package handler

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pquerna/otp/totp"
	"go-backend/internal/auth"
	"go-backend/internal/http/middleware"
	"go-backend/internal/http/response"
	"go-backend/internal/security"
	"go-backend/internal/store/model"
)

// Only verified factors go to SQLite. A restart cancels every unconfirmed
// enrollment and password-only login. The two purposes are never interchangeable.
type factorChallenge struct {
	uid, version int64
	browser      bool
	session      string
	secret       string
	expires      time.Time
	attempts     int
}

type factorChallenges struct {
	mu    sync.Mutex
	items map[string]factorChallenge
}

func (c *factorChallenges) prune(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, v := range c.items {
		if !now.Before(v.expires) {
			delete(c.items, id)
		}
	}
}

func (c *factorChallenges) issue(t factorChallenge) string {
	c.prune(time.Now())
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = make(map[string]factorChallenge)
	}
	if t.session != "" {
		for id, v := range c.items {
			if v.session == t.session {
				delete(c.items, id)
			}
		}
	}
	if len(c.items) >= 2048 {
		return ""
	}
	id := auth.OpaqueID()
	c.items[id] = t
	return id
}

// Bind password challenges to the client kind and setup challenges to the exact
// browser session. Count attempts before checking a code, including in flight.
func (c *factorChallenges) attempt(id, session string, browser bool) (factorChallenge, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.items[id]
	if !ok || v.session != session || v.browser != browser || !time.Now().Before(v.expires) || v.attempts >= 5 {
		return factorChallenge{}, false
	}
	v.attempts++
	c.items[id] = v
	return v, true
}
func (c *factorChallenges) consume(id, session string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.items[id]
	if !ok || v.session != session {
		return false
	}
	delete(c.items, id)
	return time.Now().Before(v.expires)
}

type factorRequest struct {
	Challenge string `json:"challenge"`
	Code      string `json:"code"`
	Password  string `json:"password"`
}

func isBrowser(r *http.Request) bool { return r.Header.Get(auth.BrowserHeader) == "1" }

func (h *Handler) checkFactor(f *model.TOTPFactor, code string) bool {
	code = strings.TrimSpace(code)
	if f == nil || len(code) > 64 {
		return false
	}
	if len(code) > 6 {
		return h.repo.UseRecovery(f.UserID, security.RecoveryDigest(code))
	}
	secret, err := security.OpenFactor(h.jwtSecret, f.UserID, f.EncryptedSecret)
	if err != nil {
		return false
	}
	step, ok := security.TOTPStep(secret, code, time.Now())
	return ok && h.repo.UseTOTPStep(f, step)
}

func badFactor(w http.ResponseWriter) {
	response.WriteJSON(w, response.ErrDefault("验证码无效或已使用，请使用新验证码或未使用的恢复码"))
}
func expiredChallenge(w http.ResponseWriter) {
	response.WriteJSON(w, response.Err(410, "验证请求已失效，请重新开始"))
}

func (h *Handler) finishFactorLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req factorRequest
	if r.Method != http.MethodPost || decodeJSON(r.Body, &req) != nil {
		expiredChallenge(w)
		return
	}
	t, ok := h.challenges.attempt(req.Challenge, "", isBrowser(r))
	if !ok {
		expiredChallenge(w)
		return
	}
	finish, ok := h.factorLimiter.reserve(clientIPFromRequest(r, h.trustedProxies...), strconv.FormatInt(t.uid, 10))
	if !ok {
		response.WriteJSON(w, response.Err(429, "尝试次数过多，请稍后重试"))
		return
	}
	outcome := loginFailed
	defer func() { finish(outcome) }()
	user, err := h.repo.GetUserByID(t.uid)
	if err != nil || user == nil || user.Status != 1 || user.PasswordChangedAt != t.version {
		expiredChallenge(w)
		return
	}
	f, err := h.repo.GetTOTP(t.uid)
	if err != nil || !h.checkFactor(f, req.Code) {
		badFactor(w)
		return
	}
	if !h.challenges.consume(req.Challenge, "") {
		expiredChallenge(w)
		return
	}
	outcome = loginSucceeded
	h.issueLogin(w, r, user, user.MustChangePassword != 0)
}

