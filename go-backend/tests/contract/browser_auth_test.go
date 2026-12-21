package contract_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pquerna/otp/totp"
	"go-backend/internal/auth"
	"go-backend/internal/http/response"
)

type browserClient struct {
	t      *testing.T
	router http.Handler
	cookie *http.Cookie
	api    bool
	token  string
}

func (c *browserClient) request(path string, data any, origin string, header bool) *httptest.ResponseRecorder {
	c.t.Helper()
	raw, _ := json.Marshal(data)
	req := httptest.NewRequest(http.MethodPost, "https://panel.example/api/v1/"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if header {
		req.Header.Set(auth.BrowserHeader, "1")
	}
	if c.token != "" {
		req.Header.Set("Authorization", c.token)
	}
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	rr := httptest.NewRecorder()
	c.router.ServeHTTP(rr, req)
	return rr
}

func (c *browserClient) post(path string, data any, want int) any {
	c.t.Helper()
	origin := "https://panel.example"
	if c.api {
		origin = ""
	}
	rr := c.request(path, data, origin, !c.api)
	var result response.R
	if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil {
		c.t.Fatalf("%s: %v", path, err)
	}
	if result.Code != want {
		c.t.Fatalf("%s: got %d (%s), want %d", path, result.Code, result.Msg, want)
	}
	for _, cookie := range rr.Result().Cookies() {
		if c.api || cookie.Name != auth.BrowserCookie || !cookie.Secure || !cookie.HttpOnly || cookie.Path != "/" || cookie.Domain != "" || cookie.SameSite != http.SameSiteStrictMode {
			c.t.Fatalf("unexpected cookie on %s", path)
		}
		c.cookie = cookie
	}
	return result.Data
}

const browserPassword = "example-test-password"

func (c *browserClient) login(name string) map[string]any {
	c.t.Helper()
	return c.post("user/login", map[string]string{"username": name, "password": browserPassword}, 0).(map[string]any)
}

func TestBrowserSessionsAndCSRF(t *testing.T) {
	h, r := setupContractRouter(t, "contract-browser")
	seedBcryptUserWithStatus(t, r, 701, "session-admin", browserPassword, 1)
	seedBcryptUserWithStatus(t, r, 702, "session-user", browserPassword, 1)
	if err := r.DB().Exec("UPDATE user SET role_id=1 WHERE id=702").Error; err != nil {
		t.Fatal(err)
	}
	a := browserClient{t: t, router: h}
	info := a.login("session-admin")
	if info["token"] != nil || a.cookie == nil || a.cookie.MaxAge != 86400 || info["role_id"] != float64(0) {
		t.Fatal("bad login data")
	}
	a.post("session/current", nil, 0)
	a.post("node/list", nil, 0)
	for _, x := range []struct {
		origin string
		header bool
	}{{"", true}, {"https://bad.example", true}, {"https://panel.example", false}} {
		rec := a.request("session/logout", nil, x.origin, x.header)
		var resp response.R
		if json.Unmarshal(rec.Body.Bytes(), &resp) != nil || resp.Code == 0 {
			t.Fatal("invalid origin or missing custom header accepted")
		}
	}
	a.post("session/current", nil, 0)
	b := browserClient{t: t, router: h}
	b.login("session-admin")
	u := browserClient{t: t, router: h}
	u.login("session-user")
	u.post("node/list", nil, 403)
	devices := a.post("session/list", nil, 0).([]any)
	if len(devices) != 2 {
		t.Fatalf("device count %d", len(devices))
	}
	var peer string
	for _, raw := range devices {
		row := raw.(map[string]any)
		if row["current"] == false {
			peer = row["deviceId"].(string)
		}
		encoded, _ := json.Marshal(row)
		for _, secret := range []string{a.cookie.Value, b.cookie.Value, auth.SessionDigest(a.cookie.Value, "contract-browser")} {
			if strings.Contains(string(encoded), secret) {
				t.Fatal("device list leaked credentials")
			}
		}
	}
	if peer == "" {
		t.Fatal("missing other device")
	}
	u.post("session/revoke", map[string]string{"deviceId": peer}, 0)
	b.post("session/current", nil, 0)
	a.post("session/revoke", map[string]string{"deviceId": peer}, 0)
	b.post("session/current", nil, 401)
	a.post("session/current", nil, 0)
	now := time.Now()
	if err := r.DB().Exec("UPDATE browser_session SET active_at_ms = ?", now.Add(-29*time.Minute).UnixMilli()).Error; err != nil {
		t.Fatal(err)
	}
	a.post("node/list", nil, 0)
	if mustQueryInt64(t, r, "SELECT active_at_ms FROM browser_session WHERE user_id=701") != now.Add(-29*time.Minute).UnixMilli() {
		t.Fatal("background load renewed session")
	}
	a.post("session/activity", nil, 0)
	if mustQueryInt64(t, r, "SELECT active_at_ms FROM browser_session WHERE user_id=701") < now.UnixMilli() {
		t.Fatal("interactive activity not recorded")
	}
	if err := r.DB().Exec("UPDATE browser_session SET active_at_ms = ?", now.Add(-31*time.Minute).UnixMilli()).Error; err != nil {
		t.Fatal(err)
	}
	a.post("session/activity", nil, 401)
	u.post("session/current", nil, 0)
	if err := r.DB().Exec("UPDATE browser_session SET expires_at_ms = ?", now.UnixMilli()).Error; err != nil {
		t.Fatal(err)
	}
	u.post("session/activity", nil, 401)
	a.login("session-admin")
	b.login("session-admin")
	copyA := a
	a.post("session/logout-all", nil, 0)
	copyA.post("session/current", nil, 401)
	b.post("session/current", nil, 401)
}

func TestVoluntaryFactorForBrowserAndAPI(t *testing.T) {
	h, r := setupContractRouter(t, "contract-factors")
	seedBcryptUserWithStatus(t, r, 710, "alice-totp", browserPassword, 1)
	seedBcryptUserWithStatus(t, r, 711, "bob-totp", browserPassword, 1)
	if err := r.DB().Exec("UPDATE user SET role_id=1 WHERE id=710").Error; err != nil {
		t.Fatal(err)
	}
	a, b, peer, api := browserClient{t: t, router: h}, browserClient{t: t, router: h}, browserClient{t: t, router: h}, browserClient{t: t, router: h, api: true}
	a.login("alice-totp")
	b.login("bob-totp")
	peer.login("alice-totp")
	oldAPI := api.login("alice-totp")["token"].(string)
	start := func() map[string]any {
		return a.post("totp/begin", map[string]string{"password": browserPassword}, 0).(map[string]any)
	}
	setup := start()
	if a.post("totp/status", nil, 0).(map[string]any)["enabled"] != false {
		t.Fatal("activated before confirmation")
	}
	a.post("totp/cancel", map[string]any{"challenge": setup["challenge"]}, 0)
	a.post("totp/confirm", map[string]any{"challenge": setup["challenge"], "code": "123456"}, 410)
	setup = start()
	uri, _ := url.Parse(setup["uri"].(string))
	secret := uri.Query().Get("secret")
	if secret == "" || uri.Scheme != "otpauth" {
		t.Fatal("invalid QR payload")
	}
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	req := map[string]any{"challenge": setup["challenge"], "code": "bad"}
	a.post("totp/confirm", req, -1)
	req["code"] = code
	b.post("totp/confirm", req, 410)
	peer.post("totp/confirm", req, 410)
	beforeBind := a
	expiryBefore := mustQueryInt64(t, r, "SELECT expires_at_ms FROM browser_session WHERE hash=?", auth.SessionDigest(a.cookie.Value, "contract-factors"))
	saved := a.post("totp/confirm", req, 0).(map[string]any)
	beforeBind.post("session/current", nil, 401)
	if expiryBefore != mustQueryInt64(t, r, "SELECT expires_at_ms FROM browser_session WHERE user_id=710") {
		t.Fatal("changed absolute expiry")
	}
	codes := saved["recoveryCodes"].([]any)
	if len(codes) != 10 {
		t.Fatal("no recovery codes")
	}
	stored, err := r.GetTOTP(710)
	if err != nil || stored == nil || bytes.Contains(stored.EncryptedSecret, []byte(secret)) {
		t.Fatal("invalid factor storage")
	}
	a.post("totp/confirm", req, 410)
	peer.post("session/current", nil, 401)
	api.token = oldAPI
	api.post("forward/list", nil, 401)
	api.token = ""
	other := browserClient{t: t, router: h}
	first := other.login("alice-totp")
	if first["requireTotp"] != true || first["token"] != nil || other.cookie != nil {
		t.Fatal("incomplete login created a credential")
	}
	other.post("forward/list", nil, 401)
	login := map[string]any{"code": code, "challenge": first["challenge"]}
	api.post("user/login/totp", login, 410)
	other.post("user/login/totp", login, -1)
	login["code"] = codes[0]
	other.post("user/login/totp", login, 0)
	other.post("user/login/totp", login, 410)
	other.post("session/current", nil, 0)
	chall := api.login("alice-totp")
	if chall["token"] != nil || chall["requireTotp"] != true {
		t.Fatal("incomplete API login")
	}
	login["challenge"] = chall["challenge"]
	api.post("user/login/totp", login, -1)
	login["code"] = codes[1]
	api.token = api.post("user/login/totp", login, 0).(map[string]any)["token"].(string)
	api.post("forward/list", nil, 0)
	api.post("session/list", nil, 403)
	api.post("totp/status", nil, 403)
	repl := a.post("totp/begin", map[string]any{"password": browserPassword, "code": codes[2]}, 0).(map[string]any)
	a.post("totp/confirm", map[string]any{"code": "bad", "challenge": repl["challenge"]}, -1)
	a.post("totp/cancel", map[string]any{"challenge": repl["challenge"]}, 0)
	if a.post("totp/status", nil, 0).(map[string]any)["enabled"] != true {
		t.Fatal("unsuccessful replacement disabled factor")
	}
	a.post("totp/disable", map[string]any{"password": browserPassword, "code": codes[3]}, 0)
	other.post("session/current", nil, 401)
	api.post("forward/list", nil, 401)
	api.token = ""
	if api.login("alice-totp")["token"] == nil {
		t.Fatal("login after disable")
	}
	if mustQueryInt(t, r, "SELECT count(*) FROM recovery_code") != 0 {
		t.Fatal("recovery codes not purged")
	}
}

func TestBrowserSocketAndPasswordRevocation(t *testing.T) {
	h, r := setupContractRouter(t, "contract-websocket")
	seedBcryptUserWithStatus(t, r, 721, "ws-admin", browserPassword, 1)
	s := httptest.NewServer(h)
	defer s.Close()
	a, b := browserClient{t: t, router: h}, browserClient{t: t, router: h}
	a.login("ws-admin")
	b.login("ws-admin")
	wsURL := "ws" + strings.TrimPrefix(s.URL, "http") + "/system-info?type=0&session=1"
	headers := http.Header{"Origin": []string{s.URL}}
	if c, _, err := websocket.DefaultDialer.Dial(wsURL, headers); err == nil {
		c.Close()
		t.Fatal("browser socket opened without session")
	}
	headers.Set("Cookie", a.cookie.Name+"="+a.cookie.Value)
	c, _, err := websocket.DefaultDialer.Dial(wsURL, headers)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	before := a
	a.post("user/updatePassword", map[string]string{"currentPassword": browserPassword, "newPassword": "updated-test-pass", "confirmPassword": "updated-test-pass", "newUsername": "ws-admin"}, 0)
	before.post("session/current", nil, 401)
	b.post("session/current", nil, 401)
	if _, _, err := websocket.DefaultDialer.Dial(wsURL, headers); err == nil {
		t.Fatal("revoked session reconnected")
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		if _, _, err = c.ReadMessage(); err != nil {
			break
		}
	}
	if strings.Contains(err.Error(), "timeout") {
		t.Fatal("revoked WebSocket was not closed immediately")
	}
}

func TestNativeFetchAndBrowserLoginSeparation(t *testing.T) {
	h, r := setupContractRouter(t, "contract-fetch")
	seedBcryptUserWithStatus(t, r, 723, "fetch-user", browserPassword, 1)
	data, _ := json.Marshal(map[string]string{"username": "fetch-user", "password": browserPassword})
	for _, browser := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodPost, "https://panel.example/api/v1/user/login", bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Mode", "cors")
		if browser {
			req.Header.Set("Origin", "https://panel.example")
			req.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var result response.R
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if browser {
			if result.Code != 403 || result.Data != nil {
				t.Fatal("unmarked browser request received credentials")
			}
		} else if result.Code != 0 || result.Data.(map[string]any)["token"] == nil {
			t.Fatal("native fetch login failed")
		}
	}
}
