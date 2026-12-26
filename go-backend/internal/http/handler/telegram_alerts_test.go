package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"go-backend/internal/store/model"
)

func telegramAlertsFixture(t *testing.T, alerts model.TelegramAlerts) (*Handler, int64) {
	t.Helper()
	h := loginFixture(t)
	f := mockConfig()
	f.Alerts = &alerts
	f.Success, f.Failure = false, false
	if res := tgAPI(t, h, "save", f, 0); res.Code != 0 || res.Data.Alerts != alerts {
		t.Fatalf("save alerts: %d %s", res.Code, res.Msg)
	}
	return h, seedRelayTargetNode(t, h.repo, "上海\n线路", "192.0.2.1")
}

func expectAlerts(t *testing.T, h *Handler, titles ...string) {
	t.Helper()
	if len(h.telegram.alerts) != len(titles) {
		t.Fatalf("got %d alerts, want %v", len(h.telegram.alerts), titles)
	}
	for _, title := range titles {
		a := <-h.telegram.alerts
		if a.title != title || strings.Contains(a.detail, "agent-secret") || strings.Contains(a.detail, "上海\n") {
			t.Fatalf("unexpected alert %+v", a)
		}
	}
}

// Collect a sequence of checks without starting the delivery worker.
func (h *Handler) checkTelegramNodes(now time.Time, online func(int64) bool) {
	for _, a := range h.collectNodeAlerts(now, online) {
		h.telegram.enqueueAlert(a)
	}
}

func TestTelegramReconnectBetweenScans(t *testing.T) {
	h, id := telegramAlertsFixture(t, model.TelegramAlerts{NodeOffline: true, NodeRecovery: true})
	start := time.Now()
	at := func(sec int) time.Time { return start.Add(time.Duration(sec) * time.Second) }
	w := h.telegram.watch(id)
	opts := h.telegram.active.Load().Alerts
	w.connection(at(0), false, opts)
	w.connection(at(119), true, opts)
	w.connection(at(120), false, opts)
	h.checkTelegramNodes(at(125), func(int64) bool { return false })
	expectAlerts(t, h)
	h.checkTelegramNodes(at(235), func(int64) bool { return false })
	expectAlerts(t, h)
	w.connection(at(241), true, opts)
	h.checkTelegramNodes(at(245), func(int64) bool { return true })
	h.checkTelegramNodes(at(255), func(int64) bool { return true })
	expectAlerts(t, h, "服务器离线", "服务器恢复")
}

func TestTelegramNodeAlertTimingRecoveryRestartAndDeletion(t *testing.T) {
	h, id := telegramAlertsFixture(t, model.TelegramAlerts{NodeOffline: true, NodeRecovery: true})
	never := seedRelayTargetNode(t, h.repo, "未安装", "192.0.2.2")
	mustWriteFixture(t, h.repo.DB().Model(&model.Node{}).Where("id = ?", never).Update("version", nil).Error)
	start := time.Unix(1800000000, 0)
	sample := func(seconds int, connected bool) {
		t.Helper()
		h.checkTelegramNodes(start.Add(time.Duration(seconds)*time.Second), func(nodeID int64) bool {
			if nodeID != id {
				t.Fatal("monitored a server without an agent")
			}
			return connected
		})
	}
	sample(0, false)
	sample(119, false)
	sample(119, true)
	sample(121, false)
	sample(240, false)
	expectAlerts(t, h)
	sample(241, false)
	sample(361, false)
	expectAlerts(t, h, "服务器离线")
	// A pre-alerts client edits login settings, then the panel restarts.
	f := mockConfig()
	f.Token, f.Revision = "", 1
	if res := tgAPI(t, h, "save", f, 0); res.Code != 0 || !res.Data.Alerts.NodeRecovery {
		t.Fatal("omitting alerts reset the switches")
	}
	h = New(h.repo, h.jwtSecret)
	sample(500, false)
	sample(700, false)
	sample(701, true)
	sample(702, true)
	expectAlerts(t, h, "服务器恢复")
	sample(710, false)
	sample(830, false)
	expectAlerts(t, h, "服务器离线")
	mustWriteFixture(t, h.repo.DB().Delete(&model.Node{}, id).Error)
	sample(900, true)
	if len(h.telegram.watches) != 0 || len(h.telegram.active.Load().Incidents) != 0 {
		t.Fatal("deleted server retained")
	}
	expectAlerts(t, h)
}

func TestTelegramRecoveryIndependentOfOfflineSwitch(t *testing.T) {
	h, _ := telegramAlertsFixture(t, model.TelegramAlerts{NodeRecovery: true})
	at := time.Now()
	offline := func(int64) bool { return false }
	h.checkTelegramNodes(at, offline)
	h.checkTelegramNodes(at.Add(2*time.Minute), offline)
	expectAlerts(t, h)
	h.checkTelegramNodes(at.Add(3*time.Minute), func(int64) bool { return true })
	expectAlerts(t, h, "服务器恢复")
}

