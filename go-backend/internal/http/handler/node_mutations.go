package handler

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"go-backend/internal/http/response"
	"go-backend/internal/kernel"
	"go-backend/internal/portrange"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

var errNodeDeleteBusy = errors.New("该服务器存在正在保存或迁移中的转发规则，请稍后重试")

const (
	defaultNodePortSpec   = "1000-65535"
	defaultNodeListenAddr = "[::]"
)

type nodeFieldVersions struct {
	name          uint64
	serverIP      uint64
	serverIPV4    uint64
	serverIPV6    uint64
	port          uint64
	interfaceName uint64
	extraIPs      uint64
	remark        uint64
	expiryTime    uint64
	renewalCycle  uint64
	tcpListenAddr uint64
	udpListenAddr uint64
	blockHTTP     uint64
	blockTLS      uint64
	blockSOCKS    uint64
}

func (v *nodeFieldVersions) bump(mask repo.NodePatchMask) {
	if mask.Name {
		v.name++
	}
	if mask.ServerIP {
		v.serverIP++
	}
	if mask.ServerIPV4 {
		v.serverIPV4++
	}
	if mask.ServerIPV6 {
		v.serverIPV6++
	}
	if mask.Port {
		v.port++
	}
	if mask.InterfaceName {
		v.interfaceName++
	}
	if mask.ExtraIPs {
		v.extraIPs++
	}
	if mask.Remark {
		v.remark++
	}
	if mask.ExpiryTime {
		v.expiryTime++
	}
	if mask.RenewalCycle {
		v.renewalCycle++
	}
	if mask.TCPListenAddr {
		v.tcpListenAddr++
	}
	if mask.UDPListenAddr {
		v.udpListenAddr++
	}
	if mask.BlockHTTP {
		v.blockHTTP++
	}
	if mask.BlockTLS {
		v.blockTLS++
	}
	if mask.BlockSOCKS {
		v.blockSOCKS++
	}
}

type nodeLockEntry struct {
	mu       sync.Mutex
	applyMu  sync.Mutex
	refs     int
	versions nodeFieldVersions
}

type nodeMutationLock struct {
	h       *Handler
	nodeID  int64
	entry   *nodeLockEntry
	initial nodeFieldVersions
	locked  bool
}

func (h *Handler) retainNodeLock(nodeID int64) *nodeMutationLock {
	h.nodeLocksMu.Lock()
	defer h.nodeLocksMu.Unlock()
	if h.nodeLocks == nil {
		h.nodeLocks = make(map[int64]*nodeLockEntry)
	}
	entry, ok := h.nodeLocks[nodeID]
	if !ok {
		entry = &nodeLockEntry{}
		h.nodeLocks[nodeID] = entry
	}
	entry.refs++
	// Snapshot before queueing. A waiting full form can be stale by the time
	// the previous request finishes applying its changes.
	return &nodeMutationLock{h: h, nodeID: nodeID, entry: entry, initial: entry.versions}
}

func (h *Handler) acquireNodeMutationLock(nodeID int64) *nodeMutationLock {
	l := h.retainNodeLock(nodeID)
	l.Lock()
	return l
}

// All renderers take applyMu. Only node edits also take mu, always first.
// This keeps probes and post-apply error reporting out of the render lock.
func (h *Handler) lockKernelApply(nodeID int64) func() {
	l := h.retainNodeLock(nodeID)
	l.entry.applyMu.Lock()
	return func() {
		l.entry.applyMu.Unlock()
		l.Release()
	}
}

// Writers hold both mu and nodeLocksMu. Readers hold either one.
func (l *nodeMutationLock) committed(changed repo.NodePatchMask) {
	l.h.nodeLocksMu.Lock()
	l.entry.versions.bump(changed)
	l.h.nodeLocksMu.Unlock()
}

func (l *nodeMutationLock) Lock() {
	if !l.locked {
		l.entry.mu.Lock()
		l.locked = true
	}
}

func (l *nodeMutationLock) Unlock() {
	if l.locked {
		l.locked = false
		l.entry.mu.Unlock()
	}
}

func (l *nodeMutationLock) Release() {
	l.Unlock()
	l.h.nodeLocksMu.Lock()
	l.entry.refs--
	if l.entry.refs == 0 && l.h.nodeLocks[l.nodeID] == l.entry {
		delete(l.h.nodeLocks, l.nodeID)
	}
	l.h.nodeLocksMu.Unlock()
}

type nodeMutationInput struct {
	model.ProtocolBlock
	Name          string
	ServerIP      string
	ServerIPV4    interface{}
	ServerIPV6    interface{}
	PortSpec      string
	InterfaceName string
	ExtraIPs      interface{}
	Remark        interface{}
	ExpiryTime    sql.NullInt64
	RenewalCycle  interface{}
	TCPListenAddr string
	UDPListenAddr string
}

func optionalNodeStringField(req map[string]interface{}, key, typeErrMsg string) (string, bool, error) {
	raw, exists := req[key]
	if !exists {
		return "", false, nil
	}
	switch v := raw.(type) {
	case nil:
		return "", true, nil
	case string:
		return strings.TrimSpace(v), true, nil
	default:
		return "", true, errors.New(typeErrMsg)
	}
}

