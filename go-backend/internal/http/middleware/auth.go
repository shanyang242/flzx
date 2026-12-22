package middleware

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"go-backend/internal/auth"
	"go-backend/internal/http/response"
)

type contextKey string

const ClaimsContextKey contextKey = "claims"

type AuthOptions struct {
	SessionSecret    string
	BrowserClaims    func(string) (auth.Claims, bool)
	GetUserAuthState func(userID int64) (*auth.UserAuthState, error)
}

func BrowserSession(opts AuthOptions) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/api/") {
				next.ServeHTTP(w, r)
				return
			}

			// CORS checks the origin before this middleware. Login, including its
			// second step, must pass the same browser checks before consuming codes.
			origin := r.Header.Get("Origin")
			browser := r.Header.Get(auth.BrowserHeader) == "1"
			login := r.URL.Path == "/api/v1/user/login" || r.URL.Path == "/api/v1/user/login/totp"
			if browser || login {
				w.Header().Set("Cache-Control", "no-store")
				if !browser || len(r.Header.Values(auth.BrowserHeader)) != 1 || r.Method != http.MethodPost ||
					origin == "" || len(r.Header.Values("Origin")) != 1 || len(r.Header.Values("Authorization")) != 0 {
					response.WriteJSONStatus(w, http.StatusForbidden, response.Err(403, "请从面板页面发起请求"))
					return
				}
			}
			if login || shouldSkip(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}

			var claims auth.Claims
			var ok bool
			if browser && opts.BrowserClaims != nil {
				claims, ok = opts.BrowserClaims(auth.CookieDigest(r, opts.SessionSecret))
			}
			if !ok || claims.SessionHash == "" {
				if allowsOptionalAuth(r.URL.Path) {
					next.ServeHTTP(w, r)
					return
				}
				if !browser && len(r.Header.Values("Authorization")) == 0 {
					response.WriteJSON(w, response.Err(401, "未登录或token已过期"))
					return
				}
				response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
				return
			}

			if opts.GetUserAuthState != nil {
				userID, err := strconv.ParseInt(claims.Sub, 10, 64)
				if err != nil {
					if allowsOptionalAuth(r.URL.Path) {
						next.ServeHTTP(w, r)
						return
					}
					response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
					return
				}
				state, err := opts.GetUserAuthState(userID)
				if err != nil || state == nil || state.Status != 1 || state.RoleID != claims.RoleID || !claims.MatchesCredentialVersion(state.PasswordChangedAt) {
					if allowsOptionalAuth(r.URL.Path) {
						next.ServeHTTP(w, r)
						return
					}
					response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
					return
				}
				if state.MustChangePassword && !allowsDuringPasswordChange(r.URL.Path) {
					response.WriteJSON(w, response.Err(403, "请先修改默认用户名和密码"))
					return
				}
			}

			if claims.RoleID != 0 && !allowsNonAdmin(r.URL.Path) {
				response.WriteJSON(w, response.Err(403, "权限不足"))
				return
			}

			ctx := context.WithValue(r.Context(), ClaimsContextKey, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func allowsNonAdmin(path string) bool {
	switch path {
	case "/api/v1/totp/status", "/api/v1/totp/begin", "/api/v1/totp/confirm", "/api/v1/totp/cancel", "/api/v1/totp/disable",
		"/api/v1/session/current", "/api/v1/session/list", "/api/v1/session/activity", "/api/v1/session/revoke", "/api/v1/session/logout", "/api/v1/session/logout-all",
		"/api/v1/config/get",
		"/api/v1/user/updatePassword",
		"/api/v1/user/package",
		"/api/v1/tunnel/user/tunnel",
		"/api/v1/forward/list",
		"/api/v1/forward/create",
		"/api/v1/forward/update",
		"/api/v1/forward/delete",
		"/api/v1/forward/force-delete",
		"/api/v1/forward/pause",
		"/api/v1/forward/resume",
		"/api/v1/forward/diagnose",
		"/api/v1/forward/diagnose/stream",
		"/api/v1/forward/update-order",
		"/api/v1/forward/batch-delete",
		"/api/v1/forward/batch-pause",
		"/api/v1/forward/batch-resume",
		"/api/v1/forward/batch-redeploy",
		"/api/v1/forward/batch-change-tunnel":
		return true
	default:
		return false
	}
}

func allowsDuringPasswordChange(path string) bool {
	return path == "/api/v1/user/updatePassword" || path == "/api/v1/session/current" || path == "/api/v1/session/logout" || path == "/api/v1/session/activity"
}

func allowsOptionalAuth(path string) bool {
	return path == "/api/v1/config/get"
}

func shouldSkip(path string) bool {
	switch {
	case path == "/flow/test":
		return true
	case path == "/api/v1/captcha/check":
		return true
	case path == "/api/v1/config/get":
		return false
	case path == "/api/v1/public/config/get":
		return true
	default:
		return false
	}
}
