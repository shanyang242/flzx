package handler

// enforceFlowUploadBatch acts on an upload once it is counted: services no
// forward owns go, and both user-level and per-tunnel quotas are enforced.
func (h *Handler) enforceFlowUploadBatch(nodeID int64, batch flowUploadBatch) {
	h.resumeMonthlyFlows(batch.resets)
	if len(batch.orphanServices) > 0 {
		names := make([]string, 0, len(batch.orphanServices))
		for name := range batch.orphanServices {
			names = append(names, name)
		}
		h.sendDeleteOrphanedForwardServices(nodeID, names)
	}
	seenUsers := make(map[int64]struct{})
	seenUserTunnels := make(map[int64]struct{})
	for _, delta := range batch.flowDeltas {
		if delta.UserID > 0 {
			if _, ok := seenUsers[delta.UserID]; !ok {
				seenUsers[delta.UserID] = struct{}{}
				h.enforceUserForwardFlowLimit(delta.UserID)
			}
		}
		if delta.UserTunnelID > 0 {
			if _, ok := seenUserTunnels[delta.UserTunnelID]; !ok {
				seenUserTunnels[delta.UserTunnelID] = struct{}{}
				h.enforceUserTunnelForwardLimits(delta.UserTunnelID)
			}
		}
	}
}
