package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go-backend/internal/auth"
	"go-backend/internal/http/middleware"
	"go-backend/internal/http/response"
	"go-backend/internal/security"
	"go-backend/internal/store/repo"
	"go-backend/internal/ws"
)

type userTunnelSlotKey struct {
	userID   int64
	tunnelID int64
}

type forwardPortKey struct {
	nodeID int64
	port   int
}

type forwardPortReservation struct {
	forwardID int64
	ports     []forwardPortKey
}

type Handler struct {
	repo      *repo.Repository
	jwtSecret string
	wsServer  *ws.Server

	quotaControlMu        sync.Mutex
	forwardReplays        forwardReplayCache
	forwardUpdates        sync.Map // forward ID -> struct{} while runtime changes can still roll back
	forwardSaveVersion    atomic.Uint64
	forwardPortMu         sync.Mutex
	forwardCleanupMu      sync.Mutex
	realmDNS              realmDNSCache
	filterReports         sync.Map // node ID -> last protocol filter report
	agentChecks           sync.Map // at most one pending upgrade health check per node
	nodeLocksMu           sync.Mutex
	nodeLocks             map[int64]*nodeLockEntry
	reservedTunnelSlotsMu sync.Mutex
	reservedTunnelSlots   map[userTunnelSlotKey]int64
	reservedPortsMu       sync.Mutex
	reservedPortSeq       uint64
	reservedPorts         map[uint64]forwardPortReservation

	jobsMu      sync.Mutex
	jobsCancel  context.CancelFunc
	jobsStarted bool
	jobsWG      sync.WaitGroup

	upgradeMu                sync.Mutex
	nodeOnlineRedeployAt     map[int64]time.Time
	nodeOnlineRedeployQueued map[int64]struct{}
	nodeOnlineRedeploying    map[int64]struct{}

	loginLimiter       *loginRateLimiter
	factorLimiter      *loginRateLimiter
	challenges         factorChallenges
	telegram           telegramService
	trustedProxies     []netip.Prefix
	diagnosisLimiterMu sync.Mutex
	diagnosisInFlight  map[int64]int
}

type loginRequest struct {
	Username  string `json:"username"`
	Password  string `json:"password"`
	CaptchaID string `json:"captchaId"`
}

type nameRequest struct {
	Name string `json:"name"`
}

type configSingleRequest struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type changePasswordRequest struct {
	NewUsername     string `json:"newUsername"`
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
	ConfirmPassword string `json:"confirmPassword"`
}

const (
	pngDataURLPrefix          = "data:image/png;base64,"
	maxBrandAssetDataURLBytes = 1024 * 1024
	defaultMaxJSONBodyBytes   = 1 << 20
	maxConfigJSONBodyBytes    = 4 << 20
	maxTurnstileBodyBytes     = 64 << 10
)

var (
	errRequestBodyTooLarge = errors.New("request body too large")
	turnstileHTTPClient    = &http.Client{Timeout: 10 * time.Second}
)

func New(repo *repo.Repository, jwtSecret string, trusted ...netip.Prefix) *Handler {
	h := &Handler{
		repo:                     repo,
		jwtSecret:                jwtSecret,
		wsServer:                 ws.NewServer(repo, jwtSecret),
		nodeOnlineRedeployAt:     make(map[int64]time.Time),
		nodeOnlineRedeployQueued: make(map[int64]struct{}),
		nodeOnlineRedeploying:    make(map[int64]struct{}),
		nodeLocks:                make(map[int64]*nodeLockEntry),
		loginLimiter:             newLoginRateLimiter(),
		factorLimiter:            newLoginRateLimiter(),
		trustedProxies:           trusted,
		diagnosisInFlight:        make(map[int64]int),
	}
	h.initTelegram()
	h.wsServer.SetNodeStatusHook(h.observeNodeConnection)
	h.wsServer.SetNodeOnlineHook(h.onNodeOnline)
	h.wsServer.SetNodeMetricHook(func(nodeID int64, info ws.SystemInfo) {
		if info.AgentUpdate != nil && info.AgentUpdate.Phase == "checking" {
			h.checkAgentUpdate(nodeID)
		}
		if info.Host != nil {
			go h.storeNodeHostFacts(nodeID, info.Host)
		}
	})
	h.wsServer.SetUserAuthStateLookup(h.GetUserAuthState)
	return h
}

