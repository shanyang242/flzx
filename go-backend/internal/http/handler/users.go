package handler

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"go-backend/internal/http/response"
	"go-backend/internal/security"
	"go-backend/internal/store/model"
)

const (
	mibBytes = int64(1024 * 1024)
	gibBytes = int64(1024 * 1024 * 1024)
)

// userFlowLimitBytes returns the user's forwarding traffic quota in bytes
// (0 = unlimited). Prefers FlowMiB when set, falling back to Flow (GiB).
func userFlowLimitBytes(u *model.User) int64 {
	if u == nil {
		return 0
	}
	if u.FlowMiB > 0 {
		return u.FlowMiB * mibBytes
	}
	if u.Flow > 0 {
		return u.Flow * gibBytes
	}
	return 0
}

func userFlowUsedBytes(u *model.User) int64 {
	if u == nil {
		return 0
	}
	return u.InFlow + u.OutFlow
}

func isUserForwardFlowExceeded(u *model.User) bool {
	if u == nil || u.RoleID == 0 {
		return false
	}
	limit := userFlowLimitBytes(u)
	return limit > 0 && userFlowUsedBytes(u) >= limit
}

func isUserForwardExpired(u *model.User, nowMs int64) bool {
	if u == nil || u.RoleID == 0 {
		return false
	}
	return u.ExpTime > 0 && u.ExpTime <= nowMs
}

func (h *Handler) checkUserForwardQuotaForCreate(userID int64, roleID int, tunnelID int64) error {
	if roleID == 0 {
		return nil
	}
	u, err := h.repo.GetUserByID(userID)
	if err != nil {
		return err
	}
	if u == nil || u.Status != 1 {
		return errors.New("账号已停用，无法创建转发")
	}
	nowMs := time.Now().UnixMilli()
	if isUserForwardExpired(u, nowMs) {
		return errors.New("账号中转已到期，无法创建转发")
	}
	if isUserForwardFlowExceeded(u) {
		return errors.New("中转流量已用完，无法创建转发")
	}
	if err := h.checkUserTunnelQuotaForAction(userID, roleID, tunnelID, true, "创建"); err != nil {
		return err
	}
	if u.Num > 0 {
		cnt, err := h.repo.CountForwardsByUser(userID)
		if err != nil {
			return err
		}
		if cnt >= int64(u.Num) {
			return errors.New("已达到最大转发规则数上限")
		}
	}
	return nil
}

func (h *Handler) checkUserForwardQuotaForResume(userID int64, roleID int, tunnelID int64) error {
	if roleID == 0 {
		return nil
	}
	u, err := h.repo.GetUserByID(userID)
	if err != nil {
		return err
	}
	if u == nil || u.Status != 1 {
		return errors.New("账号已停用，无法恢复转发")
	}
	nowMs := time.Now().UnixMilli()
	if isUserForwardExpired(u, nowMs) {
		return errors.New("账号中转已到期，无法恢复转发")
	}
	if isUserForwardFlowExceeded(u) {
		return errors.New("中转流量已用完，无法恢复转发")
	}
	return h.checkUserTunnelQuotaForAction(userID, roleID, tunnelID, false, "恢复")
}

// pauseUserActiveForwards pauses all active forwards belonging to userID.
func (h *Handler) pauseUserActiveForwards(userID int64) {
	h.pauseUserActiveForwardsWithReason(userID, model.ForwardPauseReasonDisabled)
}

func (h *Handler) pauseUserActiveForwardsWithReason(userID int64, reason string) {
	if h == nil || h.repo == nil || userID <= 0 {
		return
	}
	forwards, err := h.repo.ListForwardsByUserAndStatus(userID, 1)
	if err != nil {
		log.Printf("pause user forwards list failed user_id=%d err=%v", userID, err)
		return
	}
	now := time.Now().UnixMilli()
	for i := range forwards {
		f := &forwards[i]
		if err := h.controlForwardServices(f, "PauseService", false); err != nil {
			log.Printf("pause user forward service failed user_id=%d forward_id=%d err=%v", userID, f.ID, err)
			if markErr := h.repo.MarkForwardPausePending(f.ID, reason, now); markErr != nil {
				log.Printf("mark user forward pause pending failed user_id=%d forward_id=%d err=%v", userID, f.ID, markErr)
			}
			continue
		}
		if err := h.repo.UpdateForwardStatusWithReason(f.ID, 0, reason, now); err != nil {
			log.Printf("pause user forward db update failed user_id=%d forward_id=%d err=%v", userID, f.ID, err)
		}
	}
}

