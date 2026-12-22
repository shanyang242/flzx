package contract_test

import (
	"bytes"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-backend/internal/authtest"
	httpserver "go-backend/internal/http"
	"go-backend/internal/http/handler"
	"go-backend/internal/http/middleware"
	"go-backend/internal/security"
	"go-backend/internal/store/repo"

	"gorm.io/gorm"
)

func TestCaptchaLoginContract(t *testing.T) {
	secret := "contract-jwt-secret"
	router, r := setupContractRouter(t, secret)
	adminUser, adminPwd, ok := r.InitialAdminCredentials()
	if !ok || adminPwd == "" {
		t.Fatalf("expected seeded initial admin credentials")
	}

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
		authtest.Browser(req, "")
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()

		router.ServeHTTP(resp, req)

		assertCode(t, resp, 0)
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

	t.Run("captcha check reports enabled", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/captcha/check", nil)
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		assertCode(t, resp, 0)
	})

	t.Run("login denied without verified captcha token", func(t *testing.T) {
		body := bytes.NewBufferString(`{"username":"` + adminUser + `","password":"` + adminPwd + `","captchaId":""}`)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/user/login", body)
		authtest.Browser(req, "")
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()

		router.ServeHTTP(resp, req)

		assertCodeMsg(t, resp, -1, "验证码校验失败")
	})

	for _, client := range []string{"api-client", "automation", "unknown-client"} {
		t.Run("client header cannot bypass captcha/"+client, func(t *testing.T) {
			body := bytes.NewBufferString(`{"username":"` + adminUser + `","password":"` + adminPwd + `","captchaId":""}`)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/login", body)
			authtest.Browser(req, "")
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-FLZX-API-Client", client)
			resp := httptest.NewRecorder()

			router.ServeHTTP(resp, req)

			assertCodeMsg(t, resp, -1, "验证码校验失败")
		})
	}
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

func TestUpdatePasswordStoresStrongHash(t *testing.T) {
	router, r := setupContractRouter(t, "contract-jwt-secret")
	seedBcryptUserWithStatus(t, r, 9104, "self-user", "self-old-pass", 1)
	startedAt := time.Now().UnixMilli()
	token, err := authtest.Session(r, 9104, "contract-jwt-secret")
	if err != nil {
		t.Fatalf("generate token: %v", err)
	}

	body := bytes.NewBufferString(`{"newUsername":"self-updated-user","currentPassword":"self-old-pass","newPassword":"self-updated-pass","confirmPassword":"self-updated-pass"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/user/updatePassword", body)
	authtest.Browser(req, token)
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
	router, r := setupContractRouter(t, secret)

	token, err := authtest.Session(r, 1, secret)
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
		"/api/v1/open_api/sub_store", "/api/v1/captcha/verify", "/api/v1/node/check-status",
		"/flow/upload", "/flow/upload/v2", "/flow/config",
	} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		authtest.Browser(req, token)
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		if resp.Code != http.StatusNotFound {
			t.Errorf("%s: expected status 404 after route removal, got %d", path, resp.Code)
		}
	}
	// Browser authentication rejects all API GETs before dispatch. Check the
	// registered routes directly so that a 403 cannot hide a restored endpoint.
	routes := http.NewServeMux()
	handler.New(r, secret).Register(routes)
	for _, path := range []string{
		"/api/v1/monitor/nodes", "/api/v1/monitor/nodes/1/metrics", "/api/v1/monitor/nodes/1/metrics/latest",
		"/api/v1/monitor/tunnels", "/api/v1/monitor/tunnels/quality",
		"/api/v1/monitor/tunnels/1/metrics", "/api/v1/monitor/tunnels/1/quality",
		"/api/v1/monitor/services", "/api/v1/monitor/services/latest-results",
		"/api/v1/monitor/services/limits", "/api/v1/monitor/services/1/results",
		"/api/v1/system/storage", "/api/v1/open_api/gh/shanyang242/flzx/releases/latest",
		"/api/v1/open_api/sub_store", "/error",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		resp := httptest.NewRecorder()
		routes.ServeHTTP(resp, req)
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
	return httpserver.NewRouter(h, jwtSecret, middleware.OriginPolicy{}), r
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

func seedBcryptUserWithStatus(t *testing.T, r *repo.Repository, id int64, username, password string, status int) int64 {
	t.Helper()
	now := time.Now().UnixMilli()
	changedAt := now - 10_000
	hash, err := security.HashPassword(password)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	if err := r.DB().Exec(`
		INSERT INTO user(id, user, pwd, role_id, exp_time, flow, in_flow, out_flow, flow_reset_time, num, created_time, updated_time, status, password_changed_at)
		VALUES(?, ?, ?, 0, 2727251700000, 99999, 0, 0, 1, 99999, ?, ?, ?, ?)
	`, id, username, hash, now, now, status, changedAt).Error; err != nil {
		t.Fatalf("seed user %s: %v", username, err)
	}
	return changedAt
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
	if !strings.HasPrefix(user.Pwd, "$2") || !security.VerifyPassword(user.Pwd, password) {
		t.Fatalf("expected bcrypt password for %s, got %q", username, user.Pwd)
	}
}

func TestOpenRejectsUnversionedDualStackDatabase(t *testing.T) {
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

	assertUnsupportedDatabaseUnchanged(t, legacyDB, dbPath)
}

func TestFreshSchemaHasDualStackAndTunnelColumns(t *testing.T) {
	_, r := setupContractRouter(t, "contract-jwt-secret")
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

func TestOpenRejectsUnversionedNodeAndTunnelDatabase(t *testing.T) {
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

	assertUnsupportedDatabaseUnchanged(t, legacyDB, dbPath)
}

func assertUnsupportedDatabaseUnchanged(t *testing.T, db *sql.DB, path string) {
	t.Helper()
	if r, err := repo.Open(path); !errors.Is(err, repo.ErrIncompatibleSchema) {
		if r != nil {
			_ = r.Close()
		}
		t.Fatalf("expected incompatible schema, got %v", err)
	}
	var name string
	if err := db.QueryRow("SELECT name FROM node").Scan(&name); err != nil || name != "legacy-node" {
		t.Fatalf("previous data changed: %q, %v", name, err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='schema_version'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("unexpected changes to prior schema: %d, %v", count, err)
	}
}

func TestFreshSchemaHasNodeListenerColumns(t *testing.T) {
	_, r := setupContractRouter(t, "contract-jwt-secret")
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
