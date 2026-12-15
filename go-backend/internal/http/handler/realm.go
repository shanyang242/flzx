package handler

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"go-backend/internal/kernel"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

// Every forward runs via realm on its tunnel's entry nodes. realm is managed as
// one kernel instance per node (config = every active forward on that node), so
// any forward change re-renders its entry nodes' realm config.

type realmRenderOptions struct {
	// Return validation errors only for the caller's own target. Other
	// rules on this node may belong to different users.
	requiredForwardID int64
}

// realmIPHash maps the forward strategy: realm only balances by round robin
// or IP hash.
func realmIPHash(strategy string) bool { return strings.TrimSpace(strategy) == "hash" }

func realmListenAddrs(node *nodeRecord, port int, bindIP string) (tcpListen, udpListen string) {
	if bindIP = strings.TrimSpace(bindIP); bindIP != "" {
		addr := forwardListenAddr(bindIP, port)
		return addr, addr
	}
	tcpHost := "[::]"
	udpHost := ""
	if node != nil {
		if v := strings.TrimSpace(node.TCPListenAddr); v != "" {
			tcpHost = v
		}
		udpHost = strings.TrimSpace(node.UDPListenAddr)
	}
	if udpHost == "" {
		udpHost = tcpHost
	}
	return forwardListenAddr(tcpHost, port), forwardListenAddr(udpHost, port)
}

func boolPtr(v bool) *bool { return &v }

// realmNodeEndpoints lists the realm forwards to run on a node in a single
// batched pass (tunnels, owners, ports, and per-render DNS cache).
func (h *Handler) realmNodeEndpoints(nodeID int64, opts realmRenderOptions) ([]kernel.RealmEndpoint, []map[string]interface{}, error) {
	node, err := h.getNodeRecord(nodeID)
	if err != nil {
		return nil, nil, err
	}
	forwards, err := h.repo.ListRealmForwardsByNode(nodeID)
	if err != nil {
		return nil, nil, err
	}
	if len(forwards) == 0 {
		return nil, nil, nil
	}

	tunnelIDSet := make(map[int64]struct{}, len(forwards))
	tunnelIDs := make([]int64, 0, len(forwards))
	for i := range forwards {
		tid := forwards[i].TunnelID
		if _, ok := tunnelIDSet[tid]; !ok {
			tunnelIDSet[tid] = struct{}{}
			tunnelIDs = append(tunnelIDs, tid)
		}
	}
	tunnels, err := h.repo.GetTunnelsByIDs(tunnelIDs)
	if err != nil {
		return nil, nil, err
	}

	activeIndices := make([]int, 0, len(forwards))
	activeForwardIDs := make([]int64, 0, len(forwards))
	userIDSet := make(map[int64]struct{}, len(forwards))
	userIDs := make([]int64, 0, len(forwards))
	nowMs := time.Now().UnixMilli()
	for i := range forwards {
		f := &forwards[i]
		tunnel := tunnels[f.TunnelID]
		tunnelActive := tunnel != nil && tunnel.Status == 1
		run := f.Status == 1 && f.PausePending == 0 && tunnelActive
		if !run && f.ResumePending != 0 && f.PausePending == 0 && f.PauseReason != model.ForwardPauseReasonManual && tunnelActive {
			if reason, eligErr := h.currentAutoPauseReasonForForward(f, nowMs); eligErr == nil && reason == model.ForwardPauseReasonNone {
				run = true
			}
		}
		if !run {
			continue
		}
		activeIndices = append(activeIndices, i)
		activeForwardIDs = append(activeForwardIDs, f.ID)
		if _, ok := userIDSet[f.UserID]; !ok {
			userIDSet[f.UserID] = struct{}{}
			userIDs = append(userIDs, f.UserID)
		}
	}
	if len(activeIndices) == 0 {
		return nil, nil, nil
	}

	users, err := h.repo.GetUsersByIDs(userIDs)
	if err != nil {
		return nil, nil, err
	}
	portsByForward, err := h.repo.ListForwardPortsByForwardIDs(activeForwardIDs)
	if err != nil {
		return nil, nil, err
	}

	dns := h.realmDNS.forRender(lookupForwardIPs)
	var endpoints []kernel.RealmEndpoint
	var ports []map[string]interface{}
	for _, idx := range activeIndices {
		f := &forwards[idx]
		lookup := dns.lookup
		if f.ID == opts.requiredForwardID || f.ResumePending != 0 {
			lookup = dns.fresh
		}
		prepared, prepErr := prepareForwardForRuntimeWithOwner(f, users[f.UserID], lookup)
		if prepErr != nil {
			if f.ID == opts.requiredForwardID {
				return nil, nil, prepErr
			}
			log.Printf("realm render skipped invalid forward node_id=%d forward_id=%d", nodeID, f.ID)
			continue
		}
		fps := portsByForward[prepared.ID]
		receive, send := normalizeForwardProxyProtocol(prepared.ProxyProtocol, prepared.ProxyProtocolReceive, prepared.ProxyProtocolSend)
		remotes := splitRemoteTargets(prepared.RemoteAddr)
		ipHash := realmIPHash(prepared.Strategy)
		iface := strings.TrimSpace(node.InterfaceName)

		for _, fp := range fps {
			if fp.NodeID != nodeID || fp.Port <= 0 {
				continue
			}
			tcpListen, udpListen := realmListenAddrs(node, fp.Port, fp.InIP)
			if tcpListen == udpListen {
				endpoints = append(endpoints, kernel.RealmEndpoint{
					ForwardID:   prepared.ID,
					Listen:      tcpListen,
					Remotes:     remotes,
					IPHash:      ipHash,
					Interface:   iface,
					AcceptProxy: receive > 0,
					SendProxy:   send,
				})
			} else {
				endpoints = append(endpoints,
					kernel.RealmEndpoint{
						ForwardID:   prepared.ID,
						Listen:      tcpListen,
						Remotes:     remotes,
						IPHash:      ipHash,
						Interface:   iface,
						UseUDP:      boolPtr(false),
						AcceptProxy: receive > 0,
						SendProxy:   send,
					},
					kernel.RealmEndpoint{
						ForwardID: prepared.ID,
						Listen:    udpListen,
						Remotes:   remotes,
						IPHash:    ipHash,
						Interface: iface,
						NoTCP:     true,
						UseUDP:    boolPtr(true),
					},
				)
			}
			ports = append(ports, map[string]interface{}{
				"inboundId": kernel.RealmCounterID(prepared.ID), "port": fp.Port, "network": "tcp,udp",
			})
		}
	}
	return endpoints, ports, nil
}

