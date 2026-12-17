package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go-backend/internal/auth"
	"go-backend/internal/http/middleware"
	"go-backend/internal/http/response"
	"go-backend/internal/store/repo"
)

func TestPublicConfigGetAllowsBrandKeys(t *testing.T) {
	router, r := setupConfigAccessTestRouter(t)
	seedConfigValue(t, r, "app_name", "FLZX Brand")
	seedConfigValue(t, r, "app_logo", "logo-data")
	seedConfigValue(t, r, "app_favicon", "favicon-data")
	seedConfigValue(t, r, "app_bg_image", "bg-data")
	seedConfigValue(t, r, "app_bg_image_light", "light-bg-data")
	seedConfigValue(t, r, "app_bg_image_dark", "dark-bg-data")
	seedConfigValue(t, r, "cloudflare_site_key", "site-key")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/public/config/get", bytes.NewBufferString(`{"name":"app_name"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()

	router.ServeHTTP(resp, req)

	assertHandlerCode(t, resp, 0)
	for name, want := range map[string]string{
		"app_bg_image_light": "light-bg-data",
		"app_bg_image_dark":  "dark-bg-data",
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/public/config/get", bytes.NewBufferString(`{"name":"`+name+`"}`))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		assertHandlerConfigValue(t, resp, name, want)
	}
}

func TestPublicBrandConfigReturnsSavedValues(t *testing.T) {
	router, r := setupConfigAccessTestRouter(t)
	seedConfigValue(t, r, "app_name", "My Panel")
	seedConfigValue(t, r, "app_logo", "logo-data")
	seedConfigValue(t, r, "app_favicon", "favicon-data")
	seedConfigValue(t, r, "hide_footer_brand", "true")

	for name, want := range map[string]string{
		"app_name":          "My Panel",
		"app_logo":          "logo-data",
		"app_favicon":       "favicon-data",
		"hide_footer_brand": "true",
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/public/config/get", bytes.NewBufferString(`{"name":"`+name+`"}`))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		assertHandlerConfigValue(t, resp, name, want)
	}
}

func TestPublicConfigGetRejectsSensitiveKeys(t *testing.T) {
	router, _ := setupConfigAccessTestRouter(t)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/public/config/get", bytes.NewBufferString(`{"name":"jwt_secret"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()

	router.ServeHTTP(resp, req)

	assertHandlerCodeMsg(t, resp, 403, "禁止访问敏感配置")
}

func TestConfigGetAllowsPublicCloudflareSiteKeyWithoutAuthForCachedLoginPage(t *testing.T) {
	router, r := setupConfigAccessTestRouter(t)
	seedConfigValue(t, r, "cloudflare_site_key", "site-key")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/config/get", bytes.NewBufferString(`{"name":"cloudflare_site_key"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()

	router.ServeHTTP(resp, req)

	assertHandlerConfigValue(t, resp, "cloudflare_site_key", "site-key")
}

func TestConfigGetRejectsSensitiveKeysWithoutAuth(t *testing.T) {
	router, _ := setupConfigAccessTestRouter(t)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/config/get", bytes.NewBufferString(`{"name":"jwt_secret"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()

	router.ServeHTTP(resp, req)

	assertHandlerCodeMsg(t, resp, 403, "禁止访问敏感配置")
}

func TestConfigGetAllowsSensitiveKeysForAdmin(t *testing.T) {
	router, r := setupConfigAccessTestRouter(t)
	adminToken := mustGenerateConfigAccessToken(t, 1, "admin_user", 0)
	seedConfigValue(t, r, "jwt_secret", "jwt-secret")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/config/get", bytes.NewBufferString(`{"name":"jwt_secret"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", adminToken)
	resp := httptest.NewRecorder()

	router.ServeHTTP(resp, req)

	assertHandlerConfigValue(t, resp, "jwt_secret", "jwt-secret")
}

