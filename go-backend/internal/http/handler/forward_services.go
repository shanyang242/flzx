package handler

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

func (h *Handler) syncForwardServices(forward *forwardRecord, method string, allowFallbackAdd bool) error {
	_, err := h.syncForwardServicesWithWarnings(forward, method, allowFallbackAdd)
	return err
}

func (h *Handler) syncForwardServicesWithWarnings(forward *forwardRecord, method string, allowFallbackAdd bool, previous ...forwardPortRecord) ([]string, error) {
	return h.syncForwardEntries(forward, method, allowFallbackAdd, 0, previous)
}

// A repair for one missing service must not restart other entries that have
// already acknowledged a pause or resume. Zero targets all entries.
func (h *Handler) syncForwardEntries(forward *forwardRecord, method string, allowFallbackAdd bool, onlyNode int64, previous []forwardPortRecord) ([]string, error) {
	if h == nil || forward == nil {
		return nil, errors.New("invalid forward sync context")
	}

	tunnel, err := h.getTunnelRecord(forward.TunnelID)
	if err != nil {
		return nil, err
	}
	if tunnelIsRealm(tunnel) {
		return h.syncRealmForward(forward, nil)
	}
	ports, err := h.listForwardPorts(forward.ID)
	if err != nil {
		return nil, err
	}
	if len(ports) == 0 {
		return nil, errors.New("转发入口端口不存在")
	}
	warnings := make([]string, 0)

	userTunnelID, limiterID, speedMbps, err := h.resolveForwardEffectiveLimiter(forward)
	if err != nil {
		return nil, err
	}
	// A removed grant has no runtime until the user is authorized again.
	if userTunnelID == 0 {
		owner, err := h.repo.GetUserByID(forward.UserID)
		if err != nil {
			return nil, err
		}
		if owner != nil && owner.RoleID != 0 {
			if forward.Status == 1 && forward.PausePending == 0 {
				return nil, errors.New("转发所属用户没有该隧道的权限")
			}
			return nil, nil
		}
	}
	forward, err = h.prepareForwardForRuntime(forward)
	if err != nil {
		return nil, err
	}
	serviceBase := buildForwardServiceBaseWithResolvedUserTunnel(forward.ID, forward.UserID, userTunnelID)

	var pauseErrors []error
	for _, fp := range ports {
		if onlyNode != 0 && fp.NodeID != onlyNode {
			continue
		}
		node, err := h.getNodeRecord(fp.NodeID)
		if err != nil {
			return nil, err
		}
		if limiterID != nil && speedMbps != nil && *limiterID > 0 && *speedMbps > 0 {
			if limErr := h.ensureNodeSpeedLimiter(node.ID, *limiterID, *speedMbps); limErr != nil {
				if isNodeOfflineOrTimeoutError(limErr) {
					warnings = append(warnings, fmt.Sprintf("服务器 %s 不在线，已跳过下发", node.Name))
					continue
				}
				return warnings, fmt.Errorf("服务器 %s 下发限速失败: %w", node.Name, limErr)
			}
		}
		services := buildForwardServiceConfigs(serviceBase, forward, tunnel, node, fp.Port, strings.TrimSpace(fp.InIP), limiterID)
		result, err := h.sendNodeCommand(node.ID, method, services, false, false)
		// Older agents need AddService only for a missing service. A rejected
		// update may already have restored the old listener.
		if allowFallbackAdd && method == "UpdateService" && missingForwardService(err, serviceBase) {
			if delErr := h.deleteForwardServicesOnNode(forward, node.ID); delErr != nil {
				return warnings, fmt.Errorf("服务器 %s 清理旧服务失败: %w", node.Name, delErr)
			}
			result, err = h.sendNodeCommand(node.ID, "AddService", services, false, false)
		}
		if method == "UpdateService" && isAddressAlreadyInUseError(err) {
			// A different port cannot be occupied by this rule's old listener.
			// Leave that listener intact when the agent has rolled back.
			if len(previous) == 0 || slices.ContainsFunc(previous, func(old forwardPortRecord) bool {
				return old.NodeID == fp.NodeID && old.Port == fp.Port
			}) {
				err = h.rebindForwardServiceOnSelfOccupiedPort(forward, node, fp.Port, services)
			}
		}
		if method == "UpdateService" && isCannotAssignRequestedAddressError(err) {
			var warning string
			warning, err = h.fallbackForwardPortToDefaultBind(forward, tunnel, node, fp, serviceBase, limiterID)
			if err == nil && warning != "" {
				warnings = append(warnings, warning)
			}
		}
		// When a node is offline, skip it with a warning instead of failing.
		// This lets users modify forward rules even when some entry nodes are down.
		if err != nil && result.Type == "" && isNodeOfflineOrTimeoutError(err) {
			warnings = append(warnings, fmt.Sprintf("服务器 %s 不在线，已跳过下发", node.Name))
			continue
		}
		if err != nil {
			return warnings, fmt.Errorf("服务器 %s 下发失败: %w", node.Name, err)
		}
		// An update can start a listener. Pause this very entry before
		// attempting the next one, which may be unreachable or reject its update.
		if forward.Status != 1 || forward.PausePending != 0 {
			if err := h.controlEntry(forward, node.ID, []string{serviceBase}, "PauseService", false, false); err != nil {
				pauseErrors = append(pauseErrors, fmt.Errorf("服务器 %s 暂停失败: %w", node.Name, err))
			}
		}
	}
	return warnings, errors.Join(pauseErrors...)
}