// storeNodeHostFacts keeps what a node's agent says about its machine.
func (h *Handler) storeNodeHostFacts(nodeID int64, f *ws.HostFacts) {
	err := h.repo.SetNodeHostFacts(nodeID, repo.NodeHostFacts{
		OS: truncateRunes(f.OS, 200), Kernel: truncateRunes(f.Kernel, 200), Arch: truncateRunes(f.Arch, 50),
		CPUName: truncateRunes(f.CPUName, 200), Virtualization: truncateRunes(f.Virtualization, 50),
	})
	if err != nil {
		log.Printf("store host facts of node %d: %v", nodeID, err)
	}
}

func (h *Handler) WebSocketHandler(checkOrigin func(*http.Request) bool) http.Handler {
	h.wsServer.SetOriginCheck(checkOrigin)
	return h.wsServer
}

func (h *Handler) GetUserAuthState(userID int64) (*auth.UserAuthState, error) {
	return h.repo.GetUserAuthState(userID)
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/login/stats", h.loginStats)
	for _, action := range []string{"get", "save", "test", "test-report"} {
		mux.HandleFunc("/api/v1/notification/telegram/"+action, h.telegramSettings)
	}
	mux.HandleFunc("/api/v1/user/login", h.login)
	mux.HandleFunc("/api/v1/user/login/totp", h.finishFactorLogin)
	for _, action := range []string{"status", "begin", "confirm", "cancel", "disable"} {
		mux.HandleFunc("/api/v1/totp/"+action, h.manageFactor)
	}
	for _, action := range []string{"current", "list", "activity", "logout", "logout-all", "revoke"} {
		mux.HandleFunc("/api/v1/session/"+action, h.browserSession)
	}
	mux.HandleFunc("/api/v1/public/config/get", h.getPublicConfigByName)
	mux.HandleFunc("/api/v1/config/get", h.getConfigByName)
	mux.HandleFunc("/api/v1/config/list", h.getConfigs)
	mux.HandleFunc("/api/v1/config/update", h.updateConfigs)
	mux.HandleFunc("/api/v1/config/update-single", h.updateSingleConfig)
	mux.HandleFunc("/api/v1/captcha/check", h.checkCaptcha)
	mux.HandleFunc("/api/v1/user/updatePassword", h.updatePassword)
	mux.HandleFunc("/api/v1/user/list", h.userList)
	mux.HandleFunc("/api/v1/user/create", h.userCreate)
	mux.HandleFunc("/api/v1/user/update", h.userUpdate)
	mux.HandleFunc("/api/v1/user/delete", h.userDelete)
	mux.HandleFunc("/api/v1/user/reset", h.userResetFlow)
	mux.HandleFunc("/api/v1/user/package", h.userPackage)
	mux.HandleFunc("/api/v1/node/list", h.nodeList)
	mux.HandleFunc("/api/v1/node/create", h.nodeCreate)
	mux.HandleFunc("/api/v1/node/update", h.nodeUpdate)
	mux.HandleFunc("/api/v1/node/delete", h.nodeDelete)
	mux.HandleFunc("/api/v1/node/install", h.nodeInstall)
	mux.HandleFunc("/api/v1/node/agent-status", h.nodeAgentStatus)
	mux.HandleFunc("/api/v1/node/agent-update", h.nodeAgentUpdate)
	mux.HandleFunc("/api/v1/node/update-order", h.nodeUpdateOrder)
	mux.HandleFunc("/api/v1/node/dismiss-expiry-reminder", h.nodeDismissExpiryReminder)
	mux.HandleFunc("/api/v1/node/batch-delete", h.nodeBatchDelete)
	mux.HandleFunc("/api/v1/tunnel/list", h.tunnelList)
	mux.HandleFunc("/api/v1/tunnel/create", h.tunnelCreate)
	mux.HandleFunc("/api/v1/tunnel/get", h.tunnelGet)
	mux.HandleFunc("/api/v1/tunnel/update", h.tunnelUpdate)
	mux.HandleFunc("/api/v1/tunnel/delete", h.tunnelDelete)
	mux.HandleFunc("/api/v1/tunnel/delete-preview", h.tunnelDeletePreview)
	mux.HandleFunc("/api/v1/tunnel/delete-with-forwards", h.tunnelDeleteWithForwards)
	mux.HandleFunc("/api/v1/tunnel/batch-delete-preview", h.tunnelBatchDeletePreview)
	mux.HandleFunc("/api/v1/tunnel/batch-delete-with-forwards", h.tunnelBatchDeleteWithForwards)
	mux.HandleFunc("/api/v1/tunnel/diagnose", h.tunnelDiagnose)
	mux.HandleFunc("/api/v1/tunnel/diagnose/stream", h.tunnelDiagnoseStream)
	mux.HandleFunc("/api/v1/tunnel/update-order", h.tunnelUpdateOrder)
	mux.HandleFunc("/api/v1/tunnel/batch-delete", h.tunnelBatchDelete)
	mux.HandleFunc("/api/v1/tunnel/batch-redeploy", h.tunnelBatchRedeploy)
	mux.HandleFunc("/api/v1/forward/list", h.forwardList)
	mux.HandleFunc("/api/v1/forward/create", h.replayableForward(h.forwardCreate))
	mux.HandleFunc("/api/v1/forward/update", h.replayableForward(h.forwardUpdate))
	mux.HandleFunc("/api/v1/forward/delete", h.replayableForward(h.forwardDelete))
	mux.HandleFunc("/api/v1/forward/force-delete", h.replayableForward(h.forwardForceDelete))
	mux.HandleFunc("/api/v1/forward/pause", h.forwardPause)
	mux.HandleFunc("/api/v1/forward/resume", h.forwardResume)
	mux.HandleFunc("/api/v1/forward/reset-flow", h.forwardResetFlow)
	mux.HandleFunc("/api/v1/forward/diagnose", h.forwardDiagnose)
	mux.HandleFunc("/api/v1/forward/diagnose/stream", h.forwardDiagnoseStream)
	mux.HandleFunc("/api/v1/forward/update-order", h.forwardUpdateOrder)
	mux.HandleFunc("/api/v1/forward/batch-delete", h.forwardBatchDelete)
	mux.HandleFunc("/api/v1/forward/batch-pause", h.forwardBatchPause)
	mux.HandleFunc("/api/v1/forward/batch-resume", h.forwardBatchResume)
	mux.HandleFunc("/api/v1/forward/batch-redeploy", h.forwardBatchRedeploy)
	mux.HandleFunc("/api/v1/forward/batch-change-tunnel", h.forwardBatchChangeTunnel)
	mux.HandleFunc("/api/v1/tunnel/user/tunnel", h.userTunnelVisibleList)
	mux.HandleFunc("/api/v1/tunnel/user/assign", h.userTunnelAssign)
	mux.HandleFunc("/api/v1/tunnel/user/list", h.userTunnelList)
	mux.HandleFunc("/api/v1/tunnel/user/update", h.userTunnelUpdate)
	mux.HandleFunc("/api/v1/tunnel/user/remove", h.userTunnelRemove)
	mux.HandleFunc("/api/v1/flow/statistics", h.flowStatistics)

	mux.HandleFunc("/flow/test", h.flowTest)
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	h.loginWithVerifier(w, r, security.VerifyPassword)
}