func TestConfigGetRestrictsNormalUserToExplicitAllowlist(t *testing.T) {
	router, r := setupConfigAccessTestRouter(t)
	if _, err := r.CreateUser("bob", "hashed", 1, 0, 100, 1, 10, 1, 1); err != nil {
		t.Fatalf("create bob: %v", err)
	}
	bob, err := r.GetUserByUsername("bob")
	if err != nil || bob == nil {
		t.Fatalf("lookup bob: %v", err)
	}
	userToken := mustGenerateConfigAccessToken(t, bob.ID, "bob", 1)

	seedConfigValue(t, r, "ip", "https://internal-panel.example:6365")
	seedConfigValue(t, r, "forward_group_order_map", `{"1":{}}`)
	seedConfigValue(t, r, "captcha_enabled", "true")
	seedConfigValue(t, r, "forward_compact_mode", "true")
	seedConfigValue(t, r, "app_name", "FLZX")

	for _, blocked := range []string{"ip", "forward_group_order_map", "captcha_enabled", "jwt_secret", "cloudflare_secret_key"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/config/get", bytes.NewBufferString(`{"name":"`+blocked+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", userToken)
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		assertHandlerCodeMsg(t, resp, 403, "禁止访问敏感配置")
	}

	for _, path := range []string{"node/list", "node/install", "config/list", "config/update", "config/update-single"} {
		out := postRawJSON(t, router, userToken, "/api/v1/"+path, `{"id":1}`)
		if out.Code != 403 || out.Data != nil {
			t.Errorf("ordinary user at %s: code=%d, want 403 without data", path, out.Code)
		}
	}

	for name, want := range map[string]string{
		"app_name":             "FLZX",
		"forward_compact_mode": "true",
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/config/get", bytes.NewBufferString(`{"name":"`+name+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", userToken)
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		assertHandlerConfigValue(t, resp, name, want)
	}
}

func TestConfigUpdateAllowsSensitiveKeysForAdmin(t *testing.T) {
	router, _ := setupConfigAccessTestRouter(t)
	adminToken := mustGenerateConfigAccessToken(t, 1, "admin_user", 0)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/config/update", bytes.NewBufferString(`{"jwt_secret":"rotated-secret"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", adminToken)
	resp := httptest.NewRecorder()

	router.ServeHTTP(resp, req)

	assertHandlerCode(t, resp, 0)
}

func TestConfigUpdateSingleAllowsSensitiveKeysForAdmin(t *testing.T) {
	router, _ := setupConfigAccessTestRouter(t)
	adminToken := mustGenerateConfigAccessToken(t, 1, "admin_user", 0)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/config/update-single", bytes.NewBufferString(`{"name":"jwt_secret","value":"rotated-secret"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", adminToken)
	resp := httptest.NewRecorder()

	router.ServeHTTP(resp, req)

	assertHandlerCode(t, resp, 0)
}

func TestConfigUpdateAllowsCloudflareSecretKeyWrite(t *testing.T) {
	router, r := setupConfigAccessTestRouter(t)
	adminToken := mustGenerateConfigAccessToken(t, 1, "admin_user", 0)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/config/update", bytes.NewBufferString(`{"cloudflare_secret_key":"turnstile-secret"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", adminToken)
	resp := httptest.NewRecorder()

	router.ServeHTTP(resp, req)

	assertHandlerCode(t, resp, 0)

	cfg, err := r.GetConfigByName("cloudflare_secret_key")
	if err != nil {
		t.Fatalf("get config: %v", err)
	}
	if cfg == nil || cfg.Value != "turnstile-secret" {
		t.Fatalf("expected cloudflare_secret_key to be updated, got %#v", cfg)
	}
}

func TestConfigUpdateSingleAllowsCloudflareSecretKeyWrite(t *testing.T) {
	router, r := setupConfigAccessTestRouter(t)
	adminToken := mustGenerateConfigAccessToken(t, 1, "admin_user", 0)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/config/update-single", bytes.NewBufferString(`{"name":"cloudflare_secret_key","value":"turnstile-secret"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", adminToken)
	resp := httptest.NewRecorder()

	router.ServeHTTP(resp, req)

	assertHandlerCode(t, resp, 0)

	cfg, err := r.GetConfigByName("cloudflare_secret_key")
	if err != nil {
		t.Fatalf("get config: %v", err)
	}
	if cfg == nil || cfg.Value != "turnstile-secret" {
		t.Fatalf("expected cloudflare_secret_key to be updated, got %#v", cfg)
	}
}

