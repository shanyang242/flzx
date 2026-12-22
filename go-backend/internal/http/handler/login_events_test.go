package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"go-backend/internal/auth"
	"go-backend/internal/http/middleware"
	"go-backend/internal/security"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

func loginFixture(t *testing.T) *Handler {
	t.Helper()
	t.Setenv("FLZX_INIT_ADMIN_USER", "audit-admin")
	t.Setenv("FLZX_INIT_ADMIN_PASSWORD", "test-password")
	r, err := repo.Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return New(r, "local-test-key", netip.MustParsePrefix("10.0.0.0/8"))
}

type loginTestResponse struct {
	Code int
	Data struct {
		Challenge string
		Rows      []repo.LoginStats
	}
}

func postLoginTest(t *testing.T, f http.HandlerFunc, addr string, payload any, role int) loginTestResponse {
	t.Helper()
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest("POST", "https://panel.test/", bytes.NewReader(body))
	req.RemoteAddr = addr
	req.Header.Set("X-Forwarded-For", "198.51.100.33, 2001:db8::5, 10.1.1.2")
	req.Header.Set("User-Agent", "Mozilla/5.0 Chrome/123 do-not-store-raw")
	if role >= 0 {
		req = req.WithContext(context.WithValue(req.Context(), middleware.ClaimsContextKey, auth.Claims{RoleID: role, Sub: "1", SessionHash: "test"}))
	}
	w := httptest.NewRecorder()
	f(w, req)
	var res loginTestResponse
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	return res
}

const testFactorKey = "JBSWY3DPEHPK3PXP"

func setLoginFactor(t *testing.T, h *Handler) {
	t.Helper()
	b, err := security.SealFactor(h.jwtSecret, 1, testFactorKey)
	if err != nil {
		t.Fatal(err)
	}
	if err = h.repo.DB().Create(&model.TOTPFactor{UserID: 1, EncryptedSecret: b}).Error; err != nil {
		t.Fatal(err)
	}
	if err = h.repo.DB().Create(&model.RecoveryCode{UserID: 1, Digest: security.RecoveryDigest("unused-test-code")}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestLoginStatsFactorFlowAndPermissions(t *testing.T) {
	h := loginFixture(t)
	setLoginFactor(t, h)
	const peer = "10.1.1.1:443"
	login := func(p string) loginTestResponse {
		return postLoginTest(t, h.login, peer, map[string]string{"username": "audit-admin", "password": p}, -1)
	}
	factor := func(challenge, code, addr string) int {
		return postLoginTest(t, h.finishFactorLogin, addr, map[string]string{"challenge": challenge, "code": code}, -1).Code
	}
	if login("wrong").Code == 0 {
		t.Fatal("wrong password")
	}
	ch := login("test-password").Data.Challenge
	if ch == "" || factor(ch, "bad", peer) == 0 {
		t.Fatal("no challenge")
	}
	report, err := h.repo.LoginStats(repo.LoginQuery{})
	if err != nil || len(report.Rows) != 1 || report.Rows[0].Success != 0 || report.Rows[0].Failure != 2 {
		t.Fatalf("pending factor %+v %v", report, err)
	}
	code, err := totp.GenerateCode(testFactorKey, time.Now())
	if err != nil || factor(ch, code, peer) != 0 {
		t.Fatal("factor not accepted", err)
	}
	if factor(ch, code, peer) != 410 {
		t.Fatal("challenge replay")
	}
	if r := postLoginTest(t, h.loginStats, peer, map[string]any{}, 1); r.Code != 403 {
		t.Fatal("nonadmin could query login events")
	}
	res := postLoginTest(t, h.loginStats, peer, map[string]any{}, 0)
	if res.Code != 0 || len(res.Data.Rows) != 1 {
		t.Fatalf("%+v", res)
	}
	row := res.Data.Rows[0]
	if row.IP != "2001:db8::5" || row.Success != 1 || row.Failure != 2 || row.Expired != 1 {
		t.Fatalf("%+v", row)
	}
	const other = "192.0.2.7:123"
	if factor(login("test-password").Data.Challenge, "unused-test-code", other) != 0 || factor(login("test-password").Data.Challenge, "unused-test-code", other) == 0 {
		t.Fatal("recovery reuse")
	}
	report, err = h.repo.LoginStats(repo.LoginQuery{Result: "failure", IP: "192.0.2.7"})
	if err != nil || len(report.Rows) != 1 || report.Rows[0].Failure != 1 || report.Rows[0].Success != 0 {
		t.Fatalf("%+v %v", report, err)
	}
	var events []model.LoginEvent
	if err = h.repo.DB().Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(events)
	for _, v := range []string{"unused-test-code", ch, "test-password", "do-not-store-raw", "audit-admin"} {
		if strings.Contains(string(b), v) {
			t.Fatal("unexpected sensitive field")
		}
	}
}

func TestLoginStatsSessionWriteAndInterceptions(t *testing.T) {
	h := loginFixture(t)
	if err := h.repo.DB().Exec("CREATE TRIGGER fail_test BEFORE INSERT ON browser_session BEGIN SELECT RAISE(ABORT,'test'); END").Error; err != nil {
		t.Fatal(err)
	}
	const ip = "192.0.2.11:123"
	post := func() {
		postLoginTest(t, h.login, ip, map[string]string{"username": "audit-admin", "password": "test-password"}, -1)
	}
	post()
	for _, name := range []string{"captcha_enabled", "cloudflare_site_key", "cloudflare_secret_key"} {
		if err := h.repo.UpsertConfig(name, "true", time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	post()
	for i := 0; i < loginMaxFailPerIPUser; i++ {
		post()
	}
	report, err := h.repo.LoginStats(repo.LoginQuery{})
	if err != nil || len(report.Rows) != 1 {
		t.Fatal(err)
	}
	row := report.Rows[0]
	if row.Success != 0 || row.System != 1 || row.Captcha != loginMaxFailPerIPUser || row.Limited != 1 || row.Failure != 0 {
		t.Fatalf("%+v", row)
	}
}