func (h *Handler) loginWithVerifier(w http.ResponseWriter, r *http.Request, verify func(string, string) bool) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	var req loginRequest
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.Err(500, "请求参数错误"))
		return
	}

	if strings.TrimSpace(req.Username) == "" {
		response.WriteJSON(w, response.Err(500, "用户名不能为空"))
		return
	}
	if strings.TrimSpace(req.Password) == "" {
		response.WriteJSON(w, response.Err(500, "密码不能为空"))
		return
	}

	if len(req.Username) > maxLoginNameBytes {
		response.WriteJSON(w, response.ErrDefault("用户名过长，请联系管理员"))
		return
	}
	attempt := h.newLoginAttempt(r, "password")
	defer h.finishLogin(attempt, r)
	finish, ok := h.loginLimiter.reserve(attempt.IP, req.Username)
	if !ok {
		attempt.result("limited", "rate")
		response.WriteJSON(w, response.Err(429, "登录请求过多，请稍后再试"))
		return
	}

	outcome := loginAborted
	defer func() { finish(outcome) }()
	if r.Context().Err() != nil {
		return
	}
	captchaEnabled, err := h.captchaEnabled()
	if err != nil {
		writeInternalError(w, "user/login:captcha", err)
		return
	}
	if captchaEnabled {
		captchaID := strings.TrimSpace(req.CaptchaID)
		if captchaID == "" {
			outcome = loginFailed
			attempt.result("captcha", "captcha")
			response.WriteJSON(w, response.ErrDefault("验证码校验失败"))
			return
		}

		secretCfg, err := h.repo.GetConfigByName("cloudflare_secret_key")
		if err != nil || secretCfg == nil || strings.TrimSpace(secretCfg.Value) == "" {
			response.WriteJSON(w, response.ErrDefault("验证码校验失败"))
			return
		}

		if !h.verifyCloudflareTurnstile(r.Context(), captchaID, strings.TrimSpace(secretCfg.Value)) {
			if r.Context().Err() != nil {
				return
			}
			outcome = loginFailed
			attempt.result("captcha", "captcha")
			response.WriteJSON(w, response.ErrDefault("验证码校验失败"))
			return
		}
	}

	user, err := h.repo.GetUserByUsername(req.Username)
	if err != nil {
		writeInternalError(w, "user/login:query", err)
		return
	}
	if user == nil {
		attempt.result("failure", "password")
		security.DummyVerifyPassword(req.Password)
		outcome = loginFailed
		response.WriteJSON(w, response.ErrDefault("账号或密码错误"))
		return
	}
	attempt.identify(user.ID, user.RoleID, user.User)
	if !verify(user.Pwd, req.Password) {
		attempt.result("failure", "password")
		outcome = loginFailed
		response.WriteJSON(w, response.ErrDefault("账号或密码错误"))
		return
	}
	// Verify the same credentials we read before the password check began.
	current, err := h.repo.GetUserByID(user.ID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, "读取账号状态失败"))
		return
	}
	if current == nil || current.PasswordChangedAt != user.PasswordChangedAt || current.Pwd != user.Pwd || current.User != user.User || current.RoleID != user.RoleID {
		attempt.result("failure", "changed")
		outcome = loginFailed
		response.WriteJSON(w, response.ErrDefault("账号或密码错误"))
		return
	}
	user = current
	if user.Status != 1 {
		attempt.result("failure", "disabled")
		outcome = loginFailed
		response.WriteJSON(w, response.ErrDefault("账号被停用"))
		return
	}
	outcome = loginSucceeded
	mustRename := !security.ValidUsername(user.User)
	requirePasswordChange := mustRename || user.MustChangePassword != 0 || (user.RoleID == 0 && (user.User == "admin_user" || req.Password == "admin_user"))
	if requirePasswordChange && user.MustChangePassword == 0 {
		if err := h.repo.RequirePasswordChangeAtVersion(user.ID, user.PasswordChangedAt); err != nil {
			if errors.Is(err, repo.ErrCredentialsChanged) {
				response.WriteJSON(w, response.ErrDefault("账号或密码错误"))
				return
			}
			response.WriteJSON(w, response.Err(-2, "设置账号更新状态失败"))
			return
		}
	}

	w.Header().Set("Cache-Control", "no-store")
	factor, err := h.repo.GetTOTP(user.ID)
	if err != nil {
		writeInternalError(w, "user/login:factor", err)
		return
	}
	if factor != nil {
		// A successful password check alone never creates a session.
		challenge := h.challenges.issue(factorChallenge{uid: user.ID, version: user.PasswordChangedAt, expires: time.Now().Add(3 * time.Minute)})
		if challenge == "" {
			attempt.result("limited", "challenge_limit")
			response.WriteJSON(w, response.Err(429, "验证请求过多，请稍后重试"))
			return
		}
		attempt.Result = "" // pending, no final outcome yet
		response.WriteJSON(w, response.OK(map[string]any{"requireTotp": true, "challenge": challenge, "expiresIn": 180}))
		return
	}
	h.loginBrowser(w, r, user.ID, user.RoleID, user.User, user.PasswordChangedAt, requirePasswordChange, attempt)
}

