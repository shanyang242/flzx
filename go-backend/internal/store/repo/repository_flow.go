package repo

import (
	"errors"
	"sort"
	"time"

	"gorm.io/gorm"

	"go-backend/internal/store/model"
)

type FlowUploadForwardMeta struct {
	ForwardID    int64
	UserID       int64
	UserTunnelID int64
	TunnelID     int64
	TrafficRatio float64
	TunnelFlow   int64
}

const flowUploadForwardMetaChunkSize = 500

func chunkFlowUploadForwardIDs(ids []int64) [][]int64 {
	if len(ids) == 0 {
		return nil
	}
	chunks := make([][]int64, 0, (len(ids)+flowUploadForwardMetaChunkSize-1)/flowUploadForwardMetaChunkSize)
	for start := 0; start < len(ids); start += flowUploadForwardMetaChunkSize {
		end := start + flowUploadForwardMetaChunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunks = append(chunks, ids[start:end])
	}
	return chunks
}

func (r *Repository) GetFlowUploadForwardMetas(forwardIDs []int64) (map[int64]FlowUploadForwardMeta, error) {
	return r.getFlowUploadForwardMetas(0, forwardIDs)
}

func (r *Repository) GetFlowUploadForwardMetasForNode(nodeID int64, forwardIDs []int64) (map[int64]FlowUploadForwardMeta, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	if nodeID <= 0 {
		return map[int64]FlowUploadForwardMeta{}, nil
	}
	return r.getFlowUploadForwardMetas(nodeID, forwardIDs)
}

func (r *Repository) getFlowUploadForwardMetas(nodeID int64, forwardIDs []int64) (map[int64]FlowUploadForwardMeta, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	if len(forwardIDs) == 0 {
		return map[int64]FlowUploadForwardMeta{}, nil
	}

	ids := make([]int64, 0, len(forwardIDs))
	seen := make(map[int64]struct{}, len(forwardIDs))
	for _, id := range forwardIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return map[int64]FlowUploadForwardMeta{}, nil
	}

	type row struct {
		ForwardID    int64   `gorm:"column:forward_id"`
		UserID       int64   `gorm:"column:user_id"`
		UserTunnelID int64   `gorm:"column:user_tunnel_id"`
		TunnelID     int64   `gorm:"column:tunnel_id"`
		TrafficRatio float64 `gorm:"column:traffic_ratio"`
		TunnelFlow   int64   `gorm:"column:tunnel_flow"`
	}

	out := make(map[int64]FlowUploadForwardMeta, len(ids))
	for _, chunk := range chunkFlowUploadForwardIDs(ids) {
		var rows []row
		query := r.db.Table("forward AS f").
			Select("f.id AS forward_id, f.user_id AS user_id, COALESCE(ut.id, 0) AS user_tunnel_id, f.tunnel_id AS tunnel_id, COALESCE(t.traffic_ratio, 1) AS traffic_ratio, COALESCE(t.flow, 1) AS tunnel_flow").
			Joins("LEFT JOIN tunnel t ON t.id = f.tunnel_id").
			Joins("LEFT JOIN user_tunnel ut ON ut.user_id = f.user_id AND ut.tunnel_id = f.tunnel_id").
			Where("f.id IN ?", chunk)
		if nodeID > 0 {
			query = query.Where("EXISTS (SELECT 1 FROM forward_port fp WHERE fp.forward_id = f.id AND fp.node_id = ?)", nodeID)
		}
		err := query.Scan(&rows).Error
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			out[row.ForwardID] = FlowUploadForwardMeta{
				ForwardID:    row.ForwardID,
				UserID:       row.UserID,
				UserTunnelID: row.UserTunnelID,
				TunnelID:     row.TunnelID,
				TrafficRatio: row.TrafficRatio,
				TunnelFlow:   row.TunnelFlow,
			}
		}
	}
	return out, nil
}

func (r *Repository) UpdateForwardStatusWithReason(forwardID int64, status int, pauseReason string, now int64) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	if status == 1 {
		pauseReason = model.ForwardPauseReasonNone
	}
	return r.db.Model(&model.Forward{}).Where("id = ?", forwardID).Updates(map[string]interface{}{
		"status": status, "pause_reason": pauseReason, "pause_pending": 0, "resume_pending": 0, "updated_time": now,
	}).Error
}

func (r *Repository) RestoreForwardControlState(forwardID int64, status int, pauseReason string, pausePending, resumePending int, updatedTime int64) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Model(&model.Forward{}).Where("id = ?", forwardID).Updates(map[string]interface{}{
		"status":         status,
		"pause_reason":   pauseReason,
		"pause_pending":  pausePending,
		"resume_pending": resumePending,
		"updated_time":   updatedTime,
	}).Error
}