func optionalNodePortField(req map[string]interface{}) (string, bool, error) {
	raw, exists := req["port"]
	if !exists {
		return "", false, nil
	}
	switch v := raw.(type) {
	case nil:
		return "", true, nil
	case string:
		return strings.TrimSpace(v), true, nil
	case json.Number:
		s := strings.TrimSpace(v.String())
		if _, err := strconv.Atoi(s); err != nil {
			return "", true, errors.New("端口格式错误，应为 1-65535 范围内的端口或区间")
		}
		return s, true, nil
	default:
		return "", true, errors.New("端口格式错误，应为 1-65535 范围内的端口或区间")
	}
}

func nullStringTrimmed(ns sql.NullString) string {
	if !ns.Valid {
		return ""
	}
	return strings.TrimSpace(ns.String)
}

// parseNodeMutationInput parses and validates the fields shared by nodeCreate
// and nodeUpdate. When existing is nil (create), name and serverIp are required
// and omitted optional fields take create defaults; when existing is non-nil
// (update), omitted fields preserve existing values while explicit empty values
// clear optional fields (or reset listen addresses to "[::]") and reject empty
// required fields (name, serverIp, port).
func parseNodeMutationInput(req map[string]interface{}, existing *model.Node) (nodeMutationInput, error) {
	out, _, err := parseNodeMutation(req, existing)
	return out, err
}

func parseNodeMutation(req map[string]interface{}, existing *model.Node) (nodeMutationInput, repo.NodePatchMask, error) {
	var out nodeMutationInput
	var present repo.NodePatchMask
	if existing != nil {
		out.ProtocolBlock = existing.ProtocolBlock
	}
	for _, item := range []struct {
		key     string
		target  *bool
		present *bool
	}{
		{"blockHttp", &out.BlockHTTP, &present.BlockHTTP},
		{"blockTls", &out.BlockTLS, &present.BlockTLS},
		{"blockSocks", &out.BlockSOCKS, &present.BlockSOCKS},
	} {
		if raw, exists := req[item.key]; exists {
			value, ok := raw.(bool)
			if !ok {
				return out, present, fmt.Errorf("%s 必须为布尔值", item.key)
			}
			*item.target = value
			*item.present = true
		}
	}
	if existing == nil && out.ProtocolBlock.Enabled() {
		return out, present, errors.New("请在服务器上线后编辑并开启协议屏蔽")
	}

	nameVal, hasName, err := optionalNodeStringField(req, "name", "服务器名称格式错误")
	if err != nil {
		return out, present, err
	}
	present.Name = hasName
	serverIPVal, hasServerIP, err := optionalNodeStringField(req, "serverIp", "服务器地址格式错误")
	if err != nil {
		return out, present, err
	}
	present.ServerIP = hasServerIP
	if existing == nil || hasName {
		out.Name = nameVal
	} else {
		out.Name = strings.TrimSpace(existing.Name)
	}
	if existing == nil || hasServerIP {
		out.ServerIP = serverIPVal
	} else {
		out.ServerIP = strings.TrimSpace(existing.ServerIP)
	}
	if out.Name == "" || out.ServerIP == "" {
		return out, present, errors.New("服务器名称和地址不能为空")
	}
	if err := IsValidNodeAddress(out.ServerIP); err != nil {
		return out, present, err
	}

	portVal, hasPort, err := optionalNodePortField(req)
	if err != nil {
		return out, present, err
	}
	present.Port = hasPort
	var portSpec string
	switch {
	case existing == nil:
		portSpec = defaultString(portVal, defaultNodePortSpec)
	case !hasPort:
		portSpec = defaultString(strings.TrimSpace(existing.Port), defaultNodePortSpec)
	default:
		portSpec = portVal
	}
	if strings.TrimSpace(portSpec) == "" || len(portrange.Parse(portSpec)) == 0 {
		return out, present, errors.New("端口格式错误，应为 1-65535 范围内的端口或区间")
	}
	out.PortSpec = portSpec

	expiryFallback := sql.NullInt64{}
	if existing != nil {
		expiryFallback = existing.ExpiryTime
	}
	_, present.ExpiryTime = req["expiryTime"]
	expiryTime, err := parseOptionalExpiryTime(req, expiryFallback)
	if err != nil {
		return out, present, err
	}
	out.ExpiryTime = expiryTime

	v4Val, hasV4, err := optionalNodeStringField(req, "serverIpV4", "IPv4地址格式错误")
	if err != nil {
		return out, present, err
	}
	present.ServerIPV4 = hasV4
	if hasV4 && v4Val != "" {
		if ip, ipErr := netip.ParseAddr(v4Val); ipErr != nil || !ip.Is4() {
			return out, present, errors.New("请输入有效的IPv4地址")
		}
	}
	if existing != nil && !hasV4 {
		out.ServerIPV4 = nullableText(nullStringTrimmed(existing.ServerIPV4))
	} else {
		out.ServerIPV4 = nullableText(v4Val)
	}

	v6Val, hasV6, err := optionalNodeStringField(req, "serverIpV6", "IPv6地址格式错误")
	if err != nil {
		return out, present, err
	}
	present.ServerIPV6 = hasV6
	if hasV6 && v6Val != "" {
		trimmedV6 := v6Val
		if strings.HasPrefix(trimmedV6, "[") && strings.HasSuffix(trimmedV6, "]") {
			trimmedV6 = trimmedV6[1 : len(trimmedV6)-1]
		}
		if ip, ipErr := netip.ParseAddr(trimmedV6); ipErr != nil || !ip.Is6() {
			return out, present, errors.New("请输入有效的IPv6地址")
		}
	}
	if existing != nil && !hasV6 {
		out.ServerIPV6 = nullableText(nullStringTrimmed(existing.ServerIPV6))
	} else {
		out.ServerIPV6 = nullableText(v6Val)
	}

	ifaceVal, hasIface, err := optionalNodeStringField(req, "interfaceName", "出口网卡格式错误")
	if err != nil {
		return out, present, err
	}
	present.InterfaceName = hasIface
	if existing != nil && !hasIface {
		out.InterfaceName = nullStringTrimmed(existing.InterfaceName)
	} else {
		out.InterfaceName = ifaceVal
	}

	extraVal, hasExtra, err := optionalNodeStringField(req, "extraIPs", "附加IP格式错误")
	if err != nil {
		return out, present, err
	}
	present.ExtraIPs = hasExtra
	if existing != nil && !hasExtra {
		out.ExtraIPs = nullableText(nullStringTrimmed(existing.ExtraIPs))
	} else {
		out.ExtraIPs = nullableText(extraVal)
	}

	remarkVal, hasRemark, err := optionalNodeStringField(req, "remark", "备注格式错误")
	if err != nil {
		return out, present, err
	}
	present.Remark = hasRemark
	if existing != nil && !hasRemark {
		out.Remark = nullableText(nullStringTrimmed(existing.Remark))
	} else {
		out.Remark = nullableText(remarkVal)
	}

	cycleVal, hasCycle, err := optionalNodeStringField(req, "renewalCycle", "续期周期格式错误")
	if err != nil {
		return out, present, err
	}
	present.RenewalCycle = hasCycle
	if existing != nil && !hasCycle {
		out.RenewalCycle = nullableText(normalizeNodeRenewalCycle(nullStringTrimmed(existing.RenewalCycle)))
	} else {
		out.RenewalCycle = nullableText(normalizeNodeRenewalCycle(cycleVal))
	}

	tcpVal, hasTCP, err := optionalNodeStringField(req, "tcpListenAddr", "TCP监听地址格式错误")
	if err != nil {
		return out, present, err
	}
	present.TCPListenAddr = hasTCP
	if existing != nil && !hasTCP {
		out.TCPListenAddr = defaultString(strings.TrimSpace(existing.TCPListenAddr), defaultNodeListenAddr)
	} else {
		out.TCPListenAddr = defaultString(tcpVal, defaultNodeListenAddr)
	}

	udpVal, hasUDP, err := optionalNodeStringField(req, "udpListenAddr", "UDP监听地址格式错误")
	if err != nil {
		return out, present, err
	}
	present.UDPListenAddr = hasUDP
	if existing != nil && !hasUDP {
		out.UDPListenAddr = defaultString(strings.TrimSpace(existing.UDPListenAddr), defaultNodeListenAddr)
	} else {
		out.UDPListenAddr = defaultString(udpVal, defaultNodeListenAddr)
	}

	return out, present, nil
}

