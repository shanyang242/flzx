package handler

import "log"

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
	if !h.wsServer.IsNodeOnline(nodeID) {
		return
	}
	h.forwardCleanupMu.Lock()
	defer h.forwardCleanupMu.Unlock()
	for {
		rows, err := h.repo.PendingForwardCleanups(nodeID)
		if err != nil {
			log.Printf("load pending forward cleanups node=%d: %v", nodeID, err)
			return
		}
		if len(rows) == 0 {
			return
		}
		var bases []string
		realm := false
		for _, row := range rows {
			if row.Realm {
				realm = true
				continue
			}
			bases = append(bases, buildForwardServiceBaseCandidates(row.ForwardID, row.UserID, row.UserTunnelID, nil)...)
		}
		if err := h.deleteForwardServiceBasesOnNode(nodeID, bases); err != nil {
			log.Printf("delete stale forward services node=%d: %v", nodeID, err)
			return
		}
		if realm {
			warnings, err := h.syncRealmNodes([]int64{nodeID}, nil)
			if err != nil || len(warnings) != 0 {
				log.Printf("reconcile realm after deletion node=%d: %v %v", nodeID, warnings, err)
				return
			}
		}
		if err := h.repo.FinishForwardCleanups(nodeID, rows[len(rows)-1].ID); err != nil {
			log.Printf("acknowledge forward cleanups node=%d: %v", nodeID, err)
			return
		}
	}
}
