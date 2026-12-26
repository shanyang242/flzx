package handler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode/utf16"

	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

func reportLocation(zone string) (*time.Location, error) {
	if zone != "" && zone != "Local" && len(zone) <= 100 {
		if loc, err := time.LoadLocation(zone); err == nil {
			return loc, nil
		}
	}
	return nil, errors.New("请保存有效的日报时区，如 Asia/Shanghai")
}

func updateReportSchedule(cfg *model.TelegramSettings, in telegramForm, now time.Time) error {
	previous := cfg.DailyReport
	// A client that only edits login notices can omit the report preferences.
	if in.DailyReport != nil {
		cfg.DailyReport = *in.DailyReport
	}
	report := cfg.DailyReport
	if _, err := time.Parse("15:04", report.Time); err != nil || len(report.Time) != 5 {
		return errors.New("请按 HH:mm 设置每日推送时间")
	}
	switch report.Limit {
	case 0, 5, 10, 20:
	default:
		return errors.New("排行数量可选前 5、10、20 或全部")
	}
	if !report.Enabled && report.TimeZone == "" {
		return nil
	}
	loc, err := reportLocation(report.TimeZone)
	if err != nil {
		return err
	}
	if in.Enabled && report.Enabled && (!cfg.Enabled || !previous.Enabled ||
		previous.Time != report.Time || previous.TimeZone != report.TimeZone ||
		cfg.ChatID != in.ChatID || cfg.TopicID != in.TopicID || in.Token != "") {
		// Don't send a retrospective report when enabling a past time.
		first := now.In(loc)
		if first.Format("15:04") > report.Time {
			first = first.AddDate(0, 0, 1)
		}
		cfg.ReportFrom = first.Format(time.DateOnly)
	}
	return nil
}

// Keep long reports off the login queue and out of maintenance jobs.
func (h *Handler) runTelegramReports(ctx context.Context) {
	defer h.jobsWG.Done()
	for ctx.Err() == nil {
		if err := h.runDueTelegramReport(ctx, time.Now()); err != nil && ctx.Err() == nil {
			log.Printf("每日流量报告发送失败，%s", err)
		}
		timer := time.NewTimer(time.Until(time.Now().Truncate(time.Minute).Add(time.Minute)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (h *Handler) runDueTelegramReport(ctx context.Context, now time.Time) error {
	t := &h.telegram
	cfg := t.active.Load()
	if cfg == nil || !cfg.Enabled || !cfg.DailyReport.Enabled {
		return nil
	}
	loc, err := reportLocation(cfg.DailyReport.TimeZone)
	if err != nil {
		return err
	}
	local := now.In(loc)
	day := local.Format(time.DateOnly)
	// Compare wall time, so a skipped minute at a DST change or a restart
	// later on the due date still gets one chance to deliver.
	if day < cfg.ReportFrom || day <= cfg.ReportDay || local.Format("15:04") < cfg.DailyReport.Time {
		return nil
	}
	messages, err := h.telegramReportMessages(cfg.DailyReport, now)
	if err != nil {
		return err
	}
	t.mu.Lock()
	current := *t.active.Load()
	if current.Revision != cfg.Revision || ctx.Err() != nil {
		t.mu.Unlock()
		return nil
	}
	claimed, err := h.repo.ClaimTelegramReport(cfg.Revision, day)
	if err == nil && claimed {
		current.ReportDay = day
		t.active.Store(&current)
	}
	t.mu.Unlock()
	if err != nil || !claimed {
		return err
	}
	return h.sendTelegramReport(ctx, current, messages)
}

func (h *Handler) sendTelegramReport(ctx context.Context, cfg model.TelegramSettings, messages []string) error {
	for i, message := range messages {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
		if h.telegram.active.Load().Revision != cfg.Revision {
			return errors.New("通知设置已更新，已停止发送日报")
		}
		if err := h.sendTelegram(ctx, cfg, message); err != nil {
			if i > 0 {
				return fmt.Errorf("已发送 %d/%d 条，%w", i, len(messages), err)
			}
			return err
		}
	}
	return nil
}

func (h *Handler) telegramReportMessages(report model.TelegramDailyReport, now time.Time) ([]string, error) {
	loc, err := reportLocation(report.TimeZone)
	if err != nil {
		return nil, err
	}
	local := now.In(loc)
	data, err := h.repo.TelegramTraffic(local, report)
	if err != nil {
		return nil, errors.New("无法读取日报流量数据")
	}
	return formatTelegramReport(h.telegramPanelName(), local, data), nil
}

func reportBytes(bytes int64) string {
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	value := float64(bytes)
	for _, unit := range []string{"KB", "MB", "GB", "TB", "PB", "EB"} {
		value /= 1024
		if value < 1024 {
			return fmt.Sprintf("%.2f %s", value, unit)
		}
	}
	return ""
}

func rankMark(index int, medals bool) string {
	if medals && index < 3 {
		return [...]string{"🥇", "🥈", "🥉"}[index]
	}
	if index < 20 {
		return string('①' + rune(index))
	}
	return fmt.Sprintf("%d.", index+1)
}

func formatTelegramReport(panel string, now time.Time, data repo.TelegramTraffic) []string {
	header := fmt.Sprintf("📊 %s · 每日流量报告\n📅 %s", panel, now.AddDate(0, 0, -1).Format(time.DateOnly))
	peak := "—"
	if data.Peak > 0 {
		peak = data.PeakStart.Format("15:04") + " - " + data.PeakStart.Add(time.Hour).Format("15:04")
	}
	var pages []string
	var page strings.Builder
	fmt.Fprintf(&page, "%s\n\n📈 流量概览\n昨日用量　%s\n今日已用　%s\n昨日峰值　%s\n高峰时段　%s",
		header, reportBytes(data.Yesterday), reportBytes(data.Today), reportBytes(data.Peak), peak)
	// Split only between rows. Labels are bounded by noticeLabel and the
	// repeated section title keeps continuation messages self-contained.
	units := func(s string) int {
		n := 0
		for _, r := range s {
			n += utf16.RuneLen(r)
		}
		return n
	}
	used := units(page.String())
	section := func(title string, rows []repo.TelegramRanking, medals, owners bool) {
		for i, row := range rows {
			name := noticeLabel(row.Name)
			if owners {
				name += " · " + noticeLabel(row.Owner)
			}
			line := fmt.Sprintf("\n%s %s　%s", rankMark(i, medals), name, reportBytes(row.Bytes))
			prefix := ""
			if i == 0 {
				prefix = "\n\n" + title
			}
			lineSize := units(line)
			if used+units(prefix)+lineSize > 4096 {
				pages = append(pages, page.String())
				page.Reset()
				used = 0
				prefix = header + "\n\n" + title
			}
			page.WriteString(prefix)
			page.WriteString(line)
			used += units(prefix) + lineSize
		}
	}
	section("🏆 昨日用户用量排行", data.Users, true, false)
	section("🚇 隧道累计用量", data.Tunnels, false, false)
	section("🔀 转发规则累计用量", data.Forwards, false, data.HasRegularUsers)
	return append(pages, page.String())
}