func missingForwardService(err error, base string) bool {
	if !isNotFoundError(err) {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	if msg == "not found" || msg == "service not found" || msg == "服务不存在" {
		return true
	}
	for _, name := range []string{base, base + "_tcp", base + "_udp"} {
		if strings.HasSuffix(msg, "service "+name+" not found") || strings.HasSuffix(msg, "服务 "+name+" 不存在") {
			return true
		}
	}
	return false
}

func (h *Handler) fallbackForwardPortToDefaultBind(forward *forwardRecord, tunnel *tunnelRecord, node *nodeRecord, fp forwardPortRecord, serviceBase string, limiterID ...*int64) (string, error) {
	if h == nil || forward == nil || tunnel == nil || node == nil {
		return "", errors.New("invalid bind fallback context")
	}
	if fp.Port <= 0 {
		return "", errors.New("invalid forward port")
	}
	explicitBindIP := strings.TrimSpace(fp.InIP)
	if explicitBindIP == "" {
		return "", errors.New("default bind address cannot be assigned")
	}

	if err := h.deleteForwardServicesOnNode(forward, node.ID); err != nil {
		return "", err
	}

	time.Sleep(150 * time.Millisecond)
	defaultServices := buildForwardServiceConfigs(serviceBase, forward, tunnel, node, fp.Port, "", limiterID...)
	if _, err := h.sendNodeCommand(node.ID, "AddService", defaultServices, false, false); err != nil {
		return "", err
	}
	if err := h.repo.UpdateForwardPortBindIP(forward.ID, node.ID, fp.Port, ""); err != nil {
		return "", err
	}

	warning := fmt.Sprintf("服务器 %s 监听IP %s 不在主机网卡地址中，已自动回退为默认监听IP", strings.TrimSpace(node.Name), explicitBindIP)
	return warning, nil
}

func (h *Handler) rebindForwardServiceOnSelfOccupiedPort(forward *forwardRecord, node *nodeRecord, port int, services []map[string]interface{}) error {
	if h == nil || forward == nil || node == nil {
		return errors.New("invalid self-occupy rebind context")
	}
	if port <= 0 {
		return errors.New("invalid forward port")
	}

	if err := h.validateForwardPortAvailability(node, port, forward.ID); err != nil {
		return err
	}

	bases, err := h.forwardServiceBaseCandidates(forward)
	if err != nil {
		return err
	}

	if err := h.deleteForwardServiceBasesOnNode(node.ID, bases); err != nil {
		return err
	}

	time.Sleep(150 * time.Millisecond)

	add := func() error {
		_, err := h.sendNodeCommand(node.ID, "AddService", services, false, false)
		return err
	}
	return retryTunnelServiceAddWithCleanup(add, func() error {
		return h.deleteForwardServiceBasesOnNode(node.ID, bases)
	}, tunnelServiceBindRetryDelay)
}

func (h *Handler) deleteForwardServicesOnNode(forward *forwardRecord, nodeID int64) error {
	if h == nil || forward == nil {
		return errors.New("invalid forward delete context")
	}
	bases, err := h.forwardServiceBaseCandidates(forward)
	if err != nil {
		return err
	}
	return h.deleteForwardServiceBasesOnNode(nodeID, bases)

}

func (h *Handler) forwardServiceBaseCandidates(forward *forwardRecord) ([]string, error) {
	if h == nil || forward == nil {
		return nil, errors.New("invalid forward service base context")
	}
	userTunnelID, _, _, err := h.resolveUserTunnelAndLimiter(forward.UserID, forward.TunnelID)
	if err != nil {
		return nil, err
	}
	userTunnelIDs, err := h.listUserTunnelIDs(forward.UserID, forward.TunnelID)
	if err != nil {
		return nil, err
	}
	allUserTunnelIDs, err := h.listUserTunnelIDsByUser(forward.UserID)
	if err != nil {
		return nil, err
	}
	candidateTunnelIDs := make([]int64, 0, len(userTunnelIDs)+len(allUserTunnelIDs))
	candidateTunnelIDs = append(candidateTunnelIDs, userTunnelIDs...)
	candidateTunnelIDs = append(candidateTunnelIDs, allUserTunnelIDs...)
	return buildForwardServiceBaseCandidates(forward.ID, forward.UserID, userTunnelID, candidateTunnelIDs), nil

}

func (h *Handler) deleteForwardServiceBasesOnNode(nodeID int64, bases []string) error {
	names := buildForwardServiceDeleteNames(bases)
	if len(names) == 0 {
		return nil
	}
	payload := map[string]interface{}{"services": names}
	_, err := h.sendNodeCommand(nodeID, "DeleteService", payload, false, true)
	return err
}

func buildForwardServiceDeleteNames(bases []string) []string {
	names := make([]string, 0, len(bases)*3)
	seen := make(map[string]struct{}, len(bases)*3)
	appendName := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	for _, base := range bases {
		base = strings.TrimSpace(base)
		if base == "" {
			continue
		}
		appendName(base + "_tcp")
		appendName(base + "_udp")
		appendName(base)
	}
	return names
}

func (h *Handler) controlForwardServices(forward *forwardRecord, commandType string, tolerateNotFound bool) error {
	if h == nil || forward == nil {
		return errors.New("invalid forward control context")
	}
	if tunnel, err := h.getTunnelRecord(forward.TunnelID); err == nil && tunnelIsRealm(tunnel) {
		return h.controlRealmForward(forward, commandType)
	}
	var prepared *forwardRecord
	if strings.EqualFold(commandType, "ResumeService") {
		var err error
		prepared, err = h.prepareForwardForRuntime(forward)
		if err != nil {
			return err
		}
	}
	ports, err := h.listForwardPorts(forward.ID)
	if err != nil {
		return err
	}
	if len(ports) == 0 {
		return nil
	}
	if prepared != nil && prepared != forward {
		refresh := prepared.RemoteAddr != forward.RemoteAddr
		for _, fp := range ports {
			if _, _, err := net.SplitHostPort(fp.InIP); err == nil {
				refresh = true
			}
		}
		if refresh {
			// Replace old domain/embedded-port configurations before resuming.
			prepared.Status, prepared.PausePending = 1, 0
			warnings, err := h.syncForwardServicesWithWarnings(prepared, "UpdateService", true)
			if err == nil && len(warnings) > 0 {
				return errors.New(strings.Join(warnings, ", "))
			}
			return err
		}
	}
	bases, err := h.forwardServiceBaseCandidates(forward)
	if err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(commandType), "DeleteService") {
		seen := map[int64]struct{}{}
		for _, fp := range ports {
			if _, ok := seen[fp.NodeID]; ok {
				continue
			}
			seen[fp.NodeID] = struct{}{}
			if err := h.deleteForwardServiceBasesOnNode(fp.NodeID, bases); err != nil {
				if isNodeOfflineOrTimeoutError(err) {
					continue
				}
				if tolerateNotFound && isNotFoundError(err) {
					continue
				}
				return err
			}
		}
		return nil
	}
	var failures []error
	for _, nodeID := range forwardPortNodeIDs(ports) {
		if err := h.controlEntry(forward, nodeID, bases, commandType, tolerateNotFound, true); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (h *Handler) controlEntry(f *forwardRecord, nodeID int64, bases []string, command string, tolerateMissing, repair bool) error {
	handled, missing, err := h.controlForwardServicesOnNode(nodeID, bases, command)
	if err != nil {
		return err
	}
	if !handled && missing != nil && repair && shouldSelfHealForwardServiceControl(command) {
		// Upsert the missing entry in the requested state. syncForwardEntries
		// pauses the replacement itself when necessary, without recursive repair.
		desired := *f
		desired.Status, desired.PausePending = 1, 0
		if strings.EqualFold(command, "PauseService") {
			desired.Status = 0
		}
		warnings, err := h.syncForwardEntries(&desired, "UpdateService", true, nodeID, nil)
		if err != nil {
			return err
		}
		if len(warnings) > 0 {
			return errors.New(strings.Join(warnings, ", "))
		}
		if desired.Status == 0 {
			return nil
		}
		handled, missing, err = h.controlForwardServicesOnNode(nodeID, bases, command)
		if err != nil {
			return err
		}
	}
	if handled || tolerateMissing {
		return nil
	}
	if missing != nil {
		return missing
	}
	return errors.New("service control failed")
}

func (h *Handler) controlForwardServicesOnNode(nodeID int64, bases []string, commandType string) (bool, error, error) {
	return controlForwardServiceCommand(bases, commandType, func(name string) error {
		payload := map[string]interface{}{
			"services": []string{name},
		}
		_, err := h.sendNodeCommand(nodeID, commandType, payload, false, false)
		return err
	})
}

func controlForwardServiceCommand(bases []string, commandType string, send func(name string) error) (bool, error, error) {
	var lastNotFoundErr error
	for _, base := range bases {
		variants := buildForwardControlServiceNames(base, commandType)
		if shouldTryLegacySingleService(commandType) {
			variants = append(variants, base)
		}

		candidateHandled := false
		for _, name := range variants {
			err := send(name)
			if err == nil {
				candidateHandled = true
				continue
			}
			if !isNotFoundError(err) {
				return false, lastNotFoundErr, err
			}
			lastNotFoundErr = err
		}

		if candidateHandled {
			return true, nil, nil
		}
	}
	return false, lastNotFoundErr, nil
}

func shouldSelfHealForwardServiceControl(commandType string) bool {
	return shouldTryLegacySingleService(commandType)
}

func buildForwardServiceBase(forwardID, userID, userTunnelID int64) string {
	return fmt.Sprintf("%d_%d_%d", forwardID, userID, userTunnelID)
}

func buildForwardServiceBaseWithResolvedUserTunnel(forwardID, userID, resolvedUserTunnelID int64) string {
	if resolvedUserTunnelID <= 0 {
		return buildForwardServiceBase(forwardID, userID, 0)
	}
	return buildForwardServiceBase(forwardID, userID, resolvedUserTunnelID)
}

func buildForwardServiceBaseCandidates(forwardID, userID, preferredUserTunnelID int64, userTunnelIDs []int64) []string {
	orderedIDs := make([]int64, 0, len(userTunnelIDs)+2)
	seen := make(map[int64]struct{}, len(userTunnelIDs)+2)

	appendID := func(id int64) {
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		orderedIDs = append(orderedIDs, id)
	}

	appendID(preferredUserTunnelID)
	for _, id := range userTunnelIDs {
		appendID(id)
	}
	appendID(0)

	bases := make([]string, 0, len(orderedIDs))
	for _, id := range orderedIDs {
		bases = append(bases, buildForwardServiceBase(forwardID, userID, id))
	}
	return bases
}

func buildForwardControlServiceNames(base, commandType string) []string {
	names := []string{base + "_tcp", base + "_udp"}
	if strings.EqualFold(strings.TrimSpace(commandType), "DeleteService") {
		return append([]string{base}, names...)
	}
	return names
}

func shouldTryLegacySingleService(commandType string) bool {
	cmd := strings.ToLower(strings.TrimSpace(commandType))
	return cmd == "pauseservice" || cmd == "resumeservice"
}

func isNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(msg, "not found") || strings.Contains(msg, "不存在")
}

func isAlreadyExistsMessage(message string) bool {
	msg := strings.ToLower(strings.TrimSpace(message))
	if msg == "" {
		return false
	}
	if isAddressAlreadyInUseMessage(msg) {
		return false
	}
	compact := compactErrorMessage(msg)
	return strings.Contains(msg, "already exists") || strings.Contains(msg, "已存在") || strings.Contains(compact, "alreadyexists")
}

func isAddressAlreadyInUseError(err error) bool {
	if err == nil {
		return false
	}
	return isAddressAlreadyInUseMessage(strings.ToLower(strings.TrimSpace(err.Error())))
}

func isAddressAlreadyInUseMessage(msg string) bool {
	if msg == "" {
		return false
	}
	if strings.Contains(msg, "address already in use") {
		return true
	}
	return strings.Contains(compactErrorMessage(msg), "addressalreadyinuse")
}

func isCannotAssignRequestedAddressError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	if msg == "" {
		return false
	}
	if strings.Contains(msg, "cannot assign requested address") {
		return true
	}
	return strings.Contains(compactErrorMessage(msg), "cannotassignrequestedaddress")
}