// buildRealmApplyPayloadFromEndpoints renders a node's realm kernel from
// precomputed endpoints and ports without re-querying the database.
func (h *Handler) buildRealmApplyPayloadFromEndpoints(k *model.NodeKernel, info kernel.Info, endpoints []kernel.RealmEndpoint, ports []map[string]interface{}) (map[string]interface{}, string, []int64, error) {
	rendered, err := kernel.RenderRealm(endpoints)
	if err != nil {
		return nil, "", nil, err
	}
	proxy := ""
	if enabled, proxyURL := h.getGithubProxyConfig(); enabled {
		proxy = proxyURL
	}
	download, err := kernel.ResolveDownload(info, k.Version, proxy)
	if err != nil {
		return nil, "", nil, err
	}
	if ports == nil {
		ports = []map[string]interface{}{}
	}
	enabled := k.Enabled == 1 && !rendered.Idle
	var activeForwardIDs []int64
	if enabled && len(endpoints) > 0 {
		seen := make(map[int64]struct{}, len(endpoints))
		activeForwardIDs = make([]int64, 0, len(endpoints))
		for _, ep := range endpoints {
			if ep.ForwardID <= 0 {
				continue
			}
			if _, ok := seen[ep.ForwardID]; ok {
				continue
			}
			seen[ep.ForwardID] = struct{}{}
			activeForwardIDs = append(activeForwardIDs, ep.ForwardID)
		}
	}
	return map[string]interface{}{
		"type":     k.KernelType,
		"version":  k.Version,
		"download": download,
		"files":    rendered.Files,
		"args":     rendered.Args,
		"hash":     rendered.Hash,
		"enabled":  enabled,
		"ports":    ports,
	}, rendered.Hash, activeForwardIDs, nil
}

// buildRealmApplyPayload renders a node's realm kernel.
func (h *Handler) buildRealmApplyPayload(k *model.NodeKernel, info kernel.Info, opts realmRenderOptions) (map[string]interface{}, string, []int64, error) {
	endpoints, ports, err := h.realmNodeEndpoints(k.NodeID, opts)
	if err != nil {
		return nil, "", nil, err
	}
	return h.buildRealmApplyPayloadFromEndpoints(k, info, endpoints, ports)
}