func (h *Handler) getConfigByName(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	var req nameRequest
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("配置名称不能为空"))
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		response.WriteJSON(w, response.ErrDefault("配置名称不能为空"))
		return
	}
	configName := strings.ToLower(strings.TrimSpace(req.Name))
	if !repo.IsPanelConfigKey(configName) {
		response.WriteJSON(w, response.ErrDefault("配置不存在"))
		return
	}
	if !isAdminRequest(r) {
		if _, authenticated := r.Context().Value(middleware.ClaimsContextKey).(auth.Claims); !authenticated {
			if repo.IsSensitiveConfigKey(configName) {
				response.WriteJSON(w, response.Err(403, "禁止访问敏感配置"))
				return
			}
			if !repo.IsPublicConfigKey(configName) {
				response.WriteJSON(w, response.Err(401, "未登录或token已过期"))
				return
			}
		} else if !repo.IsUserReadableConfigKey(configName) {
			response.WriteJSON(w, response.Err(403, "禁止访问敏感配置"))
			return
		}
	}

	cfg, err := h.repo.GetConfigByName(configName)
	if err != nil {
		writeInternalError(w, "config/get", err)
		return
	}
	if cfg == nil {
		response.WriteJSON(w, response.ErrDefault("配置不存在"))
		return
	}

	response.WriteJSON(w, response.OK(cfg))
}

