package repo

import (
	"go-backend/internal/store/model"

	"gorm.io/gorm/clause"
)

// At most one generation of a rule runs on a node. If the node was offline
// for several moves, its first unacknowledged owner still owns the counters.
// Results are strictly scoped to forwards currently assigned to nodeID or
// awaiting migration settlement on nodeID so one node cannot forge traffic
// counters for forwards owned by another node.
func (r *Repository) NodeAccountingMetas(nodeID int64, ids []int64) (map[int64]FlowUploadForwardMeta, error) {
	metas, err := r.GetFlowUploadForwardMetasForNode(nodeID, ids)
	if err != nil || len(ids) == 0 {
		return metas, err
	}
	for _, chunk := range chunkFlowUploadForwardIDs(ids) {
		var old []model.PendingForwardCleanup
		if err := r.db.Where("node_id = ? AND previous_user_id > 0 AND forward_id IN ?", nodeID, chunk).
			Where("EXISTS (SELECT 1 FROM user WHERE user.id = pending_forward_cleanup.previous_user_id)").
			Order("id DESC").Find(&old).Error; err != nil {
			return nil, err
		}
		for _, row := range old {
			metas[row.ForwardID] = FlowUploadForwardMeta{
				ForwardID: row.ForwardID, UserID: row.PreviousUserID, UserTunnelID: row.PreviousUserTunnelID,
				TunnelID: row.PreviousTunnelID, TrafficRatio: row.PreviousTrafficRatio, TunnelFlow: row.PreviousTunnelFlow,
			}
		}
	}
	return metas, nil
}

// Capture this bound before rendering. A migration started during an RPC
// must retain its own billing context until a later apply.
func (r *Repository) PendingMigrationBound(nodeID int64) (int64, error) {
	if err := r.ensureReady(); err != nil {
		return 0, err
	}
	var id int64
	err := r.db.Model(&model.PendingForwardCleanup{}).Select("COALESCE(MAX(id), 0)").Where("node_id = ? AND previous_user_id > 0", nodeID).Scan(&id).Error
	return id, err
}

func (r *Repository) SettleMigrations(nodeID, throughID int64, snapshotWarning string) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	if throughID == 0 {
		return nil
	}
	if err := r.db.Model(&model.PendingForwardCleanup{}).
		Where("node_id = ? AND id <= ? AND previous_user_id > 0", nodeID, throughID).
		Update("previous_user_id", 0).Error; err != nil {
		return err
	}
	// A newer migration or an unrelated agent error must survive this receipt.
	pending := r.db.Model(&model.PendingForwardCleanup{}).Select("1").Where("node_id = ? AND previous_user_id > 0", nodeID)
	return r.db.Model(&model.Node{}).Where("id = ? AND nft_error = ?", nodeID, snapshotWarning).
		Where("NOT EXISTS (?)", pending).Update("nft_error", "").Error
}

func (r *Repository) QueueKernelSettlement(row *model.PendingKernelSettlement) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Create(row).Error
}

// ClaimKernelReceipt must run in the ledger transaction. The node-scoped
// generation key survives queue deletion, restarts and a lost acknowledgement.
// Keep it separate from the stream of retired nft table epochs.
func (r *Repository) ClaimKernelReceipt(nodeID int64, id string) (bool, error) {
	if err := r.ensureReady(); err != nil {
		return false, err
	}
	res := r.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.CounterEpoch{
		NodeID: nodeID, Source: "kernel-receipt", Epoch: id,
	})
	return res.RowsAffected == 1, res.Error
}

func (r *Repository) OldestKernelSettlement(nodeID int64) (*model.PendingKernelSettlement, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var row model.PendingKernelSettlement
	res := r.db.Where("node_id = ?", nodeID).Order("id ASC").Limit(1).Find(&row)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, res.Error
	}
	return &row, nil
}

func (r *Repository) FinishKernelSettlement(id int64) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Delete(&model.PendingKernelSettlement{}, id).Error
}