// ensureRealmKernel returns the node's realm kernel, registering it when the
// node needs one (create false only looks it up).
func (h *Handler) ensureRealmKernel(nodeID int64, create bool) (*model.NodeKernel, error) {
	k, err := h.repo.GetNodeKernelByType(nodeID, kernel.TypeRealm)
	if err != nil || (k == nil && !create) {
		return k, err
	}
	now := time.Now().UnixMilli()
	if k == nil {
		k = &model.NodeKernel{
			NodeID: nodeID, KernelType: kernel.TypeRealm, Version: kernel.RealmVersion,
			Status: kernelStatusPending, Enabled: 1, CreatedTime: now, UpdatedTime: now,
		}
		if err := h.repo.CreateNodeKernel(k); err != nil {
			// Another concurrent create may have registered realm for this node first.
			existing, lookupErr := h.repo.GetNodeKernelByType(nodeID, kernel.TypeRealm)
			if lookupErr == nil && existing != nil {
				return existing, nil
			}
			return nil, err
		}
		return k, nil
	}
	if k.Version != kernel.RealmVersion {
		// A panel upgrade moved to a newer realm.
		if err := h.repo.UpdateNodeKernelFields(k.ID, map[string]interface{}{"version": kernel.RealmVersion, "updated_time": now}); err != nil {
			return nil, err
		}
		k.Version = kernel.RealmVersion
	}
	return k, nil
}

func (h *Handler) syncSingleRealmNode(nodeID int64, opts realmRenderOptions) (warning string, maybeApplied bool, err error) {
	if nodeID <= 0 {
		return "", false, nil
	}
	k, err := h.ensureRealmKernel(nodeID, false)
	if err != nil {
		return "", false, err
	}
	if k == nil {
		// Node has no realm kernel row yet; check whether it needs one.
		endpoints, _, epErr := h.realmNodeEndpoints(nodeID, opts)
		if epErr != nil {
			return "", false, epErr
		}
		if len(endpoints) == 0 {
			return "", false, nil
		}
		k, err = h.ensureRealmKernel(nodeID, true)
		if err != nil {
			return "", false, err
		}
	}
	install := k.InstalledVersion == ""
	if err := h.applyKernelWith(k.ID, install, opts); err != nil {
		if isNodeOfflineError(err) {
			return fmt.Sprintf("服务器 %s 不在线，realm 配置待服务器上线后下发", h.nodeLabel(nodeID)), false, nil
		}
		if isNodeTimeoutError(err) {
			// Command was already dispatched to an online node and may have
			// taken effect after the deadline; treat it as uncertain so callers
			// include this node in rollback compensation.
			return "", true, fmt.Errorf("服务器 %s realm 下发超时，执行结果未知: %w", h.nodeLabel(nodeID), err)
		}
		if strings.Contains(err.Error(), "不支持的内核类型") {
			return "", false, fmt.Errorf("服务器 %s 的 agent 版本过旧，不支持 realm，请先升级服务器", h.nodeLabel(nodeID))
		}
		return "", false, fmt.Errorf("服务器 %s realm 下发失败: %w", h.nodeLabel(nodeID), err)
	}
	return "", true, nil
}

// syncRealmNodes re-renders realm on the nodes. Offline nodes are skipped
// with a warning; they catch up when the agent reconnects.
func (h *Handler) syncRealmNodes(nodeIDs []int64, opts realmRenderOptions) ([]string, error) {
	var warnings []string
	for _, nodeID := range uniqueInt64s(nodeIDs) {
		warning, _, err := h.syncSingleRealmNode(nodeID, opts)
		if err != nil {
			return warnings, err
		}
		if warning != "" {
			warnings = append(warnings, warning)
		}
	}
	return warnings, nil
}