func nullStringFromValue(v interface{}) sql.NullString {
	s, ok := v.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func buildNodePatch(input nodeMutationInput, present repo.NodePatchMask) repo.NodePatch {
	var p repo.NodePatch
	if present.Name {
		v := input.Name
		p.Name = &v
	}
	if present.ServerIP {
		v := input.ServerIP
		p.ServerIP = &v
	}
	if present.ServerIPV4 {
		v := nullStringFromValue(input.ServerIPV4)
		p.ServerIPV4 = &v
	}
	if present.ServerIPV6 {
		v := nullStringFromValue(input.ServerIPV6)
		p.ServerIPV6 = &v
	}
	if present.Port {
		v := input.PortSpec
		p.Port = &v
	}
	if present.InterfaceName {
		v := nullStringFromValue(nullableText(input.InterfaceName))
		p.InterfaceName = &v
	}
	if present.ExtraIPs {
		v := nullStringFromValue(input.ExtraIPs)
		p.ExtraIPs = &v
	}
	if present.Remark {
		v := nullStringFromValue(input.Remark)
		p.Remark = &v
	}
	if present.ExpiryTime {
		v := input.ExpiryTime
		p.ExpiryTime = &v
	}
	if present.RenewalCycle {
		v := nullStringFromValue(input.RenewalCycle)
		p.RenewalCycle = &v
	}
	if present.TCPListenAddr {
		v := input.TCPListenAddr
		p.TCPListenAddr = &v
	}
	if present.UDPListenAddr {
		v := input.UDPListenAddr
		p.UDPListenAddr = &v
	}
	if present.BlockHTTP {
		v := input.BlockHTTP
		p.BlockHTTP = &v
	}
	if present.BlockTLS {
		v := input.BlockTLS
		p.BlockTLS = &v
	}
	if present.BlockSOCKS {
		v := input.BlockSOCKS
		p.BlockSOCKS = &v
	}
	return p
}

func hasNodeFieldConflict(before, after *model.Node, beforeVer, afterVer nodeFieldVersions, present repo.NodePatchMask) bool {
	if present.Name && (beforeVer.name != afterVer.name || strings.TrimSpace(before.Name) != strings.TrimSpace(after.Name)) {
		return true
	}
	if present.ServerIP && (beforeVer.serverIP != afterVer.serverIP || strings.TrimSpace(before.ServerIP) != strings.TrimSpace(after.ServerIP)) {
		return true
	}
	if present.ServerIPV4 && (beforeVer.serverIPV4 != afterVer.serverIPV4 || nullStringTrimmed(before.ServerIPV4) != nullStringTrimmed(after.ServerIPV4)) {
		return true
	}
	if present.ServerIPV6 && (beforeVer.serverIPV6 != afterVer.serverIPV6 || nullStringTrimmed(before.ServerIPV6) != nullStringTrimmed(after.ServerIPV6)) {
		return true
	}
	if present.Port && (beforeVer.port != afterVer.port ||
		defaultString(strings.TrimSpace(before.Port), defaultNodePortSpec) != defaultString(strings.TrimSpace(after.Port), defaultNodePortSpec)) {
		return true
	}
	if present.InterfaceName && (beforeVer.interfaceName != afterVer.interfaceName || nullStringTrimmed(before.InterfaceName) != nullStringTrimmed(after.InterfaceName)) {
		return true
	}
	if present.ExtraIPs && (beforeVer.extraIPs != afterVer.extraIPs || nullStringTrimmed(before.ExtraIPs) != nullStringTrimmed(after.ExtraIPs)) {
		return true
	}
	if present.Remark && (beforeVer.remark != afterVer.remark || nullStringTrimmed(before.Remark) != nullStringTrimmed(after.Remark)) {
		return true
	}
	if present.ExpiryTime && (beforeVer.expiryTime != afterVer.expiryTime ||
		before.ExpiryTime.Valid != after.ExpiryTime.Valid || (before.ExpiryTime.Valid && before.ExpiryTime.Int64 != after.ExpiryTime.Int64)) {
		return true
	}
	if present.RenewalCycle && (beforeVer.renewalCycle != afterVer.renewalCycle ||
		normalizeNodeRenewalCycle(nullStringTrimmed(before.RenewalCycle)) != normalizeNodeRenewalCycle(nullStringTrimmed(after.RenewalCycle))) {
		return true
	}
	if present.TCPListenAddr && (beforeVer.tcpListenAddr != afterVer.tcpListenAddr ||
		defaultString(strings.TrimSpace(before.TCPListenAddr), defaultNodeListenAddr) != defaultString(strings.TrimSpace(after.TCPListenAddr), defaultNodeListenAddr)) {
		return true
	}
	if present.UDPListenAddr && (beforeVer.udpListenAddr != afterVer.udpListenAddr ||
		defaultString(strings.TrimSpace(before.UDPListenAddr), defaultNodeListenAddr) != defaultString(strings.TrimSpace(after.UDPListenAddr), defaultNodeListenAddr)) {
		return true
	}
	if present.BlockHTTP && (beforeVer.blockHTTP != afterVer.blockHTTP || before.BlockHTTP != after.BlockHTTP) {
		return true
	}
	if present.BlockTLS && (beforeVer.blockTLS != afterVer.blockTLS || before.BlockTLS != after.BlockTLS) {
		return true
	}
	if present.BlockSOCKS && (beforeVer.blockSOCKS != afterVer.blockSOCKS || before.BlockSOCKS != after.BlockSOCKS) {
		return true
	}
	return false
}

func (h *Handler) nodeCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req map[string]interface{}
	if err := decodeJSONNumbers(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	input, err := parseNodeMutationInput(req, nil)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}

	now := time.Now().UnixMilli()
	inx := h.repo.NextIndex("node")
	status := 0
	if err := h.repo.CreateNode(
		input.Name,
		randomToken(16),
		input.ServerIP,
		input.ServerIPV4,
		input.ServerIPV6,
		input.PortSpec,
		nullableText(input.InterfaceName),
		nullableText(""),
		input.Remark,
		input.ExpiryTime,
		input.RenewalCycle,
		now,
		status,
		input.TCPListenAddr,
		input.UDPListenAddr,
		inx,
		input.ExtraIPs,
	); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

// The editor sends the original values of the fields it modified. Parse both
// sides with the same defaults, including null text and cleared expiry dates.
func matchesNodeExpected(expected map[string]any, cur *model.Node) bool {
	if len(expected) == 0 {
		return true
	}
	current, _, err := parseNodeMutation(nil, cur)
	if err != nil {
		return false
	}
	original, _, err := parseNodeMutation(expected, cur)
	return err == nil && original == current
}

func (h *Handler) nodeUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req map[string]interface{}
	if err := decodeJSONNumbers(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	id := asInt64(req["id"], 0)
	if id <= 0 {
		response.WriteJSON(w, response.ErrDefault("服务器ID不能为空"))
		return
	}

	expected, ok := req["expected"].(map[string]any)
	if _, supplied := req["expected"]; supplied && !ok {
		response.WriteJSON(w, response.ErrDefault("expected 必须为对象"))
		return
	}
	nodeLock := h.acquireNodeMutationLock(id)
	defer nodeLock.Release()

	var (
		curNode          *model.Node
		input            nodeMutationInput
		present          repo.NodePatchMask
		tcpFilterChecked bool
		baseline         *model.Node
	)

	for {
		var err error
		curNode, err = h.repo.GetNodeByID(id)
		if err != nil {
			response.WriteJSON(w, response.Err(-2, err.Error()))
			return
		}
		if curNode == nil {
			response.WriteJSON(w, response.ErrDefault("服务器不存在"))
			return
		}

		input, present, err = parseNodeMutation(req, curNode)
		if err != nil {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}

		if baseline == nil {
			baseline = curNode
		}
		if !matchesNodeExpected(expected, curNode) || hasNodeFieldConflict(baseline, curNode, nodeLock.initial, nodeLock.entry.versions, present) {
			response.WriteJSON(w, response.ErrDefault(repo.ErrNodeEditConflict.Error()))
			return
		}

		policyChanged := curNode.ProtocolBlock != input.ProtocolBlock
		if policyChanged && input.ProtocolBlock.Enabled() && !tcpFilterChecked {
			// Release the per-node mutex during the network capability probe so
			// concurrent unrelated edits (such as remark updates) are not blocked,
			// while keeping the lock entry referenced to preserve field versions.
			nodeLock.Unlock()
			if err := h.requireTCPFilter(id); err != nil {
				response.WriteJSON(w, response.ErrDefault(err.Error()))
				return
			}
			tcpFilterChecked = true
			nodeLock.Lock()
			continue
		}
		break
	}

	oldTCP := defaultString(strings.TrimSpace(curNode.TCPListenAddr), defaultNodeListenAddr)
	oldUDP := defaultString(strings.TrimSpace(curNode.UDPListenAddr), defaultNodeListenAddr)
	oldIface := nullStringTrimmed(curNode.InterfaceName)
	policyChanged := curNode.ProtocolBlock != input.ProtocolBlock
	needRealmSync := policyChanged || oldTCP != input.TCPListenAddr || oldUDP != input.UDPListenAddr || oldIface != input.InterfaceName
	if !needRealmSync {
		if k, kErr := h.repo.GetNodeKernelByType(id, kernel.TypeRealm); kErr == nil && k != nil {
			if k.Status == kernelStatusError || k.Status == kernelStatusPending || k.AppliedHash != k.ConfigHash {
				needRealmSync = true
			}
		}
	}

	patch := buildNodePatch(input, present)
	// Expiry and cadence describe one schedule. The renewal job can change
	// the anchor independently of HTTP edits while the agent is responding.
	guard := present
	if guard.ExpiryTime || guard.RenewalCycle {
		guard.ExpiryTime, guard.RenewalCycle = true, true
	}
	save := func() error {
		change, err := h.repo.ApplyNodePatchIf(id, patch, time.Now().UnixMilli(), func(latest *model.Node) bool {
			return !hasNodeFieldConflict(curNode, latest, nodeFieldVersions{}, nodeFieldVersions{}, guard) &&
				matchesNodeExpected(expected, latest)
		})
		if err == nil {
			nodeLock.committed(change.Changed)
		}
		return err
	}

	var warning string
	var saveErr error
	if needRealmSync {
		attempted, syncErr, err := h.applyAndSaveNode(id, &input, save)
		saveErr = err
		if saveErr == nil {
			warning, _, syncErr = h.realmSyncResult(id, attempted, syncErr)
			if syncErr != nil {
				response.WriteJSON(w, response.ErrDefault(syncErr.Error()))
				return
			}
		}
	} else {
		saveErr = save()
	}
	if saveErr != nil {
		if errors.Is(saveErr, repo.ErrNodeNotFound) || errors.Is(saveErr, repo.ErrNodeEditConflict) {
			response.WriteJSON(w, response.ErrDefault(saveErr.Error()))
			return
		}
		response.WriteJSON(w, response.Err(-2, saveErr.Error()))
		return
	}
	if warning != "" {
		response.WriteJSON(w, response.OK(map[string]interface{}{"warnings": []string{warning}}))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

// Only an accepted edit becomes visible to readers. Hold the render lock until
// the row is committed, or the last committed settings have been re-applied.
// No SQLite transaction spans the RPC. Error labels are resolved afterwards.
func (h *Handler) applyAndSaveNode(id int64, input *nodeMutationInput, save func() error) (attempted bool, syncErr, saveErr error) {
	defer h.lockKernelApply(id)()
	attempted, syncErr = h.applyRealmNodeLocked(id, realmRenderOptions{nodeEdit: input})
	if syncErr == nil || (attempted && realmApplyWarning(syncErr)) {
		saveErr = save()
	}
	uncertain := isNodeTimeoutError(syncErr) || errors.Is(syncErr, errUnconfirmedApply)
	if attempted && (uncertain || (saveErr != nil && !isNodeOfflineError(syncErr))) {
		if _, err := h.applyRealmNodeLocked(id, realmRenderOptions{}); err != nil {
			log.Printf("restore committed realm configuration failed node_id=%d err=%v", id, err)
		}
	}
	return attempted, syncErr, saveErr
}

func (h *Handler) nodeDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req map[string]interface{}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	id := asInt64(req["id"], 0)
	if id <= 0 {
		response.WriteJSON(w, response.ErrDefault("id不能为空"))
		return
	}
	// Without the flag (older API clients) only the panel record is removed.
	result, err := h.deleteNode(id, asBool(req["uninstall"], false))
	if err != nil {
		if errors.Is(err, repo.ErrNodeDeleteBlocked) || errors.Is(err, errNodeDeleteBusy) {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OK(result))
}

func (h *Handler) nodeInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	var req struct {
		ID         int64  `json:"id"`
		Channel    string `json:"channel"`
		Mode       string `json:"mode"`
		Privileged bool   `json:"privileged"`
	}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if req.ID <= 0 {
		response.WriteJSON(w, response.ErrDefault("参数错误"))
		return
	}

	secret, err := h.repo.GetNodeSecret(req.ID)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault("服务器不存在"))
		return
	}
	panelAddr, err := h.repo.GetViteConfigValue("ip")
	if err != nil {
		if err == sql.ErrNoRows {
			response.WriteJSON(w, response.ErrDefault("请先在设置 → 基本中填写并保存面板后端地址（IP:端口或域名:端口），再生成安装命令"))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	address, addressErr := panelAgentAddress(panelAddr)
	if addressErr != nil {
		response.WriteJSON(w, response.ErrDefault(addressErr.Error()))
		return
	}
	if address == "" {
		response.WriteJSON(w, response.ErrDefault("请先在设置 → 基本中填写并保存面板后端地址（https://域名 或 域名:端口），再生成安装命令"))
		return
	}

	tag, expectedSHA, err := agentRelease()
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	// Component releases have a namespaced Git tag but a numeric container tag.
	version := strings.TrimPrefix(tag, "agent-")
	cmd := downloadAgentInstaller(tag, expectedSHA)
	cmd += " && chmod +x ./install.sh && ./install.sh -a " + shellQuote(address) + " -s " + shellQuote(secret)
	switch strings.ToLower(strings.TrimSpace(req.Mode)) {
	case "docker":
		response.WriteJSON(w, response.OK(dockerInstallCommand(version, address, secret, req.Privileged)))
	case "docker-compose":
		response.WriteJSON(w, response.OK(dockerComposeInstallCommand(version, address, secret, req.Privileged)))
	case "all":
		response.WriteJSON(w, response.OK(nodeInstallCommands{
			Script:                  cmd,
			Docker:                  dockerInstallCommand(version, address, secret, false),
			DockerPrivileged:        dockerInstallCommand(version, address, secret, true),
			DockerCompose:           dockerComposeInstallCommand(version, address, secret, false),
			DockerComposePrivileged: dockerComposeInstallCommand(version, address, secret, true),
		}))
	default:
		response.WriteJSON(w, response.OK(cmd))
	}
}

// Keep the verified release origin independent of user-provided arguments.
func downloadAgentInstaller(tag, expectedSHA string) string {
	scriptURL := fmt.Sprintf("https://github.com/%s/releases/latest/download/install.sh", githubRepo)
	if tag != "latest" {
		scriptURL = fmt.Sprintf("https://github.com/%s/releases/download/%s/install.sh", githubRepo, tag)
	}
	const httpsOnly = " --proto '=https' --proto-redir '=https'"
	cmd := "curl -fsSL " + scriptURL + " -o ./install.sh" + httpsOnly
	if expectedSHA != "" {
		return cmd + fmt.Sprintf(" && printf '%%s  ./install.sh\\n' '%s' | sha256sum -c -", expectedSHA)
	}
	return cmd + " && curl -fsSL " + scriptURL + ".sha256 -o ./install.sh.sha256" + httpsOnly + " && sha256sum -c ./install.sh.sha256 && rm -f ./install.sh.sha256"
}

var agentReleaseTag = regexp.MustCompile(`^(agent-)?[0-9][0-9A-Za-z.-]{0,127}$`)

// Never reuse the embedded install.sh digest for a different release. Only
// unpinned local builds may download both the installer and its checksum.
func agentRelease() (string, string, error) {
	pinned := strings.TrimSpace(pinnedReleaseVersion)
	tag := strings.TrimSpace(os.Getenv("FLZX_AGENT_VERSION"))
	if tag == "" {
		tag = pinned
	}
	if tag != "" && (!agentReleaseTag.MatchString(tag) || strings.Contains(tag, "..") || strings.HasSuffix(tag, ".")) {
		return "", "", errors.New("FLZX_AGENT_VERSION 应为完整版本号或 agent- 开头的节点发布标签")
	}
	digest := strings.ToLower(strings.TrimSpace(os.Getenv("FLZX_INSTALL_SCRIPT_SHA256")))
	if digest == "" && tag == pinned {
		digest = strings.ToLower(strings.TrimSpace(pinnedInstallScriptSHA256))
	}
	if (tag != "" || digest != "") && !isValidSHA256Hex(digest) {
		return "", "", errors.New("请配置与 Agent 版本匹配的 FLZX_INSTALL_SCRIPT_SHA256")
	}
	if tag == "" {
		tag = "latest"
	}
	return tag, digest, nil
}

func isValidSHA256Hex(v string) bool {
	if len(v) != 64 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

var panelHostLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

// panelAgentAddress enforces TLS-only panel addresses for agent installs.
// Bare host[:port] values default to https://; cleartext http:// and ws:// are rejected.
func panelAgentAddress(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if ip, err := netip.ParseAddr(raw); err == nil && ip.Is6() && ip.Zone() == "" {
		return "https://[" + ip.String() + "]", nil
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	invalid := errors.New("面板后端地址无效，请检查域名、IPv6 括号和端口")
	if err != nil || u.User != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || strings.ContainsAny(raw, " \t\n\r") {
		return "", invalid
	}
	switch u.Scheme {
	case "https", "wss":
	case "http", "ws":
		return "", errors.New("面板后端地址仅支持 HTTPS/WSS 加密连接，禁止使用明文 HTTP/WS")
	default:
		return "", errors.New("不支持的面板地址协议，仅支持 HTTPS/WSS")
	}
	host := u.Hostname()
	if strings.HasPrefix(u.Host, "[") || strings.Contains(host, ":") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || ip.Zone() != "" || !strings.HasPrefix(u.Host, "[") {
			return "", invalid
		}
	} else {
		if len(host) > 254 {
			return "", invalid
		}
		for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
			if !panelHostLabel.MatchString(label) {
				return "", invalid
			}
		}
	}
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return "", invalid
		}
	}
	return "https://" + u.Host, nil
}

