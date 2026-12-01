package handler

import (
	"log"
	"strings"

	"go-backend/internal/store/repo"
)

// Validate local node forward ownership before building counters or enforcing quotas.
func (h *Handler) buildNodeFlowUploadBatch(nodeID int64, items []flowItem, metas map[int64]repo.FlowUploadForwardMeta) flowUploadBatch {
	if h == nil || h.repo == nil || nodeID <= 0 {
		return flowUploadBatch{}
	}
	forwardIDs, err := h.repo.ListForwardIDsByNode(nodeID)
	if err != nil {
		log.Printf("flow node ownership lookup failed node_id=%d err=%v", nodeID, err)
		return flowUploadBatch{err: err}
	}
	nodeForwards := make(map[int64]struct{}, len(forwardIDs))
	for _, forwardID := range forwardIDs {
		nodeForwards[forwardID] = struct{}{}
	}
	localItems := make([]flowItem, 0, len(items))
	for _, item := range items {
		name := strings.TrimSpace(item.N)
		if forwardID, userID, _, ok := parseFlowServiceIDs(name); ok {
			if meta, exists := metas[forwardID]; exists {
				if _, onNode := nodeForwards[forwardID]; !onNode || meta.UserID != userID {
					continue
				}
			}
		}
		localItems = append(localItems, item)
	}
	return h.buildFlowUploadBatch(localItems, metas)
}
