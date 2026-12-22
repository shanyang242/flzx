package middleware

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go-backend/internal/auth"
	"go-backend/internal/authtest"
	"go-backend/internal/http/response"
)

func TestBrowserSessionRechecksAccount(t *testing.T) {
	const secret = "unit-test-secret"
	token := auth.OpaqueID()
	issued := time.Now().UnixMilli()
	version := issued - 1
	for _, tc := range []struct {
		name  string
		state *auth.UserAuthState
		err   error
		want  int
	}{
		{"current", &auth.UserAuthState{ID: 1, Status: 1, PasswordChangedAt: version}, nil, 0},
		{"password changed", &auth.UserAuthState{ID: 1, Status: 1, PasswordChangedAt: issued + 1}, nil, 401},
		{"changed at issuance millisecond", &auth.UserAuthState{ID: 1, Status: 1, PasswordChangedAt: issued}, nil, 401},
		{"disabled", &auth.UserAuthState{ID: 1, Status: 0, PasswordChangedAt: version}, nil, 401},
		{"role changed", &auth.UserAuthState{ID: 1, Status: 1, RoleID: 1, PasswordChangedAt: version}, nil, 401},
		{"missing user", nil, nil, 401},
		{"lookup error", nil, errors.New("boom"), 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wrapped := BrowserSession(AuthOptions{
				SessionSecret: secret,
				BrowserClaims: func(hash string) (auth.Claims, bool) {
					return auth.Claims{Sub: "1", SessionHash: hash, CredentialVersion: &version}, hash == auth.SessionDigest(token, secret)
				},
				GetUserAuthState: func(int64) (*auth.UserAuthState, error) { return tc.state, tc.err },
			})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				response.WriteJSON(w, response.OK("pass"))
			}))
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tunnel/list", nil)
			authtest.Browser(req, token)
			res := httptest.NewRecorder()
			wrapped.ServeHTTP(res, req)
			if tc.want == 0 {
				assertCode(t, res, 0)
			} else {
				assertAuthDenied(t, res)
			}
		})
	}
}

func TestShouldSkipDoesNotBypassConfigGet(t *testing.T) {
	if shouldSkip("/api/v1/config/get") {
		t.Fatal("expected /api/v1/config/get to require auth")
	}
}

func TestShouldSkipBypassesPublicConfigGet(t *testing.T) {
	if !shouldSkip("/api/v1/public/config/get") {
		t.Fatal("expected /api/v1/public/config/get to remain public")
	}
}

func assertCode(t *testing.T, rec *httptest.ResponseRecorder, expected int) {
	t.Helper()
	var out response.R
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.Code != expected {
		t.Fatalf("expected code %d, got %d", expected, out.Code)
	}
}

func assertAuthDenied(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	assertCodeMsg(t, rec, 401, "无效的token或token已过期")
}

func assertCodeMsg(t *testing.T, rec *httptest.ResponseRecorder, expectedCode int, expectedMsg string) {
	t.Helper()
	var out response.R
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.Code != expectedCode || out.Msg != expectedMsg {
		t.Fatalf("expected (%d,%q), got (%d,%q)", expectedCode, expectedMsg, out.Code, out.Msg)
	}
}

func TestSessionNonAdminAllowlist(t *testing.T) {
	secret := "unit-test-secret"
	token := auth.OpaqueID()
	version := int64(0)
	wrapped := BrowserSession(AuthOptions{
		SessionSecret: secret,
		BrowserClaims: func(hash string) (auth.Claims, bool) {
			return auth.Claims{Sub: "2", RoleID: 1, SessionHash: hash, CredentialVersion: &version}, hash == auth.SessionDigest(token, secret)
		},
		GetUserAuthState: func(userID int64) (*auth.UserAuthState, error) {
			return &auth.UserAuthState{ID: userID, RoleID: 1, Status: 1}, nil
		},
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response.WriteJSON(w, response.OK("pass"))
	}))
	// User-scoped path is allowed.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/forward/list", nil)
	authtest.Browser(req, token)
	res := httptest.NewRecorder()
	wrapped.ServeHTTP(res, req)
	assertCodeMsg(t, res, 0, "操作成功")

	// Admin-only path is refused.
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/user/list", nil)
	authtest.Browser(req2, token)
	res2 := httptest.NewRecorder()
	wrapped.ServeHTTP(res2, req2)
	assertCodeMsg(t, res2, 403, "权限不足")
}
