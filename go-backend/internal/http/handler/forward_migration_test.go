package handler

import (
	"strings"
	"testing"

	"go-backend/internal/store/model"
	"go-backend/internal/ws"
)

func seedMigrationTarget(t *testing.T, a *cleanupAgent, grant bool) {
	t.Helper()
	db := a.h.repo.DB()
	rows := []any{
		&model.Tunnel{ID: 11, Name: "target", Type: 1, TrafficRatio: 1, Flow: 1, Status: 1},
		&model.ChainTunnel{TunnelID: 11, ChainType: "1", NodeID: 1},
	}
	if grant {
		rows = append(rows, &model.UserTunnel{ID: 52, UserID: 2, TunnelID: 11, Status: 1, Num: 1})
	}
	for _, row := range rows {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func TestForwardMigrationRequiresOwnerGrant(t *testing.T) {
	for op, body := range map[string]map[string]any{
		"forward/update":              {"id": 31, "tunnelId": 11},
		"forward/batch-change-tunnel": {"forwardIds": []int64{31}, "targetTunnelId": 11},
		"tunnel/delete-with-forwards": {"id": 10, "action": "replace", "targetTunnelId": 11},
	} {
		t.Run(op, func(t *testing.T) {
			a, router, token := setupForwardReconciliation(t, nil)
			seedMigrationTarget(t, a, false)
			res := postJSON(t, router, token, "/api/v1/"+op, body)
			if op == "forward/batch-change-tunnel" {
				if res.Code != 0 || res.Data.(map[string]any)["failCount"] != float64(1) {
					t.Fatal(res)
				}
			} else if res.Code == 0 {
				t.Fatal(res)
			}
			f, err := a.h.getForwardRecord(31)
			if err != nil || f.TunnelID != 10 || f.Status != 1 {
				t.Fatalf("rule changed: %+v %v", f, err)
			}
			if _, err := a.h.getTunnelRecord(10); err != nil {
				t.Fatal(err)
			}
			if len(a.commandsOfType("KernelApply")) != 0 {
				t.Fatal("touched runtime before checking grant")
			}
		})
	}
}

func TestForwardReplacePlansQuotaBeforeMoving(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, nil)
	seedMigrationTarget(t, a, true)
	db := a.h.repo.DB()
	for _, row := range []any{
		&model.Forward{ID: 32, UserID: 2, UserName: "review", Name: "second", TunnelID: 10, RemoteAddr: "192.0.2.2:81", Strategy: "round", Status: 1},
		&model.ForwardPort{ForwardID: 32, NodeID: 1, Port: 30002},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	preview, previewErr := a.h.buildTunnelDeletePreview(10)
	if previewErr != nil {
		t.Fatal(previewErr)
	}
	res := postJSON(t, router, token, "/api/v1/tunnel/delete-with-forwards", map[string]any{"id": 10, "action": "replace", "targetTunnelId": 11, "previewVersion": preview.PreviewVersion})
	if res.Code == 0 || len(a.commandsOfType("KernelApply")) != 0 {
		t.Fatalf("started moving two rules with only one slot: %+v", res)
	}
}

func TestForwardReplaceQueuesOfflineSource(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, nil)
	seedMigrationTarget(t, a, true)
	r := a.h.repo
	if err := r.DB().Create(&model.Node{ID: 2, Name: "offline", Secret: "other-test-node", ServerIP: "192.0.2.2", Port: "30000-30010"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Model(&model.ChainTunnel{}).Where("tunnel_id=10").Update("node_id", 2).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.ReplaceForwardPorts(31, []forwardPortReplaceEntry{{NodeID: 2, Port: 30001}}); err != nil {
		t.Fatal(err)
	}
	preview, previewErr := a.h.buildTunnelDeletePreview(10)
	if previewErr != nil {
		t.Fatal(previewErr)
	}
	res := postJSON(t, router, token, "/api/v1/tunnel/delete-with-forwards", map[string]any{"id": 10, "action": "replace", "targetTunnelId": 11, "previewVersion": preview.PreviewVersion})
	if res.Code != 0 {
		t.Fatal(res)
	}
	rows, err := r.PendingForwardCleanups(2)
	if err != nil || len(rows) != 1 || rows[0].NodeID != 2 || rows[0].ForwardID != 31 {
		t.Fatalf("lost source cleanup: %+v %v", rows, err)
	}
	cmds := a.commandsOfType("KernelApply")
	if len(cmds) != 1 || !strings.Contains(string(cmds[0].Data), ":30001") {
		t.Fatalf("target missing: %v", cmds)
	}
}

func TestForwardMigrationRetryProtectsCurrentService(t *testing.T) {
	t.Run("rollback restores old port on apply failure", func(t *testing.T) {
		a, router, token := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
			if cmd.Type == "KernelApply" && strings.Contains(string(cmd.Data), ":30002") {
				return ws.CommandResult{Message: "rejected"}
			}
			return ws.CommandResult{Success: true}
		})
		seedMigrationTarget(t, a, true)
		res := postJSON(t, router, token, "/api/v1/forward/update", map[string]any{"id": 31, "tunnelId": 11, "inPort": 30002})
		if res.Code == 0 {
			t.Fatalf("expected rollback error, got %+v", res)
		}
		cmds := a.commandsOfType("KernelApply")
		if len(cmds) < 2 || !strings.Contains(string(cmds[len(cmds)-1].Data), ":30001") || strings.Contains(string(cmds[len(cmds)-1].Data), ":30002") {
			t.Fatalf("rollback did not restore original port: %+v", cmds)
		}
		if rows, err := a.h.repo.PendingForwardCleanups(1); err != nil || len(rows) != 0 {
			t.Fatalf("cleanup still pending after rollback: %+v %v", rows, err)
		}
	})

	t.Run("removed node cleanup retries until accepted", func(t *testing.T) {
		first := true
		a, router, token := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
			if cmd.Type == "KernelApply" && first {
				first = false
				return ws.CommandResult{Message: "temporary error"}
			}
			return ws.CommandResult{Success: true}
		})
		db := a.h.repo.DB()
		for _, row := range []any{
			&model.Node{ID: 2, Name: "offline-target", Secret: "target-node-secret", ServerIP: "192.0.2.2", Port: "30000-30010"},
			&model.Tunnel{ID: 11, Name: "target", Type: 1, TrafficRatio: 1, Flow: 1, Status: 1},
			&model.ChainTunnel{TunnelID: 11, ChainType: "1", NodeID: 2},
			&model.UserTunnel{ID: 52, UserID: 2, TunnelID: 11, Status: 1, Num: 1},
		} {
			if err := db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
		res := postJSON(t, router, token, "/api/v1/forward/update", map[string]any{"id": 31, "tunnelId": 11, "inPort": 30002})
		if res.Code != 0 {
			t.Fatalf("expected migration with offline target to succeed with warning, got %+v", res)
		}
		if rows, err := a.h.repo.PendingForwardCleanups(1); err != nil || len(rows) != 1 {
			t.Fatalf("expected pending cleanup on node 1 after rejected apply, got %+v %v", rows, err)
		}
		a.h.retryForwardCleanups()
		cmds := a.commandsOfType("KernelApply")
		if len(cmds) != 2 || strings.Contains(string(cmds[1].Data), ":30001") {
			t.Fatalf("wrong retry apply: %+v", cmds)
		}
		if rows, err := a.h.repo.PendingForwardCleanups(1); err != nil || len(rows) != 0 {
			t.Fatalf("cleanup still pending: %+v %v", rows, err)
		}
	})
}

func TestForwardExplicitPortRejectsInvalidAndReserved(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, nil)
	seedMigrationTarget(t, a, true)
	if err := a.h.repo.DB().Create(&model.ForwardPort{ForwardID: 99, NodeID: 1, Port: 30005}).Error; err != nil {
		t.Fatal(err)
	}
	for _, bad := range []any{-1, 30003.5, "bad", 65536, 30005} {
		for _, op := range []string{"create", "update"} {
			res := postJSON(t, router, token, "/api/v1/forward/"+op, map[string]any{"id": 31, "name": "port", "tunnelId": 11, "inPort": bad, "remoteAddr": "192.0.2.2:81"})
			if res.Code == 0 {
				t.Errorf("%s accepted port %v", op, bad)
			}
		}
	}
	if len(a.commandsOfType("KernelApply")) != 0 {
		t.Fatal("invalid input reached a node")
	}
}
