package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go-backend/internal/http/response"
	"go-backend/internal/security"
	"go-backend/internal/store/model"
)

type telegramService struct {
	mu        sync.Mutex
	active    atomic.Pointer[model.TelegramSettings]
	queue     chan loginNotice
	alerts    chan telegramAlert
	watches   map[int64]*telegramNodeWatch // guarded by mu
	nextTest  time.Time
	transport http.RoundTripper
	timeout   time.Duration
}

func (h *Handler) initTelegram() {
	h.telegram.queue = make(chan loginNotice, 64)
	h.telegram.alerts = make(chan telegramAlert, 64)
	h.telegram.watches = make(map[int64]*telegramNodeWatch)
	h.telegram.timeout = 5 * time.Second
	cfg, err := h.repo.TelegramSettings()
	if err != nil {
		log.Print("无法加载通知配置，通知保持关闭")
		return
	}
	h.telegram.active.Store(&cfg)
}

type telegramForm struct {
	Revision        int64                      `json:"revision"`
	Enabled         bool                       `json:"enabled"`
	Token           string                     `json:"token"`
	ClearToken      bool                       `json:"clearToken"`
	ChatID          string                     `json:"chatId"`
	TopicID         int64                      `json:"topicId"`
	Success         bool                       `json:"success"`
	Failure         bool                       `json:"failure"`
	Threshold       int                        `json:"threshold"`
	WindowMinutes   int                        `json:"windowMinutes"`
	CooldownMinutes int                        `json:"cooldownMinutes"`
	Alerts          *model.TelegramAlerts      `json:"alerts"`
	DailyReport     *model.TelegramDailyReport `json:"dailyReport"`
}

var telegramToken = regexp.MustCompile(`^[1-9][0-9]{3,19}:[A-Za-z0-9_-]{20,128}$`)
var telegramUsername = regexp.MustCompile(`^@[a-zA-Z][a-zA-Z0-9_]{4,31}$`)

func writeTelegram(w http.ResponseWriter, cfg model.TelegramSettings) {
	response.WriteJSON(w, response.OK(struct {
		model.TelegramSettings
		Configured bool `json:"configured"`
	}{cfg, len(cfg.EncryptedToken) > 0}))
}

func (h *Handler) telegramSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost || !isAdminRequest(r) {
		response.WriteJSON(w, response.Err(403, "仅管理员可管理通知"))
		return
	}
	cfg := h.telegram.active.Load()
	if cfg == nil {
		response.WriteJSON(w, response.Err(-2, "通知配置不可用"))
		return
	}
	action := strings.TrimPrefix(r.URL.Path, "/api/v1/notification/telegram/")
	switch action {
	case "get":
		writeTelegram(w, *cfg)
	case "save":
		var in telegramForm
		if decodeJSONWithLimit(r.Body, &in, 4096) != nil {
			response.WriteJSON(w, response.ErrDefault("请检查通知设置"))
			return
		}
		h.saveTelegram(w, in)
	case "test", "test-report":
		var in struct {
			Revision int64 `json:"revision"`
		}
		if decodeJSONWithLimit(r.Body, &in, 256) != nil || in.Revision != cfg.Revision {
			response.WriteJSON(w, response.Err(409, "请重新加载已保存的渠道"))
			return
		}
		h.testTelegram(w, r, *cfg, action == "test-report")
	default:
		response.WriteJSON(w, response.ErrDefault("请求失败"))
	}
}