func (r *Repository) MarkForwardPausePending(forwardID int64, pauseReason string, now int64) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	res := r.db.Model(&model.Forward{}).Where("id = ?", forwardID).Updates(map[string]interface{}{
		"pause_reason": pauseReason, "pause_pending": 1, "resume_pending": 0, "updated_time": now,
	})
	if res.Error == nil && res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return res.Error
}

func (r *Repository) MarkForwardResumePending(forwardID int64, now int64) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Model(&model.Forward{}).
		Where("id = ? AND (pause_pending = 1 OR (status = 0 AND pause_reason = ?))", forwardID, model.ForwardPauseReasonQuota).
		Updates(map[string]any{
			"status": 0, "pause_reason": model.ForwardPauseReasonQuota,
			"pause_pending": 0, "resume_pending": 1, "updated_time": now,
		}).Error
}

func (r *Repository) HasUnpausedUserForward(userID int64) (bool, error) {
	if err := r.ensureReady(); err != nil {
		return false, err
	}
	res := r.db.Select("id").
		Where("user_id = ? AND status = 1 AND pause_pending = 0 AND pause_reason <> ?", userID, model.ForwardPauseReasonManual).
		Limit(1).Find(&model.Forward{})
	return res.RowsAffected > 0, res.Error
}

func (r *Repository) MarkUserActiveForwardsPausePending(userID int64, pauseReason string, now int64) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Model(&model.Forward{}).
		Where("user_id = ? AND pause_reason <> ? AND (status = 1 OR resume_pending = 1 OR pause_pending = 1)", userID, model.ForwardPauseReasonManual).
		Updates(map[string]interface{}{
			"pause_reason":   pauseReason,
			"pause_pending":  1,
			"resume_pending": 0,
			"updated_time":   now,
		}).Error
}

func (r *Repository) ListActiveForwardsByUserTunnel(userID, tunnelID int64) ([]model.ForwardRecord, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var forwards []model.Forward
	query := r.db.Where("user_id = ? AND (status = 1 OR resume_pending = 1 OR pause_pending = 1)", userID)
	if tunnelID != 0 {
		query = query.Where("tunnel_id = ?", tunnelID)
	}
	err := query.Order("id ASC").Find(&forwards).Error
	if err != nil {
		return nil, err
	}
	return forwardRecordsFromModels(forwards), nil
}

func (r *Repository) GetForwardRecord(forwardID int64) (*model.ForwardRecord, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var f model.Forward
	err := r.db.Where("id = ?", forwardID).First(&f).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	fr := mapForwardToRecord(f)
	return &fr, nil
}

func (r *Repository) GetTunnelRecord(tunnelID int64) (*model.TunnelRecord, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var t model.Tunnel
	err := r.db.Where("id = ?", tunnelID).First(&t).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	tr := model.TunnelRecord{
		ID:           t.ID,
		Type:         t.Type,
		Status:       t.Status,
		Flow:         t.Flow,
		TrafficRatio: t.TrafficRatio,
	}
	if tr.Flow != 1 && tr.Flow != 2 {
		tr.Flow = 1
	}
	if tr.TrafficRatio < 0 {
		tr.TrafficRatio = 1
	}
	return &tr, nil
}

