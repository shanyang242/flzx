package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
	"unicode/utf16"

	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

func reportForm() telegramForm {
	form := mockConfig()
	form.DailyReport = &model.TelegramDailyReport{
		Enabled: true, Time: "08:00", TimeZone: "Asia/Shanghai",
		Users: true, Tunnels: true, Forwards: true, Limit: 5,
	}
	return form
}

func TestTelegramReportConfiguration(t *testing.T) {
	h := loginFixture(t)
	initial := tgAPI(t, h, "get", nil, 0).Data.DailyReport
	if initial.Enabled || initial.Time != "08:00" || initial.TimeZone != "" || initial.Limit != 5 || !initial.Users || !initial.Tunnels || !initial.Forwards {
		t.Fatalf("bad initial preferences: %+v", initial)
	}
	for _, role := range []int{-1, 1} {
		if tgAPI(t, h, "test-report", map[string]int{"revision": 0}, role).Code != 403 {
			t.Fatal("report test open to non-admin")
		}
	}
	for _, mutate := range []func(*model.TelegramDailyReport){
		func(d *model.TelegramDailyReport) { d.Time = "8:00" },
		func(d *model.TelegramDailyReport) { d.Time = "24:00" },
		func(d *model.TelegramDailyReport) { d.TimeZone = "Local" },
		func(d *model.TelegramDailyReport) { d.TimeZone = "Not/AZone" },
		func(d *model.TelegramDailyReport) { d.Limit = -1 },
		func(d *model.TelegramDailyReport) { d.Limit = 6 },
	} {
		f := reportForm()
		mutate(f.DailyReport)
		if res := tgAPI(t, h, "save", f, 0); res.Code == 0 {
			t.Fatal("invalid schedule accepted", f.DailyReport)
		}
	}
	f := reportForm()
	f.DailyReport.Limit = 0
	f.DailyReport.Tunnels = false
	if res := tgAPI(t, h, "save", f, 0); res.Code != 0 {
		t.Fatal(res.Msg)
	}
	oldClient := mockConfig()
	oldClient.Token, oldClient.Revision = "", 1
	if res := tgAPI(t, h, "save", oldClient, 0); res.Code != 0 {
		t.Fatal(res.Msg)
	}
	h = New(h.repo, h.jwtSecret)
	if got := tgAPI(t, h, "get", nil, 0).Data.DailyReport; got != *f.DailyReport {
		t.Fatalf("lost preferences: %+v", got)
	}
	if tgAPI(t, h, "test-report", map[string]int{"revision": 1}, 0).Code != 409 {
		t.Fatal("stale report request")
	}
}

