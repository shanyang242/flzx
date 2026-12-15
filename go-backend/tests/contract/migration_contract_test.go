package contract_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-backend/internal/auth"
	httpserver "go-backend/internal/http"
	"go-backend/internal/http/handler"
	"go-backend/internal/security"
	"go-backend/internal/store/repo"

	"gorm.io/gorm"
)

func TestCaptchaVerifyLoginContract(t *testing.T) {
	secret := "contract-jwt-secret"
	router, r := setupContractRouter(t, secret)
	adminUser, adminPwd, ok := r.InitialAdminCredentials()
	if !ok || adminPwd == "" {
		t.Fatalf("expected seeded initial admin credentials")
	}
	verifiedToken := ""

	if err := r.DB().Exec(`
		INSERT INTO vite_config(name, value, time)
		VALUES(?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET value = excluded.value, time = excluded.time
	`, "captcha_enabled", "true", time.Now().UnixMilli()).Error; err != nil {
		t.Fatalf("enable captcha: %v", err)
	}

	t.Run("login allowed when cloudflare keys are missing", func(t *testing.T) {
		body := bytes.NewBufferString(`{"username":"` + adminUser + `","password":"` + adminPwd + `","captchaId":""}`)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/user/login", body)
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()

		router.ServeHTTP(resp, req)

		assertCode(t, resp, 0)
	})

	t.Run("captcha verify remains compatible without cloudflare secret", func(t *testing.T) {
		verifyReq := httptest.NewRequest(http.MethodPost, "/api/v1/captcha/verify", bytes.NewBufferString(`{"id":"captcha-token-1","data":"ok"}`))
		verifyReq.Header.Set("Content-Type", "application/json")
		verifyResp := httptest.NewRecorder()

		router.ServeHTTP(verifyResp, verifyReq)

		var verifyOut struct {
			Success bool `json:"success"`
			Data    struct {
				ValidToken string `json:"validToken"`
			} `json:"data"`
		}
		if err := json.NewDecoder(verifyResp.Body).Decode(&verifyOut); err != nil {
			t.Fatalf("decode captcha verify response: %v", err)
		}
		if !verifyOut.Success || verifyOut.Data.ValidToken != "captcha-token-1" {
			t.Fatalf("unexpected captcha verify payload: success=%v token=%q", verifyOut.Success, verifyOut.Data.ValidToken)
		}

		verifiedToken = verifyOut.Data.ValidToken
	})

	if err := r.DB().Exec(`
		INSERT INTO vite_config(name, value, time)
		VALUES(?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET value = excluded.value, time = excluded.time
	`, "cloudflare_site_key", "test-site-key", time.Now().UnixMilli()).Error; err != nil {
		t.Fatalf("set cloudflare site key: %v", err)
	}
	if err := r.DB().Exec(`
		INSERT INTO vite_config(name, value, time)
		VALUES(?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET value = excluded.value, time = excluded.time
	`, "cloudflare_secret_key", "test-secret-key", time.Now().UnixMilli()).Error; err != nil {
		t.Fatalf("set cloudflare secret key: %v", err)
	}

	t.Run("login denied without verified captcha token", func(t *testing.T) {
		body := bytes.NewBufferString(`{"username":"` + adminUser + `","password":"` + adminPwd + `","captchaId":""}`)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/user/login", body)
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()

		router.ServeHTTP(resp, req)

		assertCodeMsg(t, resp, -1, "验证码校验失败")
	})

	for _, client := range []string{"api-client", "automation", "unknown-client"} {
		t.Run("client header cannot bypass captcha/"+client, func(t *testing.T) {
			body := bytes.NewBufferString(`{"username":"` + adminUser + `","password":"` + adminPwd + `","captchaId":""}`)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/login", body)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-FLZX-API-Client", client)
			resp := httptest.NewRecorder()

			router.ServeHTTP(resp, req)

			assertCodeMsg(t, resp, -1, "验证码校验失败")
		})
	}

	t.Run("captcha token is one-time and consumed by login", func(t *testing.T) {
		if strings.TrimSpace(verifiedToken) == "" {
			t.Fatalf("expected verified token from compatibility captcha verify")
		}

		loginBody := bytes.NewBufferString(`{"username":"` + adminUser + `","password":"` + adminPwd + `","captchaId":"` + verifiedToken + `"}`)
		loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/user/login", loginBody)
		loginReq.Header.Set("Content-Type", "application/json")
		loginReq.Header.Set("X-FLZX-API-Client", "api-client")
		loginResp := httptest.NewRecorder()
		router.ServeHTTP(loginResp, loginReq)
		assertCode(t, loginResp, 0)

		replayBody := bytes.NewBufferString(`{"username":"` + adminUser + `","password":"` + adminPwd + `","captchaId":"` + verifiedToken + `"}`)
		replayReq := httptest.NewRequest(http.MethodPost, "/api/v1/user/login", replayBody)
		replayReq.Header.Set("Content-Type", "application/json")
		replayReq.Header.Set("X-FLZX-API-Client", "api-client")
		replayResp := httptest.NewRecorder()
		router.ServeHTTP(replayResp, replayReq)
		assertCodeMsg(t, replayResp, -1, "验证码校验失败")
	})
}