func TestConfigUpdateRejectsCleartextPanelAddress(t *testing.T) {
	router, r := setupConfigAccessTestRouter(t)
	adminToken := mustGenerateConfigAccessToken(t, 1, "admin_user", 0)

	for _, bad := range []string{"http://panel.example.com:6365", "ws://panel.example.com:6365"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/config/update", bytes.NewBufferString(`{"ip":"`+bad+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", adminToken)
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		assertHandlerCodeMsg(t, resp, -1, "面板后端地址仅支持 HTTPS/WSS 加密连接，禁止使用明文 HTTP/WS")
	}

	okReq := httptest.NewRequest(http.MethodPost, "/api/v1/config/update", bytes.NewBufferString(`{"ip":"panel.example.com:443"}`))
	okReq.Header.Set("Content-Type", "application/json")
	okReq.Header.Set("Authorization", adminToken)
	okResp := httptest.NewRecorder()
	router.ServeHTTP(okResp, okReq)
	assertHandlerCode(t, okResp, 0)
	if cfg, err := r.GetConfigByName("ip"); err != nil || cfg == nil || cfg.Value != "https://panel.example.com:443" {
		t.Fatalf("expected normalized https panel address, got %+v err=%v", cfg, err)
	}
}

func setupConfigAccessTestRouter(t *testing.T) (http.Handler, *repo.Repository) {
	t.Helper()
	r, err := repo.Open(t.TempDir() + "/config-access.db")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		_ = r.Close()
	})
	if err := r.SetUserMustChangePassword(1, false); err != nil {
		t.Fatalf("clear must_change_password: %v", err)
	}

	h := New(r, "unit-test-secret")
	mux := http.NewServeMux()
	h.Register(mux)
	wrapped := middleware.Recover(mux)
	wrapped = middleware.JWT(middleware.AuthOptions{JWTSecret: "unit-test-secret", GetUserAuthState: h.GetUserAuthState})(wrapped)
	wrapped = middleware.RequestLog(wrapped)
	wrapped = middleware.OriginPolicy{}.CORS(wrapped)
	return wrapped, r
}

func seedConfigValue(t *testing.T, r *repo.Repository, name, value string) {
	t.Helper()
	if err := r.DB().Exec(`INSERT INTO vite_config(name, value, time) VALUES(?, ?, 0) ON CONFLICT(name) DO UPDATE SET value = excluded.value, time = excluded.time`, name, value).Error; err != nil {
		t.Fatalf("seed config %s: %v", name, err)
	}
}

func mustGenerateConfigAccessToken(t *testing.T, userID int64, username string, roleID int) string {
	t.Helper()
	token, err := auth.GenerateToken(userID, username, roleID, "unit-test-secret")
	if err != nil {
		t.Fatalf("generate token: %v", err)
	}
	return token
}

func assertHandlerCode(t *testing.T, rec *httptest.ResponseRecorder, expected int) {
	t.Helper()
	var out response.R
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.Code != expected {
		t.Fatalf("expected code %d, got %d", expected, out.Code)
	}
}

func assertHandlerCodeMsg(t *testing.T, rec *httptest.ResponseRecorder, expectedCode int, expectedMsg string) {
	t.Helper()
	var out response.R
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.Code != expectedCode || out.Msg != expectedMsg {
		t.Fatalf("expected (%d,%q), got (%d,%q)", expectedCode, expectedMsg, out.Code, out.Msg)
	}
}

func assertHandlerConfigValue(t *testing.T, rec *httptest.ResponseRecorder, expectedName, expectedValue string) {
	t.Helper()
	var out struct {
		Code int `json:"code"`
		Data struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.Code != 0 {
		t.Fatalf("expected code 0, got %d", out.Code)
	}
	if out.Data.Name != expectedName || out.Data.Value != expectedValue {
		t.Fatalf("expected config (%q,%q), got (%q,%q)", expectedName, expectedValue, out.Data.Name, out.Data.Value)
	}
}

func TestPublicAndAuthEndpointsSanitizeInternalErrors(t *testing.T) {
	router, r := setupConfigAccessTestRouter(t)
	adminToken := mustGenerateConfigAccessToken(t, 1, "admin_user", 0)
	seedConfigValue(t, r, "app_name", "FLZX")

	if err := r.Close(); err != nil {
		t.Fatalf("close repo: %v", err)
	}

	assertNoDriverLeak := func(t *testing.T, label string, out response.R) {
		t.Helper()
		lower := strings.ToLower(out.Msg)
		for _, leaked := range []string{"sql:", "sqlite", "database is closed", "bcrypt"} {
			if strings.Contains(lower, leaked) {
				t.Fatalf("%s leaked internal error detail %q in msg=%q", label, leaked, out.Msg)
			}
		}
		if strings.TrimSpace(out.Msg) == "" || out.TS <= 0 {
			t.Fatalf("%s violated R envelope contract: %+v", label, out)
		}
	}

	unauthCases := []struct {
		name string
		path string
		body string
	}{
		{"public_config_get", "/api/v1/public/config/get", `{"name":"app_name"}`},
		{"optional_auth_config_get", "/api/v1/config/get", `{"name":"app_name"}`},
		{"captcha_check", "/api/v1/captcha/check", `{}`},
		{"user_login", "/api/v1/user/login", `{"username":"admin_user","password":"password123"}`},
	}

	for _, tc := range unauthCases {
		t.Run(tc.name, func(t *testing.T) {
			out := postRawJSON(t, router, "", tc.path, tc.body)
			if out.Code != -2 || out.Msg != response.InternalErrorMessage {
				t.Fatalf("%s: expected (-2,%q), got (%d,%q)", tc.name, response.InternalErrorMessage, out.Code, out.Msg)
			}
			assertNoDriverLeak(t, tc.name, out)
		})
	}

	// Full router updatePassword hits JWT middleware GetUserAuthState first and returns 401 without leaking SQL text.
	t.Run("update_password_via_router_closed_db", func(t *testing.T) {
		out := postRawJSON(t, router, adminToken, "/api/v1/user/updatePassword",
			`{"newUsername":"admin_next","currentPassword":"oldPassword1","newPassword":"newPassword1","confirmPassword":"newPassword1"}`)
		if out.Code != 401 && out.Code != -2 {
			t.Fatalf("expected code 401 or -2, got code=%d msg=%q", out.Code, out.Msg)
		}
		assertNoDriverLeak(t, "update_password_via_router_closed_db", out)
	})

	// Direct handler invocation after auth context injection hits handler storage error (-2) and must also sanitize msg.
	t.Run("update_password_handler_after_auth_closed_db", func(t *testing.T) {
		h := New(r, "unit-test-secret")
		req := httptest.NewRequest(http.MethodPost, "/api/v1/user/updatePassword",
			bytes.NewBufferString(`{"newUsername":"admin_next","currentPassword":"oldPassword1","newPassword":"newPassword1","confirmPassword":"newPassword1"}`))
		req.Header.Set("Content-Type", "application/json")
		ctx := context.WithValue(req.Context(), middleware.ClaimsContextKey, auth.Claims{
			Sub:    "1",
			User:   "admin_user",
			RoleID: 0,
		})
		rec := httptest.NewRecorder()
		h.updatePassword(rec, req.WithContext(ctx))
		var out response.R
		if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if out.Code != -2 || out.Msg != response.InternalErrorMessage {
			t.Fatalf("expected (-2,%q), got (%d,%q)", response.InternalErrorMessage, out.Code, out.Msg)
		}
		assertNoDriverLeak(t, "update_password_handler_after_auth_closed_db", out)
	})

	// Panic recovery middleware must not echo raw panic text to the client.
	t.Run("recover_middleware_sanitizes_panic", func(t *testing.T) {
		panicHandler := middleware.Recover(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			panic("sql: internal driver panic detail")
		}))
		rec := httptest.NewRecorder()
		panicHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/public/config/get", nil))
		var out response.R
		if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
			t.Fatalf("decode panic response: %v", err)
		}
		if out.Code != -2 || out.Msg != response.InternalErrorMessage {
			t.Fatalf("expected (-2,%q), got (%d,%q)", response.InternalErrorMessage, out.Code, out.Msg)
		}
		assertNoDriverLeak(t, "recover_middleware_sanitizes_panic", out)
	})
}