func TestTelegramMeterAndRealmAlerts(t *testing.T) {
	h, id := telegramAlertsFixture(t, model.TelegramAlerts{TrafficAbnormal: true, RealmFailure: true})
	start := time.Now()
	sample := func(seconds int, connected bool) {
		h.checkTelegramNodes(start.Add(time.Duration(seconds)*time.Second), func(int64) bool { return connected })
	}
	meter := func(msg string) {
		if _, err := h.repo.SetNodeNftError(id, msg); err != nil {
			t.Fatal(err)
		}
	}
	meter("pending agent-secret")
	sample(0, true)
	sample(299, true)
	sample(310, false)
	sample(315, true)
	meter("")
	sample(605, true)
	meter("nft agent-secret")
	sample(620, true)
	sample(919, true)
	expectAlerts(t, h)
	sample(920, true)
	sample(1200, true)
	expectAlerts(t, h, "流量统计异常")

	failure := agentKernelState{Restarts: 3, Error: "log: agent-secret"}
	h.observeRealm(id, false, true, failure) // idle
	h.observeRealm(id, true, false, failure) // applying a different config
	sample(1210, true)
	h.observeRealm(id, true, true, failure) // transient exit
	sample(1220, true)
	h.observeRealm(id, true, true, agentKernelState{Running: true})
	sample(1230, true)
	h.observeRealm(id, true, true, agentKernelState{Restarts: 1, Error: "exit"})
	sample(1240, true)
	expectAlerts(t, h)
	h.observeRealm(id, true, true, failure)
	sample(1255, true)
	sample(1270, true)
	expectAlerts(t, h, "Realm 运行异常")
	h = New(h.repo, h.jwtSecret)
	sample(1310, true)
	h.observeRealm(id, true, true, failure)
	h.observeRealm(id, true, true, failure)
	sample(1620, true)
	expectAlerts(t, h)
	meter("")
	h.observeRealm(id, true, true, agentKernelState{Running: true})
	sample(1640, true)
	meter("nft")
	sample(1650, true)
	h.observeRealm(id, true, true, failure)
	h.observeRealm(id, true, true, failure)
	sample(1950, true)
	expectAlerts(t, h, "流量统计异常", "Realm 运行异常")
}

func TestTelegramAlertDeliveryAndDisable(t *testing.T) {
	h, id := telegramAlertsFixture(t, model.TelegramAlerts{NodeOffline: true, QuotaExhausted: true})
	tunnel := seedTunnelForNftables(t, h, "专线\nA", id)
	sent := 0
	h.telegram.transport = mockTelegram(func(r *http.Request) (*http.Response, error) {
		var msg struct {
			TopicID int64  `json:"message_thread_id"`
			Text    string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil || msg.TopicID != 4 ||
			!strings.Contains(msg.Text, "用户流量耗尽") || !strings.Contains(msg.Text, "audit-admin") ||
			!strings.Contains(msg.Text, "专线 A") || strings.Contains(msg.Text, mockBotKey) {
			t.Errorf("bad alert %v %+v", err, msg)
		}
		sent++
		return tgReply(200, `{"ok":true}`), nil
	})
	h.notifyQuotaExhausted(1, tunnel)
	if len(h.telegram.alerts) != 1 {
		t.Fatal("expected one pending alert")
	}
	f := mockConfig()
	f.Revision, f.Token = 1, ""
	if res := tgAPI(t, h, "save", f, 0); res.Code != 0 {
		t.Fatal("saving unrelated settings failed")
	}
	h.deliverAlert(context.Background(), <-h.telegram.alerts)
	if sent != 1 {
		t.Fatal("alert missing")
	}
	now := time.Now()
	h.checkTelegramNodes(now, h.wsServer.IsNodeOnline)
	h.checkTelegramNodes(now.Add(2*time.Minute), h.wsServer.IsNodeOnline)
	if len(h.telegram.alerts) != 1 {
		t.Fatal("expected a pending offline alert")
	}
	f.Revision, f.Enabled = 2, false
	if res := tgAPI(t, h, "save", f, 0); res.Code != 0 || len(h.telegram.active.Load().Incidents) != 0 {
		t.Fatal("disabling did not clear alert state")
	}
	h.deliverAlert(context.Background(), <-h.telegram.alerts)
	h.notifyQuotaExhausted(1, 0)
	h.checkTelegramNodes(now.Add(8*time.Minute), h.wsServer.IsNodeOnline)
	expectAlerts(t, h)
	if sent != 1 {
		t.Fatal("disabled channel delivered stale message")
	}
}
