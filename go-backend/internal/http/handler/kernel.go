package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"go-backend/internal/kernel"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

const (
	kernelApplyTimeout = 5 * time.Minute

	kernelStatusPending = "pending"
	kernelStatusRunning = "running"
	kernelStatusStopped = "stopped"
	kernelStatusError   = "error"
)

var (
	kernelCommandTimeout      = 20 * time.Second
	kernelStatusInterval      = 15 * time.Second
	errUnconfirmedApply       = errors.New("节点未确认本次内核配置")
	errSnapshotPending        = errors.New("切换快照尚未确认，保留原计费归属")
	errKernelAlreadyConverged = errors.New("kernel already converged")
)

type agentKernelState struct {
	TCPFilter       *filterStats         `json:"tcpFilter,omitempty"`
	Type            string               `json:"type"`
	Version         string               `json:"version"`
	Running         bool                 `json:"running"`
	ConfigHash      string               `json:"configHash"`
	Error           string               `json:"error"`
	Restarts        int                  `json:"restarts"`
	StartedAt       int64                `json:"startedAt"`
	Logs            []string             `json:"logs,omitempty"`
	SnapshotStatus  string               `json:"snapshotStatus,omitempty"`
	SnapshotCount   int                  `json:"snapshotCount,omitempty"`
	FlushedCounters []agentKernelCounter `json:"flushedCounters,omitempty"`
	FlushedEpoch    string               `json:"flushedEpoch,omitempty"`
	NewCounters     []agentKernelCounter `json:"newCounters,omitempty"`
	ReceiptID       string               `json:"receiptId,omitempty"`
	PriorReceipt    bool                 `json:"priorReceipt,omitempty"`
	NftSyncPending  bool                 `json:"nftSyncPending,omitempty"`
	NftError        string               `json:"nftError,omitempty"`
}

type agentKernelCounter struct {
	InboundID int64  `json:"inboundId"`
	Proto     string `json:"proto"`
	Dir       string `json:"dir"`
	Bytes     int64  `json:"bytes"`
	Epoch     string `json:"epoch,omitempty"`
}

type agentKernelStatus struct {
	TCPFilterVersion int                  `json:"tcpFilterVersion"`
	Kernels          []agentKernelState   `json:"kernels"`
	Counters         []agentKernelCounter `json:"counters"`
	Epoch            string               `json:"epoch"`
	NftAvailable     bool                 `json:"nftAvailable"`
	NftError         string               `json:"nftError"`
	NftSyncPending   bool                 `json:"nftSyncPending,omitempty"`
}

type filterStats struct {
	Listeners     int    `json:"listeners"`
	Active        int    `json:"active"`
	BlockedHTTP   uint64 `json:"blockedHttp"`
	BlockedTLS    uint64 `json:"blockedTls"`
	BlockedSOCKS  uint64 `json:"blockedSocks"`
	BufferLimited uint64 `json:"bufferLimited"`
	OverLimit     uint64 `json:"overLimit"`
}

type filterReport struct {
	Supported bool         `json:"supported"`
	Stats     *filterStats `json:"stats,omitempty"`
}

func (h *Handler) recordFilterStatus(nodeID int64, status agentKernelStatus) {
	report := filterReport{Supported: status.TCPFilterVersion >= 1}
	for _, k := range status.Kernels {
		if k.Type == kernel.TypeRealm && k.Running {
			report.Stats = k.TCPFilter
		}
	}
	h.filterReports.Store(nodeID, report)
}

// Check the current connection even for a node without any active forwards.
func (h *Handler) requireTCPFilter(nodeID int64) error {
	if h.wsServer == nil || !h.wsServer.IsNodeOnline(nodeID) {
		return errors.New("请在服务器上线后开启协议屏蔽")
	}
	res, err := h.sendNodeCommandWithTimeout(nodeID, "KernelStatus", map[string]any{}, kernelCommandTimeout, false)
	if err != nil {
		return fmt.Errorf("无法确认服务器的协议屏蔽能力: %w", err)
	}
	var status agentKernelStatus
	if res.Type != "KernelStatusResponse" || json.Unmarshal(res.KernelData, &status) != nil {
		return errors.New("服务器未返回有效的内核状态")
	}
	h.recordFilterStatus(nodeID, status)
	if status.TCPFilterVersion < 1 {
		return errors.New("该服务器不支持协议屏蔽，请先升级 Agent")
	}
	return nil
}