func compactErrorMessage(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return ""
	}
	return strings.Join(strings.Fields(strings.ToLower(msg)), "")
}

func buildForwardServiceConfigs(baseName string, forward *forwardRecord, tunnel *tunnelRecord, node *nodeRecord, port int, bindIP string, limiterIDs ...*int64) []map[string]interface{} {
	protocols := []string{"tcp", "udp"}
	services := make([]map[string]interface{}, 0, 2)
	targets := splitRemoteTargets(forward.RemoteAddr)
	strategy := strings.TrimSpace(forward.Strategy)
	proxyProtocolReceive, proxyProtocolSend := normalizeForwardProxyProtocol(forward.ProxyProtocol, forward.ProxyProtocolReceive, forward.ProxyProtocolSend)
	if strategy == "" {
		strategy = "fifo"
	}
	var limiterID *int64
	if len(limiterIDs) > 0 && limiterIDs[0] != nil && *limiterIDs[0] > 0 {
		limiterID = limiterIDs[0]
	}

	for _, protocol := range protocols {
		listenerAddr := node.TCPListenAddr
		if protocol == "udp" {
			listenerAddr = node.UDPListenAddr
		}
		var serviceAddr string
		if bindIP != "" {
			serviceAddr = forwardListenAddr(bindIP, port)
		} else {
			serviceAddr = forwardListenAddr(listenerAddr, port)
		}
		service := map[string]interface{}{
			"name": fmt.Sprintf("%s_%s", baseName, protocol),
			"addr": serviceAddr,
			"handler": map[string]interface{}{
				"type": protocol,
			},
			"listener": map[string]interface{}{
				"type": protocol,
			},
			"forwarder": map[string]interface{}{
				"nodes": buildForwarderNodes(targets),
				"selector": map[string]interface{}{
					"strategy":    strategy,
					"maxFails":    1,
					"failTimeout": "600s",
				},
			},
		}
		if proxyProtocolReceive > 0 {
			serviceMetadata := ensureServiceMetadata(service)
			serviceMetadata["proxyProtocol"] = proxyProtocolReceive
		}
		if proxyProtocolSend > 0 {
			handlerConfig := service["handler"].(map[string]interface{})
			if handlerConfig["metadata"] == nil {
				handlerConfig["metadata"] = map[string]interface{}{}
			}
			handlerConfig["metadata"].(map[string]interface{})["proxyProtocol"] = proxyProtocolSend
		}
		if protocol == "udp" {
			listenerMetadata := map[string]interface{}{
				"keepAlive": true,
				"ttl":       "30s",
			}
			service["listener"].(map[string]interface{})["metadata"] = listenerMetadata
		}
		if tunnel != nil && tunnel.Type == 2 {
			service["handler"].(map[string]interface{})["chain"] = fmt.Sprintf("chains_%d", forward.TunnelID)
		}
		if tunnel != nil && tunnel.Type == 1 && strings.TrimSpace(node.InterfaceName) != "" {
			serviceMetadata := ensureServiceMetadata(service)
			serviceMetadata["interface"] = node.InterfaceName
		}
		if limiterID != nil && *limiterID > 0 {
			service["limiter"] = strconv.FormatInt(*limiterID, 10)
		}
		services = append(services, service)
	}

	return services
}