type nodeInstallCommands struct {
	Script                  string `json:"script"`
	Docker                  string `json:"docker"`
	DockerPrivileged        string `json:"dockerPrivileged"`
	DockerCompose           string `json:"dockerCompose"`
	DockerComposePrivileged string `json:"dockerComposePrivileged"`
}

// dockerInstallCommand runs the agent image published with the release.
// Host networking lets forwards listen on any port, NET_ADMIN is for the
// nftables counters and whitelists, and the restart policy brings the
// container back after a one-click upgrade. An existing container of the
// same name is replaced, so the command also reinstalls.
func dockerInstallCommand(version, panelAddr, secret string, privileged bool) string {
	owner := strings.ToLower(strings.SplitN(githubRepo, "/", 2)[0])
	privilegedFlag := ""
	if privileged {
		privilegedFlag = " --privileged"
	}
	script := fmt.Sprintf(`set -eu
name=flzx-agent
data=/etc/flzx-agent
destination=/etc/flzx-agent
current=$(docker inspect -f '{{.Name}}' flzx-agent 2>/dev/null || true)
if [ -n "$current" ]; then
  data=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/etc/flzx-agent"}}{{if eq .Type "volume"}}{{.Name}}{{else}}{{.Source}}{{end}}{{println}}{{end}}{{end}}' "$name")
  case "$data" in ''|*'
'*) echo '无法唯一识别节点数据挂载，重装已停止' >&2; exit 1;; esac
fi
image=%s
docker pull "$image"
if [ -n "$current" ]; then docker rm -f "$name"; fi
# Re-arm only this explicit installation, never an automatic restart.
docker run --rm -v "$data:$destination" --entrypoint /bin/sh "$image" -c 'rm -f /etc/flzx-agent/.uninstalled'
docker run -d --name "$name" --restart unless-stopped --network host --cap-add NET_ADMIN%s \
  -v "$data:$destination" -e FLZX_AGENT_DATA_DIR="$destination" \
  -e FLZX_AGENT_ADDR=%s -e FLZX_AGENT_SECRET=%s "$image"`,
		shellQuote("ghcr.io/"+owner+"/flzx-agent:"+version), privilegedFlag, shellQuote(panelAddr), shellQuote(secret))
	return "sh -c " + shellQuote(script)
}

