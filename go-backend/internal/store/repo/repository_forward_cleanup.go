package repo

import (
	"errors"

	"gorm.io/gorm"

	"go-backend/internal/store/model"
)

// No accounting can remain after the owner is deleted. The node still
// needs to remove its old listeners.
func queueForwardCleanupTx(tx, forwardIDs *gorm.DB) error {
	return tx.Exec(`
        INSERT INTO pending_forward_cleanup (node_id, forward_id)
        SELECT DISTINCT node_id, forward_id
        FROM forward_port WHERE forward_id IN (?)`, forwardIDs).Error
}

// QueueForwardMigration snapshots the former entry nodes before the caller
// changes the tunnel and ports in the same transaction.
func (r *Repository) QueueForwardMigration(f *model.ForwardRecord) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	if f == nil {
		return nil
	}
	ids := r.db.Model(&model.Forward{}).Select("id").
		Where("id = ? AND tunnel_id = ? AND user_id = ?", f.ID, f.TunnelID, f.UserID)
	return queueForwardAccountingTx(r.db, ids)
}

// Capture ownership before the forward, tunnel or grant disappears. A
// late sample can still credit the surviving user at the original tariff.
// A never-deployed entry has no kernel, baseline or receipt to settle.
// Keep its cleanup request without requiring an impossible accounting ACK.
func queueForwardAccountingTx(tx, ids *gorm.DB) error {
	return tx.Exec(`
        INSERT INTO pending_forward_cleanup
            (node_id, forward_id, previous_user_id, previous_user_tunnel_id,
             previous_tunnel_id, previous_traffic_ratio, previous_tunnel_flow)
        SELECT DISTINCT p.node_id, f.id,
               CASE WHEN EXISTS (SELECT 1 FROM node_kernel k WHERE k.node_id=p.node_id)
                      OR EXISTS (SELECT 1 FROM nft_counter_state c WHERE c.node_id=p.node_id AND c.forward_id=f.id)
                      OR EXISTS (SELECT 1 FROM pending_kernel_settlement s WHERE s.node_id=p.node_id)
                    THEN f.user_id ELSE 0 END, COALESCE(ut.id, 0),
               f.tunnel_id, COALESCE(t.traffic_ratio, 1), COALESCE(t.flow, 1)
        FROM forward_port p JOIN forward f ON f.id = p.forward_id
        LEFT JOIN tunnel t ON t.id = f.tunnel_id
        LEFT JOIN user_tunnel ut ON ut.user_id = f.user_id AND ut.tunnel_id = f.tunnel_id
        WHERE f.id IN (?)`, ids).Error
}

// Preserve original billing ownership for every entry node that has not yet
// confirmed final counter settlement for this forward (including nodes whose
// initial state write failed before any nft_counter_state row was recorded).
func queueUnsettledForwardAccountingTx(tx *gorm.DB, forwardID int64, settledNodeIDs []int64) error {
	settled := make([]int64, 0, len(settledNodeIDs))
	seen := make(map[int64]struct{}, len(settledNodeIDs))
	for _, id := range settledNodeIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		settled = append(settled, id)
	}
	unsettledCond := `EXISTS (SELECT 1 FROM nft_counter_state c WHERE c.forward_id=p.forward_id
			AND c.node_id=p.node_id AND c.rule_hash LIKE 'realm:%' AND c.rule_hash <> 'realm:removed')
		OR EXISTS (SELECT 1 FROM pending_kernel_settlement s WHERE s.node_id=p.node_id)`
	var args []interface{}
	var nodeCond string
	if len(settled) == 0 {
		nodeCond = `EXISTS (SELECT 1 FROM node_kernel k WHERE k.node_id=p.node_id) OR ` + unsettledCond
		args = []interface{}{forwardID}
	} else {
		nodeCond = `(p.node_id NOT IN ? AND EXISTS (SELECT 1 FROM node_kernel k WHERE k.node_id=p.node_id)) OR ` + unsettledCond
		args = []interface{}{forwardID, settled}
	}
	return tx.Exec(`
        INSERT INTO pending_forward_cleanup
            (node_id, forward_id, previous_user_id, previous_user_tunnel_id,
             previous_tunnel_id, previous_traffic_ratio, previous_tunnel_flow)
        SELECT DISTINCT p.node_id, f.id, f.user_id, COALESCE(ut.id, 0),
               f.tunnel_id, COALESCE(t.traffic_ratio, 1), COALESCE(t.flow, 1)
        FROM forward_port p JOIN forward f ON f.id = p.forward_id
        LEFT JOIN tunnel t ON t.id = f.tunnel_id
        LEFT JOIN user_tunnel ut ON ut.user_id = f.user_id AND ut.tunnel_id = f.tunnel_id
        WHERE p.forward_id = ? AND (`+nodeCond+`)`, args...).Error
}