// syncRealmNodesBestEffort attempts every node without stopping on the first
// error (used when rolling back multi-entry changes so one failing node never
// leaves another applied node out of sync with the database).
func (h *Handler) syncRealmNodesBestEffort(nodeIDs []int64, opts realmRenderOptions) error {
	var failures []error
	for _, nodeID := range uniqueInt64s(nodeIDs) {
		if _, _, err := h.syncSingleRealmNode(nodeID, opts); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// syncRealmForward re-renders the realm nodes of one forward.
func (h *Handler) syncRealmForward(forward *forwardRecord, opts realmRenderOptions) ([]string, error) {
	ports, err := h.listForwardPorts(forward.ID)
	if err != nil {
		return nil, err
	}
	if opts.requiredForwardID == 0 {
		opts.requiredForwardID = forward.ID
	}
	return h.syncRealmNodes(forwardPortNodeIDs(ports), opts)
}

func (h *Handler) syncRealmForwardControlNodes(forward *forwardRecord, action forwardControlAction, opts realmRenderOptions) ([]int64, error) {
	ports, err := h.listForwardPorts(forward.ID)
	if err != nil {
		return nil, err
	}
	if opts.requiredForwardID == 0 {
		opts.requiredForwardID = forward.ID
	}
	var (
		rollbackNodes []int64
		failures      []error
	)
	for _, id := range forwardPortNodeIDs(ports) {
		warning, maybeApplied, err := h.syncSingleRealmNode(id, opts)
		if maybeApplied {
			rollbackNodes = append(rollbackNodes, id)
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if warning != "" {
			if action != forwardActionDelete {
				failures = append(failures, errors.New(warning))
			}
			continue
		}
	}
	return rollbackNodes, errors.Join(failures...)
}

// accountRealmCounters commits counter deltas to the database without running
// quota enforcement (safe when called under quotaControlMu or kernel apply locks).
func (h *Handler) accountRealmCounters(nodeID int64, epoch string, counters []agentKernelCounter, now time.Time) (flowUploadBatch, bool) {
	sequence, err := h.repo.NextCounterSnapshot(nodeID, "kernel")
	if err != nil {
		return flowUploadBatch{}, false
	}
	var batch flowUploadBatch
	applied, err := h.repo.ApplyCounterSnapshot(nodeID, "kernel", sequence, epoch, func(tx *repo.Repository) error {
		var err error
		batch, err = (&Handler{repo: tx}).applyRealmCountersTx(nodeID, epoch, counters, now)
		return err
	})
	if err != nil {
		log.Printf("realm accounting failed: %v", err)
		return flowUploadBatch{}, false
	}
	return batch, applied
}

// commitKernelApplyCounters atomically accounts any flushed pre-rebuild counters
// and resets baseline rows for forwards removed from the node's active port set.
func (h *Handler) commitKernelApplyCounters(nodeID int64, activeForwardIDs []int64, flushedEpoch string, flushedCounters []agentKernelCounter, now time.Time) (flowUploadBatch, bool) {
	sequence, err := h.repo.NextCounterSnapshot(nodeID, "kernel")
	if err != nil {
		log.Printf("realm counter sequence failed node_id=%d err=%v", nodeID, err)
		return flowUploadBatch{}, false
	}
	var batch flowUploadBatch
	epoch := strings.TrimSpace(flushedEpoch)
	applied, err := h.repo.ApplyCounterSnapshot(nodeID, "kernel", sequence, epoch, func(tx *repo.Repository) error {
		if len(flushedCounters) > 0 && epoch != "" {
			var err error
			batch, err = (&Handler{repo: tx}).applyRealmCountersTx(nodeID, epoch, flushedCounters, now)
			if err != nil {
				return err
			}
		}
		return tx.ResetRemovedNftCounterStates(nodeID, activeForwardIDs, now.UnixMilli())
	})
	if err != nil {
		log.Printf("realm post-apply counter commit failed node_id=%d err=%v", nodeID, err)
		return flowUploadBatch{}, false
	}
	return batch, applied
}

// applyRealmCounters credits realm forwards with the traffic the agent
// counted on their ports, the same way nftables forwards are accounted.
func (h *Handler) applyRealmCounters(nodeID int64, epoch string, counters []agentKernelCounter, now time.Time) {
	if batch, applied := h.accountRealmCounters(nodeID, epoch, counters, now); applied {
		h.enforceFlowUploadBatch(nodeID, batch)
	}
}
func (h *Handler) applyRealmCountersTx(nodeID int64, epoch string, counters []agentKernelCounter, now time.Time) (flowUploadBatch, error) {
	samples := make([]forwardCounterSample, 0, len(counters))
	hashes := map[int64]string{}
	for _, c := range counters {
		fid, ok := kernel.RealmForwardID(c.InboundID)
		if !ok || c.Bytes < 0 {
			continue
		}
		dir := counterDirectionToTarget
		if c.Dir == "out" {
			dir = counterDirectionFromTarget
		} else if c.Dir != "in" {
			continue
		}
		samples = append(samples, forwardCounterSample{ForwardID: fid, Direction: dir, Protocol: c.Proto, Bytes: uint64(c.Bytes)})
		// Prefer per-rule counter epoch when provided by the agent so a
		// re-added rule restarts cleanly without disturbing sibling rules.
		counterEpoch := strings.TrimSpace(c.Epoch)
		if counterEpoch == "" {
			counterEpoch = epoch
		}
		hashes[fid] = "realm:" + counterEpoch
	}
	if len(samples) == 0 {
		return flowUploadBatch{}, nil
	}
	return h.accountForwardCounterSamplesTx(nodeID, samples, hashes, now)
}