// dockerComposeInstallCommand keeps the compose file under a stable directory
// so reinstalling and changing the privileged switch only rewrites one file.
func dockerComposeInstallCommand(version, panelAddr, secret string, privileged bool) string {
	owner := strings.ToLower(strings.SplitN(githubRepo, "/", 2)[0])
	privilegedLine := ""
	if privileged {
		privilegedLine = "    privileged: true\n"
	}
	// Compose interpolates "$" in values; doubling it keeps the secret intact.
	value := func(v string) string { return strconv.Quote(strings.ReplaceAll(v, "$", "$$")) }
	return fmt.Sprintf(`(
set -eu
mkdir -p /opt/docker/flzx-agent
# The file holds the node secret: create it unreadable to other users.
(umask 077 && cat > /opt/docker/flzx-agent/docker-compose.yaml.new) <<'EOF'
services:
  flzx-agent:
    image: ghcr.io/%s/flzx-agent:%s
    container_name: flzx-agent
    restart: unless-stopped
    network_mode: host
    cap_add:
      - NET_ADMIN
%s    volumes:
      - /etc/flzx-agent:/etc/flzx-agent
    environment:
      FLZX_AGENT_DATA_DIR: "/etc/flzx-agent"
      FLZX_AGENT_ADDR: %s
      FLZX_AGENT_SECRET: %s
EOF
chmod 600 /opt/docker/flzx-agent/docker-compose.yaml.new
docker compose -f /opt/docker/flzx-agent/docker-compose.yaml.new pull
mv -f /opt/docker/flzx-agent/docker-compose.yaml.new /opt/docker/flzx-agent/docker-compose.yaml
if docker container inspect flzx-agent >/dev/null 2>&1; then
  docker rm -f flzx-agent >/dev/null
fi
docker compose -f /opt/docker/flzx-agent/docker-compose.yaml run --rm --no-deps --entrypoint /bin/sh flzx-agent -c 'rm -f /etc/flzx-agent/.uninstalled'
docker compose -f /opt/docker/flzx-agent/docker-compose.yaml up -d
)`,
		owner, version, privilegedLine, value(panelAddr), value(secret))
}