func buildForwarderNodes(targets []string) []map[string]interface{} {
	nodes := make([]map[string]interface{}, 0, len(targets))
	for i, addr := range targets {
		nodes = append(nodes, map[string]interface{}{
			"name": fmt.Sprintf("node_%d", i+1),
			"addr": addr,
		})
	}
	return nodes
}

func ensureServiceMetadata(service map[string]interface{}) map[string]interface{} {
	if service["metadata"] == nil {
		service["metadata"] = map[string]interface{}{}
	}
	metadata, ok := service["metadata"].(map[string]interface{})
	if !ok {
		metadata = map[string]interface{}{}
		service["metadata"] = metadata
	}
	return metadata
}

func normalizeForwardProxyProtocol(legacy, receive, send int) (int, int) {
	if send == 0 && legacy > 0 {
		send = legacy
	}
	return receive, send
}

func processServerAddress(serverAddr string) string {
	serverAddr = normalizeServerAddressInput(serverAddr)
	if serverAddr == "" {
		return serverAddr
	}
	if strings.HasPrefix(serverAddr, "[") {
		return serverAddr
	}
	// If the input is a bare IPv6 host (no port), bracket it.
	// IPv6-with-port must be provided in bracket form: [::1]:443.
	if looksLikeIPv6(serverAddr) {
		if ip := net.ParseIP(serverAddr); ip != nil && ip.To4() == nil {
			return "[" + serverAddr + "]"
		}
	}

	idx := strings.LastIndex(serverAddr, ":")
	if idx < 0 {
		if looksLikeIPv6(serverAddr) {
			return "[" + serverAddr + "]"
		}
		return serverAddr
	}
	host := strings.TrimSpace(serverAddr[:idx])
	port := strings.TrimSpace(serverAddr[idx+1:])
	if host == "" || port == "" {
		return serverAddr
	}
	if looksLikeIPv6(host) {
		return "[" + host + "]:" + port
	}
	return serverAddr
}

func normalizeServerAddressInput(serverAddr string) string {
	serverAddr = strings.TrimSpace(serverAddr)
	if serverAddr == "" {
		return serverAddr
	}

	if idx := strings.Index(serverAddr, "://"); idx > 0 {
		if parsed, err := url.Parse(serverAddr); err == nil {
			if host := strings.TrimSpace(parsed.Host); host != "" {
				return host
			}
		}
		serverAddr = serverAddr[idx+3:]
	}

	if idx := strings.IndexAny(serverAddr, "/?#"); idx >= 0 {
		serverAddr = serverAddr[:idx]
	}
	return strings.TrimSpace(serverAddr)
}

func looksLikeIPv6(address string) bool {
	return strings.Count(address, ":") >= 2
}
