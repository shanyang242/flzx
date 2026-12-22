package repo

import (
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"go-backend/internal/store/model"
)

func monthlyFlowBoundary(now time.Time, day int) time.Time {
	if day < 1 {
		return time.Time{}
	}
	boundary := func(year int, month time.Month) time.Time {
		last := time.Date(year, month+1, 0, 0, 0, 0, 0, now.Location()).Day()
		d := day
		if d > last {
			d = last
		}
		return time.Date(year, month, d, 0, 0, 0, 0, now.Location())
	}
	current := boundary(now.Year(), now.Month())
	if current.After(now) {
		return boundary(now.Year(), now.Month()-1)
	}
	return current
}

// Unknown legacy cycles are initialized without clearing existing usage. From
// that point onward the persisted boundary makes catch-up and retries safe.
// It returns the IDs whose in_flow/out_flow counters were actually zeroed.
func rollMonthlyFlowTx(tx *gorm.DB, table string, ids []int64, now time.Time) ([]int64, error) {
	var rows []struct {
		ID            int64
		FlowResetTime int64
		FlowResetAt   int64
	}
	if ids == nil {
		// Minute maintenance only discovers candidates here; locking every
		// account would serialize unrelated traffic uploads with this scan.
		if err := tx.Table(table).Select("id, flow_reset_time, flow_reset_at").Where("flow_reset_time > 0").Order("id ASC").Find(&rows).Error; err != nil {
			return nil, err
		}
		ids = make([]int64, 0, len(rows))
		for _, row := range rows {
			if row.FlowResetAt == 0 || row.FlowResetAt < monthlyFlowBoundary(now, int(row.FlowResetTime)).UnixMilli() {
				ids = append(ids, row.ID)
			}
		}
	}
	var resetIDs []int64
	for start := 0; start < len(ids); start += 500 {
		end := start + 500
		if end > len(ids) {
			end = len(ids)
		}
		rows = nil
		// Billing may have rolled a candidate while we were scanning. Read
		// fresh values under the billing row locks and recheck before resetting.
		if err := tx.Table(table).Select("id, flow_reset_time, flow_reset_at").Where("flow_reset_time > 0 AND id IN ?", ids[start:end]).Order("id ASC").Clauses(clause.Locking{Strength: "UPDATE"}).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			boundary := monthlyFlowBoundary(now, int(row.FlowResetTime)).UnixMilli()
			updates := map[string]any{}
			if row.FlowResetAt == 0 {
				updates["flow_reset_at"] = now.UnixMilli()
			} else if row.FlowResetAt < boundary {
				updates["flow_reset_at"], updates["in_flow"], updates["out_flow"] = boundary, 0, 0
				resetIDs = append(resetIDs, row.ID)
			}
			if len(updates) > 0 {
				if err := tx.Table(table).Where("id = ?", row.ID).Updates(updates).Error; err != nil {
					return nil, err
				}
			}
		}
	}
	return resetIDs, nil
}

type UserTunnelRef struct {
	ID       int64
	UserID   int64
	TunnelID int64
}

type FlowResetTargets struct {
	Users       []int64
	UserTunnels []UserTunnelRef
}

func (r *Repository) RollMonthlyFlows(now time.Time) (FlowResetTargets, error) {
	if err := r.ensureReady(); err != nil {
		return FlowResetTargets{}, err
	}
	var targets FlowResetTargets
	err := r.db.Transaction(func(tx *gorm.DB) error {
		return targets.rollTx(tx, nil, nil, now)
	})
	if err != nil {
		return FlowResetTargets{}, err
	}
	return targets, nil
}

func (targets *FlowResetTargets) rollTx(tx *gorm.DB, users, grants []int64, now time.Time) error {
	var err error
	targets.Users, err = rollMonthlyFlowTx(tx, "user", users, now)
	if err != nil {
		return err
	}
	ids, err := rollMonthlyFlowTx(tx, "user_tunnel", grants, now)
	if err != nil {
		return err
	}
	for start := 0; start < len(ids); start += 500 {
		var refs []UserTunnelRef
		if err := tx.Table("user_tunnel").Select("id, user_id, tunnel_id").
			Where("id IN ?", ids[start:min(start+500, len(ids))]).
			Order("id ASC").Find(&refs).Error; err != nil {
			return err
		}
		targets.UserTunnels = append(targets.UserTunnels, refs...)
	}
	// Mark quota-paused rules for retryable resume inside the reset transaction
	// so offline nodes or restarts still recover them once reachable.
	nowMs := now.UnixMilli()
	for start := 0; start < len(targets.Users); start += 500 {
		if err := tx.Model(&model.Forward{}).
			Where("user_id IN ? AND status = 0 AND pause_pending = 0 AND pause_reason = ?", targets.Users[start:min(start+500, len(targets.Users))], model.ForwardPauseReasonQuota).
			Updates(map[string]any{"resume_pending": 1, "updated_time": nowMs}).Error; err != nil {
			return err
		}
	}
	for _, ref := range targets.UserTunnels {
		if err := tx.Model(&model.Forward{}).
			Where("user_id = ? AND tunnel_id = ? AND status = 0 AND pause_pending = 0 AND pause_reason = ?", ref.UserID, ref.TunnelID, model.ForwardPauseReasonQuota).
			Updates(map[string]any{"resume_pending": 1, "updated_time": nowMs}).Error; err != nil {
			return err
		}
	}
	return nil
}
