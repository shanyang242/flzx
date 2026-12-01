package handler

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"go-backend/internal/http/response"
	"go-backend/internal/store/model"
)

func userTunnelFlowLimitBytes(ut *model.UserTunnel) int64 {
	if ut == nil {
		return 0
	}
	if ut.FlowMiB > 0 {
		return ut.FlowMiB * mibBytes
	}
	if ut.Flow > 0 {
		return ut.Flow * gibBytes
	}
	return 0
}

func userTunnelDetailFlowLimitBytes(ut *model.UserTunnelDetail) int64 {
	if ut == nil {
		return 0
	}
	if ut.FlowMiB > 0 {
		return ut.FlowMiB * mibBytes
	}
	if ut.Flow > 0 {
		return ut.Flow * gibBytes
	}
	return 0
}

func userTunnelFlowUsedBytes(ut *model.UserTunnel) int64 {
	if ut == nil {
		return 0
	}
	return ut.InFlow + ut.OutFlow
}

func isUserTunnelFlowExceeded(ut *model.UserTunnel) bool {
	if ut == nil {
		return false
	}
	limit := userTunnelFlowLimitBytes(ut)
	return limit > 0 && userTunnelFlowUsedBytes(ut) >= limit
}

func isUserTunnelExpired(ut *model.UserTunnel, nowMs int64) bool {
	if ut == nil {
		return false
	}
	return ut.ExpTime > 0 && ut.ExpTime <= nowMs
}

func (h *Handler) reserveTunnelSlot(userID, tunnelID int64) {
	if h == nil || userID <= 0 || tunnelID <= 0 {
		return
	}
	h.reservedTunnelSlotsMu.Lock()
	defer h.reservedTunnelSlotsMu.Unlock()
	if h.reservedTunnelSlots == nil {
		h.reservedTunnelSlots = make(map[userTunnelSlotKey]int64)
	}
	h.reservedTunnelSlots[userTunnelSlotKey{userID: userID, tunnelID: tunnelID}]++
}

func (h *Handler) releaseTunnelSlot(userID, tunnelID int64) {
	if h == nil || userID <= 0 || tunnelID <= 0 {
		return
	}
	h.reservedTunnelSlotsMu.Lock()
	defer h.reservedTunnelSlotsMu.Unlock()
	key := userTunnelSlotKey{userID: userID, tunnelID: tunnelID}
	if n := h.reservedTunnelSlots[key]; n <= 1 {
		delete(h.reservedTunnelSlots, key)
	} else {
		h.reservedTunnelSlots[key] = n - 1
	}
}

func (h *Handler) reservedTunnelSlotCount(userID, tunnelID int64) int64 {
	if h == nil || userID <= 0 || tunnelID <= 0 {
		return 0
	}
	h.reservedTunnelSlotsMu.Lock()
	defer h.reservedTunnelSlotsMu.Unlock()
	return h.reservedTunnelSlots[userTunnelSlotKey{userID: userID, tunnelID: tunnelID}]
}

func (h *Handler) checkUserTunnelQuotaForAction(userID int64, roleID int, tunnelID int64, checkNumLimit bool, actionVerb string) error {
	if roleID == 0 {
		return nil
	}
	ut, err := h.repo.GetUserTunnelByUserAndTunnel(userID, tunnelID)
	if err != nil {
		return err
	}
	if ut == nil {
		return errors.New("你没有该隧道的权限")
	}
	if ut.Status != 1 {
		return fmt.Errorf("该隧道权限已禁用，无法%s转发", actionVerb)
	}
	nowMs := time.Now().UnixMilli()
	if isUserTunnelExpired(ut, nowMs) {
		return fmt.Errorf("该隧道权限已到期，无法%s转发", actionVerb)
	}
	if isUserTunnelFlowExceeded(ut) {
		return fmt.Errorf("该隧道流量已用完，无法%s转发", actionVerb)
	}
	if checkNumLimit && ut.Num > 0 {
		cnt, err := h.repo.CountForwardsByUserAndTunnel(userID, tunnelID)
		if err != nil {
			return err
		}
		cnt += h.reservedTunnelSlotCount(userID, tunnelID)
		if cnt >= int64(ut.Num) {
			return errors.New("已达到该隧道最大转发规则数上限")
		}
	}
	return nil
}