func (h *Handler) getConfigs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	cfgMap, err := h.repo.ListConfigs()
	if err != nil {
		writeInternalError(w, "config/list", err)
		return
	}
	admin := isAdminRequest(r)
	for name := range cfgMap {
		if !repo.IsPanelConfigKey(name) || (!admin && !repo.IsUserReadableConfigKey(name)) || strings.EqualFold(strings.TrimSpace(name), "jwt_secret") {
			delete(cfgMap, name)
		}
	}
	response.WriteJSON(w, response.OK(cfgMap))
}

func (h *Handler) nodeList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	items, err := h.repo.ListNodes()
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}

	for _, item := range items {
		if item["status"] != 1 {
			continue
		}
		if report, ok := h.filterReports.Load(item["id"]); ok {
			item["tcpFilter"] = report
		}
	}
	response.WriteJSON(w, response.OK(items))
}

func (h *Handler) tunnelList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	items, err := h.repo.ListTunnels()
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OK(items))
}

func (h *Handler) forwardList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	userID, roleID, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}

	if roleID == 0 {
		userID = 0
	}
	// Keep the IDs that were in flight before the first SELECT. A rollback
	// during the read must not turn a transient result into a confirmed save.
	for attempt := 0; ; attempt++ {
		version := h.forwardSaveVersion.Load()
		pending := make(map[int64]bool)
		h.forwardUpdates.Range(func(key, value any) bool { pending[key.(int64)] = true; return true })
		items, err := h.repo.ListForwards(userID)
		if err != nil {
			writeForwardError(w, "forward.list", err)
			return
		}
		// If another save started during the read, re-read once. During
		// continuous writes defer confirmation to the next client poll.
		changed := version != h.forwardSaveVersion.Load()
		if changed && attempt == 0 {
			continue
		}
		for _, item := range items {
			if changed || pending[item["id"].(int64)] {
				item["savePending"] = true
			}
		}
		response.WriteJSON(w, response.OK(items))
		return
	}
}