func (r *Repository) TunnelExists(tunnelID int64) (bool, error) {
	if err := r.ensureReady(); err != nil {
		return false, err
	}
	var count int64
	err := r.db.Model(&model.Tunnel{}).Where("id = ?", tunnelID).Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func sortedFlowUploadTargetIDs[T any](totals map[int64]T) []int64 {
	ids := make([]int64, 0, len(totals))
	for id := range totals {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// ApplyTrafficAccounting commits the counters, their optional nft snapshot and
// the cycle boundary together. Only a committed reset can trigger a resume.
func (r *Repository) ApplyTrafficAccounting(deltas []FlowUploadCounterDelta, states []NftCounterStateInput, now time.Time) (FlowResetTargets, error) {
	var resets FlowResetTargets
	if err := r.ensureReady(); err != nil {
		return resets, err
	}
	if len(deltas) == 0 && len(states) == 0 {
		return resets, nil
	}
	err := r.db.Transaction(func(tx *gorm.DB) error {
		if err := applyFlowUploadDeltasTx(tx, deltas, now, &resets); err != nil {
			return err
		}
		return upsertNftCounterStatesTx(tx, states, now.UnixMilli())
	})
	if err != nil {
		return FlowResetTargets{}, err
	}
	return resets, nil
}

func applyFlowUploadDeltasTx(tx *gorm.DB, deltas []FlowUploadCounterDelta, now time.Time, resets *FlowResetTargets) error {
	if tx == nil {
		return errors.New("database unavailable")
	}
	if len(deltas) == 0 {
		return nil
	}

	forwardTotals := make(map[int64]FlowUploadCounterDelta, len(deltas))
	userTotals := make(map[int64][2]int64, len(deltas))
	userTunnelTotals := make(map[int64][2]int64, len(deltas))
	for _, delta := range deltas {
		if delta.ForwardID > 0 {
			current := forwardTotals[delta.ForwardID]
			current.InFlow += delta.InFlow
			current.OutFlow += delta.OutFlow
			current.RawInFlow += delta.RawInFlow
			current.RawOutFlow += delta.RawOutFlow
			forwardTotals[delta.ForwardID] = current
		}
		if delta.UserID > 0 {
			current := userTotals[delta.UserID]
			current[0] += delta.InFlow
			current[1] += delta.OutFlow
			userTotals[delta.UserID] = current
		}
		if delta.UserTunnelID > 0 {
			current := userTunnelTotals[delta.UserTunnelID]
			current[0] += delta.InFlow
			current[1] += delta.OutFlow
			userTunnelTotals[delta.UserTunnelID] = current
		}
	}

	// Roll the cycle before adding a new upload, including when the scheduled
	// job was missed. The row locks and increments share this transaction.
	if err := resets.rollTx(tx, sortedFlowUploadTargetIDs(userTotals), sortedFlowUploadTargetIDs(userTunnelTotals), now); err != nil {
		return err
	}

	for _, forwardID := range sortedFlowUploadTargetIDs(forwardTotals) {
		total := forwardTotals[forwardID]
		if err := tx.Model(&model.Forward{}).Where("id = ?", forwardID).UpdateColumns(map[string]interface{}{
			"in_flow":      gorm.Expr("in_flow + ?", total.InFlow),
			"out_flow":     gorm.Expr("out_flow + ?", total.OutFlow),
			"raw_in_flow":  gorm.Expr("raw_in_flow + ?", total.RawInFlow),
			"raw_out_flow": gorm.Expr("raw_out_flow + ?", total.RawOutFlow),
		}).Error; err != nil {
			return err
		}
	}
	for _, userID := range sortedFlowUploadTargetIDs(userTotals) {
		total := userTotals[userID]
		if err := tx.Model(&model.User{}).Where("id = ?", userID).UpdateColumns(map[string]interface{}{
			"in_flow":  gorm.Expr("in_flow + ?", total[0]),
			"out_flow": gorm.Expr("out_flow + ?", total[1]),
		}).Error; err != nil {
			return err
		}
		if err := recordStatisticsFlowDeltaTx(tx, userID, total[0]+total[1], now); err != nil {
			return err
		}
	}
	for _, userTunnelID := range sortedFlowUploadTargetIDs(userTunnelTotals) {
		total := userTunnelTotals[userTunnelID]
		if err := tx.Model(&model.UserTunnel{}).Where("id = ?", userTunnelID).UpdateColumns(map[string]interface{}{
			"in_flow":  gorm.Expr("in_flow + ?", total[0]),
			"out_flow": gorm.Expr("out_flow + ?", total[1]),
		}).Error; err != nil {
			return err
		}
	}
	return nil
}

// ─── Statistics Queries ──────────────────────────────────────────────

func recordStatisticsFlowDeltaTx(tx *gorm.DB, userID int64, deltaBytes int64, now time.Time) error {
	if tx == nil || userID <= 0 || deltaBytes <= 0 {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	loc := now.Location()
	hourStart := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, loc)
	hourStartMs := hourStart.UnixMilli()
	nextHourMs := hourStart.Add(time.Hour).UnixMilli()
	hourLabel := hourStart.Format("15:00")

	var u model.User
	var totalFlow int64
	err := tx.Select("in_flow, out_flow").Where("id = ?", userID).First(&u).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil {
		totalFlow = u.InFlow + u.OutFlow
	}

	var existing model.StatisticsFlow
	err = tx.Where("user_id = ? AND created_time >= ? AND created_time < ?", userID, hourStartMs, nextHourMs).
		Order("id DESC").
		First(&existing).Error
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		row := model.StatisticsFlow{
			UserID:      userID,
			Flow:        deltaBytes,
			TotalFlow:   totalFlow,
			Time:        hourLabel,
			CreatedTime: hourStartMs,
		}
		return tx.Create(&row).Error
	}

	return tx.Model(&model.StatisticsFlow{}).
		Where("id = ?", existing.ID).
		UpdateColumns(map[string]interface{}{
			"flow":       gorm.Expr("flow + ?", deltaBytes),
			"total_flow": totalFlow,
		}).Error
}

func (r *Repository) ListStatisticsFlowsByUserSince(userID int64, sinceMs int64) ([]model.StatisticsFlow, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var rows []model.StatisticsFlow
	err := r.db.Where("user_id = ? AND created_time >= ?", userID, sinceMs).
		Order("created_time ASC, id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *Repository) ListStatisticsFlowsSince(sinceMs int64) ([]model.StatisticsFlow, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var rows []model.StatisticsFlow
	err := r.db.Where("created_time >= ?", sinceMs).
		Order("created_time ASC, id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *Repository) DeleteStatisticsFlowsBefore(cutoffMs int64) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Where("created_time < ?", cutoffMs).Delete(&model.StatisticsFlow{}).Error
}