func TestTelegramReportSnapshotAndScope(t *testing.T) {
	h := loginFixture(t)
	report := *reportForm().DailyReport
	now := time.Date(2026, 12, 26, 0, 25, 0, 0, time.UTC) // 08:25 Shanghai
	start := now.Add(-32*time.Hour - 25*time.Minute)
	const mb = 1024 * 1024
	seed := func(row any) {
		t.Helper()
		if err := h.repo.DB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	message := func() string {
		t.Helper()
		msg, err := h.telegramReportMessages(report, now)
		if err != nil || len(msg) != 1 {
			t.Fatalf("report: %v, %v", msg, err)
		}
		return msg[0]
	}
	seed(&model.Tunnel{ID: 1, Name: "香港"})
	seed(&model.Forward{ID: 1, Name: "主线", TunnelID: 1, UserID: 1, RawInFlow: 3 * mb, RawOutFlow: 2 * mb, InFlow: 10 * mb})
	seed(&model.Forward{ID: 2, Name: "零流量", TunnelID: 1, UserID: 1})
	seed(&model.StatisticsFlow{UserID: 1, CreatedTime: start.UnixMilli(), Flow: 2 * mb, TotalFlow: 100 * mb})
	first := message()
	if strings.Contains(first, "audit-admin") || strings.Contains(first, "用户用量") || !strings.Contains(first, "主线　5.00 MB") {
		t.Fatalf("single admin: %s", first)
	}
	seed(&model.User{ID: 2, RoleID: 1, User: "Alice"})
	seed(&model.Forward{ID: 3, Name: "备用", TunnelID: 1, UserID: 2, RawOutFlow: mb, Status: 0})
	for hour, usage := range map[int]int64{-1: 900, 0: 6, 22: 7, 24: 20, 32: 1, 33: 200} {
		seed(&model.StatisticsFlow{UserID: 2, CreatedTime: start.Add(time.Duration(hour) * time.Hour).UnixMilli(), Flow: usage * mb})
	}
	got := message()
	for _, want := range []string{"📅 2026-12-25", "昨日用量　15.00 MB", "今日已用　21.00 MB", "昨日峰值　8.00 MB",
		"00:00 - 01:00", "🥇 Alice　13.00 MB", "🥈 audit-admin　2.00 MB", "香港　6.00 MB", "① 主线 · audit-admin　5.00 MB", "② 备用 · Alice　1.00 MB"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q: %s", want, got)
		}
	}
	for _, unwanted := range []string{"零流量", "全站统计", "管理员个人", "用户总数", "累计原始流量", "UTC+", "🕗"} {
		if strings.Contains(got, unwanted) {
			t.Fatal("unwanted text", unwanted)
		}
	}
	report.Users, report.Tunnels, report.Forwards = false, false, false
	if msg := message(); strings.Contains(msg, "累计") || strings.Contains(msg, "排行") || !strings.Contains(msg, "15.00 MB") {
		t.Fatal(msg)
	}
	report.Forwards = true
	for i := 0; i < 5; i++ {
		seed(&model.Forward{Name: "其他", TunnelID: 1, UserID: 1, RawOutFlow: 3 * mb})
	}
	if msg := message(); strings.Contains(msg, "备用") || strings.Count(msg, "其他") != 4 {
		t.Fatal(msg)
	}
	report.Limit = 0
	if msg := message(); !strings.Contains(msg, "⑦ 备用") {
		t.Fatal(msg)
	}
}

func TestTelegramReportScheduledOnceAndTestIndependent(t *testing.T) {
	h := loginFixture(t)
	form := reportForm()
	// Pick a future day so the real save time cannot affect this test.
	due := time.Date(time.Now().Year()+1, 2, 1, 0, 0, 0, 0, time.UTC)
	if res := tgAPI(t, h, "save", form, 0); res.Code != 0 {
		t.Fatal(res.Msg)
	}
	var calls int
	transport := mockTelegram(func(r *http.Request) (*http.Response, error) {
		calls++
		var payload struct {
			Text    string
			TopicID int `json:"message_thread_id"`
		}
		if json.NewDecoder(r.Body).Decode(&payload) != nil || !strings.Contains(payload.Text, "每日流量报告") || payload.TopicID != 4 {
			t.Error("missing report or topic")
		}
		return tgReply(200, `{"ok":true}`), nil
	})
	h.telegram.transport = transport
	check := func(at time.Time, want int) {
		t.Helper()
		if err := h.runDueTelegramReport(context.Background(), at); err != nil || calls != want {
			t.Fatalf("at %v: calls=%d want=%d err=%v", at, calls, want, err)
		}
	}
	check(due.Add(-time.Minute), 0)
	check(due, 1)
	check(due.Add(time.Minute), 1)
	if res := tgAPI(t, h, "test-report", map[string]int{"revision": 1}, 0); res.Code != 0 || calls != 2 {
		t.Fatal("explicit test failed", res.Msg, calls)
	}
	if tgAPI(t, h, "test", map[string]int{"revision": 1}, 0).Code != 429 {
		t.Fatal("tests should share cooldown")
	}
	h = New(h.repo, h.jwtSecret)
	h.telegram.transport = transport
	check(due.Add(time.Hour), 2)
	check(due.Add(25*time.Hour), 3)
	form.Revision, form.Token, form.Enabled = 1, "", false
	if res := tgAPI(t, h, "save", form, 0); res.Code != 0 {
		t.Fatal(res.Msg)
	}
	check(due.Add(48*time.Hour), 3)
	if res := tgAPI(t, h, "test-report", map[string]int{"revision": 2}, 0); res.Code != 0 || calls != 4 {
		t.Fatal("explicit test when disabled", res.Msg, calls)
	}
	form.Revision, form.Enabled, form.DailyReport.Enabled = 2, true, false
	if res := tgAPI(t, h, "save", form, 0); res.Code != 0 {
		t.Fatal(res.Msg)
	}
	check(due.Add(72*time.Hour), 4)
}

