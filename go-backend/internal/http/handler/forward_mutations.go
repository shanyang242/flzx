package handler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go-backend/internal/http/response"
	"go-backend/internal/portrange"
	"go-backend/internal/store/repo"
)

func normalizeForwardStrategy(raw string, fallback string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		if fallback == "" {
			return "round", nil
		}
		return fallback, nil
	}
	if s != "round" && s != "hash" {
		return "", errors.New("负载均衡策略仅支持 round 或 hash")
	}
	return s, nil
}

const maxForwardNameRunes = 200

func validateForwardName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("转发名称不能为空")
	}
	if len([]rune(name)) > maxForwardNameRunes {
		return fmt.Errorf("转发名称不能超过 %d 个字符", maxForwardNameRunes)
	}
	if strings.ContainsAny(name, "\r\n|") {
		return errors.New("转发名称不能包含换行符或 | 字符")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return errors.New("转发名称不能包含控制字符")
		}
	}
	return nil
}

func parseProxyProtocolVersion(raw any, fallback int) (int, error) {
	s := asString(raw)
	if s == "" {
		return fallback, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 || v > 2 {
		return 0, errors.New("PROXY Protocol 版本仅支持 0、1 或 2")
	}
	return v, nil
}

// Only an omitted port, a blank value, null or zero may request the default.
func parseForwardPort(raw any) (int, error) {
	s := asString(raw)
	if s == "" {
		return 0, nil
	}
	port, err := strconv.Atoi(s)
	if err != nil || port < 0 || port > 65535 {
		return 0, errors.New("入口端口必须是 1 到 65535 的整数，自动分配请留空或填 0")
	}
	return port, nil
}

// Only return known business messages. A wrapped error can include SQL or
// internal agent details even when the underlying cause is safe to display.
func writeForwardError(w http.ResponseWriter, op string, err error) {
	var denied forwardActionDeniedError
	var invalid forwardRuntimeInvalidError
	var msg string
	switch {
	case errors.As(err, &denied):
		msg = denied.Error()
	case errors.As(err, &invalid):
		msg = invalid.Error()
	case errors.Is(err, errForwardNotFound):
		msg = "转发不存在"
	case errors.Is(err, errTunnelNotFound):
		msg = errTunnelNotFound.Error()
	case errors.Is(err, errNodeRecordNotFound):
		msg = errNodeRecordNotFound.Error()
	case errors.Is(err, repo.ErrForwardPortConflict):
		msg = repo.ErrForwardPortConflict.Error()
	case errors.Is(err, errForwardSaveBusy):
		msg = errForwardSaveBusy.Error()
	case errors.Is(err, errUnconfirmedApply):
		msg = errUnconfirmedApply.Error()
	default:
		log.Printf("internal error (%s): %T", op, err)
		response.WriteJSON(w, response.ErrInternal())
		return
	}
	response.WriteJSON(w, response.ErrDefault(msg))
}

func (h *Handler) forwardCreate(w http.ResponseWriter, r *http.Request) {
	var req map[string]interface{}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	userID, roleID, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}
	tunnelID := asInt64(req["tunnelId"], 0)
	if tunnelID <= 0 {
		response.WriteJSON(w, response.ErrDefault("隧道ID不能为空"))
		return
	}
	if err := h.checkUserForwardQuotaForCreate(userID, roleID, tunnelID); err != nil {
		writeForwardError(w, "forward.create.quota", err)
		return
	}
	tunnel, err := h.getTunnelRecord(tunnelID)
	if err != nil {
		writeForwardError(w, "forward.create.tunnel", err)
		return
	}
	if tunnel.Status != 1 {
		response.WriteJSON(w, response.ErrDefault("隧道已禁用，无法创建转发"))
		return
	}
	name := asString(req["name"])
	remoteAddr := asString(req["remoteAddr"])
	if name == "" || remoteAddr == "" {
		response.WriteJSON(w, response.ErrDefault("转发名称和目标地址不能为空"))
		return
	}
	if err := validateForwardName(name); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if err := validateForwardRemoteAddrBounds(remoteAddr); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if _, err := h.prepareForwardForRuntime(&forwardRecord{UserID: userID, RemoteAddr: remoteAddr}); err != nil {
		writeForwardError(w, "forward.create.target", err)
		return
	}
	entryNodes, err := h.tunnelEntryNodeIDs(tunnelID)
	if err != nil {
		writeForwardError(w, "forward.create.entries", err)
		return
	}
	inIp := strings.TrimSpace(asString(req["inIp"]))
	if err := validateListenIP(inIp); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if roleID != 0 {
		if err := h.validateUserListenIP(tunnelID, inIp, nil); err != nil {
			writeForwardError(w, "forward.create.address", err)
			return
		}
	}
	if inIp != "" && len(entryNodes) > 1 {
		response.WriteJSON(w, response.ErrDefault("多入口隧道的转发不支持自定义监听IP"))
		return
	}
	requestedPort, err := parseForwardPort(req["inPort"])
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	proxyProtocol, err := parseProxyProtocolVersion(req["proxyProtocol"], 0)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	proxyProtocolReceive, err := parseProxyProtocolVersion(req["proxyProtocolReceive"], 0)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	proxyProtocolSend, err := parseProxyProtocolVersion(req["proxyProtocolSend"], proxyProtocol)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	strategy, err := normalizeForwardStrategy(asString(req["strategy"]), "round")
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}

	var (
		forwardID  int64
		validation error
		createErr  error
	)
	func() {
		h.forwardPortMu.Lock()
		defer h.forwardPortMu.Unlock()

		if current, e := h.getTunnelRecord(tunnelID); e != nil {
			validation = e
			return
		} else if current.Status != 1 {
			validation = newForwardActionDeniedError("隧道不存在或已禁用")
			return
		}
		if err := h.checkUserForwardQuotaForCreate(userID, roleID, tunnelID); err != nil {
			validation = err
			return
		}

		port := requestedPort
		if port <= 0 {
			port = h.pickTunnelPort(tunnelID)
		}
		if port <= 0 {
			validation = newForwardActionDeniedError("入口服务器没有共同的可用端口")
			return
		}
		if err := h.validateForwardPortOnEntryNodes(entryNodes, port, 0); err != nil {
			validation = err
			return
		}
		now := time.Now().UnixMilli()
		inx := h.repo.NextIndex("forward")
		userName := h.repo.GetUsernameByID(userID)
		if userName == "" {
			userName = "user"
		}
		// Publish the in-flight flag before the new row becomes visible.
		createErr = h.repo.Transaction(func(tx *repo.Repository) error {
			id, err := tx.CreateForwardTx(userID, userName, name, tunnelID, remoteAddr, strategy, now, inx, entryNodes, port, inIp, proxyProtocol, proxyProtocolReceive, proxyProtocolSend)
			if err != nil {
				return err
			}
			forwardID = id
			if !h.beginForwardSave(id) {
				forwardID = 0
				return errForwardSaveBusy
			}
			return nil
		})
	}()
	if validation != nil {
		writeForwardError(w, "forward.create.validate", validation)
		return
	}
	if forwardID > 0 {
		defer h.finishForwardSave(forwardID)
	}
	if createErr != nil {
		writeForwardError(w, "forward.create.save", createErr)
		return
	}
	createdForward, err := h.getForwardRecord(forwardID)
	if err != nil {
		writeForwardError(w, "forward.create.read", err)
		return
	}
	syncWarnings, err := h.syncForwardServicesWithWarnings(createdForward)
	if err != nil {
		_ = h.deleteForwardByID(forwardID)
		for _, nodeID := range uniqueInt64s(entryNodes) {
			h.cleanupNodeForwards(nodeID)
		}
		writeForwardError(w, "forward.create.deploy", err)
		return
	}
	if len(syncWarnings) > 0 {
		response.WriteJSON(w, response.OK(map[string]interface{}{"warnings": syncWarnings}))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) forwardDelete(w http.ResponseWriter, r *http.Request) {
	id := idFromBody(r, w)
	if id <= 0 {
		return
	}
	forward, _, _, err := h.resolveForwardAccess(r, id)
	if err != nil {
		if errors.Is(err, errForwardNotFound) {
			response.WriteJSON(w, response.ErrDefault("转发不存在"))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if err := h.deleteForwardWithControl(forward); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) forwardForceDelete(w http.ResponseWriter, r *http.Request) {
	id := idFromBody(r, w)
	if id <= 0 {
		return
	}
	if _, _, _, err := h.resolveForwardAccess(r, id); err != nil {
		if errors.Is(err, errForwardNotFound) {
			response.WriteJSON(w, response.ErrDefault("转发不存在"))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}

	// Force delete: remove DB record without touching node services.
	// This is used when nodes are offline or service deletion fails.
	oldPorts, _ := h.listForwardPorts(id)
	if err := h.deleteForwardByID(id); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	// realm renders from the database: settle any final counters and clear
	// pending cleanup rows now, or when the node reconnects.
	for _, nodeID := range forwardPortNodeIDs(oldPorts) {
		h.cleanupNodeForwards(nodeID)
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) forwardPause(w http.ResponseWriter, r *http.Request) {
	id := idFromBody(r, w)
	if id <= 0 {
		return
	}
	actorUserID, actorRole, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}
	h.quotaControlMu.Lock()
	defer h.quotaControlMu.Unlock()
	forward, err := h.ensureForwardAccessByActor(actorUserID, actorRole, id)
	if err != nil {
		if errors.Is(err, errForwardNotFound) {
			response.WriteJSON(w, response.ErrDefault("转发不存在"))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if err := h.applyManualForwardStatusChange(forward, 0, time.Now().UnixMilli()); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) forwardResetFlow(w http.ResponseWriter, r *http.Request) {
	id := idFromBody(r, w)
	if id <= 0 {
		return
	}
	if _, _, _, err := h.resolveForwardAccess(r, id); err != nil {
		if errors.Is(err, errForwardNotFound) {
			response.WriteJSON(w, response.ErrDefault("转发不存在"))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if err := h.repo.ResetForwardFlow(id, time.Now().UnixMilli()); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) forwardResume(w http.ResponseWriter, r *http.Request) {
	id := idFromBody(r, w)
	if id <= 0 {
		return
	}
	actorUserID, actorRole, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}
	h.quotaControlMu.Lock()
	defer h.quotaControlMu.Unlock()
	forward, err := h.ensureForwardAccessByActor(actorUserID, actorRole, id)
	if err != nil {
		if errors.Is(err, errForwardNotFound) {
			response.WriteJSON(w, response.ErrDefault("转发不存在"))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	tunnel, err := h.getTunnelRecord(forward.TunnelID)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault("隧道不存在"))
		return
	}
	if tunnel.Status != 1 {
		response.WriteJSON(w, response.ErrDefault("隧道已禁用，无法恢复转发"))
		return
	}
	if err := h.checkUserForwardQuotaForResume(forward.UserID, actorRole, forward.TunnelID); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	now := time.Now().UnixMilli()
	if err := h.applyManualForwardStatusChange(forward, 1, now); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) forwardDiagnose(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	id := asInt64FromBodyKey(r, w, "forwardId")
	if id <= 0 {
		return
	}
	prepared, err := h.prepareForwardDiagnosisRequest(r, id)
	if err != nil {
		writeDiagnosisError(w, "forward.diagnose", err)
		return
	}
	defer prepared.release()

	ctx, cancel := context.WithTimeout(r.Context(), diagnosisRequestTimeout)
	defer cancel()
	results := h.runDiagnosisWorkItems(ctx, prepared.workItems, nil)
	response.WriteJSON(w, response.OK(map[string]interface{}{
		"forwardName": prepared.forwardName,
		"timestamp":   time.Now().UnixMilli(),
		"results":     results,
	}))
}

func (h *Handler) forwardUpdateOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Forwards []repo.ForwardOrderUpdate `json:"forwards"`
		Move     []repo.ForwardMoveItem    `json:"move"`
	}
	if err := decodeJSON(r.Body, &req); err != nil || (req.Move != nil && req.Forwards != nil) {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if len(req.Forwards) > maxOrderItems {
		response.WriteJSON(w, response.ErrDefault(fmt.Sprintf("单次排序最多支持 %d 项", maxOrderItems)))
		return
	}
	userID, role, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}
	now := time.Now().UnixMilli()
	if req.Move != nil {
		err = h.repo.MoveForwardsForActor(req.Move, userID, role, now)
	} else {
		err = h.repo.UpdateForwardOrdersForActor(req.Forwards, userID, role, now)
	}
	switch {
	case err == nil:
		response.WriteJSON(w, response.OKEmpty())
	case errors.Is(err, repo.ErrForwardOrderForbidden):
		response.WriteJSON(w, response.Err(403, err.Error()))
	case errors.Is(err, repo.ErrForwardOrderConflict):
		response.WriteJSON(w, response.Err(409, err.Error()))
	case errors.Is(err, repo.ErrForwardMoveInvalid):
		response.WriteJSON(w, response.ErrDefault(err.Error()))
	default:
		writeInternalError(w, "forward.update-order", err)
	}
}

func (h *Handler) deleteForwardByID(id int64) error {
	return h.repo.DeleteForwardCascade(id)
}

func (h *Handler) deleteForwardByIDSettled(id int64, settledNodeIDs []int64) error {
	return h.repo.DeleteForwardCascadeSettled(id, settledNodeIDs)
}

func nodeLabelWithRepo(r *repo.Repository, nodeID int64) string {
	if r != nil {
		if node, err := r.GetNodeByID(nodeID); err == nil && node != nil && node.Name != "" {
			return "服务器 " + node.Name
		}
	}
	return fmt.Sprintf("服务器 %d", nodeID)
}

func (h *Handler) reserveForwardPorts(forwardID int64, ports []forwardPortRecord) uint64 {
	if h == nil || len(ports) == 0 {
		return 0
	}
	keys := make([]forwardPortKey, 0, len(ports))
	seen := make(map[forwardPortKey]struct{}, len(ports))
	for _, fp := range ports {
		if fp.NodeID <= 0 || fp.Port <= 0 {
			continue
		}
		k := forwardPortKey{nodeID: fp.NodeID, port: fp.Port}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return 0
	}
	h.reservedPortsMu.Lock()
	defer h.reservedPortsMu.Unlock()
	if h.reservedPorts == nil {
		h.reservedPorts = make(map[uint64]forwardPortReservation)
	}
	h.reservedPortSeq++
	token := h.reservedPortSeq
	h.reservedPorts[token] = forwardPortReservation{
		forwardID: forwardID,
		ports:     keys,
	}
	return token
}

func (h *Handler) releaseForwardPorts(token uint64) {
	if h == nil || token == 0 {
		return
	}
	h.reservedPortsMu.Lock()
	defer h.reservedPortsMu.Unlock()
	delete(h.reservedPorts, token)
}

func (h *Handler) releaseForwardPortsList(tokens []uint64) {
	if h == nil || len(tokens) == 0 {
		return
	}
	h.reservedPortsMu.Lock()
	defer h.reservedPortsMu.Unlock()
	for _, tok := range tokens {
		if tok != 0 {
			delete(h.reservedPorts, tok)
		}
	}
}

func (h *Handler) isForwardPortReservedByOther(nodeID int64, port int, currentForwardID int64) bool {
	if h == nil || nodeID <= 0 || port <= 0 {
		return false
	}
	h.reservedPortsMu.Lock()
	defer h.reservedPortsMu.Unlock()
	for _, res := range h.reservedPorts {
		if currentForwardID > 0 && res.forwardID == currentForwardID {
			continue
		}
		for _, k := range res.ports {
			if k.nodeID == nodeID && k.port == port {
				return true
			}
		}
	}
	return false
}

func (h *Handler) markReservedPortsOnNode(nodeID int64, used map[int]bool) {
	if h == nil || nodeID <= 0 || used == nil {
		return
	}
	h.reservedPortsMu.Lock()
	defer h.reservedPortsMu.Unlock()
	for _, res := range h.reservedPorts {
		for _, k := range res.ports {
			if k.nodeID == nodeID {
				used[k.port] = true
			}
		}
	}
}

func (h *Handler) hasReservedPortsOnNode(nodeID int64) bool {
	if h == nil || nodeID <= 0 {
		return false
	}
	h.reservedPortsMu.Lock()
	defer h.reservedPortsMu.Unlock()
	for _, res := range h.reservedPorts {
		for _, k := range res.ports {
			if k.nodeID == nodeID {
				return true
			}
		}
	}
	return false
}

func validateLocalNodePort(node *nodeRecord, port int) error {
	if port < 1 || port > 65535 {
		return newForwardActionDeniedError("端口必须在 1-65535 范围内")
	}
	if node == nil {
		return nil
	}
	portRange := strings.TrimSpace(node.PortRange)
	if portRange == "" {
		return nil
	}
	if !portrange.Parse(portRange).Contains(port) {
		return newForwardActionDeniedErrorf("端口 %d 超出服务器 %s 允许范围 %s", port, node.Name, portRange)
	}
	return nil
}

func (h *Handler) validateForwardPortOnEntryNodes(entryNodes []int64, port int, currentForwardID int64) error {
	if len(entryNodes) == 0 {
		return newForwardActionDeniedError("目标隧道缺少入口服务器")
	}
	for _, nodeID := range entryNodes {
		node, nodeErr := h.getNodeRecord(nodeID)
		if nodeErr != nil {
			return nodeErr
		}
		if err := validateLocalNodePort(node, port); err != nil {
			return err
		}
		if err := h.validateForwardPortAvailability(node, port, currentForwardID); err != nil {
			return err
		}
	}
	return nil
}

func (h *Handler) validateForwardPortAvailability(node *nodeRecord, port int, currentForwardID int64) error {
	if h == nil {
		return nil
	}
	return h.checkForwardPortAvailabilityWithRepo(h.repo, node, port, currentForwardID)
}

func (h *Handler) checkForwardPortAvailabilityWithRepo(r *repo.Repository, node *nodeRecord, port int, currentForwardID int64) error {
	if err := checkForwardPortAvailability(r, node, port, currentForwardID); err != nil {
		return err
	}
	if h != nil && node != nil && port > 0 && h.isForwardPortReservedByOther(node.ID, port, currentForwardID) {
		return newForwardActionDeniedErrorf("服务器 %s 端口 %d 已被其他转发占用", node.Name, port)
	}
	return nil
}

func checkForwardPortAvailability(r *repo.Repository, node *nodeRecord, port int, currentForwardID int64) error {
	if r == nil || node == nil || port <= 0 {
		return nil
	}
	occupied, err := r.HasOtherForwardOnNodePort(node.ID, port, currentForwardID)
	if err != nil {
		return err
	}
	if occupied {
		return newForwardActionDeniedErrorf("服务器 %s 端口 %d 已被其他转发占用", node.Name, port)
	}
	return nil
}

// validateUserListenIP lets a normal user pick only a listen IP the tunnel's
// entry server has (what the forward form offers), so a forward cannot be
// set to an address no server can bind. The forward's current listen IP,
// which an admin may have set, is kept as is.
func (h *Handler) validateUserListenIP(tunnelID int64, inIp string, current []forwardPortRecord) error {
	inIp = strings.TrimSpace(inIp)
	if err := validateListenIP(inIp); err != nil {
		return err
	}
	if inIp == "" {
		return nil
	}
	for _, fp := range current {
		if strings.TrimSpace(fp.InIP) == inIp {
			return nil
		}
	}
	opts, err := h.repo.TunnelListenOptions([]int64{tunnelID})
	if err != nil {
		return err
	}
	for _, ip := range opts[tunnelID].IPs {
		if ip == inIp {
			return nil
		}
	}
	return newForwardActionDeniedErrorf("监听 IP %s 不是该隧道入口服务器的地址", inIp)
}