// pauseUserForwardsOnTunnel pauses active forwards of userID on a specific tunnel (e.g. when tunnel access is revoked).
func (h *Handler) pauseUserForwardsOnTunnel(userID, tunnelID int64) {
	h.pauseUserForwardsOnTunnelWithReason(userID, tunnelID, model.ForwardPauseReasonDisabled)
}

func (h *Handler) pauseUserForwardsOnTunnelWithReason(userID, tunnelID int64, reason string) {
	if h == nil || h.repo == nil || userID <= 0 || tunnelID <= 0 {
		return
	}
	forwards, err := h.repo.ListActiveForwardsByUserTunnel(userID, tunnelID)
	if err != nil {
		log.Printf("pause user tunnel forwards list failed user_id=%d tunnel_id=%d err=%v", userID, tunnelID, err)
		return
	}
	now := time.Now().UnixMilli()
	for i := range forwards {
		f := &forwards[i]
		if err := h.controlForwardServices(f, "PauseService", false); err != nil {
			log.Printf("pause user tunnel forward failed user_id=%d forward_id=%d err=%v", userID, f.ID, err)
			if markErr := h.repo.MarkForwardPausePending(f.ID, reason, now); markErr != nil {
				log.Printf("mark user tunnel forward pause pending failed user_id=%d forward_id=%d err=%v", userID, f.ID, markErr)
			}
			continue
		}
		if err := h.repo.UpdateForwardStatusWithReason(f.ID, 0, reason, now); err != nil {
			log.Printf("pause user tunnel forward db update failed user_id=%d forward_id=%d err=%v", userID, f.ID, err)
		}
	}
}

func (h *Handler) currentAutoPauseReasonForForward(f *forwardRecord, nowMs int64) string {
	if h == nil || h.repo == nil || f == nil || f.UserID <= 0 {
		return model.ForwardPauseReasonNone
	}
	u, err := h.repo.GetUserByID(f.UserID)
	if err != nil || u == nil || u.RoleID == 0 {
		return model.ForwardPauseReasonNone
	}
	if reason := userPauseReason(u, nowMs); reason != model.ForwardPauseReasonNone {
		return reason
	}
	ut, err := h.repo.GetUserTunnelByUserAndTunnel(f.UserID, f.TunnelID)
	if err != nil {
		return f.PauseReason
	}
	if ut == nil {
		return model.ForwardPauseReasonDisabled
	}
	return userTunnelPauseReason(ut, nowMs)
}

// retryPendingPauseForwards retries PauseService for forwards whose previous
// auto-pause command was rejected or missed by the node, until the node confirms
// the pause or the user/tunnel becomes eligible again.
func (h *Handler) retryPendingPauseForwards() {
	if h == nil || h.repo == nil {
		return
	}
	pending, err := h.repo.ListPendingPauseForwards()
	if err != nil {
		log.Printf("list pending pause forwards failed: %v", err)
		return
	}
	for i := range pending {
		fid := pending[i].ID
		h.quotaControlMu.Lock()
		cur, getErr := h.getForwardRecord(fid)
		if getErr != nil || cur == nil || cur.PausePending == 0 {
			h.quotaControlMu.Unlock()
			continue
		}
		nowMs := time.Now().UnixMilli()
		if cur.Status != 1 {
			_ = h.repo.UpdateForwardStatusWithReason(cur.ID, cur.Status, cur.PauseReason, nowMs)
			h.quotaControlMu.Unlock()
			continue
		}
		reason := h.currentAutoPauseReasonForForward(cur, nowMs)
		if reason == model.ForwardPauseReasonNone {
			if clearErr := h.repo.ClearForwardPausePending(cur.ID, nowMs); clearErr != nil {
				log.Printf("clear pending pause forward failed forward_id=%d err=%v", cur.ID, clearErr)
			}
			h.quotaControlMu.Unlock()
			continue
		}
		if err := h.controlForwardServices(cur, "PauseService", false); err != nil {
			log.Printf("retry pause forward service failed user_id=%d forward_id=%d err=%v", cur.UserID, cur.ID, err)
			if cur.PauseReason != reason {
				_ = h.repo.MarkForwardPausePending(cur.ID, reason, nowMs)
			}
			h.quotaControlMu.Unlock()
			continue
		}
		if err := h.repo.UpdateForwardStatusWithReason(cur.ID, 0, reason, nowMs); err != nil {
			log.Printf("retry pause forward db update failed user_id=%d forward_id=%d err=%v", cur.UserID, cur.ID, err)
		}
		h.quotaControlMu.Unlock()
	}
}