func TestPublicConfigGetAndAuthConfigContract(t *testing.T) {
	router, r := setupContractRouter(t, "contract-jwt-secret")

	for name, value := range map[string]string{
		"app_name":              "FLZX Public",
		"app_logo":              "logo",
		"app_favicon":           "favicon",
		"app_bg_image":          "bg",
		"cloudflare_site_key":   "site-key",
		"cloudflare_secret_key": "secret-key",
		"jwt_secret":            "jwt-secret",
	} {
		if err := r.DB().Exec(`
			INSERT INTO vite_config(name, value, time)
			VALUES(?, ?, ?)
			ON CONFLICT(name) DO UPDATE SET value = excluded.value, time = excluded.time
		`, name, value, time.Now().UnixMilli()).Error; err != nil {
			t.Fatalf("seed config %s: %v", name, err)
		}
	}

	publicReq := httptest.NewRequest(http.MethodPost, "/api/v1/public/config/get", bytes.NewBufferString(`{"name":"app_name"}`))
	publicReq.Header.Set("Content-Type", "application/json")
	publicResp := httptest.NewRecorder()
	router.ServeHTTP(publicResp, publicReq)
	assertCode(t, publicResp, 0)

	secretReq := httptest.NewRequest(http.MethodPost, "/api/v1/public/config/get", bytes.NewBufferString(`{"name":"jwt_secret"}`))
	secretReq.Header.Set("Content-Type", "application/json")
	secretResp := httptest.NewRecorder()
	router.ServeHTTP(secretResp, secretReq)
	assertCodeMsg(t, secretResp, 403, "禁止访问敏感配置")

	configReq := httptest.NewRequest(http.MethodPost, "/api/v1/config/get", bytes.NewBufferString(`{"name":"cloudflare_site_key"}`))
	configReq.Header.Set("Content-Type", "application/json")
	configResp := httptest.NewRecorder()
	router.ServeHTTP(configResp, configReq)
	assertCode(t, configResp, 0)

	configSecretReq := httptest.NewRequest(http.MethodPost, "/api/v1/config/get", bytes.NewBufferString(`{"name":"jwt_secret"}`))
	configSecretReq.Header.Set("Content-Type", "application/json")
	configSecretResp := httptest.NewRecorder()
	router.ServeHTTP(configSecretResp, configSecretReq)
	assertCodeMsg(t, configSecretResp, 403, "禁止访问敏感配置")
}