func (h *Handler) nodeUpdateOrder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req struct {
		Nodes []repo.NodeOrderUpdate `json:"nodes"`
	}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if len(req.Nodes) > maxOrderItems {
		response.WriteJSON(w, response.ErrDefault(fmt.Sprintf("单次排序最多支持 %d 项", maxOrderItems)))
		return
	}
	if err := h.repo.UpdateNodeOrders(req.Nodes, time.Now().UnixMilli()); err != nil {
		if errors.Is(err, repo.ErrNodeNotFound) {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) nodeDismissExpiryReminder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req struct {
		ID int64 `json:"id"`
	}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if req.ID <= 0 {
		response.WriteJSON(w, response.ErrDefault("服务器ID不能为空"))
		return
	}
	if err := h.repo.UpdateNodeExpiryReminderDismissed(req.ID, 1); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) nodeBatchDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req map[string]interface{}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	ids, err := batchIDsFromValues(req["ids"])
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	uninstall := asBool(req["uninstall"], false)
	summary := nodeBatchDeleteResult{}
	for _, id := range ids {
		result, err := h.deleteNode(id, uninstall)
		if err != nil {
			summary.Failed++
			if errors.Is(err, repo.ErrNodeDeleteBlocked) || errors.Is(err, errNodeDeleteBusy) {
				summary.Warnings = append(summary.Warnings, err.Error())
			}
			continue
		}
		summary.add(result)
	}
	response.WriteJSON(w, response.OK(summary))
}

