package contract_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-backend/internal/auth"
	"go-backend/internal/authtest"
	"go-backend/internal/http/middleware"
	"go-backend/internal/http/response"
)

func TestSessionMiddlewareContracts(t *testing.T) {
	const secret = "unit-test-secret"
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response.WriteJSON(w, response.OK("pass"))
	})
	admin, user := auth.OpaqueID(), auth.OpaqueID()
	version := int64(0)
	wrapped := middleware.BrowserSession(middleware.AuthOptions{SessionSecret: secret,
		BrowserClaims: func(hash string) (auth.Claims, bool) {
			switch hash {
			case auth.SessionDigest(admin, secret):
				return auth.Claims{Sub: "1", SessionHash: hash, CredentialVersion: &version}, true
			case auth.SessionDigest(user, secret):
				return auth.Claims{Sub: "2", RoleID: 1, SessionHash: hash, CredentialVersion: &version}, true
			default:
				return auth.Claims{}, false
			}
		},
		GetUserAuthState: func(uid int64) (*auth.UserAuthState, error) {
			return &auth.UserAuthState{ID: uid, RoleID: int(uid - 1), Status: 1}, nil
		},
	})(next)
	for _, tc := range []struct {
		name, path, cookie string
		browser            bool
		code               int
		msg                string
	}{
		{"login without a prior session", "user/login", "", true, 0, "操作成功"},
		{"missing cookie", "tunnel/list", "", false, 401, "未登录或token已过期"},
		{"unknown cookie", "tunnel/list", auth.OpaqueID(), true, 401, "无效的token或token已过期"},
		{"current cookie", "tunnel/list", admin, true, 0, "操作成功"},
		{"non-admin", "config/update", user, true, 403, "权限不足"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/"+tc.path, nil)
			if tc.browser {
				authtest.Browser(req, tc.cookie)
			}
			res := httptest.NewRecorder()
			wrapped.ServeHTTP(res, req)
			assertCodeMsg(t, res, tc.code, tc.msg)
		})
	}
}

func TestLoginCookieValidatesThroughRouter(t *testing.T) {
	router, r := setupContractRouter(t, "contract-jwt-secret")
	seedBcryptUserWithStatus(t, r, 9110, "router-login-user", "router-login-pass", 1)

	body := bytes.NewBufferString(`{"username":"router-login-user","password":"router-login-pass","captchaId":""}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/user/login", body)
	authtest.Browser(req, "")
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	var out response.R
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode login response: %v", err)
	}
	if out.Code != 0 {
		t.Fatalf("expected login code 0, got %d (%s)", out.Code, out.Msg)
	}
	data, ok := out.Data.(map[string]interface{})
	if !ok {
		t.Fatalf("expected login data map, got %T", out.Data)
	}
	cookies := resp.Result().Cookies()
	if data["token"] != nil || len(cookies) != 1 || cookies[0].Name != auth.BrowserCookie {
		t.Fatal("expected only a browser session cookie")
	}

	checkReq := httptest.NewRequest(http.MethodPost, "/api/v1/tunnel/user/tunnel", nil)
	authtest.Browser(checkReq, cookies[0].Value)
	checkResp := httptest.NewRecorder()
	router.ServeHTTP(checkResp, checkReq)
	assertCode(t, checkResp, 0)
}

func TestLegacyMD5PasswordIsRejectedOnLogin(t *testing.T) {
	router, r := setupContractRouter(t, "contract-jwt-secret")
	if err := r.DB().Exec(`
		INSERT INTO user(id, user, pwd, role_id, exp_time, flow, in_flow, out_flow, flow_reset_time, num, created_time, updated_time, status, password_changed_at)
		VALUES(9101, 'legacy-md5-user', '3c85cdebade1c51cf64ca9f3c09d182d', 0, 2727251700000, 99999, 0, 0, 1, 99999, 1, 1, 1, 1)
	`).Error; err != nil {
		t.Fatalf("seed legacy md5 user: %v", err)
	}

	body := bytes.NewBufferString(`{"username":"legacy-md5-user","password":"admin_user","captchaId":""}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/user/login", body)
	authtest.Browser(req, "")
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()

	router.ServeHTTP(resp, req)
	assertCodeMsg(t, resp, -1, "账号或密码错误")
}

func TestDisabledUserIsRejectedOnLogin(t *testing.T) {
	router, r := setupContractRouter(t, "contract-jwt-secret")
	seedBcryptUserWithStatus(t, r, 9105, "disabled-user", "disabled-pass", 0)

	body := bytes.NewBufferString(`{"username":"disabled-user","password":"disabled-pass","captchaId":""}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/user/login", body)
	authtest.Browser(req, "")
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()

	router.ServeHTTP(resp, req)
	assertCodeMsg(t, resp, -1, "账号被停用")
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
