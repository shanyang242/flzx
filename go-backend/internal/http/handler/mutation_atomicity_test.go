package handler

import (
	"sync/atomic"
	"testing"
	"time"

	"go-backend/internal/store/model"
	"go-backend/internal/ws"
)

func mustWriteFixture(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestPortRemainsReservedUntilRejectedUpdateRollsBack(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	a, router, tok := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		if cmd.Type == "KernelApply" && first.CompareAndSwap(false, true) {
			close(entered)
			select {
			case <-release:
			case <-time.After(5 * time.Second):
			}
			return ws.CommandResult{Message: "simulated reject"}
		}
		return ws.CommandResult{Success: true}
	})
	update, create := make(chan int, 1), make(chan int, 1)
	go func() {
		res := postJSON(t, router, tok, "/api/v1/forward/update", map[string]any{"id": 31, "inPort": 30002})
		update <- int(res.Code)
	}()
	select {
	case <-entered:
	case <-time.After(6 * time.Second):
		t.Fatal("update never reached agent")
	}
	go func() {
		res := postJSON(t, router, tok, "/api/v1/forward/create", map[string]any{"name": "new", "tunnelId": 10, "inPort": 30001, "remoteAddr": "192.0.2.9:80"})
		create <- int(res.Code)
	}()
	// A rejected allocation should complete even while the agent RPC is blocked.
	select {
	case code := <-create:
		if code == 0 {
			t.Error("old port allocated during update")
		}
	case <-time.After(2 * time.Second):
		t.Error("conflicting allocation blocked on unrelated RPC")
	}
	close(release)
	if code := <-update; code == 0 {
		t.Fatal("agent rejection reported as success")
	}
	var ports []model.ForwardPort
	mustWriteFixture(t, a.h.repo.DB().Where("node_id=1 AND port=30001").Find(&ports).Error)
	if len(ports) != 1 || ports[0].ForwardID != 31 {
		t.Fatalf("rollback left conflicting listeners: %+v", ports)
	}
}

func TestLastEntryDeletionRejectedBeforeUninstall(t *testing.T) {
	a, router, tok := setupForwardReconciliation(t, nil)
	res := postJSON(t, router, tok, "/api/v1/node/delete", map[string]any{"id": 1, "uninstall": true})
	if res.Code == 0 || len(a.commandsOfType("UninstallAgent")) > 0 {
		t.Fatalf("unsafe delete: %+v", res)
	}
	ids, err := a.h.repo.TunnelEntryNodeIDs(10)
	mustWriteFixture(t, err)
	ports, err := a.h.listForwardPorts(31)
	mustWriteFixture(t, err)
	if len(ids) != 1 || ids[0] != 1 || len(ports) != 1 || ports[0].Port != 30001 {
		t.Fatalf("entry=%v ports=%+v", ids, ports)
	}
	if err := a.h.repo.DeleteNodeCascade(1); err == nil {
		t.Fatal("missing transactional guard")
	}
}

func TestUserGrantFailureRollsBackAccount(t *testing.T) {
	a, router, tok := setupForwardReconciliation(t, nil)
	db := a.h.repo.DB()
	mustWriteFixture(t, db.Exec("CREATE TRIGGER fail_grant BEFORE DELETE ON user_tunnel BEGIN SELECT RAISE(FAIL, 'grant unavailable'); END").Error)
	res := postJSON(t, router, tok, "/api/v1/user/update", map[string]any{"id": 2, "user": "updated", "status": 0, "tunnelIds": []int64{}})
	u, err := a.h.repo.GetUserByID(2)
	mustWriteFixture(t, err)
	if res.Code == 0 || u.Status != 1 || u.User != "review" {
		t.Fatalf("partial account change: code=%d status=%d user=%q", res.Code, u.Status, u.User)
	}
	var n int64
	mustWriteFixture(t, db.Model(&model.UserTunnel{}).Where("id=51").Count(&n).Error)
	if n != 1 || len(a.commandsOfType("KernelApply")) != 0 {
		t.Fatal("failed change had side effects")
	}
}

func TestRenameReflectedInForwards(t *testing.T) {
	a, router, tok := setupForwardReconciliation(t, nil)
	res := postJSON(t, router, tok, "/api/v1/user/update", map[string]any{"id": 2, "user": "renamed", "status": 1})
	rows, err := a.h.repo.ListForwards(2)
	mustWriteFixture(t, err)
	if res.Code != 0 || len(rows) != 1 || rows[0]["userName"] != "renamed" {
		t.Fatalf("code=%d rows=%v", res.Code, rows)
	}
}

func TestReorderRejectsPartialWrites(t *testing.T) {
	for _, kind := range []string{"node", "tunnel"} {
		t.Run(kind, func(t *testing.T) {
			a, router, tok := setupForwardReconciliation(t, nil)
			db := a.h.repo.DB()
			first, second := 1, 2
			if kind == "node" {
				mustWriteFixture(t, db.Create(&model.Node{ID: 2, Name: "extra", Secret: "test-extra", ServerIP: "192.0.2.2"}).Error)
			} else {
				seedMigrationTarget(t, a, false)
				first, second = 10, 11
			}
			mustWriteFixture(t, db.Exec("CREATE TRIGGER fail_reorder BEFORE UPDATE OF inx ON "+kind+" WHEN NEW.inx = 28 BEGIN SELECT RAISE(FAIL,'reorder'); END").Error)
			res := postJSON(t, router, tok, "/api/v1/"+kind+"/update-order", map[string]any{kind + "s": []map[string]int{{"id": first, "inx": 27}, {"id": second, "inx": 28}}})
			var count int64
			mustWriteFixture(t, db.Table(kind).Where("inx IN (27,28)").Count(&count).Error)
			if res.Code == 0 || count != 0 {
				t.Fatalf("failed reorder returned code %d, changed %d rows", res.Code, count)
			}
		})
	}
}
