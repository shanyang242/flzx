package handler

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"go-backend/internal/kernel"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

// A successful apply may be the only place a stopped listener's counters
// are ever returned. Store that receipt separately from the ledger write.
type kernelSettlement struct {
	ReceiptID   string
	Prior       bool
	Active      []int64
	ThroughID   int64
	Epoch       string
	Flushed     []agentKernelCounter
	NewCounters []agentKernelCounter
}

// Send the ACK only after both the ledger and the duplicate guard commit.
// A lost ACK causes another delivery of the same immutable receipt.
func (h *Handler) settleApply(nodeID int64, state agentKernelState, active []int64, throughID int64, requireSnapshot bool, now int64) string {
	if state.NftError != "" {
		return state.NftError
	}
	if (throughID > 0 || requireSnapshot || state.ReceiptID != "" || state.PriorReceipt) && !state.confirmsSnapshot() {
		return errSnapshotPending.Error()
	}
	if state.NftSyncPending {
		return "计量规则等待重新同步"
	}
	if state.ReceiptID != "" || state.PriorReceipt {
		if id, err := hex.DecodeString(state.ReceiptID); err != nil || len(id) != 16 {
			return "计量回执编号无效"
		}
		for _, c := range state.NewCounters {
			if _, ok := kernel.RealmForwardID(c.InboundID); !ok || c.Bytes != 0 || c.Epoch == "" ||
				(c.Dir != "in" && c.Dir != "out") || (c.Proto != "tcp" && c.Proto != "udp") {
				return "计量回执的初始计数无效"
			}
		}
	}
	if state.PriorReceipt {
		// This sample predates the current render. Only the following apply
		// can confirm its active set or transfer billing ownership.
		active, throughID = nil, 0
	}
	err := h.commitKernelApplyCounters(nodeID, kernelSettlement{
		ReceiptID: state.ReceiptID, Prior: state.PriorReceipt,
		Active: active, ThroughID: throughID,
		Epoch: state.FlushedEpoch, Flushed: state.FlushedCounters, NewCounters: state.NewCounters,
	}, now)
	if err != nil {
		log.Printf("kernel accounting node_id=%d: %v", nodeID, err)
		return "计量回执未结算，请检查数据库和面板日志"
	}
	if state.ReceiptID != "" {
		resp, err := h.sendNodeCommandWithTimeout(nodeID, "KernelReceiptAck", map[string]string{"receiptId": state.ReceiptID}, kernelCommandTimeout, false)
		if err != nil || resp.Type != "KernelReceiptAckResponse" {
			return "计量已入账，等待节点确认"
		}
	}
	return ""
}

func (h *Handler) commitKernelApplyCounters(nodeID int64, receipt kernelSettlement, now int64) error {
	data, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	if err := h.repo.QueueKernelSettlement(&model.PendingKernelSettlement{NodeID: nodeID, ReceivedAt: now, Payload: data}); err != nil {
		return fmt.Errorf("保存计量回执失败: %w", err)
	}
	return h.retryKernelSettlements(nodeID)
}

// The receipt, byte deltas, reset markers and migration ownership move
// together. A failed write leaves the previous baselines and receipt intact.
func (h *Handler) retryKernelSettlements(nodeID int64) error {
	for {
		var batch flowUploadBatch
		var found bool
		err := h.repo.Transaction(func(tx *repo.Repository) error {
			row, err := tx.OldestKernelSettlement(nodeID)
			if err != nil || row == nil {
				return err
			}
			found = true
			var receipt kernelSettlement
			if err := json.Unmarshal(row.Payload, &receipt); err != nil {
				return err
			}
			if receipt.ReceiptID != "" {
				first, err := tx.ClaimKernelReceipt(nodeID, receipt.ReceiptID)
				if err != nil {
					return err
				}
				if !first {
					return tx.FinishKernelSettlement(row.ID)
				}
			}
			seq, err := tx.NextCounterSnapshot(nodeID, "kernel")
			if err != nil {
				return err
			}
			applied, err := tx.ApplyCounterSnapshot(nodeID, "kernel", seq, receipt.Epoch, func(ledger *repo.Repository) error {
				now := time.UnixMilli(row.ReceivedAt)
				accounting := &Handler{repo: ledger}
				if len(receipt.Flushed) > 0 {
					if receipt.Epoch == "" {
						return errors.New("最终计量回执缺少计数周期")
					}
					batch, err = accounting.applyRealmCountersTx(nodeID, receipt.Epoch, receipt.Flushed, now)
					if err != nil {
						return err
					}
				}
				if !receipt.Prior {
					if err := ledger.ResetRemovedNftCounterStates(nodeID, receipt.Active, row.ReceivedAt); err != nil {
						return err
					}
				}
				if err := accounting.seedNewCounters(nodeID, receipt, now); err != nil {
					return err
				}
				return ledger.SettleMigrations(nodeID, receipt.ThroughID, errSnapshotPending.Error())
			})
			if err != nil {
				return err
			}
			if !applied {
				// A delayed reply from an already retired generation cannot
				// advance baselines. Leaving it at the head blocks every
				// subsequent report. Keep migration ownership pending until
				// a current-generation apply confirms the cutover.
				log.Printf("discarding retired kernel receipt node_id=%d receipt_id=%d", nodeID, row.ID)
			}
			return tx.FinishKernelSettlement(row.ID)
		})
		if err != nil || !found {
			return err
		}
		// A caller may hold quotaControlMu or the kernel apply lock.
		if len(batch.flowDeltas) > 0 || len(batch.resets.Users) > 0 || len(batch.resets.UserTunnels) > 0 {
			go h.enforceFlowUploadBatch(nodeID, batch)
		}
	}
}

// Do not infer zero for an old agent, a restored counter, or an unknown
// generation. Only the explicit, per-rule acknowledgement is authoritative.
func (h *Handler) seedNewCounters(nodeID int64, s kernelSettlement, now time.Time) error {
	if len(s.NewCounters) == 0 {
		return nil
	}
	active := make(map[int64]bool, len(s.Active))
	for _, id := range s.Active {
		active[id] = true
	}
	var zeros []agentKernelCounter
	for _, c := range s.NewCounters {
		id, ok := kernel.RealmForwardID(c.InboundID)
		// A previous render may include newly created ports the next
		// render removes. NodeAccountingMetas still checks their ownership.
		if ok && (active[id] || s.Prior) && c.Epoch != "" && c.Bytes == 0 {
			zeros = append(zeros, c)
		}
	}
	_, err := h.applyRealmCountersTx(nodeID, "", zeros, now)
	return err
}