func userPauseReason(u *model.User, nowMs int64) string {
	if u == nil || u.RoleID == 0 {
		return model.ForwardPauseReasonNone
	}
	if u.Status != 1 {
		return model.ForwardPauseReasonDisabled
	}
	if isUserForwardExpired(u, nowMs) {
		return model.ForwardPauseReasonExpired
	}
	if isUserForwardFlowExceeded(u) {
		return model.ForwardPauseReasonQuota
	}
	return model.ForwardPauseReasonNone
}

// resumeUserPausedForwards automatically resumes quota-paused forwards of userID
// when the user is eligible (enabled, not expired, not over quota, tunnel enabled & authorized).
// Manually paused forwards are never auto-resumed.
func (h *Handler) resumeUserPausedForwards(userID int64) {
	if h == nil || h.repo == nil || userID <= 0 {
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
	if activeForwards, err := h.repo.ListForwardsByUserAndStatus(userID, 1); err == nil {
		for i := range activeForwards {
			f := &activeForwards[i]
			if f.PausePending == 0 || f.PauseReason != model.ForwardPauseReasonQuota {
				continue
			}
			if h.currentAutoPauseReasonForForward(f, nowMs) == model.ForwardPauseReasonNone {
				_ = h.repo.ClearForwardPausePending(f.ID, nowMs)
			}
		}
	}
	forwards, err := h.repo.ListQuotaPausedForwardsByUser(userID)
	if err != nil {
		log.Printf("resume user forwards list failed user_id=%d err=%v", userID, err)
		return
	}
	for i := range forwards {
		f := &forwards[i]
		ut, err := h.repo.GetUserTunnelByUserAndTunnel(userID, f.TunnelID)
		if err != nil || ut == nil || ut.Status != 1 || isUserTunnelExpired(ut, nowMs) || isUserTunnelFlowExceeded(ut) {
			continue
		}
		tunnel, err := h.getTunnelRecord(f.TunnelID)
		if err != nil || tunnel == nil || tunnel.Status != 1 {
			continue
		}
		if err := h.controlForwardServices(f, "ResumeService", false); err != nil {
			log.Printf("auto-resume user forward failed user_id=%d forward_id=%d err=%v", userID, f.ID, err)
			continue
		}
		if err := h.repo.UpdateForwardStatusWithReason(f.ID, 1, model.ForwardPauseReasonNone, nowMs); err != nil {
			log.Printf("auto-resume user forward db update failed user_id=%d forward_id=%d err=%v", userID, f.ID, err)
		}
	}
}

// enforceUserForwardFlowLimit pauses active forwards if userID is disabled,
// expired, or has exceeded forwarding quota.
func (h *Handler) enforceUserForwardFlowLimit(userID int64) {
	if h == nil || h.repo == nil || userID <= 0 {
		return
	}
	h.quotaControlMu.Lock()
	defer h.quotaControlMu.Unlock()
	u, err := h.repo.GetUserByID(userID)
	if err != nil || u == nil || u.RoleID == 0 {
		return
	}
	if reason := userPauseReason(u, time.Now().UnixMilli()); reason != model.ForwardPauseReasonNone {
		h.pauseUserActiveForwardsWithReason(userID, reason)
	}
}

func (h *Handler) pauseExpiredUsersForwards(nowMs int64) {
	if h == nil || h.repo == nil {
		return
	}
	userIDs, err := h.repo.ListExpiredUsersWithActiveForwards(nowMs)
	if err != nil {
		log.Printf("list expired users with active forwards failed: %v", err)
	} else {
		for _, uid := range userIDs {
			h.quotaControlMu.Lock()
			h.pauseUserActiveForwardsWithReason(uid, model.ForwardPauseReasonExpired)
			h.quotaControlMu.Unlock()
		}
	}

	expiredUTs, err := h.repo.ListExpiredUserTunnelsWithActiveForwards(nowMs)
	if err != nil {
		log.Printf("list expired user tunnels with active forwards failed: %v", err)
		return
	}
	for _, ut := range expiredUTs {
		reason := model.ForwardPauseReasonExpired
		if ut.Status != 1 {
			reason = model.ForwardPauseReasonDisabled
		}
		h.quotaControlMu.Lock()
		h.pauseUserForwardsOnTunnelWithReason(ut.UserID, ut.TunnelID, reason)
		h.quotaControlMu.Unlock()
	}
}

func (h *Handler) deleteUserForwards(userID int64) {
	if h == nil || h.repo == nil || userID <= 0 {
		return
	}
	forwards, err := h.repo.ListForwardsByUser(userID)
	if err != nil {
		log.Printf("list user forwards for delete failed user_id=%d err=%v", userID, err)
		return
	}
	for i := range forwards {
		f := &forwards[i]
		_ = h.controlForwardServices(f, "DeleteService", true)
		_ = h.deleteForwardByID(f.ID)
	}
}

// ─── Admin User Management APIs ──────────────────────────────────────

type userView struct {
	ID             int64   `json:"id"`
	User           string  `json:"user"`
	RoleID         int     `json:"roleId"`
	Status         int     `json:"status"`
	ExpTime        int64   `json:"expTime"`
	Flow           int64   `json:"flow"`
	FlowMiB        int64   `json:"flowMiB"`
	FlowLimitBytes int64   `json:"flowLimitBytes"`
	InFlow         int64   `json:"inFlow"`
	OutFlow        int64   `json:"outFlow"`
	FlowResetTime  int64   `json:"flowResetTime"`
	Num            int     `json:"num"`
	ForwardCount   int     `json:"forwardCount"`
	TunnelIDs      []int64 `json:"tunnelIds"`
	CreatedTime    int64   `json:"createdTime"`
	OverQuota      bool    `json:"overQuota"`
	Expired        bool    `json:"expired"`
}

func buildUserView(u *model.User, forwardCount int, tunnelIDs []int64, nowMs int64) userView {
	if tunnelIDs == nil {
		tunnelIDs = []int64{}
	}
	return userView{
		ID:             u.ID,
		User:           u.User,
		RoleID:         u.RoleID,
		Status:         u.Status,
		ExpTime:        u.ExpTime,
		Flow:           u.Flow,
		FlowMiB:        u.FlowMiB,
		FlowLimitBytes: userFlowLimitBytes(u),
		InFlow:         u.InFlow,
		OutFlow:        u.OutFlow,
		FlowResetTime:  u.FlowResetTime,
		Num:            u.Num,
		ForwardCount:   forwardCount,
		TunnelIDs:      tunnelIDs,
		CreatedTime:    u.CreatedTime,
		OverQuota:      isUserForwardFlowExceeded(u),
		Expired:        isUserForwardExpired(u, nowMs),
	}
}

func (h *Handler) userList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	users, err := h.repo.ListUsers()
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	fwdCounts, err := h.repo.CountForwardsByUserMap()
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	tunnelMap, err := h.repo.ListUserTunnelIDsMap()
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	nowMs := time.Now().UnixMilli()
	items := make([]userView, 0, len(users))
	for i := range users {
		u := &users[i]
		if u.RoleID == 0 {
			continue
		}
		items = append(items, buildUserView(u, fwdCounts[u.ID], tunnelMap[u.ID], nowMs))
	}
	response.WriteJSON(w, response.OK(items))
}

