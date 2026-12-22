package handler

import (
	"errors"
	"log"
	"net/http"
	"time"

	"go-backend/internal/http/response"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

type loginAttempt struct {
	model.LoginEvent
	adminName string
}

func (h *Handler) newLoginAttempt(r *http.Request, method string) *loginAttempt {
	ip := clientIPFromRequest(r, h.trustedProxies...)
	if ip == "" {
		ip = "unknown"
	}
	return &loginAttempt{LoginEvent: model.LoginEvent{IP: ip, Method: method, Result: "system", Reason: "internal"}}
}
func (a *loginAttempt) identify(id int64, role int, name string) {
	a.UserID = id
	if role == 0 {
		a.adminName = truncateRunes(name, 100)
	}
}
func (a *loginAttempt) result(result, reason string) { a.Result, a.Reason = result, reason }

func (h *Handler) finishLogin(a *loginAttempt, r *http.Request) {
	if a.Result == "" {
		return
	}
	// Success has already been written with the session.
	if a.Result != "success" {
		a.At = time.Now().UnixMilli()
		if err := h.repo.RecordLogin(a.LoginEvent); err != nil {
			log.Print("登录事件记录失败")
		}
	}
	h.enqueueLogin(a, r.UserAgent())
}

func (h *Handler) loginStats(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost || !isAdminRequest(r) {
		response.WriteJSON(w, response.Err(403, "仅管理员可查询登录统计"))
		return
	}
	var query repo.LoginQuery
	if err := decodeJSONWithLimit(r.Body, &query, 4096); err != nil {
		response.WriteJSON(w, response.ErrDefault("查询参数错误"))
		return
	}
	report, err := h.repo.LoginStats(query)
	if errors.Is(err, repo.ErrLoginFilter) {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if err != nil {
		writeInternalError(w, "login/stats", err)
		return
	}
	response.WriteJSON(w, response.OK(report))
}
