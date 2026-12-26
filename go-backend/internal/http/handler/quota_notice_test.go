package handler

import (
	"testing"
	"time"

	"go-backend/internal/store/model"
)

func enableQuotaAlerts(h *Handler) {
	h.initTelegram()
	h.telegram.active.Store(&model.TelegramSettings{
		Enabled: true,
		Alerts:  model.TelegramAlerts{QuotaExhausted: true},
	})
}

// No delivery worker is started. Check exactly what enforcement enqueued.
func checkQuotaAlerts(t *testing.T, h *Handler, tunnels ...int64) {
	t.Helper()
	if n := len(h.telegram.alerts); n != len(tunnels) {
		t.Fatalf("expected %d quota notices, got %d", len(tunnels), n)
	}
	for _, tunnel := range tunnels {
		if n := <-h.telegram.alerts; n.userID != 2 || n.tunnelID != tunnel {
			t.Fatalf("wrong quota scope user=%d tunnel=%d", n.userID, n.tunnelID)
		}
	}
}

func TestQuotaAlertOncePerPauseAndAgainAfterReset(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, nil)
	h := a.h
	enableQuotaAlerts(h)
	db := h.repo.DB()
	mustWriteFixture(t, db.Create(&model.Forward{ID: 32, UserID: 2, UserName: "review", Name: "other",
		TunnelID: 10, RemoteAddr: "192.0.2.2:80", Strategy: "round", Status: 1}).Error)
	mustWriteFixture(t, db.Create(&model.ForwardPort{ForwardID: 32, NodeID: 1, Port: 30002}).Error)
	mustWriteFixture(t, db.Model(&model.User{}).Where("id=2").Updates(map[string]any{
		"flow_mib": 1, "in_flow": mibBytes,
	}).Error)
	h.enforceUserForwardFlowLimit(2)
	h.enforceUserForwardFlowLimit(2)
	checkQuotaAlerts(t, h, 0)
	for _, id := range []int64{31, 32} {
		if row, err := h.getForwardRecord(id); err != nil || row.Status != 0 || row.PauseReason != model.ForwardPauseReasonQuota {
			t.Fatalf("quota pause failed: %+v %v", row, err)
		}
	}
	if res := postJSON(t, router, token, "/api/v1/user/reset", map[string]any{"id": 2}); res.Code != 0 {
		t.Fatalf("reset: %+v", res)
	}
	mustWriteFixture(t, db.Model(&model.User{}).Where("id=2").Update("out_flow", mibBytes).Error)
	h.enforceUserForwardFlowLimit(2)
	checkQuotaAlerts(t, h, 0)
}

func TestQuotaAlertTunnelPauseRetries(t *testing.T) {
	a, _ := setupPartialForward(t, false)
	h := a.h
	enableQuotaAlerts(h)
	db := h.repo.DB()
	mustWriteFixture(t, db.Model(&model.User{}).Where("id=2").Update("flow_mib", 0).Error)
	mustWriteFixture(t, db.Model(&model.UserTunnel{}).Where("id=51").Updates(map[string]any{
		"flow_mib": 1, "in_flow": mibBytes,
	}).Error)
	h.enforceUserTunnelForwardLimits(51)
	if f, err := h.getForwardRecord(31); err != nil || f.PausePending != 1 {
		t.Fatalf("expected pending pause, got %+v %v", f, err)
	}
	checkQuotaAlerts(t, h, 10)
	h.retryPendingPauseForwards()
	h.enforceUserTunnelForwardLimits(51)
	mustWriteFixture(t, h.repo.ReplaceForwardPorts(31, []forwardPortReplaceEntry{{NodeID: 1, Port: 30001}}))
	h.retryPendingPauseForwards()
	checkQuotaAlerts(t, h)
}

func TestQuotaAlertAccountEdit(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, nil)
	h := a.h
	enableQuotaAlerts(h)
	mustWriteFixture(t, h.repo.DB().Model(&model.User{}).Where("id=2").Update("in_flow", mibBytes).Error)
	for range 2 {
		res := postJSON(t, router, token, "/api/v1/user/update", map[string]any{"id": 2, "user": "review", "flowMiB": 1})
		if res.Code != 0 {
			t.Fatalf("edit: %+v", res)
		}
	}
	checkQuotaAlerts(t, h, 0)
}

func TestQuotaAlertRequiresPersistedPause(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, nil)
	h := a.h
	enableQuotaAlerts(h)
	db := h.repo.DB()
	mustWriteFixture(t, db.Model(&model.User{}).Where("id=2").Updates(map[string]any{
		"flow_mib": 1, "in_flow": mibBytes,
	}).Error)
	mustWriteFixture(t, db.Exec("CREATE TRIGGER fail_pause BEFORE UPDATE OF pause_pending ON forward BEGIN SELECT RAISE(FAIL,'blocked'); END").Error)
	h.enforceUserForwardFlowLimit(2)
	res := postJSON(t, router, token, "/api/v1/user/update", map[string]any{"id": 2, "user": "review", "flowMiB": 1})
	if res.Code == 0 {
		t.Fatal("expected account update to roll back")
	}
	checkQuotaAlerts(t, h)
}

func TestQuotaAlertOnlyForNewQuotaPause(t *testing.T) {
	for _, reason := range []string{model.ForwardPauseReasonDisabled, model.ForwardPauseReasonExpired, model.ForwardPauseReasonManual} {
		t.Run(reason, func(t *testing.T) {
			a, _, _ := setupForwardReconciliation(t, nil)
			h := a.h
			enableQuotaAlerts(h)
			update := map[string]any{"flow_mib": 1, "in_flow": mibBytes}
			switch reason {
			case model.ForwardPauseReasonDisabled:
				update["status"] = 0
			case model.ForwardPauseReasonExpired:
				update["exp_time"] = time.Now().Add(-time.Hour).UnixMilli()
			case model.ForwardPauseReasonManual:
				mustWriteFixture(t, h.repo.UpdateForwardStatusWithReason(31, 0, reason, time.Now().UnixMilli()))
			}
			mustWriteFixture(t, h.repo.DB().Model(&model.User{}).Where("id=2").Updates(update).Error)
			h.enforceUserForwardFlowLimit(2)
			checkQuotaAlerts(t, h)
		})
	}
}
