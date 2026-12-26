package handler

import (
	"context"
	"encoding/json"
	"time"

	"go-backend/internal/kernel"
	"go-backend/internal/ws"
)

// A fresh connection reports "checking" until the updater receives an ACK.
// Start here, not in the HTTP request: closing the tab or restarting the panel
// while a node is rebooting must not abandon its health check.
func (h *Handler) checkAgentUpdate(id int64) {
	status, online := h.wsServer.AgentStatus(id)
	if !online || status.Mode != "script" || !status.Supported || status.Phase != "checking" ||
		!agentJobID.MatchString(status.JobID) || !stableAgentVersion.MatchString(status.Version) ||
		status.Version != status.TargetVersion {
		return
	}
	if _, checking := h.agentChecks.LoadOrStore(id, struct{}{}); checking {
		return
	}
	go func() {
		defer h.agentChecks.Delete(id)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
		defer cancel()
		tick := time.NewTicker(3 * time.Second)
		defer tick.Stop()
		for {
			current, online := h.wsServer.AgentStatus(id)
			if !online || !sameAgentCheck(current, status) || h.confirmAgentUpdate(ctx, id, status) {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}

func sameAgentCheck(current, expected ws.AgentUpdateStatus) bool {
	return current.Supported && current.Mode == "script" && current.Phase == "checking" &&
		current.JobID == expected.JobID && current.Version == expected.TargetVersion &&
		current.TargetVersion == expected.TargetVersion
}

func (h *Handler) confirmAgentUpdate(ctx context.Context, id int64, expected ws.AgentUpdateStatus) bool {
	unlock := h.tryAgentLock(id)
	if unlock == nil {
		return false // the reconnect renderer or a concurrent edit is still applying
	}
	defer unlock()
	if !h.agentHealthy(ctx, id) {
		return false
	}
	current, err := h.agentCommand(ctx, id, "AgentUpdateStatus", nil)
	if err != nil || !sameAgentCheck(current, expected) {
		return false
	}
	confirmed, err := h.agentCommand(ctx, id, "AgentUpdateConfirm", map[string]string{"jobId": expected.JobID})
	return err == nil && confirmed.Phase == "succeeded" && confirmed.JobID == expected.JobID &&
		confirmed.Version == expected.TargetVersion && confirmed.TargetVersion == expected.TargetVersion
}

// Verify the actual render and both directions of live traffic accounting.
// An idle node needs no nftables counters. Neither a pending migration nor an
// uncommitted settlement may disappear behind a successful upgrade status.
func (h *Handler) agentHealthy(ctx context.Context, id int64) bool {
	result, err := h.sendNodeCommandWithContext(ctx, id, "KernelStatus", map[string]any{}, kernelCommandTimeout, false)
	var status agentKernelStatus
	if err != nil || result.Type != "KernelStatusResponse" || json.Unmarshal(result.KernelData, &status) != nil ||
		status.Kernels == nil || status.NftSyncPending {
		return false
	}
	if bound, err := h.repo.PendingMigrationBound(id); err != nil || bound != 0 {
		return false
	}
	if pending, err := h.repo.OldestKernelSettlement(id); err != nil || pending != nil {
		return false
	}
	k, err := h.repo.GetNodeKernelByType(id, kernel.TypeRealm)
	if err != nil {
		return false
	}
	if k == nil {
		endpoints, _, err := h.realmNodeEndpoints(id, realmRenderOptions{})
		return err == nil && len(endpoints) == 0 && len(status.Kernels) == 0
	}
	if len(status.Kernels) != 1 {
		return false
	}
	state := status.Kernels[0]
	payload, hash, active, err := h.buildKernelApplyPayloadInternal(k, realmRenderOptions{})
	if err != nil || state.Type != kernel.TypeRealm || state.Error != "" || state.NftSyncPending {
		return false
	}
	enabled, ok := payload["enabled"].(bool)
	filter, _ := payload["tcpFilter"].(*kernel.TCPFilter)
	if !ok || !kernelApplyConfirmed(state, hash, enabled, filter) {
		return false
	}
	return !enabled || (state.NftError == "" && status.NftAvailable && status.NftError == "" &&
		agentCountersReady(active, status.Counters))
}

func agentCountersReady(active []int64, counters []agentKernelCounter) bool {
	if len(active) == 0 {
		return false
	}
	seen := make(map[nftCounterStateKey]struct{}, len(counters))
	for _, c := range counters {
		id, ok := kernel.RealmForwardID(c.InboundID)
		if !ok || c.Bytes < 0 {
			return false
		}
		seen[nftCounterKey(id, c.Proto, c.Dir)] = struct{}{}
	}
	for _, id := range active {
		for _, proto := range []string{"tcp", "udp"} {
			for _, dir := range []string{"in", "out"} {
				if _, ok := seen[nftCounterKey(id, proto, dir)]; !ok {
					return false
				}
			}
		}
	}
	return true
}
