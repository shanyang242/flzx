package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go-backend/internal/http/response"
	"go-backend/internal/portrange"
	"go-backend/internal/store/repo"
)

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
	requestedPort := asInt(req["inPort"], 0)
	proxyProtocol := asInt(req["proxyProtocol"], 0)
	proxyProtocolReceive := asInt(req["proxyProtocolReceive"], 0)
	proxyProtocolSend := asInt(req["proxyProtocolSend"], proxyProtocol)
	strategy := defaultString(asString(req["strategy"]), "fifo")

	var (
		forwardID  int64
		validation error
		createErr  error
	)
	func() {
		h.forwardPortMu.Lock()
		defer h.forwardPortMu.Unlock()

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
		for _, nodeID := range entryNodes {
			node, nodeErr := h.getNodeRecord(nodeID)
			if nodeErr != nil {
				validation = nodeErr
				return
			}
			if err := validateLocalNodePort(node, port); err != nil {
				validation = err
				return
			}
			if err := h.validateForwardPortAvailability(node, port, 0); err != nil {
				validation = err
				return
			}
		}
		now := time.Now().UnixMilli()
		inx := h.repo.NextIndex("forward")
		userName := h.repo.GetUsernameByID(userID)
		if userName == "" {
			userName = "user"
		}
		forwardID, createErr = h.repo.CreateForwardTx(userID, userName, name, tunnelID, remoteAddr, strategy, now, inx, entryNodes, port, inIp, proxyProtocol, proxyProtocolReceive, proxyProtocolSend)
	}()
	if validation != nil {
		response.WriteJSON(w, response.ErrDefault(validation.Error()))
		return
	}
	if createErr != nil {
		response.WriteJSON(w, response.Err(-2, createErr.Error()))
		return
	}
	h.forwardUpdates.Store(forwardID, struct{}{})
	defer h.forwardUpdates.Delete(forwardID)
	createdForward, err := h.getForwardRecord(forwardID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	syncWarnings, err := h.syncForwardServicesWithWarnings(createdForward, "UpdateService", true)
	if err != nil {
		_ = h.deleteForwardByID(forwardID)
		if tunnelIsRealm(tunnel) && len(entryNodes) > 1 {
			_, _ = h.syncRealmNodes(entryNodes, nil)
		}
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if len(syncWarnings) > 0 {
		response.WriteJSON(w, response.OK(map[string]interface{}{"warnings": syncWarnings}))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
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
	forward, actorUserID, actorRole, err := h.resolveForwardAccess(r, id)
	if err != nil {
		if errors.Is(err, errForwardNotFound) {
			response.WriteJSON(w, response.ErrDefault("转发不存在"))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if _, busy := h.forwardUpdates.LoadOrStore(id, struct{}{}); busy {
		response.WriteJSON(w, response.ErrDefault("该转发正在保存，请稍后重试"))
		return
	}
	defer h.forwardUpdates.Delete(id)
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
		if err := h.checkUserTunnelQuotaForAction(actorUserID, actorRole, tunnelID, true, "迁移"); err != nil {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
	} else if err := h.ensureTunnelPermission(actorUserID, actorRole, tunnelID); err != nil {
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
	remoteAddr := strings.TrimSpace(asString(req["remoteAddr"]))
	if remoteAddr == "" {
		remoteAddr = forward.RemoteAddr
	}
	if _, err := h.prepareForwardForRuntime(&forwardRecord{UserID: forward.UserID, RemoteAddr: remoteAddr}); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	strategy := strings.TrimSpace(asString(req["strategy"]))
	if strategy == "" {
		strategy = forward.Strategy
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
	requestedPort := asInt(req["inPort"], 0)
	proxyProtocol := asInt(req["proxyProtocol"], forward.ProxyProtocol)
	proxyProtocolReceive := asInt(req["proxyProtocolReceive"], forward.ProxyProtocolReceive)
	proxyProtocolSend := asInt(req["proxyProtocolSend"], forward.ProxyProtocolSend)

	var (
		validation   error
		updateErr    error
		needRollback bool
		slotReserved bool
	)
	defer func() {
		if slotReserved {
			h.releaseTunnelSlot(forward.UserID, forward.TunnelID)
		}
	}()
	func() {
		h.forwardPortMu.Lock()
		defer h.forwardPortMu.Unlock()

		if tunnelChanged {
			if err := h.checkUserTunnelQuotaForAction(actorUserID, actorRole, tunnelID, true, "迁移"); err != nil {
				validation = err
				return
			}
		}

		// A tunnel may have a different port on each entry. Only an explicit
		// port change or a migration requests one common port.
		preservePorts := !tunnelChanged && requestedPort <= 0 && len(oldPorts) > 0
		port := requestedPort
		if !preservePorts {
			if port <= 0 {
				port = pickForwardPortFromRecords(oldPorts)
				if port <= 0 {
					port = h.pickTunnelPort(tunnelID)
				}
			}
			if port <= 0 {
				validation = errors.New("入口服务器没有共同的可用端口")
				return
			}
			for _, nodeID := range fwdEntryNodes {
				node, nodeErr := h.getNodeRecord(nodeID)
				if nodeErr != nil {
					validation = nodeErr
					return
				}
				if err := validateLocalNodePort(node, port); err != nil {
					validation = err
					return
				}
				if err := h.validateForwardPortAvailability(node, port, id); err != nil {
					validation = err
					return
				}
			}
		}
		now := time.Now().UnixMilli()
		if err := h.repo.UpdateForward(id, name, tunnelID, remoteAddr, strategy, now, proxyProtocol, proxyProtocolReceive, proxyProtocolSend); err != nil {
			updateErr = err
			return
		}
		if tunnelChanged {
			h.reserveTunnelSlot(forward.UserID, forward.TunnelID)
			slotReserved = true
		}
		if preservePorts {
			if hasInIP {
				entries := make([]forwardPortReplaceEntry, len(oldPorts))
				for i, fp := range oldPorts {
					entries[i] = forwardPortReplaceEntry{NodeID: fp.NodeID, Port: fp.Port, InIP: inIp}
				}
				updateErr = h.repo.ReplaceForwardPorts(id, entries)
			}
		} else if hasInIP {
			updateErr = h.replaceForwardPorts(id, tunnelID, port, inIp)
		} else if tunnelID != forward.TunnelID {
			updateErr = h.replaceForwardPorts(id, tunnelID, port, "")
		} else {
			updateErr = h.replaceForwardPortsPreservingInIP(id, tunnelID, port, oldPorts)
		}
		if updateErr != nil {
			needRollback = true
		}
	}()
	if validation != nil {
		response.WriteJSON(w, response.ErrDefault(validation.Error()))
		return
	}
	if updateErr != nil {
		if needRollback {
			h.rollbackForwardMutationWithSlotRelease(forward, oldPorts, &slotReserved)
		}
		response.WriteJSON(w, response.Err(-2, updateErr.Error()))
		return
	}
	updatedForward, err := h.getForwardRecord(id)
	if err != nil {
		h.rollbackForwardMutationWithSlotRelease(forward, oldPorts, &slotReserved)
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	warnings := make([]string, 0)
	if tunnelChanged && len(keptNodeIDs) > 0 {
		for _, nodeID := range keptNodeIDs {
			if delErr := h.deleteForwardServicesOnNodeBatch(forward, nodeID); delErr != nil {
				nodeLabel := fmt.Sprintf("%d", nodeID)
				if n, nErr := h.getNodeRecord(nodeID); nErr == nil && n != nil && strings.TrimSpace(n.Name) != "" {
					nodeLabel = strings.TrimSpace(n.Name)
				}
				warnings = append(warnings, fmt.Sprintf("服务器 %s 清理旧转发监听失败: %v", nodeLabel, delErr))
			}
		}
		time.Sleep(tunnelServiceBindRetryDelay)
	}

	syncWarnings, err := h.syncForwardServicesWithWarnings(updatedForward, "UpdateService", true, oldPorts...)
	if err != nil {
		h.rollbackForwardMutationWithSlotRelease(forward, oldPorts, &slotReserved)
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if slotReserved {
		h.releaseTunnelSlot(forward.UserID, forward.TunnelID)
		slotReserved = false
	}
	warnings = append(warnings, syncWarnings...)

	// Best-effort cleanup for old entry nodes after a successful tunnel switch.
	// Avoid cleaning nodes that are still used by the updated forward.
	if tunnelChanged && len(removedNodeIDs) > 0 {
		for _, nodeID := range removedNodeIDs {
			if delErr := h.deleteForwardServicesOnNodeBatch(forward, nodeID); delErr != nil {
				nodeLabel := fmt.Sprintf("%d", nodeID)
				if n, nErr := h.getNodeRecord(nodeID); nErr == nil && n != nil && strings.TrimSpace(n.Name) != "" {
					nodeLabel = strings.TrimSpace(n.Name)
				}
				warnings = append(warnings, fmt.Sprintf("服务器 %s 清理旧隧道残留服务失败: %v", nodeLabel, delErr))
			}
		}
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
	if err := h.controlForwardServices(forward, "DeleteService", true); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if err := h.deleteForwardByID(id); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) forwardForceDelete(w http.ResponseWriter, r *http.Request) {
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

	// Force delete: remove DB record without touching node services.
	// This is used when nodes are offline or service deletion fails.
	oldPorts, _ := h.listForwardPorts(id)
	if err := h.deleteForwardByID(id); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if tunnel, err := h.getTunnelRecord(forward.TunnelID); err == nil && tunnelIsRealm(tunnel) {
		// realm renders from the database: the forward drops out on the
		// next apply, now or when the node reconnects.
		_, _ = h.syncRealmNodes(forwardPortNodeIDs(oldPorts), nil)
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) forwardPause(w http.ResponseWriter, r *http.Request) {
	h.quotaControlMu.Lock()
	defer h.quotaControlMu.Unlock()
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
	if err := h.controlForwardServices(forward, "PauseService", false); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if err := h.repo.SetManualForwardStatus(forward.UserID, id, 0, time.Now().UnixMilli()); err != nil {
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
	h.quotaControlMu.Lock()
	defer h.quotaControlMu.Unlock()
	id := idFromBody(r, w)
	if id <= 0 {
		return
	}
	forward, _, actorRole, err := h.resolveForwardAccess(r, id)
	if err != nil {
		if errors.Is(err, errForwardNotFound) {
			response.WriteJSON(w, response.ErrDefault("转发不存在"))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if err := h.checkUserForwardQuotaForResume(forward.UserID, actorRole, forward.TunnelID); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	now := time.Now().UnixMilli()
	if err := h.controlForwardServices(forward, "ResumeService", false); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if err := h.repo.SetManualForwardStatus(forward.UserID, id, 1, now); err != nil {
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
	forward, _, _, err := h.resolveForwardAccess(r, id)
	if err != nil {
		if errors.Is(err, errForwardNotFound) {
			response.WriteJSON(w, response.ErrDefault("转发不存在"))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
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
		if err := h.controlForwardServices(forward, "DeleteService", true); err != nil {
			f++
			failures = appendBatchFailure(failures, id, forward.Name, err)
			continue
		}
		if err := h.deleteForwardByID(id); err != nil {
			f++
			failures = appendBatchFailure(failures, id, forward.Name, err)
			continue
		}
		s++
	}
	response.WriteJSON(w, response.OK(batchOperationResult{SuccessCount: s, FailCount: f, Failures: failures}))
}

func (h *Handler) forwardBatchPause(w http.ResponseWriter, r *http.Request) {
	h.quotaControlMu.Lock()
	defer h.quotaControlMu.Unlock()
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
		if err := h.controlForwardServices(forward, "PauseService", false); err != nil {
			f++
			failures = appendBatchFailure(failures, id, forward.Name, err)
			continue
		}
		if err := h.repo.SetManualForwardStatus(forward.UserID, id, 0, time.Now().UnixMilli()); err != nil {
			f++
			failures = appendBatchFailure(failures, id, forward.Name, err)
		} else {
			s++
		}
	}
	response.WriteJSON(w, response.OK(batchOperationResult{SuccessCount: s, FailCount: f, Failures: failures}))
}

func (h *Handler) forwardBatchResume(w http.ResponseWriter, r *http.Request) {
	h.quotaControlMu.Lock()
	defer h.quotaControlMu.Unlock()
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
		forward, accessErr := h.ensureForwardAccessByActor(actorUserID, actorRole, id)
		if accessErr != nil {
			f++
			failures = appendBatchFailure(failures, id, "", accessErr)
			continue
		}
		if quotaErr := h.checkUserForwardQuotaForResume(forward.UserID, actorRole, forward.TunnelID); quotaErr != nil {
			f++
			failures = appendBatchFailure(failures, id, forward.Name, quotaErr)
			continue
		}
		if err := h.controlForwardServices(forward, "ResumeService", false); err != nil {
			f++
			failures = appendBatchFailure(failures, id, forward.Name, err)
			continue
		}
		if err := h.repo.SetManualForwardStatus(forward.UserID, id, 1, now); err != nil {
			f++
			failures = appendBatchFailure(failures, id, forward.Name, err)
		} else {
			s++
		}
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
		if err := h.syncForwardServices(forward, "UpdateService", true); err != nil {
			f++
			failures = appendBatchFailure(failures, id, forward.Name, err)
		} else {
			s++
		}
	}
	response.WriteJSON(w, response.OK(batchOperationResult{SuccessCount: s, FailCount: f, Failures: failures}))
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
	actorUserID, actorRole, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}
	if err := h.checkUserTunnelQuotaForAction(actorUserID, actorRole, req.TargetTunnelID, false, "迁移"); err != nil {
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
	success := 0
	fail := 0
	failures := make([]batchFailureDetail, 0)
	for _, id := range req.ForwardIDs {
		if id <= 0 {
			continue
		}
		forward, accessErr := h.ensureForwardAccessByActor(actorUserID, actorRole, id)
		if accessErr != nil {
			fail++
			failures = appendBatchFailure(failures, id, "", accessErr)
			continue
		}
		if forward.TunnelID == req.TargetTunnelID {
			fail++
			failures = appendBatchFailureReason(failures, id, forward.Name, "规则已在目标隧道中")
			continue
		}
		if quotaErr := h.checkUserTunnelQuotaForAction(actorUserID, actorRole, req.TargetTunnelID, true, "迁移"); quotaErr != nil {
			fail++
			failures = appendBatchFailure(failures, id, forward.Name, quotaErr)
			continue
		}
		oldPorts, listPortsErr := h.listForwardPorts(id)
		if listPortsErr != nil {
			fail++
			failures = appendBatchFailure(failures, id, forward.Name, listPortsErr)
			continue
		}
		if len(oldPorts) == 0 {
			fail++
			failures = appendBatchFailureReason(failures, id, forward.Name, "转发入口端口不存在")
			continue
		}
		oldNodeIDs := forwardPortNodeIDs(oldPorts)
		bctEntryNodes, err := h.tunnelEntryNodeIDs(req.TargetTunnelID)
		if err != nil {
			fail++
			failures = appendBatchFailure(failures, id, forward.Name, err)
			continue
		}
		newNodeIDs := uniqueInt64s(bctEntryNodes)
		removedNodeIDs := diffInt64s(oldNodeIDs, newNodeIDs)
		keptNodeIDs := diffInt64s(oldNodeIDs, removedNodeIDs)

		func() {
			var (
				mutateErr    error
				needRollback bool
				slotReserved bool
			)
			defer func() {
				if slotReserved {
					h.releaseTunnelSlot(forward.UserID, forward.TunnelID)
				}
			}()
			func() {
				h.forwardPortMu.Lock()
				defer h.forwardPortMu.Unlock()

				if quotaErr := h.checkUserTunnelQuotaForAction(actorUserID, actorRole, req.TargetTunnelID, true, "迁移"); quotaErr != nil {
					mutateErr = quotaErr
					return
				}

				port := h.repo.GetMinForwardPort(id)
				p := 0
				if port.Valid {
					p = int(port.Int64)
				}
				if p <= 0 {
					p = h.pickTunnelPort(req.TargetTunnelID)
				}
				if p <= 0 {
					mutateErr = errors.New("入口服务器没有共同的可用端口")
					return
				}
				for _, nid := range bctEntryNodes {
					nd, ndErr := h.getNodeRecord(nid)
					if ndErr != nil {
						mutateErr = ndErr
						return
					}
					if validateErr := validateLocalNodePort(nd, p); validateErr != nil {
						mutateErr = validateErr
						return
					}
					if validateErr := h.validateForwardPortAvailability(nd, p, id); validateErr != nil {
						mutateErr = validateErr
						return
					}
				}
				if err := h.repo.UpdateForwardTunnel(id, req.TargetTunnelID, time.Now().UnixMilli()); err != nil {
					mutateErr = err
					return
				}
				h.reserveTunnelSlot(forward.UserID, forward.TunnelID)
				slotReserved = true
				if err := h.replaceForwardPorts(id, req.TargetTunnelID, p, ""); err != nil {
					mutateErr = err
					needRollback = true
				}
			}()
			if mutateErr != nil {
				if needRollback {
					h.rollbackForwardMutationWithSlotRelease(forward, oldPorts, &slotReserved)
				}
				fail++
				failures = appendBatchFailure(failures, id, forward.Name, mutateErr)
				return
			}
			updatedForward, fetchErr := h.getForwardRecord(id)
			if fetchErr != nil {
				h.rollbackForwardMutationWithSlotRelease(forward, oldPorts, &slotReserved)
				fail++
				failures = appendBatchFailure(failures, id, forward.Name, fetchErr)
				return
			}
			if len(keptNodeIDs) > 0 {
				for _, nodeID := range keptNodeIDs {
					_ = h.deleteForwardServicesOnNodeBatch(forward, nodeID)
				}
				time.Sleep(tunnelServiceBindRetryDelay)
			}
			if err := h.syncForwardServices(updatedForward, "UpdateService", true); err != nil {
				h.rollbackForwardMutationWithSlotRelease(forward, oldPorts, &slotReserved)
				fail++
				failures = appendBatchFailure(failures, id, forward.Name, err)
				return
			}
			if slotReserved {
				h.releaseTunnelSlot(forward.UserID, forward.TunnelID)
				slotReserved = false
			}
			if len(removedNodeIDs) > 0 {
				for _, nodeID := range removedNodeIDs {
					_ = h.deleteForwardServicesOnNodeBatch(forward, nodeID)
				}
			}
			success++
		}()
	}
	response.WriteJSON(w, response.OK(batchOperationResult{SuccessCount: success, FailCount: fail, Failures: failures}))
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

func (h *Handler) replaceForwardPorts(forwardID, tunnelID int64, port int, inIp string) error {
	entryNodes, err := h.tunnelEntryNodeIDs(tunnelID)
	if err != nil {
		return err
	}
	entries := make([]forwardPortReplaceEntry, len(entryNodes))
	for i, nid := range entryNodes {
		entries[i] = forwardPortReplaceEntry{NodeID: nid, Port: port, InIP: inIp}
	}
	return h.repo.ReplaceForwardPorts(forwardID, entries)
}

func (h *Handler) replaceForwardPortsPreservingInIP(forwardID, tunnelID int64, port int, oldPorts []forwardPortRecord) error {
	entryNodes, err := h.tunnelEntryNodeIDs(tunnelID)
	if err != nil {
		return err
	}
	entries := buildForwardPortEntriesWithPreservedInIP(entryNodes, oldPorts, port)
	return h.repo.ReplaceForwardPorts(forwardID, entries)
}

func (h *Handler) replaceForwardPortsWithRecords(forwardID int64, ports []forwardPortRecord) error {
	entries := make([]forwardPortReplaceEntry, len(ports))
	for i, fp := range ports {
		entries[i] = forwardPortReplaceEntry{NodeID: fp.NodeID, Port: fp.Port, InIP: fp.InIP}
	}
	return h.repo.ReplaceForwardPorts(forwardID, entries)
}

func (h *Handler) rollbackForwardMutation(oldForward *forwardRecord, oldPorts []forwardPortRecord) {
	h.rollbackForwardMutationWithSlotRelease(oldForward, oldPorts, nil)
}

func (h *Handler) rollbackForwardMutationWithSlotRelease(oldForward *forwardRecord, oldPorts []forwardPortRecord, slotReserved *bool) {
	if h == nil || oldForward == nil || h.repo == nil {
		if h != nil && oldForward != nil && slotReserved != nil && *slotReserved {
			h.releaseTunnelSlot(oldForward.UserID, oldForward.TunnelID)
			*slotReserved = false
		}
		return
	}

	var portsErr error
	func() {
		h.forwardPortMu.Lock()
		defer h.forwardPortMu.Unlock()

		h.repo.RollbackForwardFields(
			oldForward.ID, oldForward.UserID, oldForward.UserName, oldForward.Name,
			oldForward.TunnelID, oldForward.RemoteAddr, oldForward.Strategy, oldForward.Status,
			oldForward.SpeedID, oldForward.MaxConn, oldForward.IPMaxConn, oldForward.IPSpeedID, oldForward.ProxyProtocol, oldForward.ProxyProtocolReceive, oldForward.ProxyProtocolSend,
			time.Now().UnixMilli(),
		)

		portsErr = h.replaceForwardPortsWithRecords(oldForward.ID, oldPorts)
		if slotReserved != nil && *slotReserved {
			h.releaseTunnelSlot(oldForward.UserID, oldForward.TunnelID)
			*slotReserved = false
		}
	}()

	if portsErr != nil {
		return
	}

	_ = h.syncForwardServices(oldForward, "UpdateService", true)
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

func (h *Handler) validateForwardPortAvailability(node *nodeRecord, port int, currentForwardID int64) error {
	if h == nil || h.repo == nil || node == nil || port <= 0 {
		return nil
	}
	occupied, err := h.repo.HasOtherForwardOnNodePort(node.ID, port, currentForwardID)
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