func (h *Handler) beginForwardSave(id int64) bool {
	if _, busy := h.forwardUpdates.LoadOrStore(id, struct{}{}); busy {
		return false
	}
	h.forwardSaveVersion.Add(1)
	return true
}

func (h *Handler) finishForwardSave(id int64) {
	h.forwardUpdates.Delete(id)
}

func (h *Handler) userTunnelVisibleList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	userID, roleID, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}

	var items []map[string]interface{}
	if roleID == 0 {
		items, err = h.repo.ListEnabledTunnelSummaries()
	} else {
		items, err = h.repo.ListEnabledTunnelSummariesForUser(userID)
	}
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OK(items))
}

func (h *Handler) checkCaptcha(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	enabled, err := h.captchaEnabled()
	if err != nil {
		writeInternalError(w, "captcha/check", err)
		return
	}
	if enabled {
		response.WriteJSON(w, response.OK(1))
		return
	}
	response.WriteJSON(w, response.OK(0))
}

func (h *Handler) flowTest(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("test"))
}

func (h *Handler) updateConfigs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	var payload map[string]string
	if err := decodeJSONWithLimit(r.Body, &payload, maxConfigJSONBodyBytes); err != nil {
		response.WriteJSON(w, response.ErrDefault("配置数据不能为空"))
		return
	}
	if len(payload) == 0 {
		response.WriteJSON(w, response.ErrDefault("配置数据不能为空"))
		return
	}

	values := make(map[string]string, len(payload))
	for k, v := range payload {
		key := strings.ToLower(strings.TrimSpace(k))
		if key == "" {
			continue
		}
		if repo.IsSensitiveConfigKey(key) && !isAdminRequest(r) {
			response.WriteJSON(w, response.Err(403, "禁止访问敏感配置"))
			return
		}

		value, err := normalizeAndValidateConfigValue(key, v)
		if err != nil {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}

		if _, exists := values[key]; exists {
			response.WriteJSON(w, response.ErrDefault("配置名称重复"))
			return
		}
		values[key] = value
	}
	if err := h.repo.UpsertConfigs(values, time.Now().UnixMilli()); err != nil {
		writeInternalError(w, "config/update", err)
		return
	}

	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) updateSingleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	var req configSingleRequest
	if err := decodeJSONWithLimit(r.Body, &req, maxConfigJSONBodyBytes); err != nil {
		response.WriteJSON(w, response.ErrDefault("配置名称不能为空"))
		return
	}
	name := strings.ToLower(strings.TrimSpace(req.Name))
	if name == "" {
		response.WriteJSON(w, response.ErrDefault("配置名称不能为空"))
		return
	}
	if repo.IsSensitiveConfigKey(name) && !isAdminRequest(r) {
		response.WriteJSON(w, response.Err(403, "禁止访问敏感配置"))
		return
	}

	value, err := normalizeAndValidateConfigValue(name, req.Value)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}

	if value == "" && name != "app_logo" && name != "app_favicon" {
		response.WriteJSON(w, response.ErrDefault("配置值不能为空"))
		return
	}

	if err := h.repo.UpsertConfig(name, value, time.Now().UnixMilli()); err != nil {
		writeInternalError(w, "config/update-single", err)
		return
	}

	response.WriteJSON(w, response.OKEmpty())
}

func isAdminRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	claims, ok := r.Context().Value(middleware.ClaimsContextKey).(auth.Claims)
	return ok && claims.RoleID == 0
}

