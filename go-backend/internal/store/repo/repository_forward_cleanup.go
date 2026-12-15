package repo

import (
	"gorm.io/gorm"

	"go-backend/internal/store/model"
)

// queueForwardCleanupTx records nodes whose realm configuration needs re-syncing
// after forwards are deleted or migrated.
func queueForwardCleanupTx(tx, forwardIDs *gorm.DB) error {
	return tx.Exec(`
        INSERT INTO pending_forward_cleanup (node_id, forward_id)
        SELECT DISTINCT node_id, forward_id
        FROM forward_port WHERE forward_id IN (?)`, forwardIDs).Error
}

// QueueForwardMigration snapshots the former entry nodes before the caller
// changes the tunnel and ports in the same transaction.
func (r *Repository) QueueForwardMigration(f *model.ForwardRecord) error {
	ids := r.db.Model(&model.Forward{}).Select("id").
		Where("id = ? AND tunnel_id = ? AND user_id = ?", f.ID, f.TunnelID, f.UserID)
	return queueForwardCleanupTx(r.db, ids)
}

// Delete only the rules being removed, including their accounting snapshots.
func deleteTunnelForwardsTx(tx *gorm.DB, tunnelID, userID int64) error {
	query := tx.Where("tunnel_id = ?", tunnelID)
	if userID != 0 {
		query = query.Where("user_id = ?", userID)
	}
	return deleteForwardsTx(tx, query)
}

func deleteForwardsTx(tx, query *gorm.DB) error {
	ids := query.Session(&gorm.Session{}).Model(&model.Forward{}).Select("id")
	if err := queueForwardCleanupTx(tx, ids); err != nil {
		return err
	}
	for _, dependent := range []any{&model.NftCounterState{}, &model.ForwardPort{}} {
		if err := tx.Where("forward_id IN (?)", ids).Delete(dependent).Error; err != nil {
			return err
		}
	}
	return query.Delete(&model.Forward{}).Error
}

func (r *Repository) PendingForwardCleanupNodes() ([]int64, error) {
	var ids []int64
	err := r.db.Model(&model.PendingForwardCleanup{}).Distinct("node_id").Pluck("node_id", &ids).Error
	return ids, err
}

func (r *Repository) PendingForwardCleanups(nodeID int64) ([]model.PendingForwardCleanup, error) {
	var rows []model.PendingForwardCleanup
	err := r.db.Where("node_id = ?", nodeID).Order("id ASC").Limit(200).Find(&rows).Error
	return rows, err
}

func (r *Repository) FinishForwardCleanups(nodeID, throughID int64) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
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