func userTunnelPauseReason(ut *model.UserTunnel, nowMs int64) string {
	if ut == nil {
		return model.ForwardPauseReasonNone
	}
	if ut.Status != 1 {
		return model.ForwardPauseReasonDisabled
	}
	if isUserTunnelExpired(ut, nowMs) {
		return model.ForwardPauseReasonExpired
	}
	if isUserTunnelFlowExceeded(ut) {
		return model.ForwardPauseReasonQuota
	}
	return model.ForwardPauseReasonNone
}

// enforceUserTunnelForwardLimits pauses active forwards on (ut.UserID, ut.TunnelID)
// if the user_tunnel is disabled, expired, or over its traffic quota.
func (h *Handler) enforceUserTunnelForwardLimits(userTunnelID int64) {
	if h == nil || h.repo == nil || userTunnelID <= 0 {
		return
	}
	h.quotaControlMu.Lock()
	defer h.quotaControlMu.Unlock()

	ut, err := h.repo.GetUserTunnelByID(userTunnelID)
	if err != nil || ut == nil {
		return
	}
	u, err := h.repo.GetUserByID(ut.UserID)
	if err != nil || u == nil || u.RoleID == 0 {
		return
	}
	if reason := userTunnelPauseReason(ut, time.Now().UnixMilli()); reason != model.ForwardPauseReasonNone {
		h.pauseUserForwardsOnTunnelWithReason(ut.UserID, ut.TunnelID, reason)
	}
}

// resumeUserPausedForwardsOnTunnel resumes quota-paused forwards for (userID, tunnelID)
// when both user-level and user_tunnel-level quotas/status/expiry allow it.
// Manually paused forwards are never auto-resumed.
func (h *Handler) resumeUserPausedForwardsOnTunnel(userID, tunnelID int64) {
	if h == nil || h.repo == nil || userID <= 0 || tunnelID <= 0 {
		return
	}
	u, err := h.repo.GetUserByID(userID)
	if err != nil || u == nil || u.RoleID == 0 || u.Status != 1 {
		return
	}
	nowMs := time.Now().UnixMilli()
	if isUserForwardExpired(u, nowMs) || isUserForwardFlowExceeded(u) {
		return
	}
	ut, err := h.repo.GetUserTunnelByUserAndTunnel(userID, tunnelID)
	if err != nil || ut == nil || ut.Status != 1 || isUserTunnelExpired(ut, nowMs) || isUserTunnelFlowExceeded(ut) {
		return
	}
	tunnel, err := h.getTunnelRecord(tunnelID)
	if err != nil || tunnel == nil || tunnel.Status != 1 {
		return
	}
	_ = h.repo.ClearQuotaPendingPausesByUserTunnel(userID, tunnelID, nowMs)
	forwards, err := h.repo.ListQuotaPausedForwardsByUserTunnel(userID, tunnelID)
	if err != nil {
		log.Printf("resume user tunnel forwards list failed user_id=%d tunnel_id=%d err=%v", userID, tunnelID, err)
		return
	}
	for i := range forwards {
		f := &forwards[i]
		if err := h.controlForwardServices(f, "ResumeService", false); err != nil {
			log.Printf("auto-resume user tunnel forward failed user_id=%d tunnel_id=%d forward_id=%d err=%v", userID, tunnelID, f.ID, err)
			continue
		}
		if err := h.repo.UpdateForwardStatusWithReason(f.ID, 1, model.ForwardPauseReasonNone, nowMs); err != nil {
			log.Printf("auto-resume user tunnel forward db update failed user_id=%d tunnel_id=%d forward_id=%d err=%v", userID, tunnelID, f.ID, err)
		}
	}
}

