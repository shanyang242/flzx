package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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

const mockBotKey = "12345678:mock_long_token_for_local_tests_only"

type mockTelegram func(*http.Request) (*http.Response, error)

func (f mockTelegram) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func tgReply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}
func mockConfig() telegramForm {
	return telegramForm{Token: mockBotKey, ChatID: "-100123456", TopicID: 4, Enabled: true, Success: true, Failure: true, Threshold: 5, WindowMinutes: 5, CooldownMinutes: 15}
}

type tgResult struct {
	Code int
	Msg  string
	Data struct {
		model.TelegramSettings
		Configured bool
	}
}

func tgAPI(t *testing.T, h *Handler, action string, body any, role int) tgResult {
	t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", "https://panel.test/api/v1/notification/telegram/"+action, bytes.NewReader(b))
	if role >= 0 {
		r = r.WithContext(context.WithValue(r.Context(), middleware.ClaimsContextKey, auth.Claims{RoleID: role, Sub: "1", SessionHash: "x"}))
	}
	w := httptest.NewRecorder()
	h.telegramSettings(w, r)
	if strings.Contains(w.Body.String(), mockBotKey) || strings.Contains(w.Body.String(), "api.telegram.org") || strings.Contains(w.Body.String(), "EncryptedToken") {
		t.Fatal("channel secret returned")
	}
	var res tgResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	return res
}
func TestTelegramSettingsIsolationAndRestart(t *testing.T) {
	h := loginFixture(t)
	for _, action := range []string{"get", "save", "test"} {
		for _, role := range []int{-1, 1} {
			if tgAPI(t, h, action, mockConfig(), role).Code != 403 {
				t.Fatal("unauthorized", role, action)
			}
		}
	}
	initial := tgAPI(t, h, "get", nil, 0)
	if initial.Data.Enabled || initial.Data.Configured || initial.Data.Success || initial.Data.Failure || initial.Data.Threshold != 5 {
		t.Fatal("unsafe default")
	}
	bad := mockConfig()
	bad.ChatID = "invalid"
	if tgAPI(t, h, "save", bad, 0).Code == 0 {
		t.Fatal("bad destination")
	}
	bad = mockConfig()
	bad.Token = mockBotKey + "/debug"
	if tgAPI(t, h, "save", bad, 0).Code == 0 {
		t.Fatal("bad token")
	}
	cfg := mockConfig()
	res := tgAPI(t, h, "save", cfg, 0)
	if res.Code != 0 || !res.Data.Configured || res.Data.Revision != 1 {
		t.Fatal("save failed", res.Code, res.Msg)
	}
	if tgAPI(t, h, "save", cfg, 0).Code != 409 {
		t.Fatal("stale update accepted")
	}
	row, err := h.repo.TelegramSettings()
	if err != nil || len(row.EncryptedToken) == 0 || bytes.Contains(row.EncryptedToken, []byte(mockBotKey)) {
		t.Fatal("plaintext key")
	}
	if _, err = security.OpenTelegramToken("other-key", row.EncryptedToken); err == nil {
		t.Fatal("key separation")
	}
	if _, err = security.OpenFactor(h.jwtSecret, 1, row.EncryptedToken); err == nil {
		t.Fatal("TOTP context")
	}
	configs, err := h.repo.ListConfigs()
	if err != nil {
		t.Fatal(err)
	}
	for k := range configs {
		if strings.Contains(k, "telegram") {
			t.Fatal("generic config exposure")
		}
	}
	h = New(h.repo, h.jwtSecret)
	calls := 0
	h.telegram.transport = mockTelegram(func(r *http.Request) (*http.Response, error) {
		calls++
		b, _ := io.ReadAll(r.Body)
		if r.URL.Host != "api.telegram.org" || r.URL.Scheme != "https" || r.URL.Path != "/bot"+mockBotKey+"/sendMessage" || !bytes.Contains(b, []byte("模拟消息")) || !bytes.Contains(b, []byte(`"message_thread_id":4`)) || bytes.Contains(b, []byte("audit-admin")) {
			t.Error("unexpected test send")
		}
		return tgReply(200, `{"ok":true}`), nil
	})
	payload := map[string]int{"revision": 1}
	test := tgAPI(t, h, "test", payload, 0)
	if test.Code != 0 || test.Data.LastTestAt == 0 || calls != 1 {
		t.Fatal("restart/test failed", test.Code)
	}
	if tgAPI(t, h, "test", payload, 0).Code != 429 || calls != 1 {
		t.Fatal("test throttling")
	}
	report, err := h.repo.LoginStats(repo.LoginQuery{})
	if err != nil || len(report.Rows) != 0 {
		t.Fatal("test generated login event")
	}
	cfg.Revision = 1
	cfg.Token = ""
	cfg.Enabled = false
	if res := tgAPI(t, h, "save", cfg, 0); res.Code != 0 || !res.Data.Configured {
		t.Fatal("blank token replaced configured value")
	}
	cfg.Revision = 2
	cfg.Token = mockBotKey + "_new"
	if res := tgAPI(t, h, "save", cfg, 0); res.Code != 0 || !res.Data.Configured || res.Data.LastTestAt != 0 {
		t.Fatal("token replacement")
	}
	cfg.Revision = 3
	cfg.Token = ""
	cfg.ClearToken = true
	if res := tgAPI(t, h, "save", cfg, 0); res.Code != 0 || res.Data.Configured {
		t.Fatal("token clear")
	}
	row, err = h.repo.TelegramSettings()
	if err != nil || len(row.EncryptedToken) != 0 {
		t.Fatal("token still stored")
	}
}

