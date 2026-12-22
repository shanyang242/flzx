package handler

import (
	"errors"
	"net/http"
	"time"

	"go-backend/internal/http/response"
)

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
