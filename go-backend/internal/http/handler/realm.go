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
	// A node edit renders its proposed settings privately. Other renders and
	// maintenance jobs continue to see the committed row until acceptance.
	nodeEdit *nodeMutationInput
	// Return validation errors only for the caller's own target. Other
	// rules on this node may belong to different users.
	requiredForwardID int64
	// Require a confirmed final counter snapshot before treating this sync
	// as settled (used when deleting a forward).
	snapshotCounters bool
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
	if edit := opts.nodeEdit; edit != nil {
		node.ProtocolBlock = edit.ProtocolBlock
		node.TCPListenAddr = edit.TCPListenAddr
		node.UDPListenAddr = edit.UDPListenAddr
		node.InterfaceName = edit.InterfaceName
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
	for i := range forwards {
		f := &forwards[i]
		tunnel := tunnels[f.TunnelID]
		tunnelActive := tunnel != nil && tunnel.Status == 1
		resuming := f.ResumePending != 0 && f.PauseReason != model.ForwardPauseReasonManual
		run := (f.Status == 1 || resuming) && f.PausePending == 0 && tunnelActive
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
	grants, err := h.repo.ListRealmGrantsByNode(nodeID)
	if err != nil {
		return nil, nil, err
	}
	byOwner := make(map[userTunnelSlotKey]*model.UserTunnel, len(grants))
	for i := range grants {
		g := &grants[i]
		byOwner[userTunnelSlotKey{userID: g.UserID, tunnelID: g.TunnelID}] = g
	}
	portsByForward, err := h.repo.ListForwardPortsByForwardIDs(activeForwardIDs)
	if err != nil {
		return nil, nil, err
	}

	dns := h.realmDNS.forRender(lookupForwardIPs)
	var endpoints []kernel.RealmEndpoint
	var ports []map[string]interface{}
	nowMs := time.Now().UnixMilli()
	for _, idx := range activeIndices {
		f := &forwards[idx]
		owner := users[f.UserID]
		grant := byOwner[userTunnelSlotKey{userID: f.UserID, tunnelID: f.TunnelID}]
		if err := checkForwardRuntimeAccess(owner, grant, nowMs); err != nil {
			if f.ID == opts.requiredForwardID {
				return nil, nil, err
			}
			continue
		}
		lookup := dns.lookup
		if f.ID == opts.requiredForwardID || f.ResumePending != 0 {
			lookup = dns.fresh
		}
		prepared, prepErr := prepareForwardForRuntimeWithOwner(f, owner, lookup)
		if prepErr != nil {
			if f.ID == opts.requiredForwardID {
				return nil, nil, prepErr
			}
			log.Printf("realm render skipped invalid forward node_id=%d forward_id=%d", nodeID, f.ID)
			continue
		}
		fps := portsByForward[prepared.ID]
		receive, send := repo.NormalizeForwardProxyProtocol(prepared.ProxyProtocol, prepared.ProxyProtocolReceive, prepared.ProxyProtocolSend)
		remotes := splitRemoteTargets(prepared.RemoteAddr)
		ipHash := realmIPHash(prepared.Strategy)
		iface := strings.TrimSpace(node.InterfaceName)

		for _, fp := range fps {
			if fp.NodeID != nodeID || fp.Port <= 0 {
				continue
			}
			tcpListen, udpListen := realmListenAddrs(node, fp.Port, fp.InIP)
			if tcpListen == udpListen && !node.ProtocolBlock.Enabled() {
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
						Block:       kernel.BlockPolicy{HTTP: node.BlockHTTP, TLS: node.BlockTLS, SOCKS: node.BlockSOCKS},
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
	download, err := kernel.ResolveDownload(info, k.Version)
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
	payload := map[string]interface{}{
		"type":     k.KernelType,
		"version":  k.Version,
		"download": download,
		"files":    rendered.Files,
		"args":     rendered.Args,
		"hash":     rendered.Hash,
		"enabled":  enabled,
		"ports":    ports,
	}
	if rendered.TCPFilter != nil {
		payload["tcpFilter"] = rendered.TCPFilter
	}
	return payload, rendered.Hash, activeForwardIDs, nil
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
	defer h.lockKernelApply(nodeID)()
	attempted, err := h.applyRealmNodeLocked(nodeID, opts)
	return h.realmSyncResult(nodeID, attempted, err)
}

// The caller holds the node's render lock through any associated database
// commit. A missing kernel with no active endpoints needs no dispatch.
func (h *Handler) applyRealmNodeLocked(nodeID int64, opts realmRenderOptions) (bool, error) {
	if nodeID <= 0 {
		return false, nil
	}
	k, err := h.ensureRealmKernel(nodeID, false)
	if err != nil {
		return false, err
	}
	if k == nil {
		// Node has no realm kernel row yet; check whether it needs one.
		endpoints, _, epErr := h.realmNodeEndpoints(nodeID, opts)
		if epErr != nil {
			return false, epErr
		}
		if len(endpoints) == 0 {
			return false, nil
		}
		k, err = h.ensureRealmKernel(nodeID, true)
		if err != nil {
			return false, err
		}
	}
	return true, h.applyKernelWithLocked(k.ID, k.InstalledVersion == "", opts)
}

// These two outcomes already save the desired configuration with a warning.
// Unconfirmed applies require compensation even if the cause mentions offline.
func realmApplyWarning(err error) bool {
	return errors.Is(err, errSnapshotPending) || (!errors.Is(err, errUnconfirmedApply) && isNodeOfflineError(err))
}

func (h *Handler) realmSyncResult(nodeID int64, attempted bool, err error) (string, bool, error) {
	if !attempted {
		return "", false, err
	}
	if err != nil {
		if errors.Is(err, errSnapshotPending) {
			return fmt.Sprintf("服务器 %s %v", h.nodeLabel(nodeID), err), true, nil
		}
		if errors.Is(err, errUnconfirmedApply) {
			return "", true, err
		}
		if realmApplyWarning(err) {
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

func (h *Handler) syncRealmForwardControlNodes(forward *forwardRecord, action forwardControlAction, opts realmRenderOptions) ([]int64, []int64, error) {
	ports, err := h.listForwardPorts(forward.ID)
	if err != nil {
		return nil, nil, err
	}
	if opts.requiredForwardID == 0 {
		opts.requiredForwardID = forward.ID
	}
	if action == forwardActionDelete {
		opts.snapshotCounters = true
	}
	var (
		rollbackNodes []int64
		settledNodes  []int64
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
		settledNodes = append(settledNodes, id)
	}
	return rollbackNodes, settledNodes, errors.Join(failures...)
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