func (h *Handler) deleteUserForwardsOnTunnel(userID, tunnelID int64) {
	if h == nil || h.repo == nil || userID <= 0 || tunnelID <= 0 {
		return
	}
	forwards, err := h.repo.ListForwardsByUserTunnel(userID, tunnelID)
	if err != nil {
		log.Printf("list user tunnel forwards for delete failed user_id=%d tunnel_id=%d err=%v", userID, tunnelID, err)
		return
	}
	for i := range forwards {
		f := &forwards[i]
		_ = h.controlForwardServices(f, "DeleteService", true)
		_ = h.deleteForwardByID(f.ID)
	}
}

type userTunnelPermissionView struct {
	ID             int64   `json:"id"`
	UserID         int64   `json:"userId"`
	TunnelID       int64   `json:"tunnelId"`
	TunnelName     string  `json:"tunnelName"`
	Status         int     `json:"status"`
	TunnelFlow     int     `json:"tunnelFlow"`
	Flow           int64   `json:"flow"`
	FlowMiB        int64   `json:"flowMiB"`
	FlowLimitBytes int64   `json:"flowLimitBytes"`
	InFlow         int64   `json:"inFlow"`
	OutFlow        int64   `json:"outFlow"`
	Num            int     `json:"num"`
	ForwardCount   int64   `json:"forwardCount"`
	FlowResetTime  int64   `json:"flowResetTime"`
	ExpTime        int64   `json:"expTime"`
	SpeedID        *int64  `json:"speedId"`
	SpeedLimitName *string `json:"speedLimitName"`
	Speed          *int64  `json:"speed"`
	OverQuota      bool    `json:"overQuota"`
	Expired        bool    `json:"expired"`
}

func buildUserTunnelPermissionViews(rows []model.UserTunnelDetail, fwdCounts map[int64]int64, nowMs int64) []userTunnelPermissionView {
	items := make([]userTunnelPermissionView, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		limitBytes := userTunnelDetailFlowLimitBytes(row)
		used := row.InFlow + row.OutFlow
		var speedID *int64
		if row.SpeedID.Valid && row.SpeedID.Int64 > 0 {
			v := row.SpeedID.Int64
			speedID = &v
		}
		var speedLimitName *string
		if row.SpeedLimit.Valid && row.SpeedLimit.String != "" {
			s := row.SpeedLimit.String
			speedLimitName = &s
		}
		var speedVal *int64
		if row.Speed.Valid && row.Speed.Int64 > 0 {
			s := row.Speed.Int64
			speedVal = &s
		}
		items = append(items, userTunnelPermissionView{
			ID:             row.ID,
			UserID:         row.UserID,
			TunnelID:       row.TunnelID,
			TunnelName:     row.TunnelName,
			Status:         row.Status,
			TunnelFlow:     row.TunnelFlow,
			Flow:           row.Flow,
			FlowMiB:        row.FlowMiB,
			FlowLimitBytes: limitBytes,
			InFlow:         row.InFlow,
			OutFlow:        row.OutFlow,
			Num:            row.Num,
			ForwardCount:   fwdCounts[row.TunnelID],
			FlowResetTime:  row.FlowResetTime,
			ExpTime:        row.ExpTime,
			SpeedID:        speedID,
			SpeedLimitName: speedLimitName,
			Speed:          speedVal,
			OverQuota:      limitBytes > 0 && used >= limitBytes,
			Expired:        row.ExpTime > 0 && row.ExpTime <= nowMs,
		})
	}
	return items
}

type userTunnelListRequest struct {
	UserID int64 `json:"userId"`
}

type userTunnelAssignRequest struct {
	UserID        int64  `json:"userId"`
	TunnelID      int64  `json:"tunnelId"`
	Flow          int64  `json:"flow"`
	FlowMiB       int64  `json:"flowMiB"`
	Num           int    `json:"num"`
	ExpTime       int64  `json:"expTime"`
	FlowResetTime int64  `json:"flowResetTime"`
	SpeedID       *int64 `json:"speedId"`
	Status        *int   `json:"status"`
}