func TestOpenAPISubStoreContracts(t *testing.T) {
	router, r := setupContractRouter(t, "contract-jwt-secret")

	const tunnelFlowGB = int64(500)
	const tunnelInFlow = int64(123)
	const tunnelOutFlow = int64(456)
	const tunnelExpTimeMs = int64(2727251700000)

	now := time.Now().UnixMilli()
	if err := r.DB().Exec(`INSERT INTO tunnel(name, traffic_ratio, type, flow, created_time, updated_time, status, in_ip, inx) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"contract-tunnel", 1.0, 1, 1, now, now, 1, nil, 0).Error; err != nil {
		t.Fatalf("insert tunnel: %v", err)
	}
	tunnelID := mustLastInsertID(t, r, "contract-tunnel")
	if err := r.DB().Exec(`INSERT INTO user_tunnel(user_id, tunnel_id, num, flow, in_flow, out_flow, flow_reset_time, exp_time, status) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		1, tunnelID, 99999, tunnelFlowGB, tunnelInFlow, tunnelOutFlow, 1, tunnelExpTimeMs, 1).Error; err != nil {
		t.Fatalf("insert user_tunnel: %v", err)
	}

	adminUser, adminPwd, _ := r.InitialAdminCredentials()

	t.Run("query password is rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/open_api/sub_store?user="+adminUser+"&pwd="+adminPwd, nil)
		resp := httptest.NewRecorder()

		router.ServeHTTP(resp, req)

		assertCode(t, resp, 400)
	})

	t.Run("default user subscription payload via POST", func(t *testing.T) {
		body := bytes.NewBufferString(`{"user":"` + adminUser + `","pwd":"` + adminPwd + `"}`)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/open_api/sub_store", body)
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()

		router.ServeHTTP(resp, req)

		bodyBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}

		expected := "upload=0; download=0; total=107373108658176; expire=2727251700"
		if string(bodyBytes) != expected {
			t.Fatalf("expected body %q, got %q", expected, string(bodyBytes))
		}
		if got := resp.Header().Get("subscription-userinfo"); got != expected {
			t.Fatalf("expected subscription-userinfo %q, got %q", expected, got)
		}
		if !strings.Contains(resp.Header().Get("Content-Type"), "text/plain") {
			t.Fatalf("expected text/plain content type, got %q", resp.Header().Get("Content-Type"))
		}
	})

	t.Run("tunnel scoped subscription payload via Basic Auth", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/open_api/sub_store?tunnel="+strconv.FormatInt(tunnelID, 10), nil)
		req.SetBasicAuth(adminUser, adminPwd)
		resp := httptest.NewRecorder()

		router.ServeHTTP(resp, req)

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}

		expected := "upload=123; download=456; total=536870912000; expire=2727251700"
		if string(body) != expected {
			t.Fatalf("expected body %q, got %q", expected, string(body))
		}
		if got := resp.Header().Get("subscription-userinfo"); got != expected {
			t.Fatalf("expected subscription-userinfo %q, got %q", expected, got)
		}
	})

	t.Run("invalid credentials returns contract error", func(t *testing.T) {
		body := bytes.NewBufferString(`{"user":"` + adminUser + `","pwd":"wrong"}`)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/open_api/sub_store", body)
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()

		router.ServeHTTP(resp, req)

		assertCodeMsg(t, resp, -1, "鉴权失败")
	})

	t.Run("missing tunnel returns contract error", func(t *testing.T) {
		body := bytes.NewBufferString(`{"user":"` + adminUser + `","pwd":"` + adminPwd + `","tunnel":"999999"}`)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/open_api/sub_store", body)
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()

		router.ServeHTTP(resp, req)

		assertCodeMsg(t, resp, -1, "隧道不存在")
	})
}

func TestLegacyPasswordMigratesOnSubStore(t *testing.T) {
	router, r := setupContractRouter(t, "contract-jwt-secret")
	legacyChangedAt := seedLegacyUser(t, r, 9102, "legacy-substore-user", "legacy-substore-pass")

	req := httptest.NewRequest(http.MethodGet, "/api/v1/open_api/sub_store", nil)
	req.SetBasicAuth("legacy-substore-user", "legacy-substore-pass")
	resp := httptest.NewRecorder()

	router.ServeHTTP(resp, req)

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	expected := "upload=0; download=0; total=107373108658176; expire=2727251700"
	if string(body) != expected {
		t.Fatalf("expected body %q, got %q", expected, string(body))
	}
	assertUserPasswordIsBcrypt(t, r, "legacy-substore-user", "legacy-substore-pass")
	if changedAt := mustQueryPasswordChangedAtByUsername(t, r, "legacy-substore-user"); changedAt <= legacyChangedAt {
		t.Fatalf("expected password_changed_at to advance on sub-store migration, got %d <= %d", changedAt, legacyChangedAt)
	}
}