func (h *Handler) manageFactor(w http.ResponseWriter, r *http.Request) {
	claims, ok := r.Context().Value(middleware.ClaimsContextKey).(auth.Claims)
	if !ok || claims.SessionHash == "" || r.Method != http.MethodPost {
		response.WriteJSON(w, response.Err(403, "请使用网页会话"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	action := strings.TrimPrefix(r.URL.Path, "/api/v1/totp/")
	uid, _ := strconv.ParseInt(claims.Sub, 10, 64)
	f, err := h.repo.GetTOTP(uid)
	if err != nil {
		writeInternalError(w, "totp/status", err)
		return
	}
	if action == "status" {
		response.WriteJSON(w, response.OK(map[string]bool{"enabled": f != nil}))
		return
	}
	var req factorRequest
	if decodeJSON(r.Body, &req) != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if action == "cancel" {
		h.challenges.consume(req.Challenge, claims.SessionHash)
		response.WriteJSON(w, response.OKEmpty())
		return
	}
	finish, ok := h.factorLimiter.reserve(clientIPFromRequest(r, h.trustedProxies...), claims.Sub)
	if !ok {
		response.WriteJSON(w, response.Err(429, "尝试次数过多，请稍后重试"))
		return
	}
	outcome := loginFailed
	defer func() { finish(outcome) }()
	user, err := h.repo.GetUserByID(uid)
	if err != nil || user == nil || user.Status != 1 || !claims.MatchesCredentialVersion(user.PasswordChangedAt) {
		expiredChallenge(w)
		return
	}
	if action == "confirm" {
		t, valid := h.challenges.attempt(req.Challenge, claims.SessionHash, true)
		if !valid || t.uid != uid || t.version != user.PasswordChangedAt {
			expiredChallenge(w)
			return
		}
		step, ok := security.TOTPStep(t.secret, strings.TrimSpace(req.Code), time.Now())
		if !ok {
			response.WriteJSON(w, response.ErrDefault("请输入新验证器当前显示的 6 位验证码"))
			return
		}
		if !h.challenges.consume(req.Challenge, claims.SessionHash) {
			expiredChallenge(w)
			return
		}
		data, err := security.SealFactor(h.jwtSecret, uid, t.secret)
		if err != nil {
			response.WriteJSON(w, response.ErrDefault("无法保存验证器"))
			return
		}
		codes, digests := security.NewRecoveryCodes()
		factor := &model.TOTPFactor{UserID: uid, EncryptedSecret: data, LastStep: step}
		if !h.saveFactor(w, uid, claims, factor, digests) {
			return
		}
		outcome = loginSucceeded
		response.WriteJSON(w, response.OK(map[string]any{"recoveryCodes": codes, "enabled": true}))
		return
	}
	if !security.VerifyPassword(user.Pwd, req.Password) || (f != nil && !h.checkFactor(f, req.Code)) {
		response.WriteJSON(w, response.ErrDefault("当前密码或验证码有误，请重新验证"))
		return
	}
	switch action {
	case "disable":
		if f == nil {
			expiredChallenge(w)
			return
		}
		if !h.saveFactor(w, uid, claims, nil, nil) {
			return
		}
		outcome = loginSucceeded
		response.WriteJSON(w, response.OK(map[string]bool{"enabled": false}))
	case "begin":
		key, err := totp.Generate(totp.GenerateOpts{Issuer: "FLZX", AccountName: user.User, SecretSize: 20})
		if err != nil {
			response.WriteJSON(w, response.ErrDefault("无法生成绑定请求"))
			return
		}
		id := h.challenges.issue(factorChallenge{uid: uid, version: user.PasswordChangedAt, browser: true, session: claims.SessionHash, secret: key.Secret(), expires: time.Now().Add(5 * time.Minute)})
		if id == "" {
			response.WriteJSON(w, response.Err(429, "请求过多，请稍后重试"))
			return
		}
		outcome = loginSucceeded
		response.WriteJSON(w, response.OK(map[string]any{"challenge": id, "uri": key.URL(), "expiresIn": 300}))
	default:
		http.NotFound(w, r)
	}
}

// Rotate even the device that authorized the change without extending its lifetime.
func (h *Handler) saveFactor(w http.ResponseWriter, uid int64, claims auth.Claims, f *model.TOTPFactor, digests []string) bool {
	next := auth.OpaqueID()
	if err := h.repo.ReplaceTOTP(uid, *claims.CredentialVersion, claims.SessionHash, auth.SessionDigest(next, h.jwtSecret), f, digests); err != nil {
		expiredChallenge(w)
		return false
	}
	setBrowserCookie(w, next, int(claims.Exp-time.Now().Unix()))
	h.wsServer.CloseRevoked(uid)
	return true
}
