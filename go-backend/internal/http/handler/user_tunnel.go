package handler

import (
	"fmt"
	"log"
	"net/http"
	"time"

	"go-backend/internal/http/response"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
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
	return h.checkTunnelGrant(h.repo, userID, roleID, tunnelID, checkNumLimit, actionVerb, 0)
}

func (h *Handler) checkForwardMigrationOwner(r *repo.Repository, f *forwardRecord, target, planned int64) error {
	owner, err := r.GetUserByID(f.UserID)
	if err != nil {
		return err
	}
	if owner == nil {
		return newForwardActionDeniedError("转发所属用户不存在")
	}
	return h.checkTunnelGrant(r, f.UserID, owner.RoleID, target, true, "迁移", planned)
}

func newForwardActionDeniedErrorf(format string, args ...any) error {
	return forwardActionDeniedError{msg: fmt.Sprintf(format, args...)}
}

func (h *Handler) checkTunnelGrant(r *repo.Repository, userID int64, roleID int, tunnelID int64, checkNumLimit bool, actionVerb string, planned int64) error {
	if roleID == 0 {
		return nil
	}
	ut, err := r.GetUserTunnelByUserAndTunnel(userID, tunnelID)
	if err != nil {
		return err
	}
	if ut == nil {
		return newForwardActionDeniedError("你没有该隧道的权限")
	}
	if ut.Status != 1 {
		return newForwardActionDeniedErrorf("该隧道权限已禁用，无法%s转发", actionVerb)
	}
	nowMs := time.Now().UnixMilli()
	if isUserTunnelExpired(ut, nowMs) {
		return newForwardActionDeniedErrorf("该隧道权限已到期，无法%s转发", actionVerb)
	}
	if isUserTunnelFlowExceeded(ut) {
		return newForwardActionDeniedErrorf("该隧道流量已用完，无法%s转发", actionVerb)
	}
	if checkNumLimit && ut.Num > 0 {
		cnt, err := r.CountForwardsByUserAndTunnel(userID, tunnelID)
		if err != nil {
			return err
		}
		cnt += h.reservedTunnelSlotCount(userID, tunnelID) + planned
		if cnt >= int64(ut.Num) {
			return newForwardActionDeniedError("已达到该隧道最大转发规则数上限")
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

// A zero tunnel ID covers a user-wide reset. Manual pauses are never selected.
func (h *Handler) resumeUserPausedForwardsOnTunnel(userID, tunnelID int64) {
	if h == nil || h.repo == nil || userID <= 0 {
		return
	}
	forwards, err := h.repo.ListQuotaPausedForwardsByUserTunnel(userID, tunnelID)
	if err != nil {
		log.Printf("list quota-paused forwards user=%d tunnel=%d: %v", userID, tunnelID, err)
		return
	}
	h.reconcileAutoForwardsLocked(forwards, nil, false, false)
}

type userTunnelPermissionView struct {
	ID             int64  `json:"id"`
	UserID         int64  `json:"userId"`
	TunnelID       int64  `json:"tunnelId"`
	TunnelName     string `json:"tunnelName"`
	Status         int    `json:"status"`
	TunnelFlow     int    `json:"tunnelFlow"`
	Flow           int64  `json:"flow"`
	FlowMiB        int64  `json:"flowMiB"`
	FlowLimitBytes int64  `json:"flowLimitBytes"`
	InFlow         int64  `json:"inFlow"`
	OutFlow        int64  `json:"outFlow"`
	Num            int    `json:"num"`
	ForwardCount   int64  `json:"forwardCount"`
	FlowResetTime  int64  `json:"flowResetTime"`
	ExpTime        int64  `json:"expTime"`
	OverQuota      bool   `json:"overQuota"`
	Expired        bool   `json:"expired"`
}

func buildUserTunnelPermissionViews(rows []model.UserTunnelDetail, fwdCounts map[int64]int64, nowMs int64) []userTunnelPermissionView {
	items := make([]userTunnelPermissionView, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		limitBytes := userTunnelDetailFlowLimitBytes(row)
		used := row.InFlow + row.OutFlow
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
	UserID        int64 `json:"userId"`
	TunnelID      int64 `json:"tunnelId"`
	Flow          int64 `json:"flow"`
	FlowMiB       int64 `json:"flowMiB"`
	Num           int   `json:"num"`
	ExpTime       int64 `json:"expTime"`
	FlowResetTime int64 `json:"flowResetTime"`
	Status        *int  `json:"status"`
}

type userTunnelUpdateRequest struct {
	ID            int64 `json:"id"`
	Flow          int64 `json:"flow"`
	FlowMiB       int64 `json:"flowMiB"`
	Num           int   `json:"num"`
	ExpTime       int64 `json:"expTime"`
	FlowResetTime int64 `json:"flowResetTime"`
	Status        *int  `json:"status"`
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
	status := 1
	if req.Status != nil && *req.Status == 0 {
		status = 0
	}
	flow, flowMiB := normalizeUserFlowQuota(req.Flow, req.FlowMiB)
	now := time.Now().UnixMilli()
	ut := &model.UserTunnel{
		UserID:        req.UserID,
		TunnelID:      req.TunnelID,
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
	grant, err := h.updateUserTunnelLimits(req)
	if err != nil {
		writeInternalError(w, "tunnel/user/update:tx", err)
		return
	}
	if grant == nil {
		response.WriteJSON(w, response.ErrDefault("隧道权限不存在"))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) updateUserTunnelLimits(req userTunnelUpdateRequest) (*model.UserTunnel, error) {
	h.quotaControlMu.Lock()
	defer h.quotaControlMu.Unlock()

	now := time.Now().UnixMilli()
	var grant *model.UserTunnel
	var renewed []forwardRecord
	err := h.repo.Transaction(func(tx *repo.Repository) error {
		var err error
		grant, err = tx.GetUserTunnelByID(req.ID)
		if err != nil || grant == nil {
			return err
		}
		expired := isUserTunnelExpired(grant, now)
		grant.Status = updatedLimitStatus(grant.Status, req.Status)
		grant.Flow, grant.FlowMiB = normalizeUserFlowQuota(req.Flow, req.FlowMiB)
		grant.ExpTime, grant.FlowResetTime, grant.Num = req.ExpTime, req.FlowResetTime, req.Num
		if err := tx.UpdateUserTunnel(grant); err != nil {
			return err
		}
		if expired && !isUserTunnelExpired(grant, now) {
			renewed, err = tx.QueueExpiredForwardResumes(grant.UserID, grant.TunnelID, now)
		}
		return err
	})
	if err != nil || grant == nil {
		return nil, err
	}
	if reason := userTunnelPauseReason(grant, now); reason != model.ForwardPauseReasonNone {
		h.pauseUserForwardsOnTunnelWithReason(grant.UserID, grant.TunnelID, reason)
	} else {
		h.reconcileAutoForwardsLocked(renewed, nil, true, false)
	}
	return grant, nil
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
	err = h.repo.DeleteUserTunnel(existing.ID)
	h.quotaControlMu.Unlock()
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	h.retryForwardCleanups()
	response.WriteJSON(w, response.OKEmpty())
}