func normalizeAndValidateConfigValue(key, value string) (string, error) {
	if !repo.IsPanelConfigKey(key) {
		return "", fmt.Errorf("不支持的配置项")
	}
	switch strings.TrimSpace(key) {
	case "ip":
		normalized := strings.TrimSpace(value)
		if normalized == "" {
			return "", nil
		}
		return panelAgentAddress(normalized)
	case "app_logo", "app_favicon":
		normalized := strings.TrimSpace(value)
		if normalized == "" {
			return "", nil
		}

		if !strings.HasPrefix(normalized, pngDataURLPrefix) {
			return "", fmt.Errorf("品牌图片必须通过上传生成 PNG 数据")
		}

		if len(normalized) > maxBrandAssetDataURLBytes {
			return "", fmt.Errorf("品牌图片过大，请上传更小图片")
		}

		payload := strings.TrimSpace(strings.TrimPrefix(normalized, pngDataURLPrefix))
		if payload == "" {
			return "", fmt.Errorf("品牌图片数据不能为空")
		}

		if _, err := base64.StdEncoding.DecodeString(payload); err != nil {
			return "", fmt.Errorf("品牌图片数据格式无效")
		}

		return pngDataURLPrefix + payload, nil
	default:
		return value, nil
	}
}

func (h *Handler) updatePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	claims, ok := r.Context().Value(middleware.ClaimsContextKey).(auth.Claims)
	if !ok {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}

	userID, err := parseUserID(claims.Sub)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}

	var req changePasswordRequest
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("修改账号密码时发生错误"))
		return
	}

	req.NewUsername = strings.TrimSpace(req.NewUsername)
	if req.NewUsername == "" {
		response.WriteJSON(w, response.ErrDefault("新用户名不能为空"))
		return
	}
	if !security.ValidUsername(req.NewUsername) {
		response.WriteJSON(w, response.ErrDefault("用户名长度不能超过 100 个字符"))
		return
	}
	if strings.TrimSpace(req.CurrentPassword) == "" {
		response.WriteJSON(w, response.ErrDefault("当前密码不能为空"))
		return
	}
	if strings.TrimSpace(req.NewPassword) == "" {
		response.WriteJSON(w, response.ErrDefault("新密码不能为空"))
		return
	}
	if err := security.ValidateNewPassword(req.NewPassword); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if strings.TrimSpace(req.ConfirmPassword) == "" {
		response.WriteJSON(w, response.ErrDefault("确认密码不能为空"))
		return
	}
	if req.NewPassword != req.ConfirmPassword {
		response.WriteJSON(w, response.ErrDefault("新密码和确认密码不匹配"))
		return
	}

	user, err := h.repo.GetUserByID(userID)
	if err != nil {
		writeInternalError(w, "user/updatePassword:get", err)
		return
	}
	if user == nil {
		response.WriteJSON(w, response.ErrDefault("用户不存在"))
		return
	}

	if !claims.MatchesCredentialVersion(user.PasswordChangedAt) {
		response.WriteJSON(w, response.Err(401, repo.ErrCredentialsChanged.Error()))
		return
	}
	if !security.VerifyPassword(user.Pwd, req.CurrentPassword) {
		response.WriteJSON(w, response.ErrDefault("当前密码错误"))
		return
	}

	if user.MustChangePassword != 0 || (user.RoleID == 0 && user.User == "admin_user") {
		if req.NewUsername == "admin_user" {
			response.WriteJSON(w, response.ErrDefault("首次修改时不能继续使用默认用户名 admin_user"))
			return
		}
		if req.NewPassword == "admin_user" || req.NewPassword == req.CurrentPassword {
			response.WriteJSON(w, response.ErrDefault("首次修改时不能继续使用默认密码或当前密码"))
			return
		}
	}

	exists, err := h.repo.UsernameExistsExceptID(req.NewUsername, userID)
	if err != nil {
		writeInternalError(w, "user/updatePassword:exists", err)
		return
	}
	if exists {
		response.WriteJSON(w, response.ErrDefault("用户名已存在"))
		return
	}

	hashedPassword, err := security.HashPassword(req.NewPassword)
	if err != nil {
		writeInternalError(w, "user/updatePassword:hash", err)
		return
	}
	if err := h.repo.UpdateUserNameAndPassword(userID, req.NewUsername, hashedPassword, time.Now().UnixMilli(), user.PasswordChangedAt); err != nil {
		if errors.Is(err, repo.ErrCredentialsChanged) {
			response.WriteJSON(w, response.Err(409, err.Error()))
			return
		}
		writeInternalError(w, "user/updatePassword:save", err)
		return
	}

	h.wsServer.CloseRevoked(userID)
	if claims.SessionHash != "" {
		setBrowserCookie(w, "", -1)
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) captchaEnabled() (bool, error) {
	cfg, err := h.repo.GetConfigByName("captcha_enabled")
	if err != nil {
		return false, err
	}
	if cfg == nil || !strings.EqualFold(strings.TrimSpace(cfg.Value), "true") {
		return false, nil
	}

	siteCfg, err := h.repo.GetConfigByName("cloudflare_site_key")
	if err != nil {
		return false, err
	}
	if siteCfg == nil || strings.TrimSpace(siteCfg.Value) == "" {
		return false, nil
	}

	secretCfg, err := h.repo.GetConfigByName("cloudflare_secret_key")
	if err != nil {
		return false, err
	}
	if secretCfg == nil || strings.TrimSpace(secretCfg.Value) == "" {
		return false, nil
	}

	return true, nil
}

