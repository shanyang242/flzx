package handler

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode"

	"go-backend/internal/store/model"
)

type loginNotice struct {
	event        model.LoginEvent
	name, device string
	revision     int64
}

func deviceLabel(ua string) string {
	browser := "其他浏览器"
	switch {
	case strings.Contains(ua, "Edg/"):
		browser = "Edge"
	case strings.Contains(ua, "Firefox/"):
		browser = "Firefox"
	case strings.Contains(ua, "Chrome/"):
		browser = "Chrome"
	case strings.Contains(ua, "Safari/"):
		browser = "Safari"
	}
	system := "未知系统"
	for _, s := range []string{"Android", "iPhone", "iPad", "Windows", "Macintosh", "Linux"} {
		if strings.Contains(ua, s) {
			system = s
			break
		}
	}
	return browser + " / " + system
}

func noticeLabel(s string) string {
	return truncateRunes(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, s), 100)
}

func (h *Handler) enqueueLogin(a *loginAttempt, ua string) {
	cfg := h.telegram.active.Load()
	if cfg == nil || !cfg.Enabled || a.adminName == "" || !(a.Result == "success" && cfg.Success || a.Result == "failure" && cfg.Failure) {
		return
	}
	select {
	case h.telegram.queue <- loginNotice{a.LoginEvent, noticeLabel(a.adminName), deviceLabel(ua), cfg.Revision}:
	default:
		log.Print("登录通知队列已满，本次通知已跳过")
	}
}

type noticeKey struct {
	uid int64
	ip  string
}
type failures struct {
	timestamps []int64
	until      int64
}
type failureGroups map[noticeKey]*failures

// Owned by the single delivery worker. Bound the key count, timestamps per
// key and queue even if a large number of clients attempt to log in.
func (groups failureGroups) trigger(e model.LoginEvent, cfg *model.TelegramSettings) bool {
	cutoff := e.At - int64(cfg.WindowMinutes)*60000
	key := noticeKey{e.UserID, e.IP}
	g := groups[key]
	if g == nil {
		if len(groups) >= 4096 {
			for id, b := range groups {
				if b.until <= e.At && (len(b.timestamps) == 0 || b.timestamps[len(b.timestamps)-1] < cutoff) {
					delete(groups, id)
				}
			}
			if len(groups) >= 4096 {
				return false
			}
		}
		g = &failures{}
		groups[key] = g
	}
	if e.At < g.until {
		return false
	}
	keep := g.timestamps[:0]
	for _, ts := range g.timestamps {
		if ts >= cutoff {
			keep = append(keep, ts)
		}
	}
	g.timestamps = append(keep, e.At)
	if len(g.timestamps) < cfg.Threshold {
		return false
	}
	g.timestamps = nil
	g.until = e.At + int64(cfg.CooldownMinutes)*60000
	return true
}

func (n loginNotice) message(panel string, cfg *model.TelegramSettings) string {
	title := "管理员登录成功"
	if n.event.Result == "failure" {
		title = fmt.Sprintf("管理员登录失败 · %d 分钟内 %d 次", cfg.WindowMinutes, cfg.Threshold)
	}
	method := map[string]string{"password": "密码", "totp": "密码 + 动态验证码", "recovery": "密码 + 恢复码"}[n.event.Method]
	return fmt.Sprintf("%s · %s\n时间 %s\n账号 %s\n来源 %s\n验证 %s\n设备 %s",
		noticeLabel(panel), title, time.UnixMilli(n.event.At).Format("2006-01-02 15:04:05 MST -07:00"), n.name, n.event.IP, method, n.device)
}

func (h *Handler) telegramPanelName() string {
	if item, err := h.repo.GetConfigByName("app_name"); err == nil && item != nil && strings.TrimSpace(item.Value) != "" {
		return noticeLabel(item.Value)
	}
	return "FLZX"
}

func (h *Handler) runTelegram(ctx context.Context) {
	var revision int64
	groups := make(failureGroups)
	for {
		select {
		case <-ctx.Done():
			return
		case n := <-h.telegram.queue:
			cfg := h.telegram.active.Load()
			if cfg == nil || !cfg.Enabled || cfg.Revision != n.revision {
				continue
			}
			if revision != cfg.Revision {
				revision = cfg.Revision
				clear(groups)
			}
			if n.event.Result == "failure" && !groups.trigger(n.event, cfg) {
				continue
			}
			name := h.telegramPanelName()
			if current := h.telegram.active.Load(); current.Revision != cfg.Revision {
				continue
			}
			if err := h.sendTelegram(ctx, *cfg, n.message(name, cfg)); err != nil && ctx.Err() == nil {
				log.Printf("登录通知发送失败，%s", err)
			}
		}
	}
}