func (h *Handler) saveTelegram(w http.ResponseWriter, in telegramForm) {
	t := &h.telegram
	t.mu.Lock()
	defer t.mu.Unlock()
	cfg := *t.active.Load()
	if cfg.Revision != in.Revision {
		response.WriteJSON(w, response.Err(409, "通知设置已更新，请重新加载"))
		return
	}
	invalid := func(s string) { response.WriteJSON(w, response.ErrDefault(s)) }
	in.Token = strings.TrimSpace(in.Token)
	in.ChatID = strings.TrimSpace(in.ChatID)
	if in.ClearToken && in.Token != "" {
		invalid("请分别执行清除或替换操作")
		return
	}
	if in.Token != "" && !telegramToken.MatchString(in.Token) {
		invalid("Bot Token 格式不正确")
		return
	}
	if in.ChatID != "" && !telegramUsername.MatchString(in.ChatID) {
		id, err := strconv.ParseInt(in.ChatID, 10, 53)
		if err != nil || id == 0 || strconv.FormatInt(id, 10) != in.ChatID {
			invalid("Chat ID 需为非零整数或 @频道名")
			return
		}
	}
	if in.TopicID < 0 || in.TopicID > 2147483647 {
		invalid("话题 ID 需为正整数或留空")
		return
	}
	if in.Threshold < 1 || in.Threshold > 30 || in.WindowMinutes < 1 || in.WindowMinutes > 60 || in.CooldownMinutes < 1 || in.CooldownMinutes > 1440 {
		invalid("次数范围 1–30，统计窗口 1–60 分钟，冷却 1–1440 分钟")
		return
	}
	if err := updateReportSchedule(&cfg, in, time.Now()); err != nil {
		invalid(err.Error())
		return
	}
	if in.Alerts != nil {
		cfg.Alerts = *in.Alerts
	}
	if in.ClearToken {
		cfg.EncryptedToken = nil
	}
	if in.Token != "" {
		sealed, err := security.SealTelegramToken(h.jwtSecret, in.Token)
		if err != nil {
			invalid("无法加密 Bot Token")
			return
		}
		cfg.EncryptedToken = sealed
	}
	if in.Enabled {
		if len(cfg.EncryptedToken) == 0 || in.ChatID == "" {
			invalid("启用渠道前请填写 Bot Token 和 Chat ID")
			return
		}
		if _, err := security.OpenTelegramToken(h.jwtSecret, cfg.EncryptedToken); err != nil {
			invalid("请重新配置 Bot Token")
			return
		}
	}
	if in.Token != "" || in.ClearToken || cfg.ChatID != in.ChatID || cfg.TopicID != in.TopicID {
		cfg.LastTestAt, cfg.LastTestResult = 0, ""
	}
	cfg.Enabled, cfg.ChatID, cfg.TopicID = in.Enabled, in.ChatID, in.TopicID
	cfg.Success, cfg.Failure = in.Success, in.Failure
	cfg.Threshold, cfg.WindowMinutes, cfg.CooldownMinutes = in.Threshold, in.WindowMinutes, in.CooldownMinutes
	cfg.Revision++
	cfg.Incidents = activeIncidents(cfg)
	if err := h.repo.SaveTelegramSettings(cfg); err != nil {
		response.WriteJSON(w, response.Err(-2, "保存通知设置失败"))
		return
	}
	t.trimWatches(cfg)
	t.active.Store(&cfg)
	writeTelegram(w, cfg)
}

func (h *Handler) testTelegram(w http.ResponseWriter, r *http.Request, cfg model.TelegramSettings, report bool) {
	if cfg.ChatID == "" || len(cfg.EncryptedToken) == 0 {
		response.WriteJSON(w, response.ErrDefault("请先保存 Bot Token 和 Chat ID"))
		return
	}
	t := &h.telegram
	t.mu.Lock()
	if cfg.Revision != t.active.Load().Revision {
		t.mu.Unlock()
		response.WriteJSON(w, response.Err(409, "渠道已变更，请重新加载"))
		return
	}
	if time.Now().Before(t.nextTest) {
		t.mu.Unlock()
		response.WriteJSON(w, response.Err(429, "请在 10 秒后再试"))
		return
	}
	t.nextTest = time.Now().Add(10 * time.Second)
	t.mu.Unlock()
	var err error
	result := "测试消息已发送"
	if report {
		result = "测试日报已发送"
		var messages []string
		messages, err = h.telegramReportMessages(cfg.DailyReport, time.Now())
		if err == nil {
			err = h.sendTelegramReport(r.Context(), cfg, messages)
		}
	} else {
		err = h.sendTelegram(r.Context(), cfg, "FLZX · 通知测试\n这是一条模拟消息，未发生真实登录。")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if cfg.Revision != t.active.Load().Revision {
		response.WriteJSON(w, response.Err(409, "渠道已变更，请重新加载"))
		return
	}
	cfg = *t.active.Load()
	cfg.LastTestAt = time.Now().UnixMilli()
	cfg.LastTestResult = result
	if err != nil {
		cfg.LastTestResult = err.Error()
	}
	if e := h.repo.SaveTelegramSettings(cfg); e != nil {
		response.WriteJSON(w, response.Err(-2, "保存测试结果失败"))
		return
	}
	t.active.Store(&cfg)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(cfg.LastTestResult))
		return
	}
	writeTelegram(w, cfg)
}

// The transport is replaceable for local tests only. Never include the raw
// HTTP error, URL, Bot API description or response body in a log or response.
func (h *Handler) sendTelegram(ctx context.Context, cfg model.TelegramSettings, message string) error {
	token, err := security.OpenTelegramToken(h.jwtSecret, cfg.EncryptedToken)
	if err != nil || !telegramToken.MatchString(token) {
		return errors.New("请重新配置 Bot Token")
	}
	data := map[string]any{"chat_id": cfg.ChatID, "text": message, "link_preview_options": map[string]bool{"is_disabled": true}}
	if cfg.TopicID > 0 {
		data["message_thread_id"] = cfg.TopicID
	}
	body, _ := json.Marshal(data)
	ctx, cancel := context.WithTimeout(ctx, h.telegram.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.telegram.org/bot"+token+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return errors.New("消息参数错误")
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Transport: h.telegram.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return errors.New("Telegram 请求超时或已取消")
		}
		return errors.New("无法连接 Telegram")
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 400:
		return errors.New("请检查 Chat ID、话题 ID 和会话权限")
	case 401, 404:
		return errors.New("Bot Token 无效或已失效")
	case 403:
		return errors.New("机器人没有发送权限")
	case 429:
		return errors.New("Telegram 已限流，请稍后再试")
	}
	var result struct {
		OK bool `json:"ok"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&result) != nil || !result.OK {
		return errors.New("Telegram 未确认发送成功")
	}
	return nil
}
