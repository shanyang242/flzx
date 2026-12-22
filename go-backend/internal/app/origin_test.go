package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"go-backend/internal/authtest"
	"go-backend/internal/config"
	"go-backend/internal/http/response"
)

func newOriginTestApp(t *testing.T, origins string) http.Handler {
	t.Helper()
	t.Setenv("FLZX_ALLOWED_ORIGINS", origins)
	t.Setenv("FLZX_TRUSTED_PROXIES", "192.0.2.10")
	cfg := config.FromEnv()
	cfg.DBType, cfg.DatabaseURL, cfg.DBPath = "sqlite", "", filepath.Join(t.TempDir(), "panel.db")
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown(context.Background()) })
	return a.server.Handler
}

func TestDefaultBrowserOrigins(t *testing.T) {
	router := newOriginTestApp(t, "")
	for _, tc := range []struct {
		origins []string
		want    int
	}{
		{[]string{"https://panel.example"}, http.StatusOK},
		{[]string{"http://panel.example"}, http.StatusForbidden},
		{[]string{"https://ui.example"}, http.StatusForbidden},
		{[]string{"https://panel.example", "https://ui.example"}, http.StatusForbidden},
	} {
		r := httptest.NewRequest(http.MethodPost, "https://panel.example:443/api/v1/captcha/check", strings.NewReader("{}"))
		r.Header["Origin"] = tc.origins
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		if rec.Code != tc.want {
			t.Errorf("origins %v: status %d, want %d", tc.origins, rec.Code, tc.want)
		}
	}
}

func TestBrowserOrigins(t *testing.T) {
	router := newOriginTestApp(t, "https://UI.example:443/, https://other.example:8443")
	for _, tc := range []struct {
		name, origin, proxy, proto string
		allow                      bool
	}{
		{"non-browser", "", "", "", true},
		{"direct", "http://panel.example:8080", "", "", true},
		{"tls-at-proxy", "https://panel.example:8080", "192.0.2.10", "https", true},
		{"untrusted-proto", "https://panel.example:8080", "192.0.2.11", "https", false},
		{"wrong-scheme", "http://panel.example:8080", "192.0.2.10", "https", false},
		{"configured", "https://ui.example", "", "", true},
		{"configured-port", "https://other.example:8443", "", "", true},
		{"wrong-port", "https://other.example", "", "", false},
		{"suffix", "https://ui.example.invalid", "", "", false},
		{"opaque", "null", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, method := range []string{http.MethodPost, http.MethodOptions} {
				r := httptest.NewRequest(method, "http://panel.example:8080/api/v1/captcha/check", strings.NewReader("{}"))
				if tc.origin != "" {
					r.Header.Set("Origin", tc.origin)
				}
				if tc.proxy != "" {
					r.RemoteAddr = tc.proxy + ":1234"
					r.Header.Set("X-Forwarded-Proto", tc.proto)
				}
				if method == http.MethodOptions {
					r.Header.Set("Access-Control-Request-Method", "POST")
					r.Header.Set("Access-Control-Request-Headers", "authorization, content-type, idempotency-key")
				}
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, r)
				got := rec.Header().Get("Access-Control-Allow-Origin")
				if !tc.allow {
					var out response.R
					if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
						t.Fatal(err)
					}
					if rec.Code != http.StatusForbidden || got != "" || out.Code != 403 || out.Msg == "" || out.TS == 0 {
						t.Errorf("%s denied origin: status=%d allow=%q body=%s", method, rec.Code, got, rec.Body)
					}
					continue
				}
				if got != tc.origin || rec.Header().Get("Vary") != "Origin" {
					t.Errorf("%s: allow=%q vary=%q", method, got, rec.Header().Get("Vary"))
				}
				if method == http.MethodOptions {
					allowed := rec.Header().Get("Access-Control-Allow-Headers")
					if rec.Code != http.StatusNoContent || tc.origin != "" && (strings.Contains(allowed, "Authorization") || !strings.Contains(allowed, "X-FLZX-Browser") || rec.Header().Get("Access-Control-Expose-Headers") != "" || !strings.Contains(allowed, "Idempotency-Key")) {
						t.Errorf("preflight: %d %v", rec.Code, rec.Header())
					}
				} else if rec.Code != http.StatusOK {
					t.Errorf("POST: %d", rec.Code)
				}
			}
		})
	}
}

func TestWebSocketOrigins(t *testing.T) {
	t.Setenv("FLZX_INIT_ADMIN_USER", "origin-admin")
	t.Setenv("FLZX_INIT_ADMIN_PASSWORD", "origin-test-password")
	router := newOriginTestApp(t, "https://ui.example")
	server := httptest.NewServer(router)
	defer server.Close()
	target := "ws" + strings.TrimPrefix(server.URL, "http") + "/system-info?type=0&session=1"
	req := httptest.NewRequest(http.MethodPost, server.URL+"/api/v1/user/login", strings.NewReader(`{"username":"origin-admin","password":"origin-test-password"}`))
	authtest.Browser(req, "")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("test login did not set a cookie")
	}
	cookie := cookies[0].Name + "=" + cookies[0].Value
	for _, tc := range []struct {
		origin string
		want   int
	}{
		{server.URL, http.StatusSwitchingProtocols},
		{"https://ui.example", http.StatusSwitchingProtocols},
		{"https://third.example", http.StatusForbidden},
	} {
		conn, resp, err := websocket.DefaultDialer.Dial(target, http.Header{"Origin": {tc.origin}, "Cookie": {cookie}})
		if conn != nil {
			conn.Close()
		}
		if resp == nil || resp.StatusCode != tc.want {
			t.Errorf("origin %q: response=%v err=%v, want %d", tc.origin, resp, err, tc.want)
		}
	}
}

func TestInvalidBrowserOriginsStopStartup(t *testing.T) {
	for _, value := range []string{"*", "null", "https://*.example", "http://ui.example", "https://user@ui.example", "https://ui.example/path", "https://ui.example:65536"} {
		t.Setenv("FLZX_ALLOWED_ORIGINS", value)
		cfg := config.FromEnv()
		cfg.DBType, cfg.DatabaseURL, cfg.DBPath = "sqlite", "", filepath.Join(t.TempDir(), "panel.db")
		a, err := New(cfg)
		if err == nil {
			a.Shutdown(context.Background())
			t.Errorf("accepted %q", value)
		} else if !strings.Contains(err.Error(), "FLZX_ALLOWED_ORIGINS") {
			t.Errorf("unexpected startup error: %v", err)
		}
	}
}
