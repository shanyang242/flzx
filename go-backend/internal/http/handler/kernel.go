package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"go-backend/internal/kernel"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

const (
	kernelApplyTimeout   = 5 * time.Minute
	kernelCommandTimeout = 20 * time.Second

	kernelStatusPending = "pending"
	kernelStatusRunning = "running"
	kernelStatusStopped = "stopped"
	kernelStatusError   = "error"
)

var kernelStatusInterval = 60 * time.Second

// kernelApplyLocks serializes renders and dispatches per kernel so two edits
// in quick succession cannot reach the agent out of order.
var kernelApplyLocks sync.Map

func lockKernelApply(kernelID int64) func() {
	v, _ := kernelApplyLocks.LoadOrStore(kernelID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

type agentKernelState struct {
	Type       string `json:"type"`
	Version    string `json:"version"`
	Running    bool   `json:"running"`
	ConfigHash string `json:"configHash"`
	Error      string `json:"error"`
	Restarts   int    `json:"restarts"`
	StartedAt  int64  `json:"startedAt"`
	Logs       string `json:"logs,omitempty"`
}

type agentKernelCounter struct {
	InboundID int64  `json:"inboundId"`
	Proto     string `json:"proto"`
	Dir       string `json:"dir"`
	Bytes     int64  `json:"bytes"`
}

type agentKernelStatus struct {
	Kernels      []agentKernelState   `json:"kernels"`
	Counters     []agentKernelCounter `json:"counters"`
	Epoch        string               `json:"epoch"`
	NftAvailable bool                 `json:"nftAvailable"`
	NftError     string               `json:"nftError"`
}

func remarshal(in interface{}, out interface{}) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func kernelStateStatus(state agentKernelState, enabled bool) string {
	switch {
	case state.Running:
		return kernelStatusRunning
	case !enabled:
		return kernelStatusStopped
	case state.Error != "":
		return kernelStatusError
	default:
		return kernelStatusStopped
	}
}

// buildKernelApplyPayload renders the realm kernel's configuration into the
// KernelApply command body.
func (h *Handler) buildKernelApplyPayload(k *model.NodeKernel) (map[string]interface{}, string, error) {
	return h.buildKernelApplyPayloadWith(k, nil)
}

// buildKernelApplyPayloadWith takes realm forwards to force on or off (realm.go).
func (h *Handler) buildKernelApplyPayloadWith(k *model.NodeKernel, realmOverride map[int64]bool) (map[string]interface{}, string, error) {
	info, ok := kernel.Lookup(k.KernelType)
	if !ok || !info.Implemented || !info.Relay {
		return nil, "", fmt.Errorf("暂不支持内核 %s", k.KernelType)
	}
	return h.buildRealmApplyPayload(k, info, realmOverride)
}

// applyKernel pushes the current configuration of a realm kernel to its node.
func (h *Handler) applyKernel(kernelID int64, install bool) error {
	return h.applyKernelWith(kernelID, install, nil)
}

func (h *Handler) applyKernelWith(kernelID int64, install bool, realmOverride map[int64]bool) error {
	unlock := lockKernelApply(kernelID)
	defer unlock()

	k, err := h.repo.GetNodeKernel(kernelID)
	if err != nil {
		return err
	}
	if k == nil {
		return errors.New("内核不存在")
	}
	payload, hash, err := h.buildKernelApplyPayloadWith(k, realmOverride)
	now := time.Now().UnixMilli()
	if err != nil {
		_ = h.repo.UpdateNodeKernelFields(k.ID, map[string]interface{}{
			"status": kernelStatusError, "last_error": err.Error(), "updated_time": now,
		})
		return err
	}
	_ = h.repo.UpdateNodeKernelFields(k.ID, map[string]interface{}{"config_hash": hash, "updated_time": now})

	timeout := kernelCommandTimeout
	if install || k.InstalledVersion == "" || k.Version != "latest" && !strings.Contains(k.InstalledVersion, k.Version) {
		timeout = kernelApplyTimeout
	}
	res, err := h.sendNodeCommandWithTimeout(k.NodeID, "KernelApply", payload, timeout, false, false)
	now = time.Now().UnixMilli()
	if err != nil {
		status := kernelStatusError
		if strings.Contains(err.Error(), "不在线") {
			status = kernelStatusPending
		}
		_ = h.repo.UpdateNodeKernelFields(k.ID, map[string]interface{}{
			"status": status, "last_error": err.Error(), "updated_time": now,
		})
		return err
	}

	var state agentKernelState
	_ = remarshal(res.Data, &state)
	fields := map[string]interface{}{
		"applied_hash": hash,
		"status":       kernelStateStatus(state, k.Enabled == 1),
		"last_error":   state.Error,
		"updated_time": now,
	}
	if state.Version != "" {
		fields["installed_version"] = truncate(state.Version, 100)
	}
	return h.repo.UpdateNodeKernelFields(k.ID, fields)
}

// reconcileNodeKernels re-applies realm on a reconnecting node.
func (h *Handler) reconcileNodeKernels(nodeID int64) {
	if endpoints, _, err := h.realmNodeEndpoints(nodeID, nil); err == nil && len(endpoints) > 0 {
		if _, err := h.ensureRealmKernel(nodeID, true); err != nil {
			log.Printf("realm kernel ensure failed node_id=%d err=%v", nodeID, err)
		}
	}
	kernels, err := h.repo.ListNodeKernels(nodeID)
	if err != nil {
		return
	}
	failed := make(map[int64]error)
	for _, k := range kernels {
		if k.KernelType != kernel.TypeRealm {
			continue
		}
		if err := h.applyKernel(k.ID, true); err != nil {
			log.Printf("realm reconcile failed node_id=%d err=%v", nodeID, err)
			failed[k.ID] = err
		}
	}
	h.pollNodeKernels(nodeID, true)
	for id, failure := range failed {
		if !isRetryableError(failure) || h.wsServer == nil || !h.wsServer.IsNodeOnline(nodeID) {
			continue
		}
		if err := h.applyKernel(id, true); err != nil {
			log.Printf("realm reconcile retry failed node_id=%d err=%v", nodeID, err)
		}
	}
}

// refreshNodeKernelStatus polls one node for realm state and per-port counters.
func (h *Handler) refreshNodeKernelStatus(nodeID int64) {
	h.pollNodeKernels(nodeID, false)
}

func (h *Handler) pollNodeKernels(nodeID int64, reconnecting bool) {
	kernels, err := h.repo.ListNodeKernels(nodeID)
	if err != nil {
		return
	}
	if len(kernels) == 0 && !reconnecting {
		return
	}
	sequence, err := h.repo.NextCounterSnapshot(nodeID, "kernel")
	if err != nil {
		log.Printf("counter sequence failed: %v", err)
		return
	}

	res, err := h.sendNodeCommandWithTimeout(nodeID, "KernelStatus", map[string]interface{}{}, kernelCommandTimeout, false, false)
	if err != nil {
		return // offline, or an agent without kernel support
	}
	var status agentKernelStatus
	if err := remarshal(res.Data, &status); err != nil {
		log.Printf("kernel status decode failed node_id=%d err=%v", nodeID, err)
		return
	}
	nftErr := strings.TrimSpace(status.NftError)
	if status.NftAvailable {
		nftErr = ""
	}
	if _, err := h.repo.SetNodeNftError(nodeID, truncate(nftErr, 500)); err != nil {
		log.Printf("nft status save failed node_id=%d err=%v", nodeID, err)
	}

	now := time.Now().UnixMilli()
	byType := make(map[string]agentKernelState, len(status.Kernels))
	for _, s := range status.Kernels {
		byType[s.Type] = s
	}
	hasRealm := false
	for _, k := range kernels {
		if k.KernelType == kernel.TypeRealm {
			hasRealm = true
		}
	}
	if !hasRealm {
		if _, ok := byType[kernel.TypeRealm]; ok {
			if _, err := h.sendNodeCommandWithTimeout(nodeID, "KernelControl", map[string]interface{}{
				"type": kernel.TypeRealm, "action": "remove",
			}, kernelCommandTimeout, false, true); err != nil {
				log.Printf("realm orphan removal failed node_id=%d err=%v", nodeID, err)
			}
		}
	}
	for _, k := range kernels {
		if k.KernelType != kernel.TypeRealm {
			continue
		}
		s, ok := byType[k.KernelType]
		if !ok || s.ConfigHash != k.ConfigHash {
			// The reconnect path owns its own retry. Only a subsequent status
			// poll should repair drift for an acknowledged configuration.
			if reconnecting || k.AppliedHash != k.ConfigHash || k.ConfigHash == "" {
				continue
			}
			go func(id int64) {
				if err := h.applyKernel(id, true); err != nil {
					log.Printf("realm drift re-apply failed kernel_id=%d err=%v", id, err)
				}
			}(k.ID)
			continue
		}
		newStatus := kernelStateStatus(s, k.Enabled == 1)
		fields := map[string]interface{}{
			"status":       newStatus,
			"last_error":   s.Error,
			"applied_hash": s.ConfigHash,
			"updated_time": now,
		}
		if s.Version != "" {
			fields["installed_version"] = truncate(s.Version, 100)
		}
		_ = h.repo.UpdateNodeKernelFields(k.ID, fields)
	}

	if !status.NftAvailable || len(status.Counters) == 0 {
		return
	}
	var realmCounters []agentKernelCounter
	for _, c := range status.Counters {
		if _, ok := kernel.RealmForwardID(c.InboundID); ok {
			realmCounters = append(realmCounters, c)
		}
	}
	if len(realmCounters) == 0 {
		return
	}
	var batch flowUploadBatch
	applied, err := h.repo.ApplyCounterSnapshot(nodeID, "kernel", sequence, status.Epoch, func(tx *repo.Repository) error {
		var err error
		batch, err = (&Handler{repo: tx}).applyRealmCountersTx(nodeID, status.Epoch, realmCounters, time.UnixMilli(now))
		return err
	})
	if err != nil {
		log.Printf("realm traffic apply failed node_id=%d err=%v", nodeID, err)
		return
	}
	if applied {
		h.enforceFlowUploadBatch(nodeID, batch)
	}
}

func (h *Handler) runKernelStatusLoop(ctx context.Context) {
	defer h.jobsWG.Done()
	ticker := time.NewTicker(kernelStatusInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		nodeIDs, err := h.repo.ListKernelNodeIDs()
		if err != nil {
			log.Printf("kernel status node lookup failed: %v", err)
			continue
		}
		for _, nodeID := range nodeIDs {
			node, err := h.repo.GetNodeByID(nodeID)
			if err != nil || node == nil || node.Status != 1 {
				continue
			}
			h.refreshNodeKernelStatus(nodeID)
		}
	}
}
