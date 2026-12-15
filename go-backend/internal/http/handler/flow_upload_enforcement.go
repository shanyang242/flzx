package handler

// enforceFlowUploadBatch acts on a counted traffic batch: resuming any monthly
// resets and enforcing both user-level and per-tunnel quotas.
func (h *Handler) enforceFlowUploadBatch(_ int64, batch flowUploadBatch) {
	h.resumeMonthlyFlows(batch.resets)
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