func decodeJSON(body io.ReadCloser, out interface{}) error {
	return decodeJSONWithOptions(body, out, defaultMaxJSONBodyBytes, false)
}

func decodeJSONNumbers(body io.ReadCloser, out interface{}) error {
	return decodeJSONWithOptions(body, out, defaultMaxJSONBodyBytes, true)
}

func decodeJSONWithLimit(body io.ReadCloser, out interface{}, maxBytes int64) error {
	return decodeJSONWithOptions(body, out, maxBytes, false)
}

func decodeJSONWithOptions(body io.ReadCloser, out interface{}, maxBytes int64, useNumber bool) error {
	if body == nil {
		return io.EOF
	}
	defer body.Close()
	if maxBytes <= 0 {
		maxBytes = defaultMaxJSONBodyBytes
	}
	data, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > maxBytes {
		return errRequestBodyTooLarge
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if useNumber {
		decoder.UseNumber()
	}
	return decoder.Decode(out)
}

func parseUserID(sub string) (int64, error) {
	id, err := strconv.ParseInt(sub, 10, 64)
	if err != nil || id <= 0 {
		return 0, strconv.ErrSyntax
	}
	return id, nil
}

func userRoleFromRequest(r *http.Request) (int64, int, error) {
	claims, ok := r.Context().Value(middleware.ClaimsContextKey).(auth.Claims)
	if !ok {
		return 0, 0, strconv.ErrSyntax
	}
	userID, err := parseUserID(claims.Sub)
	if err != nil {
		return 0, 0, err
	}
	return userID, claims.RoleID, nil
}

func (h *Handler) verifyCloudflareTurnstile(ctx context.Context, token, secretKey string) bool {
	if token == "" || secretKey == "" {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	form := url.Values{
		"secret":   {secretKey},
		"response": {token},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://challenges.cloudflare.com/turnstile/v0/siteverify", strings.NewReader(form.Encode()))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := turnstileHTTPClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var body struct {
		Success bool `json:"success"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxTurnstileBodyBytes)).Decode(&body); err != nil {
		return false
	}
	return body.Success
}

func (h *Handler) nodeLabel(nodeID int64) string {
	if h != nil && h.repo != nil {
		if node, err := h.repo.GetNodeByID(nodeID); err == nil && node != nil && node.Name != "" {
			return node.Name
		}
	}
	return fmt.Sprintf("服务器 %d", nodeID)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
