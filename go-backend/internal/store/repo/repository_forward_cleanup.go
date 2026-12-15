package repo

import (
	"database/sql"
	"time"

	"gorm.io/gorm"

	"go-backend/internal/store/model"
)

// Snapshot identities before deleting either side of the join. The caller's
// transaction owns both the cleanup request and the change that requires it.
func queueForwardCleanupTx(tx *gorm.DB, tunnelID, userID, forwardID int64) error {
	return tx.Exec(`
        INSERT INTO pending_forward_cleanup (node_id, forward_id, user_id, user_tunnel_id, realm)
        SELECT DISTINCT p.node_id, f.id, f.user_id, COALESCE(ut.id, 0), LOWER(TRIM(COALESCE(t.engine, ''))) = 'realm'
        FROM forward f
        JOIN forward_port p ON p.forward_id = f.id
        JOIN tunnel t ON t.id = f.tunnel_id
        LEFT JOIN user_tunnel ut ON ut.tunnel_id = f.tunnel_id AND ut.user_id = f.user_id
        WHERE f.tunnel_id = ? AND (? = 0 OR f.user_id = ?) AND (? = 0 OR f.id = ?)`,
		tunnelID, userID, userID, forwardID, forwardID).Error
}

// QueueForwardMigration snapshots the former listeners before the caller
// changes the tunnel and ports in the same transaction.
func (r *Repository) QueueForwardMigration(f *model.ForwardRecord) error {
	return queueForwardCleanupTx(r.db, f.TunnelID, f.UserID, f.ID)
}

// Delete only the rules being removed, including their accounting snapshots.
func deleteTunnelForwardsTx(tx *gorm.DB, tunnelID, userID int64) error {
	if err := queueForwardCleanupTx(tx, tunnelID, userID, 0); err != nil {
		return err
	}
	query := tx.Where("tunnel_id = ?", tunnelID)
	if userID != 0 {
		query = query.Where("user_id = ?", userID)
	}
	ids := query.Session(&gorm.Session{}).Model(&model.Forward{}).Select("id")
	for _, dependent := range []any{&model.NftCounterState{}, &model.ForwardPort{}} {
		if err := tx.Where("forward_id IN (?)", ids).Delete(dependent).Error; err != nil {
			return err
		}
	}
	return query.Delete(&model.Forward{}).Error
}

// RecoverRevokedForward handles pending pauses from before cleanup identities
// were persisted. Verify ownership and absence of a grant in the same transaction.
func (r *Repository) RecoverRevokedForward(nodeID, forwardID, userID, grantID int64) (bool, error) {
	queued := false
	err := r.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Exec(`
			INSERT INTO pending_forward_cleanup (node_id, forward_id, user_id, user_tunnel_id, realm)
			SELECT DISTINCT p.node_id, f.id, f.user_id, ?, 0
			FROM forward f
			JOIN user u ON u.id=f.user_id AND u.role_id<>0
			JOIN tunnel t ON t.id=f.tunnel_id AND LOWER(TRIM(COALESCE(t.engine, ''))) <> 'realm'
			JOIN forward_port p ON p.forward_id=f.id
			WHERE f.id=? AND f.user_id=? AND f.pause_pending=1 AND f.pause_reason=?
			  AND EXISTS (SELECT 1 FROM forward_port WHERE forward_id=f.id AND node_id=?)
			  AND NOT EXISTS (SELECT 1 FROM user_tunnel WHERE user_id=f.user_id AND tunnel_id=f.tunnel_id)
			  AND NOT EXISTS (SELECT 1 FROM user_tunnel WHERE id=?)`,
			grantID, forwardID, userID, model.ForwardPauseReasonDisabled, nodeID, grantID)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		queued = true
		return r.WithTx(tx).UpdateForwardStatusWithReason(forwardID, 0, model.ForwardPauseReasonDisabled, time.Now().UnixMilli())
	})
	return queued && err == nil, err
}

func (r *Repository) PendingForwardCleanupNodes() ([]int64, error) {
	var ids []int64
	err := r.db.Model(&model.PendingForwardCleanup{}).Distinct("node_id").Pluck("node_id", &ids).Error
	return ids, err
}

type ForwardCleanup struct {
	model.PendingForwardCleanup
	LiveGrantID sql.NullInt64
}

// A retry may run after a rollback or a move back to the same node. A live
// GOST identity, including an administrator's zero grant, must be preserved.
func (r *Repository) PendingForwardCleanups(nodeID int64) ([]ForwardCleanup, error) {
	var rows []ForwardCleanup
	err := r.db.Raw(`SELECT pc.*, (
        SELECT COALESCE(ut.id, 0) FROM forward f
        JOIN forward_port p ON p.forward_id = f.id AND p.node_id = pc.node_id
        JOIN tunnel t ON t.id = f.tunnel_id AND LOWER(TRIM(COALESCE(t.engine, ''))) <> 'realm'
        JOIN user u ON u.id = f.user_id
        LEFT JOIN user_tunnel ut ON ut.user_id = f.user_id AND ut.tunnel_id = f.tunnel_id
        WHERE f.id = pc.forward_id AND f.user_id = pc.user_id AND (ut.id IS NOT NULL OR u.role_id = 0)
        ORDER BY ut.id LIMIT 1
    ) AS live_grant_id FROM pending_forward_cleanup pc
    WHERE pc.node_id = ? ORDER BY pc.id LIMIT 200`, nodeID).Scan(&rows).Error
	return rows, err
}

func (r *Repository) FinishForwardCleanups(nodeID, throughID int64) error {
	return r.db.Where("node_id = ? AND id <= ?", nodeID, throughID).Delete(&model.PendingForwardCleanup{}).Error
}