func TestDisabledLegacyPasswordIsRejectedOnSubStoreWithoutMigration(t *testing.T) {
	router, r := setupContractRouter(t, "contract-jwt-secret")
	legacyChangedAt := seedLegacyUserWithStatus(t, r, 9106, "disabled-substore-user", "disabled-substore-pass", 0)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/open_api/sub_store", nil)
	req.SetBasicAuth("disabled-substore-user", "disabled-substore-pass")
	resp := httptest.NewRecorder()

	router.ServeHTTP(resp, req)
	assertCodeMsg(t, resp, -1, "账号被停用")

	user, err := r.GetUserByUsername("disabled-substore-user")
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if user == nil {
		t.Fatal("expected disabled user to exist")
	}
	if ok, migrated := security.VerifyPassword(user.Pwd, "disabled-substore-pass"); !ok || !migrated {
		t.Fatalf("expected disabled user to remain legacy MD5, got (%v,%v) with hash %q", ok, migrated, user.Pwd)
	}
	if changedAt := mustQueryPasswordChangedAtByUsername(t, r, "disabled-substore-user"); changedAt != legacyChangedAt {
		t.Fatalf("expected password_changed_at to remain unchanged, got %d want %d", changedAt, legacyChangedAt)
	}
}

func TestUpdatePasswordStoresStrongHash(t *testing.T) {
	router, r := setupContractRouter(t, "contract-jwt-secret")
	seedLegacyUser(t, r, 9104, "legacy-self-user", "legacy-self-pass")
	startedAt := time.Now().UnixMilli()
	token, err := auth.GenerateToken(9104, "legacy-self-user", 0, "contract-jwt-secret")
	if err != nil {
		t.Fatalf("generate token: %v", err)
	}

	body := bytes.NewBufferString(`{"newUsername":"self-updated-user","currentPassword":"legacy-self-pass","newPassword":"self-updated-pass","confirmPassword":"self-updated-pass"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/user/updatePassword", body)
	req.Header.Set("Authorization", token)
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()

	router.ServeHTTP(resp, req)
	assertCode(t, resp, 0)
	assertUserPasswordIsBcrypt(t, r, "self-updated-user", "self-updated-pass")
	if changedAt := mustQueryPasswordChangedAtByUsername(t, r, "self-updated-user"); changedAt < startedAt {
		t.Fatalf("expected password_changed_at to be updated on password change, got %d < %d", changedAt, startedAt)
	}
}

// Group, subscription, monitor-service, passkey, OAuth and announcement APIs remain removed.
func TestMultiUserAndLimitRoutesRemoved(t *testing.T) {
	secret := "contract-jwt-secret"
	router, _ := setupContractRouter(t, secret)

	token, err := auth.GenerateToken(1, "admin_user", 0, secret)
	if err != nil {
		t.Fatalf("generate token: %v", err)
	}
	for _, path := range []string{
		"/api/v1/user/quota/reset",
		"/api/v1/user/subscription/list", "/api/v1/user/subscriptions", "/api/v1/subscription/list", "/api/v1/subscription/group/list", "/api/v1/inbound/sub/info",
		"/api/v1/group/user/list", "/api/v1/group/tunnel/list", "/api/v1/group/permission/list",
		"/api/v1/monitor/permission/list", "/api/v1/monitor/access",
		"/api/v1/announcement/get", "/api/v1/announcement/update",
		"/api/v1/kernel/list", "/api/v1/inbound/list",
		"/api/v1/node/port-mux/list", "/api/v1/node/nftables/test",
		"/api/v1/node/latency/probe", "/api/v1/node/latency/targets", "/api/v1/node/latency/history",
		"/api/v1/node/route", "/api/v1/node/route/probe",
		"/api/v1/notify/test",
		"/api/v1/monitor/services/create", "/api/v1/monitor/services/update",
		"/api/v1/monitor/services/delete", "/api/v1/monitor/services/run",
		"/api/v1/user/login/methods",
		"/api/v1/user/passkey/status", "/api/v1/user/passkey/login/begin", "/api/v1/user/passkey/login/finish",
		"/api/v1/user/passkey/register/begin", "/api/v1/user/passkey/register/finish",
		"/api/v1/user/passkey/list", "/api/v1/user/passkey/delete",
		"/api/v1/user/github/status", "/api/v1/user/github/login/begin", "/api/v1/user/github/login/finish",
		"/api/v1/user/github/info", "/api/v1/user/github/bind/begin", "/api/v1/user/github/bind/finish", "/api/v1/user/github/unbind",
		"/api/v1/backup/export", "/api/v1/backup/import", "/api/v1/backup/restore",
		"/api/v1/api/v1/backup/export", "/api/v1/api/v1/backup/import", "/api/v1/api/v1/backup/restore",
		"/api/v1/backup/gist/status", "/api/v1/backup/gist/save", "/api/v1/backup/gist/upload",
		"/api/v1/backup/gist/versions", "/api/v1/backup/gist/restore",
		"/api/v1/system/version", "/api/v1/system/check-updates", "/api/v1/system/upgrade",
		"/api/v1/node/upgrade", "/api/v1/node/batch-upgrade", "/api/v1/node/rollback",
		"/api/v1/node/tune", "/api/v1/node/releases",
		"/api/v1/node/traffic/month", "/api/v1/node/traffic/history", "/api/v1/node/billing",
		"/api/v1/speed-limit/list", "/api/v1/speed-limit/create", "/api/v1/speed-limit/update", "/api/v1/speed-limit/delete",
		"/flow/upload", "/flow/upload/v2", "/flow/config",
	} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set("Authorization", token)
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		if resp.Code != http.StatusNotFound {
			t.Errorf("%s: expected status 404 after route removal, got %d", path, resp.Code)
		}
	}
	for _, path := range []string{
		"/api/v1/monitor/nodes", "/api/v1/monitor/nodes/1/metrics", "/api/v1/monitor/nodes/1/metrics/latest",
		"/api/v1/monitor/tunnels", "/api/v1/monitor/tunnels/quality",
		"/api/v1/monitor/tunnels/1/metrics", "/api/v1/monitor/tunnels/1/quality",
		"/api/v1/monitor/services", "/api/v1/monitor/services/latest-results",
		"/api/v1/monitor/services/limits", "/api/v1/monitor/services/1/results",
		"/api/v1/system/storage", "/api/v1/open_api/gh/shanyang242/flzx/releases/latest",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", token)
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		if resp.Code != http.StatusNotFound {
			t.Errorf("GET %s: expected status 404 after route removal, got %d", path, resp.Code)
		}
	}
}

func setupContractRouter(t *testing.T, jwtSecret string) (http.Handler, *repo.Repository) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "contract.db")
	r, err := repo.Open(dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		_ = r.Close()
	})
	if err := r.SetUserMustChangePassword(1, false); err != nil {
		t.Fatalf("clear must_change_password: %v", err)
	}

	h := handler.New(r, jwtSecret)
	return httpserver.NewRouter(h, jwtSecret), r
}

func assertConfigValue(t *testing.T, r *repo.Repository, name, want string) {
	t.Helper()
	cfg, err := r.GetConfigByName(name)
	if err != nil {
		t.Fatalf("get config %s: %v", name, err)
	}
	if cfg == nil || cfg.Value != want {
		t.Fatalf("expected config %s=%q, got %+v", name, want, cfg)
	}
}

func seedLegacyUser(t *testing.T, r *repo.Repository, id int64, username, password string) int64 {
	return seedLegacyUserWithStatus(t, r, id, username, password, 1)
}

func seedContractUser(t *testing.T, r *repo.Repository, id int64, username string, roleID, status int) int64 {
	t.Helper()
	now := time.Now().UnixMilli()
	passwordChangedAt := now - 10_000
	if err := r.DB().Exec(`
		INSERT INTO user(id, user, pwd, role_id, exp_time, flow, in_flow, out_flow, flow_reset_time, num, created_time, updated_time, status, password_changed_at)
		VALUES(?, ?, ?, ?, 2727251700000, 99999, 0, 0, 1, 99999, ?, ?, ?, ?)
	`, id, username, security.MD5("contract-pass"), roleID, now, now, status, passwordChangedAt).Error; err != nil {
		t.Fatalf("seed contract user %s: %v", username, err)
	}
	return passwordChangedAt
}

func seedLegacyUserWithStatus(t *testing.T, r *repo.Repository, id int64, username, password string, status int) int64 {
	t.Helper()
	now := time.Now().UnixMilli()
	legacyChangedAt := now - 10_000
	if err := r.DB().Exec(`
		INSERT INTO user(id, user, pwd, role_id, exp_time, flow, in_flow, out_flow, flow_reset_time, num, created_time, updated_time, status, password_changed_at)
		VALUES(?, ?, ?, 0, 2727251700000, 99999, 0, 0, 1, 99999, ?, ?, ?, ?)
	`, id, username, security.MD5(password), now, now, status, legacyChangedAt).Error; err != nil {
		t.Fatalf("seed legacy user %s: %v", username, err)
	}
	return legacyChangedAt
}

func mustQueryPasswordChangedAtByUsername(t *testing.T, r *repo.Repository, username string) int64 {
	t.Helper()
	return mustQueryInt64(t, r, `SELECT password_changed_at FROM user WHERE user = ?`, username)
}

func assertUserPasswordIsBcrypt(t *testing.T, r *repo.Repository, username, password string) {
	t.Helper()
	user, err := r.GetUserByUsername(username)
	if err != nil {
		t.Fatalf("get user %s: %v", username, err)
	}
	if user == nil {
		t.Fatalf("expected user %s to exist", username)
	}
	if ok, migrated := security.VerifyPassword(user.Pwd, password); !ok || migrated {
		t.Fatalf("expected bcrypt password for %s, got %q", username, user.Pwd)
	}
}

func TestOpenMigratesLegacyNodeDualStackColumns(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-2.0.7-beta.db")
	legacyDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}

	t.Cleanup(func() {
		_ = legacyDB.Close()
	})

	if _, err := legacyDB.Exec(`
		CREATE TABLE IF NOT EXISTS node (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name VARCHAR(100) NOT NULL,
			secret VARCHAR(100) NOT NULL,
			server_ip VARCHAR(100) NOT NULL,
			port TEXT NOT NULL,
			interface_name VARCHAR(200),
			version VARCHAR(100),
			http INTEGER NOT NULL DEFAULT 0,
			tls INTEGER NOT NULL DEFAULT 0,
			socks INTEGER NOT NULL DEFAULT 0,
			created_time INTEGER NOT NULL,
			updated_time INTEGER,
			status INTEGER NOT NULL,
			tcp_listen_addr VARCHAR(100) NOT NULL DEFAULT '[::]',
			udp_listen_addr VARCHAR(100) NOT NULL DEFAULT '[::]'
		)
	`); err != nil {
		t.Fatalf("create legacy node table: %v", err)
	}

	if _, err := legacyDB.Exec(`
		CREATE TABLE IF NOT EXISTS tunnel (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name VARCHAR(100) NOT NULL,
			traffic_ratio REAL NOT NULL DEFAULT 1.0,
			type INTEGER NOT NULL,
			protocol VARCHAR(10) NOT NULL DEFAULT 'tls',
			flow INTEGER NOT NULL,
			created_time INTEGER NOT NULL,
			updated_time INTEGER NOT NULL,
			status INTEGER NOT NULL,
			in_ip TEXT
		)
	`); err != nil {
		t.Fatalf("create legacy tunnel table: %v", err)
	}

	now := time.Now().UnixMilli()
	if _, err := legacyDB.Exec(`
		INSERT INTO node(name, secret, server_ip, port, interface_name, version, http, tls, socks, created_time, updated_time, status, tcp_listen_addr, udp_listen_addr)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, "legacy-node", "legacy-secret", "10.10.0.1", "10000-10010", "eth0", "v-old", 1, 1, 1, now, now, 1, "[::]", "[::]"); err != nil {
		t.Fatalf("seed legacy node row: %v", err)
	}

	r, err := repo.Open(dbPath)
	if err != nil {
		t.Fatalf("open migrated sqlite: %v", err)
	}
	t.Cleanup(func() {
		_ = r.Close()
	})

	nodes, err := r.ListNodes()
	if err != nil {
		t.Fatalf("list nodes after migration: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("expected 1 node after migration, got %d", len(nodes))
	}

	columns := readTableColumns(t, r.DB(), "node")

	for _, required := range []string{"server_ip_v4", "server_ip_v6", "inx", "extra_ips"} {
		if !columns[required] {
			t.Fatalf("expected node column %q to exist after migration", required)
		}
	}

	tunnelColumns := readTableColumns(t, r.DB(), "tunnel")
	for _, required := range []string{"inx", "ip_preference"} {
		if !tunnelColumns[required] {
			t.Fatalf("expected tunnel column %q to exist after migration", required)
		}
	}
}

func TestOpenMigratesVeryLegacyNodeAndTunnelColumns(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-1.x.db")
	legacyDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}

	t.Cleanup(func() {
		_ = legacyDB.Close()
	})

	if _, err := legacyDB.Exec(`
		CREATE TABLE IF NOT EXISTS node (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name VARCHAR(100) NOT NULL,
			secret VARCHAR(100) NOT NULL,
			server_ip VARCHAR(100) NOT NULL,
			port TEXT NOT NULL,
			interface_name VARCHAR(200),
			version VARCHAR(100),
			http INTEGER NOT NULL DEFAULT 0,
			tls INTEGER NOT NULL DEFAULT 0,
			socks INTEGER NOT NULL DEFAULT 0,
			created_time INTEGER NOT NULL,
			updated_time INTEGER,
			status INTEGER NOT NULL
		)
	`); err != nil {
		t.Fatalf("create very legacy node table: %v", err)
	}

	if _, err := legacyDB.Exec(`
		CREATE TABLE IF NOT EXISTS tunnel (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name VARCHAR(100) NOT NULL,
			traffic_ratio REAL NOT NULL DEFAULT 1.0,
			type INTEGER NOT NULL,
			protocol VARCHAR(10) NOT NULL DEFAULT 'tls',
			flow INTEGER NOT NULL,
			created_time INTEGER NOT NULL,
			updated_time INTEGER NOT NULL,
			status INTEGER NOT NULL,
			in_ip TEXT
		)
	`); err != nil {
		t.Fatalf("create very legacy tunnel table: %v", err)
	}

	now := time.Now().UnixMilli()
	if _, err := legacyDB.Exec(`
		INSERT INTO node(name, secret, server_ip, port, interface_name, version, http, tls, socks, created_time, updated_time, status)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, "legacy-node", "legacy-secret", "10.10.0.1", "10000-10010", "eth0", "v-old", 1, 1, 1, now, now, 1); err != nil {
		t.Fatalf("seed legacy node row: %v", err)
	}

	r, err := repo.Open(dbPath)
	if err != nil {
		t.Fatalf("open migrated sqlite: %v", err)
	}
	t.Cleanup(func() {
		_ = r.Close()
	})

	columns := readTableColumns(t, r.DB(), "node")
	for _, required := range []string{
		"server_ip_v4",
		"server_ip_v6",
		"extra_ips",
		"tcp_listen_addr",
		"udp_listen_addr",
		"inx",
	} {
		if !columns[required] {
			t.Fatalf("expected node column %q to exist after migration", required)
		}
	}

	tunnelColumns := readTableColumns(t, r.DB(), "tunnel")
	for _, required := range []string{"inx", "ip_preference"} {
		if !tunnelColumns[required] {
			t.Fatalf("expected tunnel column %q to exist after migration", required)
		}
	}
}

func readTableColumns(t *testing.T, db *gorm.DB, table string) map[string]bool {
	t.Helper()

	columnTypes, err := db.Migrator().ColumnTypes(table)
	if err != nil {
		t.Fatalf("inspect %s columns: %v", table, err)
	}

	columns := map[string]bool{}
	for _, col := range columnTypes {
		name := strings.TrimSpace(col.Name())
		if name == "" {
			continue
		}
		columns[name] = true
	}

	return columns
}