type userTunnelUpdateRequest struct {
	ID            int64  `json:"id"`
	Flow          int64  `json:"flow"`
	FlowMiB       int64  `json:"flowMiB"`
	Num           int    `json:"num"`
	ExpTime       int64  `json:"expTime"`
	FlowResetTime int64  `json:"flowResetTime"`
	SpeedID       *int64 `json:"speedId"`
	Status        *int   `json:"status"`
}

type userTunnelRemoveRequest struct {
	ID       int64 `json:"id"`
	UserID   int64 `json:"userId"`
	TunnelID int64 `json:"tunnelId"`
}

func (h *Handler) userTunnelList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req userTunnelListRequest
	if err := decodeJSON(r.Body, &req); err != nil || req.UserID <= 0 {
		response.WriteJSON(w, response.ErrDefault("用户 ID 不能为空"))
		return
	}
	rows, err := h.repo.GetUserPackageTunnels(req.UserID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	fwdCounts, err := h.repo.CountForwardsByUserTunnelMap(req.UserID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OK(buildUserTunnelPermissionViews(rows, fwdCounts, time.Now().UnixMilli())))
}

func (h *Handler) userTunnelAssign(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req userTunnelAssignRequest
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if req.UserID <= 0 || req.TunnelID <= 0 {
		response.WriteJSON(w, response.ErrDefault("用户 ID 和隧道 ID 不能为空"))
		return
	}
	user, err := h.repo.GetUserByID(req.UserID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if user == nil {
		response.WriteJSON(w, response.ErrDefault("用户不存在"))
		return
	}
	if user.RoleID == 0 {
		response.WriteJSON(w, response.ErrDefault("不能为管理员配置隧道权限"))
		return
	}
	tunnelExists, err := h.repo.TunnelExists(req.TunnelID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if !tunnelExists {
		response.WriteJSON(w, response.ErrDefault("隧道不存在"))
		return
	}
	dup, err := h.repo.GetUserTunnelByUserAndTunnel(req.UserID, req.TunnelID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if dup != nil {
		response.WriteJSON(w, response.ErrDefault("该用户已拥有此隧道权限"))
		return
	}
	if req.FlowResetTime < 0 || req.FlowResetTime > 28 {
		response.WriteJSON(w, response.ErrDefault("每月重置日只能是 0–28（0 表示不重置）"))
		return
	}
	if req.Num < 0 {
		req.Num = 0
	}
	if req.ExpTime < 0 {
		req.ExpTime = 0
	}
	var speedID sql.NullInt64
	if req.SpeedID != nil && *req.SpeedID > 0 {
		exists, slErr := h.repo.SpeedLimitExists(*req.SpeedID)
		if slErr != nil {
			response.WriteJSON(w, response.Err(-2, slErr.Error()))
			return
		}
		if !exists {
			response.WriteJSON(w, response.ErrDefault("指定的限速规则不存在"))
			return
		}
		speedID = sql.NullInt64{Int64: *req.SpeedID, Valid: true}
	}
	status := 1
	if req.Status != nil && *req.Status == 0 {
		status = 0
	}
	flow, flowMiB := normalizeUserFlowQuota(req.Flow, req.FlowMiB)
	now := time.Now().UnixMilli()
	ut := &model.UserTunnel{
		UserID:        req.UserID,
		TunnelID:      req.TunnelID,
		SpeedID:       speedID,
		Num:           req.Num,
		Flow:          flow,
		FlowMiB:       flowMiB,
		InFlow:        0,
		OutFlow:       0,
		FlowResetTime: req.FlowResetTime,
		FlowResetAt:   now,
		ExpTime:       req.ExpTime,
		Status:        status,
	}
	id, err := h.repo.CreateUserTunnel(ut)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OK(map[string]interface{}{"id": id}))
}

func (h *Handler) userTunnelUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req userTunnelUpdateRequest
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if req.ID <= 0 {
		response.WriteJSON(w, response.ErrDefault("隧道权限 ID 不能为空"))
		return
	}
	existing, err := h.repo.GetUserTunnelByID(req.ID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if existing == nil {
		response.WriteJSON(w, response.ErrDefault("隧道权限不存在"))
		return
	}
	if req.FlowResetTime < 0 || req.FlowResetTime > 28 {
		response.WriteJSON(w, response.ErrDefault("每月重置日只能是 0–28（0 表示不重置）"))
		return
	}
	if req.Num < 0 {
		req.Num = 0
	}
	if req.ExpTime < 0 {
		req.ExpTime = 0
	}
	var speedID sql.NullInt64
	if req.SpeedID != nil && *req.SpeedID > 0 {
		exists, slErr := h.repo.SpeedLimitExists(*req.SpeedID)
		if slErr != nil {
			response.WriteJSON(w, response.Err(-2, slErr.Error()))
			return
		}
		if !exists {
			response.WriteJSON(w, response.ErrDefault("指定的限速规则不存在"))
			return
		}
		speedID = sql.NullInt64{Int64: *req.SpeedID, Valid: true}
	}
	status := existing.Status
	if req.Status != nil {
		if *req.Status == 0 {
			status = 0
		} else {
			status = 1
		}
	}
	flow, flowMiB := normalizeUserFlowQuota(req.Flow, req.FlowMiB)
	if err := h.repo.UpdateUserTunnel(existing.ID, flow, flowMiB, req.FlowResetTime, req.ExpTime, req.Num, status, speedID); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}

	updated, err := h.repo.GetUserTunnelByID(existing.ID)
	if err != nil || updated == nil {
		response.WriteJSON(w, response.OKEmpty())
		return
	}
	now := time.Now().UnixMilli()
	speedChanged := existing.SpeedID.Valid != updated.SpeedID.Valid || existing.SpeedID.Int64 != updated.SpeedID.Int64

	if reason := userTunnelPauseReason(updated, now); reason != model.ForwardPauseReasonNone {
		h.quotaControlMu.Lock()
		h.pauseUserForwardsOnTunnelWithReason(updated.UserID, updated.TunnelID, reason)
		h.quotaControlMu.Unlock()
	}

	warnings := make([]string, 0)
	if speedChanged && h.wsServer != nil {
		forwards, listErr := h.repo.ListForwardsByUserTunnel(updated.UserID, updated.TunnelID)
		if listErr != nil {
			warnings = append(warnings, fmt.Sprintf("查询关联转发失败: %v", listErr))
		} else {
			for i := range forwards {
				f := &forwards[i]
				wList, syncErr := h.syncForwardServicesWithWarnings(f, "UpdateService", true)
				warnings = append(warnings, wList...)
				if syncErr != nil {
					warnings = append(warnings, fmt.Sprintf("转发 %s 同步限速失败: %v", f.Name, syncErr))
				}
			}
		}
	}
	if len(warnings) > 0 {
		response.WriteJSON(w, response.OK(map[string]interface{}{"warnings": warnings}))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) userTunnelRemove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req userTunnelRemoveRequest
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	var existing *model.UserTunnel
	var err error
	if req.ID > 0 {
		existing, err = h.repo.GetUserTunnelByID(req.ID)
	} else if req.UserID > 0 && req.TunnelID > 0 {
		existing, err = h.repo.GetUserTunnelByUserAndTunnel(req.UserID, req.TunnelID)
	} else {
		response.WriteJSON(w, response.ErrDefault("隧道权限 ID 不能为空"))
		return
	}
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if existing == nil {
		response.WriteJSON(w, response.ErrDefault("隧道权限不存在"))
		return
	}
	h.quotaControlMu.Lock()
	h.deleteUserForwardsOnTunnel(existing.UserID, existing.TunnelID)
	h.quotaControlMu.Unlock()
	if err := h.repo.DeleteUserTunnel(existing.ID); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}
