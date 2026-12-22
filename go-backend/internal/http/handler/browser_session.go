package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go-backend/internal/auth"
	"go-backend/internal/http/middleware"
	"go-backend/internal/http/response"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

func (h *Handler) BrowserClaims(hash string) (auth.Claims, bool) {
	return h.repo.BrowserClaims(hash)
}

func setBrowserCookie(w http.ResponseWriter, value string, maxAge int) {
	if value == "" {
		maxAge = -1
	} else if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(w, &http.Cookie{Name: auth.BrowserCookie, Value: value, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

func browserInfo(uid int64, role int, name string, required bool, expires int64) map[string]any {
	return map[string]any{"userId": uid, "role_id": role, "name": name, "requirePasswordChange": required, "expiresAt": expires}
}

func (h *Handler) loginBrowser(w http.ResponseWriter, r *http.Request, uid int64, role int, name string, version int64, required bool, attempt *loginAttempt) {
	token := auth.OpaqueID()
	now := time.Now()
	old := auth.CookieDigest(r, h.jwtSecret)
	s := model.BrowserSession{Hash: auth.SessionDigest(token, h.jwtSecret), DeviceID: auth.OpaqueID(), UserID: uid, RoleID: role, Version: version, Agent: truncateRunes(r.UserAgent(), 240), CreatedAtMs: now.UnixMilli(), ActiveAtMs: now.UnixMilli(), ExpiresAtMs: now.Add(auth.BrowserLifetime).UnixMilli()}
	success := attempt.LoginEvent
	success.At, success.Result, success.Reason = now.UnixMilli(), "success", "session"
	if err := h.repo.CreateLoginSession(&s, old, &success); err != nil {
		attempt.result("system", "session_write")
		response.WriteJSON(w, response.ErrDefault("登录状态已变化，请重新登录"))
		return
	}
	attempt.LoginEvent = success
	setBrowserCookie(w, token, int(auth.BrowserLifetime.Seconds()))
	response.WriteJSON(w, response.OK(browserInfo(uid, role, name, required, s.ExpiresAtMs)))
}

func (h *Handler) browserSession(w http.ResponseWriter, r *http.Request) {
	claims, ok := r.Context().Value(middleware.ClaimsContextKey).(auth.Claims)
	if !ok || claims.SessionHash == "" || r.Method != http.MethodPost {
		response.WriteJSON(w, response.Err(403, "请使用网页会话"))
		return
	}
	id, _ := strconv.ParseInt(claims.Sub, 10, 64)
	now := time.Now().UnixMilli()
	action := strings.TrimPrefix(r.URL.Path, "/api/v1/session/")
	var err error
	switch action {
	case "current":
		user, e := h.repo.GetUserByID(id)
		if e != nil || user == nil || !claims.MatchesCredentialVersion(user.PasswordChangedAt) {
			response.WriteJSON(w, response.Err(401, "未登录或token已过期"))
			return
		}
		response.WriteJSON(w, response.OK(browserInfo(id, user.RoleID, user.User, user.MustChangePassword != 0, claims.Exp*1000)))
		return
	case "list":
		devices, e := h.repo.ListBrowserSessions(id, *claims.CredentialVersion, now)
		if e != nil {
			writeInternalError(w, "session/list", e)
			return
		}
		list := make([]map[string]any, 0, len(devices))
		for _, s := range devices {
			list = append(list, map[string]any{"deviceId": s.DeviceID, "current": s.Hash == claims.SessionHash, "agent": s.Agent, "createdAt": s.CreatedAtMs, "lastActive": s.ActiveAtMs, "expiresAt": s.ExpiresAtMs})
		}
		response.WriteJSON(w, response.OK(list))
		return
	case "activity":
		err = h.repo.TouchBrowserSession(claims.SessionHash, now)
		if errors.Is(err, repo.ErrCredentialsChanged) {
			response.WriteJSON(w, response.Err(401, "未登录或token已过期"))
			return
		}
	case "revoke", "logout", "logout-all":
		var req struct {
			DeviceID string `json:"deviceId"`
		}
		if action == "revoke" && (decodeJSON(r.Body, &req) != nil || len(req.DeviceID) != 43) {
			response.WriteJSON(w, response.ErrDefault("请选择登录设备"))
			return
		}
		err = h.repo.RevokeBrowserSession(id, claims.SessionHash, req.DeviceID, action == "logout-all")
		if err == nil {
			if action != "revoke" {
				setBrowserCookie(w, "", -1)
			}
			h.wsServer.CloseRevoked(id)
		}
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		writeInternalError(w, "session", err)
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}