// Switching billing ownership needs positive evidence. A missing slice alone
// cannot distinguish a legitimate empty table from an incomplete receipt.
func (s agentKernelState) confirmsSnapshot() bool {
	if s.NftSyncPending || s.NftError != "" || s.SnapshotCount != len(s.FlushedCounters) {
		return false
	}
	if s.SnapshotStatus == "empty" {
		return s.SnapshotCount == 0 && s.FlushedEpoch == ""
	}
	if s.SnapshotStatus != "complete" || s.SnapshotCount == 0 || strings.TrimSpace(s.FlushedEpoch) == "" {
		return false
	}
	seen := make(map[nftCounterStateKey]bool, len(s.FlushedCounters))
	for _, c := range s.FlushedCounters {
		id, ok := kernel.RealmForwardID(c.InboundID)
		if !ok || c.Bytes < 0 || (c.Proto != "tcp" && c.Proto != "udp") || (c.Dir != "in" && c.Dir != "out") {
			return false
		}
		key := nftCounterKey(id, c.Proto, c.Dir)
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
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

func (h *Handler) buildKernelApplyPayloadInternal(k *model.NodeKernel, opts realmRenderOptions) (map[string]interface{}, string, []int64, error) {
	info, ok := kernel.Lookup(k.KernelType)
	if !ok || !info.Implemented || !info.Relay {
		return nil, "", nil, fmt.Errorf("暂不支持内核 %s", k.KernelType)
	}
	return h.buildRealmApplyPayload(k, info, opts)
}

// applyKernel pushes the current configuration of a realm kernel to its node.
func (h *Handler) applyKernel(kernelID int64, install bool) error {
	return h.withKernelApplyLock(kernelID, func() error {
		return h.applyKernelWithLocked(kernelID, install, realmRenderOptions{})
	})
}

// Reconnect and drift repair start with a kernel ID. Join the same per-node
// lock as the normal render path, including the first render on a new node.
func (h *Handler) withKernelApplyLock(kernelID int64, apply func() error) error {
	k, err := h.repo.GetNodeKernel(kernelID)
	if err != nil {
		return err
	}
	if k == nil {
		return errors.New("内核不存在")
	}
	defer h.lockKernelApply(k.NodeID)()
	return apply()
}

func kernelApplyConfirmed(state agentKernelState, hash string, enabled bool, filter *kernel.TCPFilter) bool {
	return hash != "" &&
		state.ConfigHash == hash &&
		state.Running == enabled &&
		(!enabled || filter == nil || (state.TCPFilter != nil && state.TCPFilter.Listeners == len(filter.Listeners))) &&
		(filter != nil || state.TCPFilter == nil)
}

func (h *Handler) applyKernelWithLocked(kernelID int64, install bool, opts realmRenderOptions) error {
	return h.applyKernelLocked(kernelID, install, opts.snapshotCounters, func(k *model.NodeKernel) (map[string]interface{}, string, []int64, error) {
		return h.buildKernelApplyPayloadInternal(k, opts)
	})
}

// repairKernelDrift reconciles a node whose reported configHash no longer
// matches the current DB render, skipping duplicate applies when a concurrent
// operation has already converged the kernel after pollStartedAt.
func (h *Handler) repairKernelDrift(kernelID int64, pollStartedAt int64) error {
	return h.withKernelApplyLock(kernelID, func() error {
		return h.applyKernelLocked(kernelID, true, false, func(k *model.NodeKernel) (map[string]interface{}, string, []int64, error) {
			payload, hash, activeForwardIDs, err := h.buildKernelApplyPayloadInternal(k, realmRenderOptions{})
			if err != nil {
				return nil, "", nil, err
			}
			if k.AppliedHash == hash && k.UpdatedTime >= pollStartedAt {
				return nil, hash, activeForwardIDs, errKernelAlreadyConverged
			}
			return payload, hash, activeForwardIDs, nil
		})
	})
}

func (h *Handler) applyKernelLocked(kernelID int64, install bool, requireSnapshot bool, build func(*model.NodeKernel) (map[string]interface{}, string, []int64, error)) error {
	k, err := h.repo.GetNodeKernel(kernelID)
	if err != nil {
		return err
	}
	if k == nil {
		return errors.New("内核不存在")
	}
	throughID, err := h.repo.PendingMigrationBound(k.NodeID)
	if err != nil {
		return err
	}
	payload, hash, activeForwardIDs, err := build(k)
	if errors.Is(err, errKernelAlreadyConverged) {
		return nil
	}
	now := time.Now().UnixMilli()
	if err != nil {
		_ = h.repo.UpdateNodeKernelFields(k.ID, map[string]interface{}{
			"status": kernelStatusError, "last_error": err.Error(), "updated_time": now,
		})
		return err
	}
	if throughID > 0 || requireSnapshot {
		payload["snapshotCounters"] = true
	}
	// Bind recovery to the rendered config and the exact migration boundary.
	// Older agents ignore this field and do not return a receipt ID.
	enabled, hasEnabled := payload["enabled"].(bool)
	payload["counterScope"] = fmt.Sprintf("%s:%t:%d", hash, enabled, throughID)
	_ = h.repo.UpdateNodeKernelFields(k.ID, map[string]interface{}{"config_hash": hash, "updated_time": now})

	timeout := kernelCommandTimeout
	if install || k.InstalledVersion == "" || k.Version != "latest" && !strings.Contains(k.InstalledVersion, k.Version) {
		timeout = kernelApplyTimeout
	}
	filter, _ := payload["tcpFilter"].(*kernel.TCPFilter)
	if k.Enabled == 0 {
		activeForwardIDs = nil
	}
	var state agentKernelState
	var accountingErr string
	// At most one outstanding receipt. Drain it before retrying the current
	// render; a different operation must never confirm this migration.
	for attempt := 0; ; attempt++ {
		res, err := h.sendNodeCommandWithTimeout(k.NodeID, "KernelApply", payload, timeout, false)
		now = time.Now().UnixMilli()
		state = agentKernelState{}
		if err == nil && (res.Type != "KernelApplyResponse" || json.Unmarshal(res.KernelData, &state) != nil ||
			state.Type != k.KernelType || hash == "" || !hasEnabled) {
			err = errUnconfirmedApply
		}
		if err == nil && !state.PriorReceipt && !kernelApplyConfirmed(state, hash, enabled, filter) {
			err = errUnconfirmedApply
		}
		if err != nil {
			status := kernelStatusError
			if errors.Is(err, errUnconfirmedApply) || isNodeOfflineOrTimeoutError(err) {
				status = kernelStatusPending
			}
			_ = h.repo.UpdateNodeKernelFields(k.ID, map[string]interface{}{
				"status": status, "last_error": err.Error(), "updated_time": now,
			})
			return err
		}
		if state.PriorReceipt && attempt > 0 {
			accountingErr = errSnapshotPending.Error()
			break
		}
		accountingErr = h.settleApply(k.NodeID, state, activeForwardIDs, throughID, requireSnapshot, now)
		if accountingErr != "" || !state.PriorReceipt {
			break
		}
	}
	if state.PriorReceipt && !kernelApplyConfirmed(state, hash, enabled, filter) {
		// The agent withheld the new config while draining a prior receipt and
		// the follow-up apply did not run. Never mark applied_hash or succeed.
		errMsg := accountingErr
		if errMsg == "" {
			errMsg = errUnconfirmedApply.Error()
		}
		if accountingErr != "" {
			_, _ = h.repo.SetNodeNftError(k.NodeID, truncate(accountingErr, 500))
		}
		_ = h.repo.UpdateNodeKernelFields(k.ID, map[string]interface{}{
			"status":       kernelStatusPending,
			"last_error":   truncate(errMsg, 500),
			"updated_time": now,
		})
		return fmt.Errorf("%w: %s", errUnconfirmedApply, errMsg)
	}
	if state.TCPFilter != nil {
		h.filterReports.Store(k.NodeID, filterReport{Supported: true, Stats: state.TCPFilter})
	} else if prev, ok := h.filterReports.Load(k.NodeID); ok {
		h.filterReports.Store(k.NodeID, filterReport{Supported: prev.(filterReport).Supported})
	}
	// Realm may already be serving the new configuration even when accounting
	// is delayed. Preserve this distinction instead of rolling back the service.
	fields := map[string]interface{}{
		"applied_hash": hash,
		"status":       kernelStateStatus(state, k.Enabled == 1),
		"last_error":   state.Error,
		"updated_time": now,
	}
	if accountingErr != "" {
		_, _ = h.repo.SetNodeNftError(k.NodeID, truncate(accountingErr, 500))
		fields["status"] = kernelStatusPending
		fields["last_error"] = truncate(accountingErr, 500)
	}
	if state.Version != "" {
		fields["installed_version"] = truncate(state.Version, 100)
	}
	if err := h.repo.UpdateNodeKernelFields(k.ID, fields); err != nil {
		// The agent has acknowledged the render. Callers must compensate this
		// node even if recording the acknowledgement itself failed.
		log.Printf("save applied kernel state failed kernel_id=%d err=%v", k.ID, err)
		return fmt.Errorf("%w（内核状态写入失败）", errUnconfirmedApply)
	}
	if (throughID > 0 || requireSnapshot) && accountingErr != "" {
		return errSnapshotPending
	}
	return nil
}

// reconcileNodeKernels re-applies realm on a reconnecting node.
func (h *Handler) reconcileNodeKernels(nodeID int64) {
	kernels, err := h.repo.ListNodeKernels(nodeID)
	if err != nil {
		return
	}
	hasRealm := false
	for _, k := range kernels {
		if k.KernelType == kernel.TypeRealm {
			hasRealm = true
			break
		}
	}
	if !hasRealm {
		endpoints, _, epErr := h.realmNodeEndpoints(nodeID, realmRenderOptions{})
		if epErr == nil && len(endpoints) > 0 {
			if _, err := h.ensureRealmKernel(nodeID, true); err != nil {
				log.Printf("realm kernel ensure failed node_id=%d err=%v", nodeID, err)
			} else if updated, listErr := h.repo.ListNodeKernels(nodeID); listErr == nil {
				kernels = updated
			}
		}
	}
	failed := make(map[int64]error)
	for _, k := range kernels {
		if k.KernelType != kernel.TypeRealm {
			continue
		}
		if applyErr := h.applyKernel(k.ID, true); applyErr != nil {
			log.Printf("realm reconcile failed node_id=%d err=%v", nodeID, applyErr)
			failed[k.ID] = applyErr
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
	if err := h.retryKernelSettlements(nodeID); err != nil {
		log.Printf("retry kernel accounting node_id=%d: %v", nodeID, err)
		_, _ = h.repo.SetNodeNftError(nodeID, "计量回执未结算，请检查数据库和面板日志")
		return
	}
	sequence, err := h.repo.NextCounterSnapshot(nodeID, "kernel")
	if err != nil {
		log.Printf("counter sequence failed: %v", err)
		return
	}

	pollStartedAt := time.Now().UnixMilli()
	res, err := h.sendNodeCommandWithTimeout(nodeID, "KernelStatus", map[string]interface{}{}, kernelCommandTimeout, false)
	if err != nil {
		return // offline, or an agent without kernel support
	}
	var status agentKernelStatus
	if res.Type != "KernelStatusResponse" {
		return
	}
	if err := json.Unmarshal(res.KernelData, &status); err != nil {
		log.Printf("kernel status decode failed node_id=%d err=%v", nodeID, err)
		return
	}
	h.recordFilterStatus(nodeID, status)
	nftErr := strings.TrimSpace(status.NftError)
	if status.NftAvailable && !status.NftSyncPending {
		nftErr = ""
	}
	// Read the migration boundary and publish its warning atomically so a
	// concurrent settlement cannot be overwritten by a stale poll.
	err = h.repo.Transaction(func(tx *repo.Repository) error {
		if nftErr == "" {
			bound, err := tx.PendingMigrationBound(nodeID)
			if err != nil {
				return err
			}
			if bound > 0 {
				nftErr = errSnapshotPending.Error()
			}
		}
		_, err := tx.SetNodeNftError(nodeID, truncate(nftErr, 500))
		return err
	})
	if err != nil {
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
			}, kernelCommandTimeout, true); err != nil {
				log.Printf("realm orphan removal failed node_id=%d err=%v", nodeID, err)
			}
		}
	}
	for _, k := range kernels {
		if k.KernelType != kernel.TypeRealm {
			continue
		}
		// Compare against a fresh render from the database so a stale configHash
		// left behind by a timed-out & rolled-back operation can never be falsely
		// confirmed as applied.
		payload, targetHash, _, err := h.buildKernelApplyPayloadInternal(&k, realmRenderOptions{})
		if err != nil || targetHash == "" {
			// The last attempted hash may describe a rolled-back operation.
			// Retry next poll and still process the counters below.
			log.Printf("realm status render failed kernel_id=%d err=%v", k.ID, err)
			continue
		}
		s, ok := byType[k.KernelType]
		h.observeRealm(nodeID, payload["enabled"] == true, ok && s.ConfigHash == targetHash, s)
		if !ok || s.ConfigHash != targetHash || status.NftSyncPending {
			// The reconnect path owns its own retry. On status polls, repair any
			// drift between the agent's live configHash and the DB's desired hash.
			if reconnecting {
				continue
			}
			go func(id int64) {
				if err := h.repairKernelDrift(id, pollStartedAt); err != nil {
					log.Printf("realm drift re-apply failed kernel_id=%d err=%v", id, err)
				}
			}(k.ID)
			continue
		}
		newStatus := kernelStateStatus(s, k.Enabled == 1)
		fields := map[string]interface{}{
			"config_hash":  targetHash,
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

	if status.NftSyncPending || !status.NftAvailable || len(status.Counters) == 0 {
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
		// A concurrent Apply may have staged an uncommitted final snapshot
		// while the status request was in flight. Never advance past it.
		if pending, err := tx.OldestKernelSettlement(nodeID); err != nil || pending != nil {
			if err != nil {
				return err
			}
			return errors.New("存在待结算的计量回执")
		}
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