func TestTelegramDeliveryErrorsAreSafe(t *testing.T) {
	h := loginFixture(t)
	if tgAPI(t, h, "save", mockConfig(), 0).Code != 0 {
		t.Fatal("setup")
	}
	h.telegram.timeout = 30 * time.Millisecond
	for _, status := range []int{302, 400, 401, 403, 429, 500, 200, -1, -2} {
		calls := 0
		h.telegram.nextTest = time.Time{}
		h.telegram.transport = mockTelegram(func(r *http.Request) (*http.Response, error) {
			calls++
			if status == -1 {
				return nil, errors.New(r.URL.String())
			}
			if status == -2 {
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			out := tgReply(status, `{"ok":false,"description":"`+mockBotKey+`"}`)
			if status == 302 {
				out.Header.Set("Location", "https://invalid.test/redirect")
			}
			return out, nil
		})
		res := tgAPI(t, h, "test", map[string]int{"revision": 1}, 0)
		if res.Code == 0 || calls != 1 || res.Msg == "" {
			t.Fatal(status, "unexpected success or retry")
		}
		latest := tgAPI(t, h, "get", nil, 0)
		if latest.Data.LastTestResult != res.Msg || latest.Data.LastTestAt == 0 {
			t.Fatal("test result not saved")
		}
	}
}

func TestTelegramAggregatesAndSkipsDisabledAccounts(t *testing.T) {
	h := loginFixture(t)
	a := h.newLoginAttempt(httptest.NewRequest("POST", "/", nil), "password")
	a.identify(1, 0, "audit-admin")
	a.result("success", "session")
	h.enqueueLogin(a, "")
	if len(h.telegram.queue) != 0 {
		t.Fatal("disabled notification")
	}
	if tgAPI(t, h, "save", mockConfig(), 0).Code != 0 {
		t.Fatal("setup")
	}
	a.adminName = ""
	a.identify(2, 1, "normal")
	h.enqueueLogin(a, "")
	if len(h.telegram.queue) != 0 {
		t.Fatal("non-admin notification")
	}
	groups := make(failureGroups)
	cfg := h.telegram.active.Load()
	for i := 0; i < 5; i++ {
		e := model.LoginEvent{At: int64(i+1) * 1000, UserID: 1, IP: "192.0.2.2"}
		if groups.trigger(e, cfg) != (i == 4) {
			t.Fatal("threshold", i)
		}
		e.IP = "192.0.2.3"
		e.UserID = int64(i + 1)
		if groups.trigger(e, cfg) {
			t.Fatal("accounts mixed")
		}
	}
	for i := 0; i < 6; i++ {
		if groups.trigger(model.LoginEvent{At: 6000, UserID: 1, IP: "192.0.2.2"}, cfg) {
			t.Fatal("cooldown")
		}
	}
	for i := 0; i < 5; i++ {
		if groups.trigger(model.LoginEvent{At: 910000, UserID: 1, IP: "192.0.2.2"}, cfg) != (i == 4) {
			t.Fatal("did not rearm")
		}
	}
}

func TestTelegramOnlyAfterRealLoginAndAsynchronous(t *testing.T) {
	h := loginFixture(t)
	cfg := mockConfig()
	cfg.Threshold = 2
	if tgAPI(t, h, "save", cfg, 0).Code != 0 {
		t.Fatal("setup")
	}
	setLoginFactor(t, h)
	ch := postLoginTest(t, h.login, "192.0.2.8:23", map[string]string{"username": "audit-admin", "password": "test-password"}, -1).Data.Challenge
	if ch == "" || len(h.telegram.queue) != 0 {
		t.Fatal("notified before second step")
	}
	factor := func(code string) int {
		return postLoginTest(t, h.finishFactorLogin, "192.0.2.8:23", map[string]string{"challenge": ch, "code": code}, -1).Code
	}
	for range 3 {
		if factor("wrong") == 0 {
			t.Fatal("wrong factor accepted")
		}
	}
	sent := make(chan string, 8)
	release := make(chan struct{})
	h.telegram.transport = mockTelegram(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		sent <- string(body)
		select {
		case <-release:
		case <-r.Context().Done():
		}
		return nil, errors.New("simulated outage")
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); h.runTelegram(ctx) }()
	defer func() { cancel(); <-done }()
	read := func() string {
		select {
		case data := <-sent:
			return data
		case <-time.After(2 * time.Second):
			t.Fatal("no delivery")
			return ""
		}
	}
	failure := read()
	if !strings.Contains(failure, "5 分钟内 2 次") || strings.Contains(failure, "wrong") {
		t.Fatal("bad alert")
	}
	code, _ := totp.GenerateCode(testFactorKey, time.Now())
	if factor(code) != 0 {
		t.Fatal("delivery blocked login")
	}
	report, err := h.repo.LoginStats(repo.LoginQuery{})
	if err != nil || len(report.Rows) != 1 || report.Rows[0].Success != 1 || report.Rows[0].Failure != 3 {
		t.Fatal("incorrect accounting")
	}
	close(release)
	message := read()
	for _, expected := range []string{"管理员登录成功", "audit-admin", "192.0.2.8", "Chrome", "动态验证码"} {
		if !strings.Contains(message, expected) {
			t.Fatal("missing", expected)
		}
	}
	if strings.Contains(message, ch) || strings.Contains(message, "do-not-store-raw") || strings.Contains(message, "test-password") {
		t.Fatal("secret field")
	}
	if factor(code) != 410 || len(h.telegram.queue) > 0 || len(sent) > 0 {
		t.Fatal("duplicate notification")
	}
}
