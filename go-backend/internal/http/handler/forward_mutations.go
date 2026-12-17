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
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	tunnel, err := h.getTunnelRecord(tunnelID)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault("隧道不存在"))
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
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	entryNodes, err := h.tunnelEntryNodeIDs(tunnelID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	inIp := strings.TrimSpace(asString(req["inIp"]))
	if err := validateListenIP(inIp); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if roleID != 0 {
		if err := h.validateUserListenIP(tunnelID, inIp, nil); err != nil {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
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

		if current, e := h.getTunnelRecord(tunnelID); e != nil || current.Status != 1 {
			validation = errors.New("隧道不存在或已禁用")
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
			validation = errors.New("入口服务器没有共同的可用端口")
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
		response.WriteJSON(w, response.ErrDefault(validation.Error()))
		return
	}
	if forwardID > 0 {
		defer h.finishForwardSave(forwardID)
	}
	if createErr != nil {
		if errors.Is(createErr, repo.ErrForwardPortConflict) {
			response.WriteJSON(w, response.ErrDefault(createErr.Error()))
			return
		}
		response.WriteJSON(w, response.Err(-2, createErr.Error()))
		return
	}
	createdForward, err := h.getForwardRecord(forwardID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	syncWarnings, err := h.syncForwardServicesWithWarnings(createdForward)
	if err != nil {
		_ = h.deleteForwardByID(forwardID)
		_ = h.syncRealmNodesBestEffort(entryNodes, realmRenderOptions{})
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if len(syncWarnings) > 0 {
		response.WriteJSON(w, response.OK(map[string]interface{}{"warnings": syncWarnings}))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

var errForwardSaveBusy = errors.New("该转发正在保存，请稍后重试")

// Only an authorized editor may observe or claim the save marker. Re-read
// the rule after claiming it in case another save completed in between.
func (h *Handler) beginForwardEdit(actorID int64, role int, id int64) (*forwardRecord, error) {
	if _, err := h.ensureForwardAccessByActor(actorID, role, id); err != nil {
		return nil, err
	}
	if !h.beginForwardSave(id) {
		return nil, errForwardSaveBusy
	}
	f, err := h.ensureForwardAccessByActor(actorID, role, id)
	if err != nil {
		h.finishForwardSave(id)
		return nil, err
	}
	return f, nil
}

func (h *Handler) forwardUpdate(w http.ResponseWriter, r *http.Request) {
	var req map[string]interface{}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	id := asInt64(req["id"], 0)
	if id <= 0 {
		response.WriteJSON(w, response.ErrDefault("转发ID不能为空"))
		return
	}
	actorUserID, actorRole, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}
	forward, err := h.beginForwardEdit(actorUserID, actorRole, id)
	if err != nil {
		switch {
		case errors.Is(err, errForwardNotFound):
			response.WriteJSON(w, response.ErrDefault("转发不存在"))
		case errors.Is(err, errForwardSaveBusy):
			response.WriteJSON(w, response.ErrDefault(err.Error()))
		default:
			response.WriteJSON(w, response.Err(-2, err.Error()))
		}
		return
	}
	defer h.finishForwardSave(id)

	oldPorts, err := h.listForwardPorts(id)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}

	tunnelID := asInt64(req["tunnelId"], forward.TunnelID)
	if tunnelID <= 0 {
		response.WriteJSON(w, response.ErrDefault("隧道ID不能为空"))
		return
	}
	if tunnelID != forward.TunnelID {
		if actorRole != 0 {
			if err := h.checkUserForwardActionAllowed(actorUserID, actorRole, tunnelID, "迁移"); err != nil {
				response.WriteJSON(w, response.ErrDefault(err.Error()))
				return
			}
		}
		if err := h.checkForwardMigrationOwner(h.repo, forward, tunnelID, 0); err != nil {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
	} else if err := h.checkUserForwardActionAllowed(actorUserID, actorRole, tunnelID, "更新"); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	tunnel, err := h.getTunnelRecord(tunnelID)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault("隧道不存在"))
		return
	}
	if tunnel.Status != 1 {
		response.WriteJSON(w, response.ErrDefault("隧道已禁用，无法更新转发"))
		return
	}

	name := strings.TrimSpace(asString(req["name"]))
	if name == "" {
		name = forward.Name
	}
	if err := validateForwardName(name); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	remoteAddr := strings.TrimSpace(asString(req["remoteAddr"]))
	if remoteAddr == "" {
		remoteAddr = forward.RemoteAddr
	}
	if err := validateForwardRemoteAddrBounds(remoteAddr); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if _, err := h.prepareForwardForRuntime(&forwardRecord{UserID: forward.UserID, RemoteAddr: remoteAddr}); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	strategy, err := normalizeForwardStrategy(asString(req["strategy"]), forward.Strategy)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	hasInIP := false
	inIp := ""
	if rawInIP, ok := req["inIp"]; ok {
		hasInIP = true
		inIp = strings.TrimSpace(asString(rawInIP))
		if err := validateListenIP(inIp); err != nil {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
		if actorRole != 0 {
			var current []forwardPortRecord
			if tunnelID == forward.TunnelID {
				current = oldPorts
			}
			if err := h.validateUserListenIP(tunnelID, inIp, current); err != nil {
				response.WriteJSON(w, response.ErrDefault(err.Error()))
				return
			}
		}
	}
	fwdEntryNodes, err := h.tunnelEntryNodeIDs(tunnelID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if hasInIP && strings.TrimSpace(inIp) != "" && len(fwdEntryNodes) > 1 {
		response.WriteJSON(w, response.ErrDefault("多入口隧道的转发不支持自定义监听IP"))
		return
	}
	// When switching tunnels, entry nodes / service base may change. We must clean up old
	// listeners on nodes that will be removed, otherwise the old ports keep listening.
	tunnelChanged := tunnelID != forward.TunnelID
	oldNodeIDs := forwardPortNodeIDs(oldPorts)
	newNodeIDs := uniqueInt64s(fwdEntryNodes)
	var removedNodeIDs []int64
	var keptNodeIDs []int64
	if tunnelChanged {
		removedNodeIDs = diffInt64s(oldNodeIDs, newNodeIDs)
		keptNodeIDs = diffInt64s(oldNodeIDs, removedNodeIDs)
	}
	requestedPort, err := parseForwardPort(req["inPort"])
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	_, inPortProvided := req["inPort"]
	proxyProtocol, err := parseProxyProtocolVersion(req["proxyProtocol"], forward.ProxyProtocol)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	proxyProtocolReceive, err := parseProxyProtocolVersion(req["proxyProtocolReceive"], forward.ProxyProtocolReceive)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	proxyProtocolSend, err := parseProxyProtocolVersion(req["proxyProtocolSend"], forward.ProxyProtocolSend)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}

	var (
		validation   error
		updateErr    error
		slotReserved bool
		portResToken uint64
	)
	defer func() {
		if portResToken != 0 {
			h.releaseForwardPorts(portResToken)
		}
		if slotReserved {
			h.releaseTunnelSlot(forward.UserID, forward.TunnelID)
		}
	}()
	func() {
		h.forwardPortMu.Lock()
		defer h.forwardPortMu.Unlock()

		// A tunnel may have a different port on each entry. Only an explicit
		// port change or a migration requests one common port.
		preservePorts := !tunnelChanged && requestedPort <= 0 && len(oldPorts) > 0
		port := requestedPort
		if !preservePorts {
			if port <= 0 {
				if !inPortProvided {
					port = pickForwardPortFromRecords(oldPorts)
				}
				if port <= 0 {
					port = h.pickTunnelPort(tunnelID)
				}
			}
			if port <= 0 {
				validation = errors.New("入口服务器没有共同的可用端口")
				return
			}
			if err := h.validateForwardPortOnEntryNodes(fwdEntryNodes, port, id); err != nil {
				validation = err
				return
			}
		}
		var entries []forwardPortReplaceEntry
		switch {
		case preservePorts && hasInIP:
			for _, fp := range oldPorts {
				entries = append(entries, forwardPortReplaceEntry{NodeID: fp.NodeID, Port: fp.Port, InIP: inIp})
			}
		case !preservePorts && (hasInIP || tunnelChanged):
			entries = forwardPortEntries(fwdEntryNodes, port, inIp)
		case !preservePorts:
			entries = buildForwardPortEntriesWithPreservedInIP(fwdEntryNodes, oldPorts, port)
		}
		if entries != nil {
			portResToken = h.reserveForwardPorts(forward.ID, oldPorts)
		}
		updateErr = h.saveForwardChange(forward, tunnelID, entries, func(tx *repo.Repository) error {
			return tx.UpdateForward(id, name, tunnelID, remoteAddr, strategy, time.Now().UnixMilli(), proxyProtocol, proxyProtocolReceive, proxyProtocolSend)
		})
		if updateErr != nil {
			if portResToken != 0 {
				h.releaseForwardPorts(portResToken)
				portResToken = 0
			}
			return
		}
		if tunnelChanged {
			h.reserveTunnelSlot(forward.UserID, forward.TunnelID)
			slotReserved = true
		}
	}()
	if validation != nil {
		response.WriteJSON(w, response.ErrDefault(validation.Error()))
		return
	}
	if updateErr != nil {
		if errors.Is(updateErr, repo.ErrForwardPortConflict) {
			response.WriteJSON(w, response.ErrDefault(updateErr.Error()))
			return
		}
		response.WriteJSON(w, response.Err(-2, updateErr.Error()))
		return
	}
	warnings, err := h.deployForwardChange(forward, oldPorts, keptNodeIDs, removedNodeIDs)
	if err != nil {
		if rbErr := h.rollbackForwardMutationWithRelease(forward, oldPorts, &slotReserved, &portResToken); rbErr != nil {
			response.WriteJSON(w, response.ErrDefault(fmt.Sprintf("%v（回滚失败：%v）", err, rbErr)))
			return
		}
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if len(warnings) > 0 {
		response.WriteJSON(w, response.OK(map[string]interface{}{"warnings": warnings}))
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
	// realm renders from the database: the forward drops out on the
	// next apply, now or when the node reconnects.
	_ = h.syncRealmNodesBestEffort(forwardPortNodeIDs(oldPorts), realmRenderOptions{})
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
	id := asInt64FromBodyKey(r, w, "forwardId")
	if id <= 0 {
		return
	}
	forward, actorUserID, actorRole, err := h.resolveForwardAccess(r, id)
	if err != nil {
		if errors.Is(err, errForwardNotFound) {
			response.WriteJSON(w, response.ErrDefault("转发不存在"))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if actorRole != 0 {
		tunnel, tErr := h.getTunnelRecord(forward.TunnelID)
		if tErr != nil {
			response.WriteJSON(w, response.ErrDefault("隧道不存在"))
			return
		}
		if tunnel.Status != 1 {
			response.WriteJSON(w, response.ErrDefault("隧道已禁用，无法诊断转发"))
			return
		}
		if qErr := h.checkUserForwardActionAllowed(actorUserID, actorRole, forward.TunnelID, "诊断"); qErr != nil {
			response.WriteJSON(w, response.ErrDefault(qErr.Error()))
			return
		}
	}
	if !h.acquireDiagnosisSlot(actorUserID, actorRole) {
		response.WriteJSON(w, response.Err(429, "诊断任务过多，请等待当前诊断完成"))
		return
	}
	defer h.releaseDiagnosisSlot(actorUserID)

	ctx, cancel := context.WithTimeout(r.Context(), diagnosisRequestTimeout)
	defer cancel()
	payload, err := h.diagnoseForwardRuntime(ctx, forward)
	if err != nil {
		if strings.Contains(err.Error(), "不存在") || strings.Contains(err.Error(), "不能为空") || strings.Contains(err.Error(), "错误") {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OK(payload))
}

func (h *Handler) forwardUpdateOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Forwards []repo.ForwardOrderUpdate `json:"forwards"`
	}
	if err := decodeJSON(r.Body, &req); err != nil {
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
	if err := h.repo.UpdateForwardOrdersForActor(req.Forwards, userID, role, time.Now().UnixMilli()); err != nil {
		code := -2
		if errors.Is(err, repo.ErrForwardOrderForbidden) {
			code = 403
		}
		response.WriteJSON(w, response.Err(code, err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) forwardBatchDelete(w http.ResponseWriter, r *http.Request) {
	ids := idsFromBody(r, w)
	if ids == nil {
		return
	}
	actorUserID, actorRole, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}
	s := 0
	f := 0
	failures := make([]batchFailureDetail, 0)
	for _, id := range ids {
		forward, accessErr := h.ensureForwardAccessByActor(actorUserID, actorRole, id)
		if accessErr != nil {
			f++
			failures = appendBatchFailure(failures, id, "", accessErr)
			continue
		}
		if err := h.deleteForwardWithControl(forward); err != nil {
			f++
			failures = appendBatchFailure(failures, id, forward.Name, err)
			continue
		}
		s++
	}
	response.WriteJSON(w, response.OK(batchOperationResult{SuccessCount: s, FailCount: f, Failures: failures}))
}

func (h *Handler) forwardBatchPause(w http.ResponseWriter, r *http.Request) {
	ids := idsFromBody(r, w)
	if ids == nil {
		return
	}
	actorUserID, actorRole, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}
	s := 0
	f := 0
	failures := make([]batchFailureDetail, 0)
	for _, id := range ids {
		func() {
			h.quotaControlMu.Lock()
			defer h.quotaControlMu.Unlock()
			forward, accessErr := h.ensureForwardAccessByActor(actorUserID, actorRole, id)
			if accessErr != nil {
				f++
				failures = appendBatchFailure(failures, id, "", accessErr)
				return
			}
			if err := h.applyManualForwardStatusChange(forward, 0, time.Now().UnixMilli()); err != nil {
				f++
				failures = appendBatchFailure(failures, id, forward.Name, err)
				return
			}
			s++
		}()
	}
	response.WriteJSON(w, response.OK(batchOperationResult{SuccessCount: s, FailCount: f, Failures: failures}))
}

func (h *Handler) forwardBatchResume(w http.ResponseWriter, r *http.Request) {
	ids := idsFromBody(r, w)
	if ids == nil {
		return
	}
	actorUserID, actorRole, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}
	s := 0
	f := 0
	now := time.Now().UnixMilli()
	failures := make([]batchFailureDetail, 0)
	for _, id := range ids {
		func() {
			h.quotaControlMu.Lock()
			defer h.quotaControlMu.Unlock()
			forward, accessErr := h.ensureForwardAccessByActor(actorUserID, actorRole, id)
			if accessErr != nil {
				f++
				failures = appendBatchFailure(failures, id, "", accessErr)
				return
			}
			tunnel, tunnelErr := h.getTunnelRecord(forward.TunnelID)
			if tunnelErr != nil {
				f++
				failures = appendBatchFailure(failures, id, forward.Name, errors.New("隧道不存在"))
				return
			}
			if tunnel.Status != 1 {
				f++
				failures = appendBatchFailure(failures, id, forward.Name, errors.New("隧道已禁用，无法恢复转发"))
				return
			}
			if quotaErr := h.checkUserForwardQuotaForResume(forward.UserID, actorRole, forward.TunnelID); quotaErr != nil {
				f++
				failures = appendBatchFailure(failures, id, forward.Name, quotaErr)
				return
			}
			if err := h.applyManualForwardStatusChange(forward, 1, now); err != nil {
				f++
				failures = appendBatchFailure(failures, id, forward.Name, err)
				return
			}
			s++
		}()
	}
	response.WriteJSON(w, response.OK(batchOperationResult{SuccessCount: s, FailCount: f, Failures: failures}))
}

func (h *Handler) forwardBatchRedeploy(w http.ResponseWriter, r *http.Request) {
	ids := idsFromBody(r, w)
	if ids == nil {
		return
	}
	actorUserID, actorRole, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}
	var result batchOperationResult
	for _, id := range ids {
		forward, accessErr := h.ensureForwardAccessByActor(actorUserID, actorRole, id)
		if accessErr != nil {
			result.recordDeployment(id, "", nil, accessErr)
			continue
		}
		warnings, err := h.syncForwardServicesWithWarnings(forward)
		result.recordDeployment(id, forward.Name, warnings, err)
	}
	response.WriteJSON(w, response.OK(result))
}

func (h *Handler) forwardBatchChangeTunnel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ForwardIDs     []int64 `json:"forwardIds"`
		TargetTunnelID int64   `json:"targetTunnelId"`
	}
	if err := decodeJSON(r.Body, &req); err != nil || req.TargetTunnelID <= 0 {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	forwardIDs, err := dedupeBoundedIDs(req.ForwardIDs, maxBatchIDs)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if len(forwardIDs) == 0 {
		response.WriteJSON(w, response.ErrDefault("请选择需要迁移的转发"))
		return
	}
	actorUserID, actorRole, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}
	if err := h.checkUserForwardActionAllowed(actorUserID, actorRole, req.TargetTunnelID, "迁移"); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	targetTunnel, err := h.getTunnelRecord(req.TargetTunnelID)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault("目标隧道不存在"))
		return
	}
	if targetTunnel.Status != 1 {
		response.WriteJSON(w, response.ErrDefault("目标隧道已禁用"))
		return
	}
	var result batchOperationResult
	for _, id := range forwardIDs {
		warnings, err := h.migrateForward(id, actorUserID, actorRole, req.TargetTunnelID)
		var name string
		if err != nil {
			if f, e := h.ensureForwardAccessByActor(actorUserID, actorRole, id); e == nil {
				name = f.Name
			}
		}
		result.recordDeployment(id, name, warnings, err)
	}
	response.WriteJSON(w, response.OK(result))
}

func (h *Handler) deleteForwardByID(id int64) error {
	return h.repo.DeleteForwardCascade(id)
}

type forwardPortReplaceEntry = struct {
	NodeID int64
	Port   int
	InIP   string
}

func buildForwardPortEntriesWithPreservedInIP(entryNodeIDs []int64, oldPorts []forwardPortRecord, port int) []forwardPortReplaceEntry {
	preservedByNode := make(map[int64]string)
	for _, fp := range oldPorts {
		current, exists := preservedByNode[fp.NodeID]
		if !exists {
			preservedByNode[fp.NodeID] = fp.InIP
			continue
		}
		if strings.TrimSpace(current) == "" && strings.TrimSpace(fp.InIP) != "" {
			preservedByNode[fp.NodeID] = fp.InIP
		}
	}

	entries := make([]forwardPortReplaceEntry, 0, len(entryNodeIDs))
	for _, nid := range entryNodeIDs {
		entries = append(entries, forwardPortReplaceEntry{
			NodeID: nid,
			Port:   port,
			InIP:   preservedByNode[nid],
		})
	}

	return entries
}

func forwardPortEntries(nodeIDs []int64, port int, inIP string) []forwardPortReplaceEntry {
	entries := make([]forwardPortReplaceEntry, len(nodeIDs))
	for i, id := range nodeIDs {
		entries[i] = forwardPortReplaceEntry{NodeID: id, Port: port, InIP: inIP}
	}
	return entries
}

// The caller holds forwardPortMu. A migration must never publish the new
// tunnel without a durable record of the old runtime and its ports.
func (h *Handler) saveForwardChange(old *forwardRecord, target int64, entries []forwardPortReplaceEntry, update func(*repo.Repository) error) error {
	if old.TunnelID != target {
		h.forwardCleanupMu.Lock()
		defer h.forwardCleanupMu.Unlock()
	}
	return h.repo.Transaction(func(tx *repo.Repository) error {
		if old.TunnelID != target {
			current, err := tx.GetForwardRecord(old.ID)
			if err != nil {
				return err
			}
			if current == nil || current.TunnelID != old.TunnelID || current.UserID != old.UserID {
				return errors.New("转发已变更，请刷新后重试")
			}
			if err := h.checkForwardMigrationOwner(tx, old, target, 0); err != nil {
				return err
			}
			if err := tx.QueueForwardMigration(old); err != nil {
				return err
			}
		}
		if update != nil {
			if err := update(tx); err != nil {
				return err
			}
		} else if err := tx.UpdateForwardTunnel(old.ID, target, time.Now().UnixMilli()); err != nil {
			return err
		}
		if entries != nil {
			return tx.ReplaceForwardPorts(old.ID, entries)
		}
		return nil
	})
}

func (h *Handler) migrateForward(id, actorID int64, role int, target int64) ([]string, error) {
	f, err := h.beginForwardEdit(actorID, role, id)
	if err != nil {
		return nil, err
	}
	defer h.finishForwardSave(id)
	if f.TunnelID == target {
		return nil, errors.New("规则已在目标隧道中")
	}
	nodes, err := h.tunnelEntryNodeIDs(target)
	if err != nil {
		return nil, err
	}
	ports, err := h.listForwardPorts(id)
	if err != nil {
		return nil, err
	}
	if len(ports) == 0 {
		return nil, errors.New("转发入口端口不存在")
	}
	var portResToken uint64
	err = func() error {
		h.forwardPortMu.Lock()
		defer h.forwardPortMu.Unlock()
		port := pickForwardPortFromRecords(ports)
		if port <= 0 {
			port = h.pickTunnelPort(target)
		}
		if port <= 0 {
			return errors.New("入口服务器没有共同的可用端口")
		}
		if err := h.validateForwardPortOnEntryNodes(nodes, port, id); err != nil {
			return err
		}
		portResToken = h.reserveForwardPorts(f.ID, ports)
		if err := h.saveForwardChange(f, target, forwardPortEntries(nodes, port, ""), nil); err != nil {
			if portResToken != 0 {
				h.releaseForwardPorts(portResToken)
				portResToken = 0
			}
			return err
		}
		h.reserveTunnelSlot(f.UserID, f.TunnelID)
		return nil
	}()
	if err != nil {
		return nil, err
	}
	reserved := true
	defer func() {
		if portResToken != 0 {
			h.releaseForwardPorts(portResToken)
		}
		if reserved {
			h.releaseTunnelSlot(f.UserID, f.TunnelID)
		}
	}()
	oldNodes := forwardPortNodeIDs(ports)
	removed := diffInt64s(oldNodes, nodes)
	warnings, err := h.deployForwardChange(f, ports, diffInt64s(oldNodes, removed), removed)
	if err != nil {
		if rbErr := h.rollbackForwardMutationWithRelease(f, ports, &reserved, &portResToken); rbErr != nil {
			return nil, fmt.Errorf("%w（回滚失败：%v）", err, rbErr)
		}
	}
	return warnings, err
}

func (h *Handler) deployForwardChange(old *forwardRecord, oldPorts []forwardPortRecord, kept, removed []int64) ([]string, error) {
	updated, err := h.getForwardRecord(old.ID)
	if err != nil {
		return nil, err
	}
	// Snapshot any pending cleanup IDs on kept nodes before syncing realm so
	// we can acknowledge them once the full node render succeeds without
	// clearing rows queued concurrently during the RPC.
	keptLastID := make(map[int64]int64, len(kept))
	for _, id := range kept {
		if rows, err := h.repo.PendingForwardCleanups(id); err == nil && len(rows) > 0 {
			keptLastID[id] = rows[len(rows)-1].ID
		}
	}
	syncWarnings, err := h.syncForwardServicesWithWarnings(updated)
	if err != nil {
		return nil, err
	}
	warnings := append([]string(nil), syncWarnings...)
	if len(syncWarnings) == 0 {
		for id, lastID := range keptLastID {
			_ = h.repo.FinishForwardCleanups(id, lastID)
		}
	}
	for _, id := range removed {
		if err := h.flushForwardCleanups(id); err != nil {
			warnings = append(warnings, fmt.Sprintf("服务器 %s 旧监听等待清理，稍后重试。%v", h.nodeLabel(id), err))
		}
	}
	return warnings, nil
}

func (h *Handler) rollbackForwardMutation(oldForward *forwardRecord, oldPorts []forwardPortRecord) error {
	return h.rollbackForwardMutationWithRelease(oldForward, oldPorts, nil, nil)
}

func (h *Handler) rollbackForwardMutationWithRelease(oldForward *forwardRecord, oldPorts []forwardPortRecord, slotReserved *bool, portResToken *uint64) error {
	if h == nil || oldForward == nil || h.repo == nil {
		if h != nil {
			if portResToken != nil && *portResToken != 0 {
				h.releaseForwardPorts(*portResToken)
				*portResToken = 0
			}
			if oldForward != nil {
				if slotReserved != nil && *slotReserved {
					h.releaseTunnelSlot(oldForward.UserID, oldForward.TunnelID)
					*slotReserved = false
				}
			}
		}
		return nil
	}

	var cleanupNodes []int64
	var portsErr error
	func() {
		h.forwardPortMu.Lock()
		defer h.forwardPortMu.Unlock()
		defer func() {
			if portResToken != nil && *portResToken != 0 {
				h.releaseForwardPorts(*portResToken)
				*portResToken = 0
			}
			if slotReserved != nil && *slotReserved {
				h.releaseTunnelSlot(oldForward.UserID, oldForward.TunnelID)
				*slotReserved = false
			}
		}()
		h.forwardCleanupMu.Lock()
		defer h.forwardCleanupMu.Unlock()
		portsErr = h.repo.Transaction(func(tx *repo.Repository) error {
			current, err := tx.GetForwardRecord(oldForward.ID)
			if err != nil {
				return err
			}
			if current == nil {
				return errForwardNotFound
			}
			for _, fp := range oldPorts {
				if fp.NodeID <= 0 || fp.Port <= 0 {
					continue
				}
				occupied, err := tx.HasOtherForwardOnNodePort(fp.NodeID, fp.Port, oldForward.ID)
				if err != nil {
					return err
				}
				if occupied || h.isForwardPortReservedByOther(fp.NodeID, fp.Port, oldForward.ID) {
					return fmt.Errorf("%w: %s 端口 %d 已被其他转发占用", repo.ErrForwardPortConflict, nodeLabelWithRepo(tx, fp.NodeID), fp.Port)
				}
			}
			if current.TunnelID != oldForward.TunnelID {
				if err := tx.QueueForwardMigration(current); err != nil {
					return err
				}
				ports, err := tx.ListForwardPorts(oldForward.ID)
				if err != nil {
					return err
				}
				cleanupNodes = forwardPortNodeIDs(ports)
			}
			userName := oldForward.UserName
			if strings.TrimSpace(current.UserName) != "" {
				userName = current.UserName
			}
			if err := tx.RollbackForwardFields(
				oldForward.ID, oldForward.UserID, userName, oldForward.Name,
				oldForward.TunnelID, oldForward.RemoteAddr, oldForward.Strategy, current.Status,
				oldForward.ProxyProtocol, oldForward.ProxyProtocolReceive, oldForward.ProxyProtocolSend,
				time.Now().UnixMilli(),
			); err != nil {
				return err
			}
			entries := make([]forwardPortReplaceEntry, len(oldPorts))
			for i, fp := range oldPorts {
				entries[i] = forwardPortReplaceEntry{NodeID: fp.NodeID, Port: fp.Port, InIP: fp.InIP}
			}
			return tx.ReplaceForwardPorts(oldForward.ID, entries)
		})
	}()

	if portsErr != nil {
		log.Printf("rollback forward %d: %v", oldForward.ID, portsErr)
		return portsErr
	}
	for _, id := range cleanupNodes {
		h.cleanupNodeForwards(id)
	}
	if restored, err := h.getForwardRecord(oldForward.ID); err == nil {
		ports, pErr := h.listForwardPorts(restored.ID)
		if pErr == nil {
			if err := h.syncRealmNodesBestEffort(forwardPortNodeIDs(ports), realmRenderOptions{}); err != nil {
				log.Printf("restore forward %d: %v", restored.ID, err)
			}
		}
	}
	return nil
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
		return fmt.Errorf("端口必须在 1-65535 范围内")
	}
	if node == nil {
		return nil
	}
	portRange := strings.TrimSpace(node.PortRange)
	if portRange == "" {
		return nil
	}
	if !portrange.Parse(portRange).Contains(port) {
		return fmt.Errorf("端口 %d 超出服务器 %s 允许范围 %s", port, node.Name, portRange)
	}
	return nil
}

func (h *Handler) validateForwardPortOnEntryNodes(entryNodes []int64, port int, currentForwardID int64) error {
	if len(entryNodes) == 0 {
		return errors.New("目标隧道缺少入口服务器")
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
		return fmt.Errorf("服务器 %s 端口 %d 已被其他转发占用", node.Name, port)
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
		return fmt.Errorf("服务器 %s 端口 %d 已被其他转发占用", node.Name, port)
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
	return fmt.Errorf("监听 IP %s 不是该隧道入口服务器的地址", inIp)
}