// The caller removes the grant or tunnel in this same transaction.
func deleteTunnelForwardsTx(tx *gorm.DB, tunnelID, userID int64) error {
	query := tx.Where("tunnel_id = ?", tunnelID)
	if userID != 0 {
		query = query.Where("user_id = ?", userID)
	}
	ids := query.Session(&gorm.Session{}).Model(&model.Forward{}).Select("id")
	if err := queueForwardAccountingTx(tx, ids); err != nil {
		return err
	}
	return deleteForwardRowsTx(tx, query)
}

func deleteForwardRowsTx(tx, query *gorm.DB) error {
	ids := query.Session(&gorm.Session{}).Model(&model.Forward{}).Select("id")
	// Keep only baselines awaiting an ACK from that specific node.
	if err := tx.Where("forward_id IN (?)", ids).Where(`NOT EXISTS (
		SELECT 1 FROM pending_forward_cleanup p
		WHERE p.node_id = nft_counter_state.node_id
		  AND p.forward_id = nft_counter_state.forward_id AND p.previous_user_id > 0
	)`).Delete(&model.NftCounterState{}).Error; err != nil {
		return err
	}
	if err := tx.Where("forward_id IN (?)", ids).Delete(&model.ForwardPort{}).Error; err != nil {
		return err
	}
	return query.Delete(&model.Forward{}).Error
}

func (r *Repository) PendingForwardCleanupNodes() ([]int64, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var ids []int64
	err := r.db.Model(&model.PendingForwardCleanup{}).Distinct("node_id").Pluck("node_id", &ids).Error
	return ids, err
}

func (r *Repository) PendingForwardCleanups(nodeID int64) ([]model.PendingForwardCleanup, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var rows []model.PendingForwardCleanup
	err := r.db.Where("node_id = ?", nodeID).Order("id ASC").Limit(200).Find(&rows).Error
	return rows, err
}

func (r *Repository) FinishForwardCleanups(nodeID, throughID int64) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		var pending int64
		if err := tx.Model(&model.PendingForwardCleanup{}).Where("node_id = ? AND id <= ? AND previous_user_id > 0", nodeID, throughID).Count(&pending).Error; err != nil {
			return err
		}
		if pending != 0 {
			return errors.New("旧入口流量等待结算")
		}
		// The final agent snapshot can recreate baselines after a rule was
		// deleted. Retire those only after ACK, preserving migrated/live rules.
		removed := tx.Model(&model.PendingForwardCleanup{}).Select("forward_id").
			Where("node_id = ? AND id <= ?", nodeID, throughID).
			Where("NOT EXISTS (SELECT 1 FROM forward WHERE forward.id = pending_forward_cleanup.forward_id)")
		if err := tx.Where("node_id = ? AND forward_id IN (?)", nodeID, removed).Delete(&model.NftCounterState{}).Error; err != nil {
			return err
		}
		return tx.Where("node_id = ? AND id <= ?", nodeID, throughID).Delete(&model.PendingForwardCleanup{}).Error
	})
}
