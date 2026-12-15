package handler

import (
	"errors"
	"log"
)

func (h *Handler) retryForwardCleanups() {
	if h == nil || h.repo == nil || h.wsServer == nil {
		return
	}
	ids, err := h.repo.PendingForwardCleanupNodes()
	if err != nil {
		log.Printf("list pending forward cleanup nodes: %v", err)
		return
	}
	for _, id := range ids {
		h.cleanupNodeForwards(id)
	}
}

// Keep offline or rejected requests for the next connection or maintenance tick.
// Acknowledge only the snapshot actually sent, never rows queued during the RPC.
func (h *Handler) cleanupNodeForwards(nodeID int64) {
	if h.wsServer == nil || !h.wsServer.IsNodeOnline(nodeID) {
		return
	}
	if err := h.flushForwardCleanups(nodeID); err != nil {
		log.Printf("cleanup pending forwards node=%d: %v", nodeID, err)
	}
}

func (h *Handler) flushForwardCleanups(nodeID int64) error {
	if h.wsServer == nil || !h.wsServer.IsNodeOnline(nodeID) {
		return errors.New("服务器不在线")
	}
	h.forwardCleanupMu.Lock()
	defer h.forwardCleanupMu.Unlock()
	for {
		rows, err := h.repo.PendingForwardCleanups(nodeID)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		var bases []string
		realm := false
		for _, row := range rows {
			if row.Realm {
				realm = true
				continue
			}
			for _, base := range buildForwardServiceBaseCandidates(row.ForwardID, row.UserID, row.UserTunnelID, nil) {
				if row.LiveGrantID.Valid && base == buildForwardServiceBase(row.ForwardID, row.UserID, row.LiveGrantID.Int64) {
					continue
				}
				bases = append(bases, base)
			}
		}
		if err := h.deleteForwardServiceBasesOnNode(nodeID, bases); err != nil {
			return err
		}
		if realm {
			warnings, err := h.syncRealmNodes([]int64{nodeID}, nil)
			if err != nil {
				return err
			}
			if len(warnings) > 0 {
				return errors.New(warnings[0])
			}
		}
		if err := h.repo.FinishForwardCleanups(nodeID, rows[len(rows)-1].ID); err != nil {
			return err
		}
	}
}