type userMutationRequest struct {
	ID            int64    `json:"id"`
	User          string   `json:"user"`
	Pwd           string   `json:"pwd"`
	Status        *int     `json:"status"`
	ExpTime       int64    `json:"expTime"`
	Flow          int64    `json:"flow"`
	FlowMiB       int64    `json:"flowMiB"`
	FlowResetTime int64    `json:"flowResetTime"`
	Num           int      `json:"num"`
	TunnelIDs     *[]int64 `json:"tunnelIds"`
}

func normalizeUserFlowQuota(flow, flowMiB int64) (int64, int64) {
	if flowMiB < 0 {
		flowMiB = 0
	}
	if flow < 0 {
		flow = 0
	}
	if flowMiB > 0 {
		return flowMiB / 1024, flowMiB
	}
	if flow > 0 {
		return flow, flow * 1024
	}
	return 0, 0
}

func (h *Handler) userCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req userMutationRequest
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	username := strings.TrimSpace(req.User)
	if username == "" || len([]rune(username)) > 100 {
		response.WriteJSON(w, response.ErrDefault("用户名不能为空且不超过 100 个字符"))
		return
	}
	if len(req.Pwd) < 6 {
		response.WriteJSON(w, response.ErrDefault("密码长度至少为 6 位"))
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
	existing, err := h.repo.GetUserByUsername(username)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if existing != nil {
		response.WriteJSON(w, response.ErrDefault("用户名已存在"))
		return
	}
	pwdHash, err := security.HashPassword(req.Pwd)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	status := 1
	if req.Status != nil && *req.Status == 0 {
		status = 0
	}
	flow, flowMiB := normalizeUserFlowQuota(req.Flow, req.FlowMiB)
	now := time.Now().UnixMilli()
	userID, err := h.repo.CreateUser(username, pwdHash, 1, req.ExpTime, flow, req.FlowResetTime, req.Num, status, 0, now, flowMiB)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if req.TunnelIDs != nil {
		if err := h.repo.ReplaceUserTunnels(userID, *req.TunnelIDs); err != nil {
			response.WriteJSON(w, response.Err(-2, err.Error()))
			return
		}
	}
	response.WriteJSON(w, response.OK(map[string]interface{}{"id": userID}))
}