func TestTelegramReportSplitting(t *testing.T) {
	snapshot := repo.TelegramTraffic{HasRegularUsers: true}
	for i := 0; i < 100; i++ {
		snapshot.Forwards = append(snapshot.Forwards, repo.TelegramRanking{
			Name: fmt.Sprintf("id%03d\n%s", i, strings.Repeat("🌏", 105)), Owner: "user", Bytes: 1111,
		})
	}
	pages := formatTelegramReport("FLZX", time.Now(), snapshot)
	if len(pages) < 2 {
		t.Fatal("long report not split")
	}
	for _, page := range pages {
		if len(utf16.Encode([]rune(page))) > 4096 || !strings.Contains(page, "转发规则累计用量") || strings.Contains(page, "\n🌏") {
			t.Fatal("bad split or injected newline")
		}
	}
	all := strings.Join(pages, "\n")
	for i := 0; i < 100; i++ {
		if strings.Count(all, fmt.Sprintf("id%03d ", i)) != 1 {
			t.Fatalf("lost or duplicated row %d", i)
		}
	}
}

func TestTelegramReportLongDayAndLateActivation(t *testing.T) {
	h := loginFixture(t)
	f := reportForm()
	f.DailyReport.TimeZone = "America/New_York"
	f.DailyReport.Time = "23:50"
	loc, err := reportLocation(f.DailyReport.TimeZone)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 2, 23, 55, 0, 0, loc)
	var cfg model.TelegramSettings
	if err := updateReportSchedule(&cfg, f, now.UTC()); err != nil || cfg.ReportFrom != "2026-11-03" {
		t.Fatal("past time must start tomorrow", cfg.ReportFrom, err)
	}
	if res := tgAPI(t, h, "save", f, 0); res.Code != 0 {
		t.Fatal(res.Msg)
	}
	// Two distinct 01:00s and the first hour of the long day must all count.
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	for i := 0; i <= 25; i++ {
		row := model.StatisticsFlow{UserID: 1, CreatedTime: start.Add(time.Duration(i) * time.Hour).UnixMilli(), Flow: 1}
		if err := h.repo.DB().Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	h.pruneOldStatisticsFlow(now.UTC())
	msg, err := h.telegramReportMessages(*f.DailyReport, now.UTC())
	if err != nil || len(msg) != 1 || !strings.Contains(msg[0], "昨日用量　25 B\n今日已用　1 B") {
		t.Fatalf("wrong local date or hours: %v, %v", msg, err)
	}
}

func TestTelegramReportNoReplayAfterDeliveryFailure(t *testing.T) {
	h := loginFixture(t)
	if res := tgAPI(t, h, "save", reportForm(), 0); res.Code != 0 {
		t.Fatal(res.Msg)
	}
	now := time.Date(time.Now().Year()+1, 3, 1, 1, 0, 0, 0, time.UTC)
	calls := 0
	transport := mockTelegram(func(r *http.Request) (*http.Response, error) {
		calls++
		return tgReply(429, "{}"), nil
	})
	h.telegram.transport = transport
	if err := h.runDueTelegramReport(context.Background(), now); err == nil {
		t.Fatal("missed delivery error")
	}
	h = New(h.repo, h.jwtSecret)
	h.telegram.transport = transport
	if err := h.runDueTelegramReport(context.Background(), now.Add(time.Minute)); err != nil || calls != 1 {
		t.Fatalf("unexpected replay: %d, %v", calls, err)
	}
}