func (h *Handler) deleteNodeByID(id int64) error {
	if err := h.repo.DeleteNodeCascade(id); err != nil {
		return err
	}
	h.filterReports.Delete(id)
	return nil
}

// Agent uninstall outcomes reported to the panel when a server is deleted.
const (
	nodeUninstallDone        = "done"        // the agent confirmed and is removing itself
	nodeUninstallPending     = "pending"     // offline: it uninstalls when it reconnects
	nodeUninstallUnsupported = "unsupported" // the agent is too old to uninstall itself
)

type nodeDeleteResult struct {
	Uninstall string   `json:"uninstall,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
}

type nodeBatchDeleteResult struct {
	Deleted     int      `json:"deleted"`
	Failed      int      `json:"failed"`
	Uninstalled int      `json:"uninstalled"`
	Pending     int      `json:"pending"`
	Unsupported int      `json:"unsupported"`
	Warnings    []string `json:"warnings,omitempty"`
}

func (s *nodeBatchDeleteResult) add(r nodeDeleteResult) {
	s.Deleted++
	switch r.Uninstall {
	case nodeUninstallDone:
		s.Uninstalled++
	case nodeUninstallPending:
		s.Pending++
	case nodeUninstallUnsupported:
		s.Unsupported++
	}
	s.Warnings = append(s.Warnings, r.Warnings...)
}

// deleteNode validates deletability before uninstalling the agent, then
// deletes the server record while re-checking consistency inside the DB tx.
func (h *Handler) deleteNode(id int64, uninstall bool) (nodeDeleteResult, error) {
	var result nodeDeleteResult
	if h.hasReservedPortsOnNode(id) {
		return result, errNodeDeleteBusy
	}
	if err := h.repo.CheckNodeDeletable(id); err != nil {
		return result, err
	}
	if uninstall {
		node, err := h.repo.GetNodeByID(id)
		if err != nil {
			return result, err
		}
		if node != nil {
			result = h.uninstallNodeAgent(node)
		}
	}
	h.forwardPortMu.Lock()
	defer h.forwardPortMu.Unlock()
	if h.hasReservedPortsOnNode(id) {
		return result, errNodeDeleteBusy
	}
	return result, h.deleteNodeByID(id)
}

func (h *Handler) uninstallNodeAgent(node *model.Node) nodeDeleteResult {
	var result nodeDeleteResult
	warn := func(format string, args ...interface{}) {
		result.Warnings = append(result.Warnings, node.Name+"："+fmt.Sprintf(format, args...))
	}
	if h.wsServer != nil && h.wsServer.IsNodeOnline(node.ID) {
		_, err := h.wsServer.SendCommand(node.ID, "UninstallAgent", nil, 15*time.Second)
		if err == nil {
			result.Uninstall = nodeUninstallDone
			return result
		}
		if strings.Contains(err.Error(), "未知命令") {
			warn("agent 版本过旧，不支持自动卸载，请在服务器上手动卸载")
			result.Uninstall = nodeUninstallUnsupported
			return result
		}
		warn("卸载命令未确认（%v），将在 agent 重新连接时卸载", err)
	}
	if err := h.repo.AddNodeUninstall(node.Secret, node.Name, time.Now()); err != nil {
		warn("记录待卸载失败：%v，请在服务器上手动卸载", err)
		return result
	}
	result.Uninstall = nodeUninstallPending
	return result
}

// normalizeNodeRenewalCycle accepts "month", "quarter", "year" and "<n>m" /
// "<n>y"; "" for anything else (no cycle).
func normalizeNodeRenewalCycle(v string) string {
	return model.CanonicalRenewalCycle(model.RenewalCycleMonths(strings.ToLower(strings.TrimSpace(v))))
}
