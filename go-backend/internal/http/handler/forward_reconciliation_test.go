package handler

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go-backend/internal/kernel"
	"go-backend/internal/store/model"
	"go-backend/internal/ws"

	"gorm.io/gorm"
)

func setupPartialForward(t *testing.T, offlineFirst bool) (*cleanupAgent, time.Time) {
	t.Helper()
	a, _, _ := setupForwardReconciliation(t, nil)
	r := a.h.repo
	now := time.Date(2026, 12, 1, 0, 0, 5, 0, time.Local)
	for _, row := range []any{
		&model.Node{ID: 2, Name: "offline", Secret: "second-test-node", ServerIP: "192.0.2.2", Port: "30000-30010"},
		&model.NodeKernel{NodeID: 2, KernelType: kernel.TypeRealm, Version: kernel.RealmVersion, Status: kernelStatusRunning, Enabled: 1},
		&model.ChainTunnel{TunnelID: 10, ChainType: "1", NodeID: 2},
	} {
		if err := r.DB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	ports := []forwardPortReplaceEntry{{NodeID: 1, Port: 30001}, {NodeID: 2, Port: 30001}}
	if offlineFirst {
		ports[0], ports[1] = ports[1], ports[0]
	}
	if err := r.ReplaceForwardPorts(31, ports); err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Model(&model.User{}).Where("id=2").Updates(map[string]any{
		"flow_reset_at": now.AddDate(0, -1, 0).UnixMilli(), "flow_reset_time": 1, "flow_mib": 1, "in_flow": 1048576,
	}).Error; err != nil {
		t.Fatal(err)
	}
	return a, now
}

func TestForwardPausedRedeployOfflineEntryFirst(t *testing.T) {
	for _, reason := range []string{model.ForwardPauseReasonManual, model.ForwardPauseReasonQuota} {
		t.Run(reason, func(t *testing.T) {
			a, now := setupPartialForward(t, true)
			r := a.h.repo
			if reason == model.ForwardPauseReasonManual {
				if err := r.UpdateForwardStatusWithReason(31, 0, reason, now.UnixMilli()); err != nil {
					t.Fatal(err)
				}
			} else if err := r.MarkForwardPausePending(31, reason, now.UnixMilli()); err != nil {
				t.Fatal(err)
			}
			if err := a.h.redeployTunnelAndForwards(10); err != nil && !isNodeOfflineOrTimeoutError(err) {
				t.Fatal(err)
			}
			cmds := a.commandsOfType("KernelApply")
			if len(cmds) != 1 || strings.Contains(string(cmds[0].Data), ":30001") {
				t.Fatalf("online entry should render without paused forward: %+v", cmds)
			}
			if reason == model.ForwardPauseReasonQuota {
				count := len(cmds)
				a.h.retryPendingPauseForwards()
				if len(a.commandsOfType("KernelApply")) == count {
					t.Fatal("offline first entry blocked pause retry")
				}
			}
		})
	}
}

func TestForwardPartialPauseAndResumeReverseDirection(t *testing.T) {
	a, now := setupPartialForward(t, false)
	h := a.h
	assertPending := func(pause, resume int) {
		t.Helper()
		f, err := h.getForwardRecord(31)
		if err != nil || f.PausePending != pause || f.ResumePending != resume {
			t.Fatalf("want pending pause=%d resume=%d, got %+v %v", pause, resume, f, err)
		}
	}
	h.enforceUserForwardFlowLimit(2)
	assertPending(1, 0)
	cmds := a.commandsOfType("KernelApply")
	if len(cmds) == 0 || strings.Contains(string(cmds[len(cmds)-1].Data), ":30001") {
		t.Fatalf("online entry not paused: %+v", cmds)
	}
	pauses := len(cmds)

	h.runResetAndExpiryJob(now)
	assertPending(0, 1)
	cmds = a.commandsOfType("KernelApply")
	if len(cmds) <= pauses || !strings.Contains(string(cmds[len(cmds)-1].Data), ":30001") {
		t.Fatalf("online entry not resumed after reset: %+v", cmds)
	}
	resumedCount := len(cmds)

	if err := h.repo.DB().Model(&model.User{}).Where("id=2").Update("in_flow", 1048576).Error; err != nil {
		t.Fatal(err)
	}
	h.enforceUserForwardFlowLimit(2)
	assertPending(1, 0)
	cmds = a.commandsOfType("KernelApply")
	if len(cmds) <= resumedCount || strings.Contains(string(cmds[len(cmds)-1].Data), ":30001") {
		t.Fatalf("entry still active after exceeding quota again: %+v", cmds)
	}
	// The offline entry is removed. The remaining entry can now confirm the pause.
	if err := h.repo.ReplaceForwardPorts(31, []forwardPortReplaceEntry{{NodeID: 1, Port: 30001}}); err != nil {
		t.Fatal(err)
	}
	h.retryPendingPauseForwards()
	assertPending(0, 0)
	if f, err := h.getForwardRecord(31); err != nil || f.Status != 0 || f.PauseReason != model.ForwardPauseReasonQuota {
		t.Fatalf("pause not confirmed: %+v %v", f, err)
	}
}

func TestForwardRealmOfflineResetKeepsPending(t *testing.T) {
	a, now := setupPartialForward(t, false)
	r := a.h.repo
	if err := r.UpdateForwardStatusWithReason(31, 0, model.ForwardPauseReasonQuota, now.Add(-time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	a.h.runResetAndExpiryJob(now)
	f, err := a.h.getForwardRecord(31)
	if err != nil || f.Status != 0 || f.ResumePending != 1 || len(a.commandsOfType("KernelApply")) != 1 {
		t.Fatalf("incomplete realm apply: %+v %v", f, err)
	}
}

func TestForwardRealmReconnectAppliesOnce(t *testing.T) {
	var hash string
	a, _, _ := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		if c.Type == "KernelApply" {
			var cfg struct{ Hash string }
			if err := json.Unmarshal(c.Data, &cfg); err != nil {
				t.Error(err)
			}
			hash = cfg.Hash
		}
		state := map[string]any{"type": "realm", "running": true, "configHash": hash}
		if c.Type == "KernelStatus" {
			return ws.CommandResult{Success: true, Data: map[string]any{"kernels": []any{state}}}
		}
		return ws.CommandResult{Success: true, Data: state}
	})
	db := a.h.repo.DB()
	for _, row := range []any{
		&model.Forward{ID: 32, UserID: 2, UserName: "review", Name: "second", TunnelID: 10, RemoteAddr: "192.0.2.2:81", Strategy: "round", Status: 1},
		&model.ForwardPort{ForwardID: 32, NodeID: 1, Port: 30002},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	a.h.onNodeOnline(1)
	cmds := a.commandsOfType("KernelApply")
	if len(cmds) != 1 || !strings.Contains(string(cmds[0].Data), "30001") || !strings.Contains(string(cmds[0].Data), "30002") {
		t.Fatalf("expected one complete config, got %v", cmds)
	}
}

func TestForwardRealmReconnectRetriesRejectedApply(t *testing.T) {
	first := true
	a, _, _ := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		if c.Type == "KernelApply" && first {
			first = false
			return ws.CommandResult{Message: "temporary error"}
		}
		return ws.CommandResult{Success: true}
	})
	a.h.onNodeOnline(1)
	if cmds := a.commandsOfType("KernelApply"); len(cmds) != 2 || !strings.Contains(string(cmds[1].Data), "30001") {
		t.Fatalf("expected a single retry of the rejected configuration: %v", cmds)
	}
}

