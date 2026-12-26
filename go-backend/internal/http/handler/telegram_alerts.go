package handler

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"maps"
	"strings"
	"time"

	"go-backend/internal/store/model"
)

type telegramAlert struct {
	target           *model.TelegramSettings
	at               time.Time
	title, detail    string
	userID, tunnelID int64
}

// Saving an unrelated setting (such as the report time) should not drop
// queued alerts. Never redirect an existing event to a replacement channel.
func (a telegramAlert) valid(cfg *model.TelegramSettings) bool {
	return cfg != nil && cfg.Enabled && a.target != nil && cfg.Alerts == a.target.Alerts &&
		cfg.ChatID == a.target.ChatID && cfg.TopicID == a.target.TopicID &&
		bytes.Equal(cfg.EncryptedToken, a.target.EncryptedToken)
}

func (t *telegramService) enqueueAlert(a telegramAlert) {
	select {
	case t.alerts <- a:
	default:
		log.Print("运维通知队列已满，本次通知已跳过")
	}
}

// Pause processing can hold the quota lock. Defer lookups and Telegram I/O
// to the worker, even when the agent is offline and a pause still needs retrying.
func (h *Handler) notifyQuotaExhausted(userID, tunnelID int64) {
	cfg := h.telegram.active.Load()
	if cfg == nil || !cfg.Enabled || !cfg.Alerts.QuotaExhausted {
		return
	}
	h.telegram.enqueueAlert(telegramAlert{
		target: cfg, at: time.Now(), title: "用户流量耗尽",
		userID: userID, tunnelID: tunnelID,
	})
}

func (h *Handler) deliverAlert(ctx context.Context, a telegramAlert) {
	cfg := h.telegram.active.Load()
	if !a.valid(cfg) {
		return
	}
	if a.userID > 0 {
		name := noticeLabel(h.repo.GetUsernameByID(a.userID))
		scope := "账号总流量"
		if a.tunnelID > 0 {
			tunnel, _ := h.repo.GetTunnelName(a.tunnelID)
			scope = fmt.Sprintf("隧道 %s (#%d)", noticeLabel(tunnel), a.tunnelID)
		}
		a.detail = fmt.Sprintf("用户 %s (#%d)\n配额 %s\n已触发相关转发规则暂停。", name, a.userID, scope)
	}
	message := fmt.Sprintf("%s · %s\n时间 %s\n%s", h.telegramPanelName(), a.title,
		a.at.Format("2006-01-02 15:04:05 MST -07:00"), a.detail)
	if !a.valid(h.telegram.active.Load()) || ctx.Err() != nil {
		return
	}
	if err := h.sendTelegram(ctx, *cfg, message); err != nil && ctx.Err() == nil {
		log.Printf("运维通知发送失败，%s", err)
	}
}

func (h *Handler) runTelegramAlerts(ctx context.Context) {
	defer h.jobsWG.Done()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case a := <-h.telegram.alerts:
			h.deliverAlert(ctx, a)
		case <-ticker.C:
			// The worker already owns these alerts. Send outside the settings
			// lock without competing for space in the quota event queue.
			for _, a := range h.collectNodeAlerts(time.Now(), h.wsServer.IsNodeOnline) {
				h.deliverAlert(ctx, a)
			}
		}
	}
}

type realmObservation uint8

const (
	realmUnknown realmObservation = iota
	realmHealthy
	realmRetrying
	realmFailed
)

type telegramNodeWatch struct {
	offlineSince, trafficSince time.Time
	completedOutage            time.Time
	realm                      realmObservation
}

// Capture the actual connection edges. A brief reconnect between two scans
// must interrupt the timer, even if the server is offline at both scans.
func (h *Handler) observeNodeConnection(id int64, online bool) {
	t := &h.telegram
	t.mu.Lock()
	defer t.mu.Unlock()
	cfg := t.active.Load()
	if cfg == nil || !cfg.Enabled || h.wsServer.IsNodeOnline(id) != online {
		return
	}
	opts := cfg.Alerts
	if opts.NodeOffline || opts.NodeRecovery || opts.TrafficAbnormal || opts.RealmFailure {
		t.watch(id).connection(time.Now(), online, opts)
	}
}

func (w *telegramNodeWatch) connection(now time.Time, online bool, opts model.TelegramAlerts) {
	if !online {
		w.trafficSince, w.realm = time.Time{}, realmUnknown
		if (opts.NodeOffline || opts.NodeRecovery) && w.offlineSince.IsZero() {
			w.offlineSince = now
		}
	} else if !w.offlineSince.IsZero() {
		if now.Sub(w.offlineSince) >= 2*time.Minute {
			w.completedOutage = w.offlineSince
		}
		w.offlineSince = time.Time{}
	}
}

func (t *telegramService) watch(id int64) *telegramNodeWatch {
	if t.watches[id] == nil {
		t.watches[id] = &telegramNodeWatch{}
	}
	return t.watches[id]
}

