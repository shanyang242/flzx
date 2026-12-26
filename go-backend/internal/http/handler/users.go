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
	"go-backend/internal/store/repo"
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
		return newForwardActionDeniedError("账号已停用，无法创建转发")
	}
	nowMs := time.Now().UnixMilli()
	if isUserForwardExpired(u, nowMs) {
		return newForwardActionDeniedError("账号中转已到期，无法创建转发")
	}
	if isUserForwardFlowExceeded(u) {
		return newForwardActionDeniedError("中转流量已用完，无法创建转发")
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
			return newForwardActionDeniedError("已达到最大转发规则数上限")
		}
	}
	return nil
}

func (h *Handler) checkUserForwardQuotaForResume(userID int64, roleID int, tunnelID int64) error {
	u, err := h.repo.GetUserByID(userID)
	if err != nil {
		return err
	}
	if roleID == 0 && u != nil {
		// An admin may manage another user's forward, but a removed grant
		// must be restored before that user's service can run again.
		return h.ensureTunnelPermission(userID, u.RoleID, tunnelID)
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

var errForwardActionDenied = errors.New("forward action denied")

type forwardActionDeniedError struct {
	msg string
}

func (e forwardActionDeniedError) Error() string { return e.msg }
func (e forwardActionDeniedError) Unwrap() error { return errForwardActionDenied }

func newForwardActionDeniedError(msg string) error {
	return forwardActionDeniedError{msg: msg}
}

func (h *Handler) checkUserForwardActionAllowed(userID int64, roleID int, tunnelID int64, actionVerb string) error {
	if roleID == 0 {
		return nil
	}
	u, err := h.repo.GetUserByID(userID)
	if err != nil {
		return err
	}
	if u == nil || u.Status != 1 {
		return newForwardActionDeniedError("账号已停用，无法" + actionVerb + "转发")
	}
	nowMs := time.Now().UnixMilli()
	if isUserForwardExpired(u, nowMs) {
		return newForwardActionDeniedError("账号中转已到期，无法" + actionVerb + "转发")
	}
	if isUserForwardFlowExceeded(u) {
		return newForwardActionDeniedError("中转流量已用完，无法" + actionVerb + "转发")
	}
	return h.checkUserTunnelQuotaForAction(userID, roleID, tunnelID, false, actionVerb)
}

func (h *Handler) pauseUserActiveForwardsWithReason(userID int64, reason string) {
	h.pauseUserForwardsOnTunnelWithReason(userID, 0, reason)
}

// tunnelID zero applies the user-wide limit, including partially resumed rules.
// All callers hold quotaControlMu while checking eligibility and applying it.
func (h *Handler) pauseUserForwardsOnTunnelWithReason(userID, tunnelID int64, reason string) {
	if h == nil || h.repo == nil || userID <= 0 {
		return
	}
	forwards, err := h.repo.ListActiveForwardsByUserTunnel(userID, tunnelID)
	if err != nil {
		log.Printf("list active forwards user=%d tunnel=%d: %v", userID, tunnelID, err)
		return
	}
	if h.reconcileAutoForwardsLocked(forwards, &reason, false, false) {
		h.notifyQuotaExhausted(userID, tunnelID)
	}
}

func (h *Handler) currentAutoPauseReasonForForward(f *forwardRecord, now int64) (string, error) {
	u, err := h.repo.GetUserByID(f.UserID)
	if err != nil {
		return "", err
	}
	if u == nil {
		return model.ForwardPauseReasonDisabled, nil
	}
	if u.RoleID != 0 {
		if reason := userPauseReason(u, now); reason != model.ForwardPauseReasonNone {
			return reason, nil
		}
		ut, err := h.repo.GetUserTunnelByUserAndTunnel(f.UserID, f.TunnelID)
		if err != nil {
			return "", err
		}
		if ut == nil {
			return model.ForwardPauseReasonDisabled, nil
		}
		if reason := userTunnelPauseReason(ut, now); reason != model.ForwardPauseReasonNone {
			return reason, nil
		}
	}
	tunnel, err := h.repo.GetTunnelRecord(f.TunnelID)
	if err != nil {
		return "", err
	}
	if tunnel == nil || tunnel.Status != 1 {
		return model.ForwardPauseReasonDisabled, nil
	}
	return model.ForwardPauseReasonNone, nil
}

type autoForwardReconcilePlan struct {
	forward *forwardRecord
	action  forwardControlAction
	status  int
	reason  string
	nodeIDs []int64
	prepErr error
}

// Persist intent for every candidate before issuing whole-node KernelApply RPCs,
// sync each affected node once with the combined desired state, and confirm each
// forward independently once all of its entry nodes have acknowledged the change.
// All callers hold quotaControlMu. Only a newly persisted quota pause of a
// running rule counts as a trigger, even if the node needs a later retry.
func (h *Handler) reconcileAutoForwardsLocked(forwards []forwardRecord, forcedReason *string, requireResumePending, requirePausePending bool) (quotaTriggered bool) {
	if len(forwards) == 0 {
		return false
	}
	now := time.Now().UnixMilli()
	plans := make([]autoForwardReconcilePlan, 0, len(forwards))
	allNodeIDs := make([]int64, 0, len(forwards))
	seenNodes := make(map[int64]struct{})

	for i := range forwards {
		cur, err := h.getForwardRecord(forwards[i].ID)
		if err != nil || cur == nil {
			continue
		}
		if requireResumePending && cur.ResumePending == 0 {
			continue
		}
		if requirePausePending && cur.PausePending == 0 {
			continue
		}
		if cur.PauseReason == model.ForwardPauseReasonManual {
			continue
		}

		var reason string
		if forcedReason != nil {
			reason = *forcedReason
		} else {
			reason, err = h.currentAutoPauseReasonForForward(cur, now)
			if err != nil {
				log.Printf("check forward eligibility id=%d: %v", cur.ID, err)
				continue
			}
		}

		action, status := forwardActionPause, 0
		var prepErr error
		if reason == model.ForwardPauseReasonNone {
			if cur.PauseReason != model.ForwardPauseReasonQuota && cur.PausePending == 0 && cur.ResumePending == 0 {
				continue
			}
			action, status = forwardActionResume, 1
			if cur.ResumePending == 0 {
				if err := h.repo.MarkForwardResumePending(cur.ID, now); err != nil {
					log.Printf("apply %s forward=%d user=%d: %v", action, cur.ID, cur.UserID, err)
					continue
				}
			}
			if _, err := h.prepareForwardForRuntime(cur); err != nil {
				prepErr = err
			}
		} else {
			if cur.Status == 0 && cur.PausePending == 0 && cur.ResumePending == 0 {
				continue
			}
			if cur.PausePending == 0 || reason != cur.PauseReason {
				if err := h.repo.MarkForwardPausePending(cur.ID, reason, now); err != nil {
					log.Printf("apply %s forward=%d user=%d: %v", action, cur.ID, cur.UserID, err)
					continue
				}
				if reason == model.ForwardPauseReasonQuota && cur.Status == 1 && cur.PausePending == 0 {
					quotaTriggered = true
				}
			}
		}

		ports, err := h.listForwardPorts(cur.ID)
		if err != nil {
			log.Printf("apply %s forward=%d user=%d: %v", action, cur.ID, cur.UserID, err)
			continue
		}
		nodeIDs := forwardPortNodeIDs(ports)
		for _, nid := range nodeIDs {
			if _, ok := seenNodes[nid]; !ok {
				seenNodes[nid] = struct{}{}
				allNodeIDs = append(allNodeIDs, nid)
			}
		}
		plans = append(plans, autoForwardReconcilePlan{
			forward: cur,
			action:  action,
			status:  status,
			reason:  reason,
			nodeIDs: nodeIDs,
			prepErr: prepErr,
		})
	}
	if len(plans) == 0 {
		return quotaTriggered
	}

	nodeErrors := make(map[int64]error, len(allNodeIDs))
	for _, nodeID := range allNodeIDs {
		warning, _, err := h.syncSingleRealmNode(nodeID, realmRenderOptions{})
		if err != nil {
			nodeErrors[nodeID] = err
		} else if warning != "" {
			nodeErrors[nodeID] = errors.New(warning)
		}
	}

	for _, plan := range plans {
		if plan.prepErr != nil {
			log.Printf("apply %s forward=%d user=%d: %v", plan.action, plan.forward.ID, plan.forward.UserID, plan.prepErr)
			continue
		}
		var failures []error
		for _, nid := range plan.nodeIDs {
			if err := nodeErrors[nid]; err != nil {
				failures = append(failures, err)
			}
		}
		if len(failures) > 0 {
			log.Printf("apply %s forward=%d user=%d: %v", plan.action, plan.forward.ID, plan.forward.UserID, errors.Join(failures...))
			continue
		}
		if err := h.repo.UpdateForwardStatusWithReason(plan.forward.ID, plan.status, plan.reason, now); err != nil {
			log.Printf("apply %s forward=%d user=%d: %v", plan.action, plan.forward.ID, plan.forward.UserID, err)
		}
	}
	return quotaTriggered
}

func (h *Handler) retryPendingPauseForwards() {
	h.retryPendingForwards(false)
}

func (h *Handler) retryPendingResumeForwards() {
	h.retryPendingForwards(true)
}

func (h *Handler) retryPendingForwards(resume bool) {
	if h == nil || h.repo == nil || h.wsServer == nil {
		return
	}
	var pending []forwardRecord
	var err error
	if resume {
		pending, err = h.repo.ListPendingResumeForwards()
	} else {
		pending, err = h.repo.ListPendingPauseForwards()
	}
	if err != nil {
		log.Printf("list pending forwards: %v", err)
		return
	}
	if len(pending) == 0 {
		return
	}
	h.quotaControlMu.Lock()
	defer h.quotaControlMu.Unlock()
	h.reconcileAutoForwardsLocked(pending, nil, resume, !resume)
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

func (h *Handler) resumeUserPausedForwards(userID int64) {
	h.resumeUserPausedForwardsOnTunnel(userID, 0)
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

func (h *Handler) deleteUserAndForwards(userID int64) ([]int64, error) {
	h.quotaControlMu.Lock()
	defer h.quotaControlMu.Unlock()
	h.forwardPortMu.Lock()
	defer h.forwardPortMu.Unlock()

	// Block creation between the quota check and insert. Reserve existing
	// rules so a concurrent edit cannot put ports back after the deletion.
	ids, err := h.repo.ListForwardIDsByUser(userID)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if !h.beginForwardSave(id) {
			return nil, errForwardSaveBusy
		}
		defer h.finishForwardSave(id)
	}
	return h.repo.DeleteUserCascade(userID)
}

// Cleanup is durable at this point. Give healthy nodes a chance to ACK now
// without making the HTTP response wait through multiple agent timeouts.
func (h *Handler) flushDeletedUserNodes(nodeIDs []int64) bool {
	if len(nodeIDs) == 0 {
		return true
	}
	done := make(chan bool, 1)
	go func() {
		complete := true
		for _, nodeID := range nodeIDs {
			if err := h.flushForwardCleanups(nodeID); err != nil {
				complete = false
				log.Printf("user deletion cleanup pending node=%d err=%v", nodeID, err)
			}
		}
		done <- complete
	}()
	select {
	case complete := <-done:
		return complete
	case <-time.After(5 * time.Second):
		return false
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
	if !security.ValidUsername(username) {
		response.WriteJSON(w, response.ErrDefault("用户名不能为空且不超过 100 个字符"))
		return
	}
	if err := security.ValidateNewPassword(req.Pwd); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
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
		writeInternalError(w, "user/create:query", err)
		return
	}
	if existing != nil {
		response.WriteJSON(w, response.ErrDefault("用户名已存在"))
		return
	}
	pwdHash, err := security.HashPassword(req.Pwd)
	if err != nil {
		writeInternalError(w, "user/create:hash", err)
		return
	}
	status := 1
	if req.Status != nil && *req.Status == 0 {
		status = 0
	}
	flow, flowMiB := normalizeUserFlowQuota(req.Flow, req.FlowMiB)
	now := time.Now().UnixMilli()
	var (
		userID      int64
		businessErr error
	)
	txErr := h.repo.Transaction(func(tx *repo.Repository) error {
		dup, err := tx.GetUserByUsername(username)
		if err != nil {
			return err
		}
		if dup != nil {
			businessErr = errors.New("用户名已存在")
			return businessErr
		}
		id, err := tx.CreateUser(username, pwdHash, 1, req.ExpTime, flow, req.FlowResetTime, req.Num, status, now, flowMiB)
		if err != nil {
			return err
		}
		if req.TunnelIDs != nil {
			if err := tx.ReplaceUserTunnels(id, *req.TunnelIDs); err != nil {
				if errors.Is(err, repo.ErrTunnelNotFound) {
					businessErr = err
				}
				return err
			}
		}
		userID = id
		return nil
	})
	if txErr != nil {
		if businessErr != nil {
			response.WriteJSON(w, response.ErrDefault(businessErr.Error()))
			return
		}
		writeInternalError(w, "user/create:tx", txErr)
		return
	}
	response.WriteJSON(w, response.OK(map[string]interface{}{"id": userID}))
}

func updatedLimitStatus(current int, requested *int) int {
	if requested == nil {
		return current
	}
	if *requested == 0 {
		return 0
	}
	return 1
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
		writeInternalError(w, "user/update:get", err)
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
	if !security.ValidUsername(username) {
		response.WriteJSON(w, response.ErrDefault("用户名不能为空且不超过 100 个字符"))
		return
	}
	taken, err := h.repo.UsernameExistsExceptID(username, existing.ID)
	if err != nil {
		writeInternalError(w, "user/update:exists", err)
		return
	}
	if taken {
		response.WriteJSON(w, response.ErrDefault("用户名已存在"))
		return
	}
	var pwdHash string
	if req.Pwd != "" {
		if err := security.ValidateNewPassword(req.Pwd); err != nil {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
		pwdHash, err = security.HashPassword(req.Pwd)
		if err != nil {
			writeInternalError(w, "user/update:hash", err)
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
	flow, flowMiB := normalizeUserFlowQuota(req.Flow, req.FlowMiB)

	var (
		renewed        []forwardRecord
		pauseReason    string
		quotaTriggered bool
		businessErr    error
		txErr          error
	)
	func() {
		h.quotaControlMu.Lock()
		defer h.quotaControlMu.Unlock()
		h.forwardPortMu.Lock()
		now := time.Now().UnixMilli()

		txErr = h.repo.Transaction(func(tx *repo.Repository) error {
			cur, err := tx.GetUserByID(req.ID)
			if err != nil {
				return err
			}
			if cur == nil {
				businessErr = errors.New("用户不存在")
				return businessErr
			}
			if cur.RoleID == 0 {
				businessErr = errors.New("不能在此修改管理员账号")
				return businessErr
			}
			dup, err := tx.UsernameExistsExceptID(username, cur.ID)
			if err != nil {
				return err
			}
			if dup {
				businessErr = errors.New("用户名已存在")
				return businessErr
			}
			nextStatus := updatedLimitStatus(cur.Status, req.Status)
			if err := tx.UpdateUser(cur.ID, username, pwdHash, req.ExpTime, flow, flowMiB, req.FlowResetTime, req.Num, nextStatus, now); err != nil {
				return err
			}
			if req.TunnelIDs != nil {
				if err := tx.ReplaceUserTunnels(cur.ID, *req.TunnelIDs); err != nil {
					if errors.Is(err, repo.ErrTunnelNotFound) {
						businessErr = err
					}
					return err
				}
			}
			saved, err := tx.GetUserByID(cur.ID)
			if err != nil {
				return err
			}
			if isUserForwardExpired(cur, now) && !isUserForwardExpired(saved, now) {
				renewed, err = tx.QueueExpiredForwardResumes(cur.ID, 0, now)
				if err != nil {
					return err
				}
			}
			pauseReason = userPauseReason(saved, now)
			if pauseReason != model.ForwardPauseReasonNone {
				// This edit pre-marks all pauses in the transaction, before
				// reconciliation can distinguish a new pause from a retry.
				cfg := h.telegram.active.Load()
				if pauseReason == model.ForwardPauseReasonQuota && cfg != nil && cfg.Enabled && cfg.Alerts.QuotaExhausted {
					// A notification lookup must never block enforcement.
					active, err := tx.HasUnpausedUserForward(cur.ID)
					quotaTriggered = err == nil && active
				}
				return tx.MarkUserActiveForwardsPausePending(cur.ID, pauseReason, now)
			}
			return nil
		})
		h.forwardPortMu.Unlock()
		if txErr != nil {
			return
		}
		if quotaTriggered {
			h.notifyQuotaExhausted(req.ID, 0)
		}
		if pauseReason != model.ForwardPauseReasonNone {
			h.pauseUserActiveForwardsWithReason(req.ID, pauseReason)
		} else {
			h.reconcileAutoForwardsLocked(renewed, nil, true, false)
		}
	}()
	if txErr != nil {
		if businessErr != nil {
			response.WriteJSON(w, response.ErrDefault(businessErr.Error()))
			return
		}
		writeInternalError(w, "user/update:tx", txErr)
		return
	}

	if req.TunnelIDs != nil {
		h.retryForwardCleanups()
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
	nodeIDs, err := h.deleteUserAndForwards(id)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if !h.flushDeletedUserNodes(nodeIDs) {
		response.WriteJSON(w, response.OK(map[string]any{
			"warnings": []string{"用户已删除，部分服务器的转发监听尚未清理，系统将自动重试。"},
		}))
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
		writeInternalError(w, "user/reset:get", err)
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