func TestForwardListDuringRollbackDoesNotConfirmSave(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, nil)
	h := a.h
	original, err := h.getForwardRecord(31)
	if err != nil {
		t.Fatal(err)
	}
	ports, err := h.listForwardPorts(31)
	if err != nil {
		t.Fatal(err)
	}
	if !h.beginForwardSave(31) {
		t.Fatal("busy")
	}
	const next = "192.0.2.2:443"
	db := h.repo.DB()
	if err := db.Model(&model.Forward{}).Where("id=31").Update("remote_addr", next).Error; err != nil {
		t.Fatal(err)
	}
	// Finish a failed update between the first list SELECT and the flag check.
	rolledBack := false
	if err := db.Callback().Query().After("gorm:query").Register("test:finish-rollback", func(tx *gorm.DB) {
		if rolledBack || !strings.Contains(tx.Statement.SQL.String(), "AS tunnel_name") {
			return
		}
		rolledBack = true
		h.rollbackForwardMutation(original, ports)
		h.finishForwardSave(31)
	}); err != nil {
		t.Fatal(err)
	}
	row := func() map[string]any {
		res := postJSON(t, router, token, "/api/v1/forward/list", map[string]any{})
		if res.Code != 0 {
			t.Fatal(res)
		}
		return res.Data.([]any)[0].(map[string]any)
	}
	if item := row(); !rolledBack || item["remoteAddr"] == next && item["savePending"] != true {
		t.Fatalf("stale value looked final: %v", item)
	}
	if item := row(); item["remoteAddr"] != original.RemoteAddr || item["savePending"] == true {
		t.Fatalf("unexpected final row: %v", item)
	}
}