func (h *Handler) userUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req userMutationRequest
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if req.ID <= 0 {
		response.WriteJSON(w, response.ErrDefault("用户 ID 不能为空"))
		return
	}
	existing, err := h.repo.GetUserByID(req.ID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if existing == nil {
		response.WriteJSON(w, response.ErrDefault("用户不存在"))
		return
	}
	if existing.RoleID == 0 {
		response.WriteJSON(w, response.ErrDefault("不能在此修改管理员账号"))
		return
	}
	username := strings.TrimSpace(req.User)
	if username == "" || len([]rune(username)) > 100 {
		response.WriteJSON(w, response.ErrDefault("用户名不能为空且不超过 100 个字符"))
		return
	}
	taken, err := h.repo.UsernameExistsExceptID(username, existing.ID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if taken {
		response.WriteJSON(w, response.ErrDefault("用户名已存在"))
		return
	}
	var pwdHash string
	if req.Pwd != "" {
		if len(req.Pwd) < 6 {
			response.WriteJSON(w, response.ErrDefault("密码长度至少为 6 位"))
			return
		}
		pwdHash, err = security.HashPassword(req.Pwd)
		if err != nil {
			response.WriteJSON(w, response.Err(-2, err.Error()))
			return
		}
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
	status := existing.Status
	if req.Status != nil {
		if *req.Status == 0 {
			status = 0
		} else {
			status = 1
		}
	}
	flow, flowMiB := normalizeUserFlowQuota(req.Flow, req.FlowMiB)
	now := time.Now().UnixMilli()

	// Track old tunnels before replacement so revoked tunnels get their active forwards paused.
	var oldTunnelIDs []int64
	if req.TunnelIDs != nil {
		tMap, _ := h.repo.ListUserTunnelIDsMap()
		oldTunnelIDs = tMap[existing.ID]
	}

	if err := h.repo.UpdateUser(existing.ID, username, pwdHash, req.ExpTime, flow, flowMiB, req.FlowResetTime, req.Num, status, now); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if req.TunnelIDs != nil {
		if err := h.repo.ReplaceUserTunnels(existing.ID, *req.TunnelIDs); err != nil {
			response.WriteJSON(w, response.Err(-2, err.Error()))
			return
		}
		keep := make(map[int64]bool, len(*req.TunnelIDs))
		for _, tid := range *req.TunnelIDs {
			keep[tid] = true
		}
		for _, oldTID := range oldTunnelIDs {
			if !keep[oldTID] {
				h.quotaControlMu.Lock()
				h.pauseUserForwardsOnTunnel(existing.ID, oldTID)
				h.quotaControlMu.Unlock()
			}
		}
	}

	updated, err := h.repo.GetUserByID(existing.ID)
	if err == nil && updated != nil {
		if reason := userPauseReason(updated, now); reason != model.ForwardPauseReasonNone {
			h.quotaControlMu.Lock()
			h.pauseUserActiveForwardsWithReason(updated.ID, reason)
			h.quotaControlMu.Unlock()
		}
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) userDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	id := idFromBody(r, w)
	if id <= 0 {
		return
	}
	existing, err := h.repo.GetUserByID(id)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if existing == nil {
		response.WriteJSON(w, response.ErrDefault("用户不存在"))
		return
	}
	if existing.RoleID == 0 {
		response.WriteJSON(w, response.ErrDefault("不能删除管理员账号"))
		return
	}
	h.quotaControlMu.Lock()
	h.deleteUserForwards(id)
	h.quotaControlMu.Unlock()
	if err := h.repo.DeleteUserCascade(id); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

type userResetFlowRequest struct {
	ID   int64 `json:"id"`
	Type int   `json:"type"`
}

func (h *Handler) userResetFlow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req userResetFlowRequest
	if err := decodeJSON(r.Body, &req); err != nil || req.ID <= 0 {
		response.WriteJSON(w, response.ErrDefault("ID不能为空"))
		return
	}
	now := time.Now().UnixMilli()
	if req.Type == 2 {
		ut, err := h.repo.GetUserTunnelByID(req.ID)
		if err != nil {
			response.WriteJSON(w, response.Err(-2, err.Error()))
			return
		}
		if ut == nil {
			response.WriteJSON(w, response.ErrDefault("隧道权限不存在"))
			return
		}
		if err := h.repo.ResetUserTunnelFlow(ut.ID, now); err != nil {
			response.WriteJSON(w, response.Err(-2, err.Error()))
			return
		}
		h.quotaControlMu.Lock()
		h.resumeUserPausedForwardsOnTunnel(ut.UserID, ut.TunnelID)
		h.quotaControlMu.Unlock()
		response.WriteJSON(w, response.OKEmpty())
		return
	}
	existing, err := h.repo.GetUserByID(req.ID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if existing == nil {
		response.WriteJSON(w, response.ErrDefault("用户不存在"))
		return
	}
	if err := h.repo.ResetUserFlow(req.ID, now); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if existing.RoleID != 0 {
		h.quotaControlMu.Lock()
		h.resumeUserPausedForwards(req.ID)
		h.quotaControlMu.Unlock()
	}
	response.WriteJSON(w, response.OKEmpty())
}

// ─── User Self-Service APIs ──────────────────────────────────────────

func (h *Handler) userPackage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	userID, roleID, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}
	u, err := h.repo.GetUserByID(userID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if u == nil {
		response.WriteJSON(w, response.ErrDefault("用户不存在"))
		return
	}
	fwdCount, err := h.repo.CountForwardsByUser(userID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	var tunnels []map[string]interface{}
	if roleID == 0 {
		tunnels, err = h.repo.ListEnabledTunnelSummaries()
	} else {
		tunnels, err = h.repo.ListEnabledTunnelSummariesForUser(userID)
	}
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if tunnels == nil {
		tunnels = []map[string]interface{}{}
	}
	utRows, err := h.repo.GetUserPackageTunnels(userID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	fwdCountsByTunnel, err := h.repo.CountForwardsByUserTunnelMap(userID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	now := time.Now()
	nowMs := now.UnixMilli()
	tunnelPermissions := buildUserTunnelPermissionViews(utRows, fwdCountsByTunnel, nowMs)
	windowStart, _ := statisticsFlowWindow24h(now)
	flowRows, err := h.repo.ListStatisticsFlowsByUserSince(userID, windowStart.UnixMilli())
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	statisticsFlows := buildHourlyStatisticsFlowSeries(flowRows, userID, now)
	response.WriteJSON(w, response.OK(map[string]interface{}{
		"userInfo": map[string]interface{}{
			"id":             u.ID,
			"name":           u.User,
			"roleId":         u.RoleID,
			"status":         u.Status,
			"expTime":        u.ExpTime,
			"flow":           u.Flow,
			"flowMiB":        u.FlowMiB,
			"flowLimitBytes": userFlowLimitBytes(u),
			"inFlow":         u.InFlow,
			"outFlow":        u.OutFlow,
			"flowResetTime":  u.FlowResetTime,
			"num":            u.Num,
			"forwardCount":   fwdCount,
			"overQuota":      isUserForwardFlowExceeded(u),
			"expired":        isUserForwardExpired(u, nowMs),
		},
		"tunnels":           tunnels,
		"tunnelPermissions": tunnelPermissions,
		"statisticsFlows":   statisticsFlows,
	}))
}
