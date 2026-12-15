package handler

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-backend/internal/kernel"
	"go-backend/internal/store/model"
	"go-backend/internal/ws"
)

func TestDeleteUserRollsBackBeforeCleanup(t *testing.T) {
	for _, failure := range []string{"INSERT ON pending_forward_cleanup", "DELETE ON forward", "DELETE ON user"} {
		t.Run(failure, func(t *testing.T) {
			a, router, token := setupForwardReconciliation(t, nil)
			r := a.h.repo
			if err := r.DB().Create(&model.StatisticsFlow{UserID: 2, Flow: 123}).Error; err != nil {
				t.Fatal(err)
			}
			if err := r.DB().Create(&model.NftCounterState{ForwardID: 31, NodeID: 1, Bytes: 123}).Error; err != nil {
				t.Fatal(err)
			}
			if err := r.DB().Exec("CREATE TEMP TRIGGER fail_delete BEFORE " + failure +
				" BEGIN SELECT RAISE(ABORT, 'injected failure'); END").Error; err != nil {
				t.Fatal(err)
			}

			res := postJSON(t, router, token, "/api/v1/user/delete", map[string]any{"id": 2})
			if res.Code == 0 || len(a.commandsOfType("KernelApply")) != 0 {
				t.Fatal("failed transaction reported success or changed the live node")
			}
			for _, query := range []string{
				"SELECT count(*) FROM user WHERE id=2",
				"SELECT count(*) FROM user_tunnel WHERE user_id=2",
				"SELECT count(*) FROM statistics_flow WHERE user_id=2",
				"SELECT count(*) FROM forward WHERE id=31 AND status=1 AND pause_pending=0",
				"SELECT count(*) FROM forward_port WHERE forward_id=31",
				"SELECT count(*) FROM nft_counter_state WHERE forward_id=31 AND bytes=123",
			} {
				if got := mustQueryInt(t, r, query); got != 1 {
					t.Errorf("%s: got %d after rollback", query, got)
				}
			}
			if mustQueryInt(t, r, "SELECT count(*) FROM pending_forward_cleanup") != 0 {
				t.Fatal("cleanup queued despite rollback")
			}
			if err := r.DB().Exec("DROP TRIGGER fail_delete").Error; err != nil {
				t.Fatal(err)
			}
			res = postJSON(t, router, token, "/api/v1/user/delete", map[string]any{"id": 2})
			if res.Code != 0 || len(a.commandsOfType("KernelApply")) != 1 ||
				mustQueryInt(t, r, "SELECT count(*) FROM pending_forward_cleanup") != 0 {
				t.Fatal("retry after rollback did not clean the node", res)
			}
		})
	}
}

func TestDeleteUserQueuesRejectedAndOfflineNodes(t *testing.T) {
	var attempts atomic.Int32
	counters := []agentKernelCounter{
		{InboundID: kernel.RealmCounterID(31), Proto: "tcp", Dir: "in", Bytes: 500},
		{InboundID: kernel.RealmCounterID(32), Proto: "tcp", Dir: "in", Bytes: 600},
	}
	a, router, token := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		if c.Type == "KernelApply" && attempts.Add(1) == 1 {
			return ws.CommandResult{Message: "private failure details"}
		}
		return ws.CommandResult{Success: true, Data: map[string]any{
			"type": kernel.TypeRealm, "running": true, "flushedEpoch": "before", "flushedCounters": counters,
		}}
	})
	r := a.h.repo
	for _, row := range []any{
		&model.Node{ID: 2, Name: "offline", Secret: "test-offline", ServerIP: "192.0.2.22"},
		&model.ChainTunnel{TunnelID: 10, ChainType: "1", NodeID: 2},
		&model.ForwardPort{ForwardID: 31, NodeID: 2, Port: 30001},
		&model.Forward{ID: 32, UserID: 1, TunnelID: 10, RemoteAddr: "192.0.2.3:80", Status: 1},
		&model.ForwardPort{ForwardID: 32, NodeID: 1, Port: 30002},
		&model.Forward{ID: 33, UserID: 2, TunnelID: 11, RemoteAddr: "192.0.2.4:80", Status: 0},
		&model.ForwardPort{ForwardID: 33, NodeID: 1, Port: 30003},
		&model.StatisticsFlow{UserID: 2, Flow: 123},
	} {
		if err := r.DB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	a.h.applyRealmCounters(1, "before", []agentKernelCounter{
		{InboundID: kernel.RealmCounterID(31), Proto: "tcp", Dir: "in", Bytes: 100},
		{InboundID: kernel.RealmCounterID(32), Proto: "tcp", Dir: "in", Bytes: 400},
	}, time.Now().Add(-time.Minute))

	res := postJSON(t, router, token, "/api/v1/user/delete", map[string]any{"id": 2})
	data, _ := res.Data.(map[string]any)
	warnings, _ := data["warnings"].([]any)
	if res.Code != 0 || len(warnings) != 1 || attempts.Load() != 1 {
		t.Fatalf("expected committed deletion with pending cleanup: %+v", res)
	}
	if warning, _ := warnings[0].(string); !strings.Contains(warning, "重试") || strings.Contains(warning, "private") {
		t.Fatalf("unexpected cleanup warning: %q", warning)
	}
	for _, query := range []string{
		"SELECT count(*) FROM user WHERE id=2",
		"SELECT count(*) FROM user_tunnel WHERE user_id=2",
		"SELECT count(*) FROM statistics_flow WHERE user_id=2",
		"SELECT count(*) FROM forward WHERE user_id=2",
		"SELECT count(*) FROM forward_port WHERE forward_id IN (31,33)",
		"SELECT count(*) FROM nft_counter_state WHERE forward_id IN (31,33)",
	} {
		if got := mustQueryInt(t, r, query); got != 0 {
			t.Errorf("%s: got %d after commit", query, got)
		}
	}
	if got := mustQueryInt(t, r, "SELECT count(*) FROM pending_forward_cleanup"); got != 3 {
		t.Fatalf("lost pending entries, got %d", got)
	}
	// Even if the first node is offline, retry the other entry. The node's
	// final snapshot must not recreate counters belonging to the deleted user.
	if a.h.flushDeletedUserNodes([]int64{2, 1}) {
		t.Fatal("offline node reported as clean")
	}
	cmds := a.commandsOfType("KernelApply")
	if len(cmds) != 2 || strings.Contains(string(cmds[1].Data), ":30001") || !strings.Contains(string(cmds[1].Data), ":30002") {
		t.Fatal("reconciled configuration did not preserve the other user")
	}
	if got := mustQueryInt(t, r, "SELECT count(*) FROM pending_forward_cleanup"); got != 1 ||
		mustQueryInt(t, r, "SELECT count(*) FROM pending_forward_cleanup WHERE node_id=2 AND forward_id=31") != 1 {
		t.Fatal("wrong cleanup entries acknowledged")
	}
	if mustQueryInt(t, r, "SELECT count(*) FROM nft_counter_state WHERE forward_id=31") != 0 ||
		mustQueryInt(t, r, "SELECT in_flow FROM forward WHERE id=32") != 200 {
		t.Fatal("late counters recreated a deleted baseline or lost live traffic")
	}
}
