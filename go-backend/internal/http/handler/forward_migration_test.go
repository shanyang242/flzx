package handler

import (
	"database/sql"
	"strings"
	"testing"

	"go-backend/internal/store/model"
	"go-backend/internal/ws"
)

func seedMigrationTarget(t *testing.T, a *cleanupAgent, grant bool) {
	t.Helper()
	db := a.h.repo.DB()
	rows := []any{
		&model.Tunnel{ID: 11, Name: "target", Type: 1, Protocol: "tls", TrafficRatio: 1, Flow: 1, Status: 1},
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
			if len(a.commandsOfType("DeleteService"))+len(a.commandsOfType("UpdateService")) != 0 {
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
		&model.Forward{ID: 32, UserID: 2, UserName: "review", Name: "second", TunnelID: 10, RemoteAddr: "192.0.2.2:81", Strategy: "fifo", Status: 1},
		&model.ForwardPort{ForwardID: 32, NodeID: 1, Port: 30002},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	res := postJSON(t, router, token, "/api/v1/tunnel/delete-with-forwards", map[string]any{"id": 10, "action": "replace", "targetTunnelId": 11})
	if res.Code == 0 || len(a.commandsOfType("DeleteService")) != 0 || len(a.commandsOfType("UpdateService")) != 0 {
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
	res := postJSON(t, router, token, "/api/v1/tunnel/delete-with-forwards", map[string]any{"id": 10, "action": "replace", "targetTunnelId": 11})
	if res.Code != 0 {
		t.Fatal(res)
	}
	rows, err := r.PendingForwardCleanups(2)
	if err != nil || len(rows) != 1 || rows[0].UserTunnelID != 51 || rows[0].ForwardID != 31 {
		t.Fatalf("lost source identity: %+v %v", rows, err)
	}
	cmds := a.commandsOfType("UpdateService")
	if len(cmds) != 1 || !strings.Contains(string(cmds[0].Data), "31_2_52_tcp") {
		t.Fatalf("target missing: %v", cmds)
	}
}

func TestForwardMigrationRetryProtectsCurrentService(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		name := "success"
		if rollback {
			name = "rollback"
		}
		t.Run(name, func(t *testing.T) {
			first := true
			a, router, token := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
				if cmd.Type == "DeleteService" && first {
					first = false
					return ws.CommandResult{Message: "temporary error"}
				}
				if rollback && cmd.Type == "UpdateService" && strings.Contains(string(cmd.Data), "31_2_52_tcp") {
					return ws.CommandResult{Message: "rejected"}
				}
				return ws.CommandResult{Success: true}
			})
			seedMigrationTarget(t, a, true)
			res := postJSON(t, router, token, "/api/v1/forward/update", map[string]any{"id": 31, "tunnelId": 11, "inPort": 30002})
			if (res.Code != 0) != rollback {
				t.Fatal(res)
			}
			live, obsolete := "31_2_52", "31_2_51"
			if rollback {
				live, obsolete = obsolete, live
			}
			a.h.retryForwardCleanups()
			cmds := a.commandsOfType("DeleteService")
			if len(cmds) != 2 || !strings.Contains(string(cmds[1].Data), obsolete+"_tcp") || strings.Contains(string(cmds[1].Data), live+"_tcp") {
				t.Fatalf("wrong retry: %+v", cmds)
			}
			if rows, err := a.h.repo.PendingForwardCleanups(1); err != nil || len(rows) != 0 {
				t.Fatalf("cleanup still pending: %+v %v", rows, err)
			}
		})
	}
}

func TestForwardExplicitPortRejectsInvalidAndReserved(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, nil)
	seedMigrationTarget(t, a, true)
	if err := a.h.repo.DB().Create(&model.ChainTunnel{TunnelID: 12, ChainType: "3", NodeID: 1, Port: sql.NullInt64{Int64: 30005, Valid: true}}).Error; err != nil {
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
	if len(a.commandsOfType("UpdateService")) != 0 {
		t.Fatal("invalid input reached a node")
	}
}