// The supervisor counts exits, including the first one before any retry.
// Require two bad reports and at least one failed restart. Stopped idle
// kernels, changing configurations and accounting errors are not outages.
func (h *Handler) observeRealm(id int64, desired, matches bool, s agentKernelState) {
	t := &h.telegram
	cfg := t.active.Load()
	if cfg == nil || !cfg.Enabled || !cfg.Alerts.RealmFailure {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if cfg.Revision != t.active.Load().Revision {
		return
	}
	w := t.watch(id)
	switch {
	case !desired || s.Running:
		w.realm = realmHealthy
	case !matches || s.Error == "":
		w.realm = realmUnknown
	case s.Restarts >= 2 && (w.realm == realmRetrying || w.realm == realmFailed):
		w.realm = realmFailed
	default:
		w.realm = realmRetrying
	}
}

// Keep incidents on unrelated edits, including changes to the daily report.
func activeIncidents(cfg model.TelegramSettings) map[int64]model.TelegramIncident {
	if !cfg.Enabled {
		return nil
	}
	next := make(map[int64]model.TelegramIncident)
	for id, state := range cfg.Incidents {
		if !cfg.Alerts.NodeOffline && !cfg.Alerts.NodeRecovery {
			state.OfflineAt = 0
		}
		state.Traffic = state.Traffic && cfg.Alerts.TrafficAbnormal
		state.Realm = state.Realm && cfg.Alerts.RealmFailure
		if state != (model.TelegramIncident{}) {
			next[id] = state
		}
	}
	return next
}

func (t *telegramService) trimWatches(cfg model.TelegramSettings) {
	if !cfg.Enabled {
		clear(t.watches)
		return
	}
	for _, w := range t.watches {
		if !cfg.Alerts.NodeOffline && !cfg.Alerts.NodeRecovery {
			w.offlineSince, w.completedOutage = time.Time{}, time.Time{}
		}
		if !cfg.Alerts.TrafficAbnormal {
			w.trafficSince = time.Time{}
		}
		if !cfg.Alerts.RealmFailure {
			w.realm = realmUnknown
		}
	}
}

func (h *Handler) collectNodeAlerts(now time.Time, online func(int64) bool) []telegramAlert {
	t := &h.telegram
	cfg := t.active.Load()
	if cfg == nil || !cfg.Enabled {
		return nil
	}
	opts := cfg.Alerts
	if !opts.NodeOffline && !opts.NodeRecovery && !opts.TrafficAbnormal && !opts.RealmFailure {
		return nil
	}
	nodes, err := h.repo.TelegramNodes()
	if err != nil {
		log.Print("无法读取运维通知所需的服务器状态")
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	current := *t.active.Load()
	if cfg.Revision != current.Revision {
		return nil
	}
	next := make(map[int64]model.TelegramIncident)
	watches := make(map[int64]*telegramNodeWatch, len(nodes))
	var pending []telegramAlert
	for _, n := range nodes {
		w := t.watch(n.ID)
		watches[n.ID] = w
		state := current.Incidents[n.ID]
		add := func(title, detail string) {
			pending = append(pending, telegramAlert{
				target: cfg, at: now, title: title,
				detail: fmt.Sprintf("服务器 %s (#%d)\n%s", noticeLabel(n.Name), n.ID, detail),
			})
		}
		w.observe(now, online(n.ID), strings.TrimSpace(n.NftError) != "", opts, &state, add)
		if state != (model.TelegramIncident{}) {
			next[n.ID] = state
		}
	}
	t.watches = watches
	// Claim transitions before delivery, as with scheduled reports. A restart
	// or ambiguous HTTP response must not repeat an ongoing incident.
	if !maps.Equal(current.Incidents, next) {
		current.Incidents = next
		if err := h.repo.SaveTelegramSettings(current); err != nil {
			log.Print("保存运维通知状态失败")
			return nil
		}
		t.active.Store(&current)
	}
	return pending
}

func (w *telegramNodeWatch) observe(now time.Time, online, abnormal bool, opts model.TelegramAlerts, state *model.TelegramIncident, add func(string, string)) {
	w.connection(now, online, opts)
	since := w.offlineSince
	if !w.completedOutage.IsZero() {
		since = w.completedOutage
	}
	if state.OfflineAt == 0 && !since.IsZero() && now.Sub(since) >= 2*time.Minute {
		state.OfflineAt = since.UnixMilli()
		if opts.NodeOffline {
			add("服务器离线", "已连续离线 2 分钟，请检查 Agent 和网络连接。")
		}
	}
	if online || !w.completedOutage.IsZero() {
		if state.OfflineAt != 0 && opts.NodeRecovery {
			duration := now.Sub(time.UnixMilli(state.OfflineAt))
			add("服务器恢复", fmt.Sprintf("已重新上线，本次离线约 %d 分钟。", int(duration.Minutes())))
		}
		state.OfflineAt = 0
		w.completedOutage = time.Time{}
	}
	if !online {
		return // A disconnected agent cannot confirm or clear a kernel incident.
	}
	if !abnormal {
		w.trafficSince, state.Traffic = time.Time{}, false
	} else if opts.TrafficAbnormal && !state.Traffic {
		if w.trafficSince.IsZero() {
			w.trafficSince = now
		}
		if now.Sub(w.trafficSince) >= 5*time.Minute {
			state.Traffic = true
			add("流量统计异常", "流量统计已连续异常 5 分钟，请在服务器页查看计量状态。")
		}
	}
	switch w.realm {
	case realmHealthy:
		state.Realm = false
	case realmFailed:
		if opts.RealmFailure && !state.Realm {
			state.Realm = true
			add("Realm 运行异常", "自动重启后仍未正常运行，请检查 Realm 日志。")
		}
	}
}
