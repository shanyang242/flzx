package handler

import (
	"strings"
	"sync"
	"testing"
	"time"

	"go-backend/internal/http/response"
	"go-backend/internal/store/model"
	"go-backend/internal/ws"
)

// Pause exactly the first apply. Subsequent renders (including a recovery
// after a storage failure) receive a normal acknowledgement.
func holdFirstNodeApply(t *testing.T, reject bool) (func(cleanupAgentCommand) ws.CommandResult, func(), func()) {
	t.Helper()
	started, resume := make(chan struct{}), make(chan struct{})
	var first, release sync.Once
	reply := func(cmd cleanupAgentCommand) ws.CommandResult {
		if cmd.Type == "KernelStatus" {
			return ws.CommandResult{Success: true, Data: map[string]any{"tcpFilterVersion": 1}}
		}
		if cmd.Type != "KernelApply" {
			return ws.CommandResult{Success: true}
		}
		held := false
		first.Do(func() {
			held = true
			close(started)
			select {
			case <-resume:
			case <-time.After(6 * time.Second):
				t.Error("node apply was not released")
			}
		})
		if held && reject {
			return ws.CommandResult{Message: "node rejected settings"}
		}
		data := map[string]any{}
		if filter := decodeAppliedRealm(t, cmd.Data).TCPFilter; filter != nil {
			data["tcpFilter"] = map[string]any{"listeners": len(filter.Listeners)}
		}
		return ws.CommandResult{Success: true, Data: data}
	}
	wait := func() {
		t.Helper()
		select {
		case <-started:
		case <-time.After(4 * time.Second):
			t.Fatal("no node apply")
		}
	}
	return reply, wait, func() { release.Do(func() { close(resume) }) }
}

func nodeEditResult(t *testing.T, result <-chan response.R) response.R {
	t.Helper()
	select {
	case r := <-result:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("node edit did not finish")
	}
	return response.R{}
}

func TestNodeUpdateQueuedDuringSuccessfulApply(t *testing.T) {
	for _, tc := range []struct {
		name string
		full bool
	}{{"partial", false}, {"old_full_form", true}} {
		t.Run(tc.name, func(t *testing.T) {
			reply, wait, release := holdFirstNodeApply(t, false)
			a, router, tok := setupForwardReconciliation(t, reply)
			defer release()
			const path = "/api/v1/node/update"
			first, second := make(chan response.R, 1), make(chan response.R, 1)
			go func() { first <- postJSON(t, router, tok, path, map[string]any{"id": 1, "blockTls": true}) }()
			wait()
			b := map[string]any{"id": 1, "remark": "new note", "expected": map[string]any{"remark": ""}}
			if tc.full {
				b = map[string]any{"id": 1, "remark": "new note", "name": "relay", "serverIp": "127.0.0.1",
					"port": "30000-30010,31000-31010", "blockTls": false, "blockHttp": false, "blockSocks": false}
			}
			go func() { second <- postJSON(t, router, tok, path, b) }()
			waitForNodeUpdateBlockedOnLock(t, 3*time.Second)
			release()
			ra, rb := nodeEditResult(t, first), nodeEditResult(t, second)
			n, err := a.h.repo.GetNodeByID(1)
			if err != nil || n == nil || !n.BlockTLS || ra.Code != 0 {
				t.Fatalf("A=%+v node=%+v err=%v", ra, n, err)
			}
			if tc.full {
				if rb.Code != -1 || !strings.Contains(rb.Msg, "刷新") || n.Remark.Valid {
					t.Fatalf("stale save: %+v remark=%v", rb, n.Remark)
				}
			} else if rb.Code != 0 || n.Remark.String != "new note" {
				t.Fatalf("partial save: %+v remark=%v", rb, n.Remark)
			}
			ops := a.commandsOfType("KernelApply")
			if len(ops) != 1 {
				t.Fatalf("got %d renders, want 1", len(ops))
			}
			if filter := decodeAppliedRealm(t, ops[0].Data).TCPFilter; filter == nil || !filter.Block.TLS {
				t.Fatal("TLS was not enabled")
			}
		})
	}
}

func TestNodeUpdateExpectedValuesAcrossDialogs(t *testing.T) {
	a, router, tok := setupForwardReconciliation(t, nil)
	const path = "/api/v1/node/update"
	if r := postJSON(t, router, tok, path, map[string]any{"id": 1, "remark": "first", "expected": map[string]any{"remark": ""}}); r.Code != 0 {
		t.Fatal(r)
	}
	for _, expected := range []any{map[string]any{"remark": ""}, nil, "invalid"} {
		r := postJSON(t, router, tok, path, map[string]any{"id": 1, "remark": "stale", "blockTls": true, "expected": expected})
		if r.Code != -1 {
			t.Fatalf("expected stale or invalid edit rejection: %+v", r)
		}
	}
	n, err := a.h.repo.GetNodeByID(1)
	if err != nil || n == nil || n.Remark.String != "first" || n.BlockTLS || len(a.commandsOfType("KernelStatus")) != 0 {
		t.Fatalf("stale edit reached agent or storage: %+v err=%v", n, err)
	}
	if r := postJSON(t, router, tok, path, map[string]any{"id": 1, "remark": "", "expected": map[string]any{"remark": "first"}}); r.Code != 0 {
		t.Fatal(r)
	}
}

func TestNodeUpdateRejectedEditInvisibleToRenewalAndForward(t *testing.T) {
	reply, wait, release := holdFirstNodeApply(t, true)
	a, router, tok := setupForwardReconciliation(t, reply)
	defer release()
	const path = "/api/v1/node/update"
	now := time.Date(2030, 5, 15, 12, 0, 0, 0, time.UTC)
	original := now.AddDate(3, 1, 0).UnixMilli()
	if r := postJSON(t, router, tok, path, map[string]any{"id": 1, "expiryTime": original}); r.Code != 0 {
		t.Fatal(r)
	}
	edit := make(chan response.R, 1)
	go func() {
		edit <- postJSON(t, router, tok, path, map[string]any{"id": 1, "expiryTime": now.AddDate(0, 0, -1).UnixMilli(), "renewalCycle": "month", "blockTls": true})
	}()
	wait()
	check := func() {
		t.Helper()
		n, err := a.h.repo.GetNodeByID(1)
		if err != nil || n == nil || n.ExpiryTime.Int64 != original || n.RenewalCycle.Valid || n.BlockTLS {
			t.Fatalf("unconfirmed settings visible: %+v err=%v", n, err)
		}
	}
	check()
	a.h.runNodeRenewalCycleJob(now)
	check()
	forward := make(chan response.R, 1)
	go func() {
		forward <- postJSON(t, router, tok, "/api/v1/forward/update", map[string]any{"id": 31, "remoteAddr": "192.0.2.2:443"})
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		a.h.nodeLocksMu.Lock()
		entry := a.h.nodeLocks[1]
		queued := entry != nil && entry.refs >= 3 // node edit, its render, and the forward render
		a.h.nodeLocksMu.Unlock()
		if queued {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("forward did not queue behind node render")
		}
		time.Sleep(time.Millisecond)
	}
	release()
	if r := nodeEditResult(t, edit); r.Code != -1 {
		t.Fatalf("node response: %+v", r)
	}
	if r := nodeEditResult(t, forward); r.Code != 0 {
		t.Fatalf("forward response: %+v", r)
	}
	check()
	ops := a.commandsOfType("KernelApply")
	if len(ops) != 2 {
		t.Fatalf("render count = %d", len(ops))
	}
	last := decodeAppliedRealm(t, ops[1].Data)
	if last.TCPFilter != nil || !strings.Contains(last.Config, "192.0.2.2:443") {
		t.Fatalf("rejected settings escaped to forward: %+v", last)
	}
}

func TestNodeUpdateRestoreOnCommitFailure(t *testing.T) {
	for _, failure := range []string{"node_write", "kernel_write", "renewal_advanced"} {
		t.Run(failure, func(t *testing.T) {
			reply, wait, release := holdFirstNodeApply(t, false)
			a, router, tok := setupForwardReconciliation(t, reply)
			defer release()
			db := a.h.repo.DB()
			now := time.Date(2030, 5, 15, 12, 0, 0, 0, time.UTC)
			old := now.AddDate(0, 0, -1).UnixMilli()
			mustWriteFixture(t, db.Model(&model.Node{}).Where("id=1").Updates(map[string]any{"expiry_time": old, "renewal_cycle": "month"}).Error)
			if failure == "node_write" {
				mustWriteFixture(t, db.Exec("CREATE TRIGGER fail_node BEFORE UPDATE OF block_tls ON node BEGIN SELECT RAISE(FAIL,'test node write'); END").Error)
			}
			ch := make(chan response.R, 1)
			go func() {
				ch <- postJSON(t, router, tok, "/api/v1/node/update", map[string]any{"id": 1, "expiryTime": now.AddDate(1, 0, 0).UnixMilli(), "blockTls": true})
			}()
			wait()
			if failure == "kernel_write" {
				// Fail only the acknowledged candidate hash. The compensation
				// writes the old configuration and must remain recordable.
				mustWriteFixture(t, db.Exec("CREATE TEMP TABLE failed_candidate AS SELECT config_hash FROM node_kernel").Error)
				mustWriteFixture(t, db.Exec("CREATE TEMP TRIGGER fail_hash BEFORE UPDATE OF applied_hash ON node_kernel WHEN NEW.applied_hash IN (SELECT config_hash FROM failed_candidate) BEGIN SELECT RAISE(FAIL,'test hash write'); END").Error)
			}
			if failure == "renewal_advanced" {
				a.h.runNodeRenewalCycleJob(now)
			}
			before, err := a.h.repo.GetNodeByID(1)
			if err != nil || before == nil || (failure == "renewal_advanced" && before.ExpiryTime.Int64 <= now.UnixMilli()) {
				t.Fatalf("renewal failed: %+v err=%v", before, err)
			}
			release()
			r := nodeEditResult(t, ch)
			if r.Code == 0 || (failure == "renewal_advanced" && !strings.Contains(r.Msg, "刷新")) {
				t.Fatalf("edit response: %+v", r)
			}
			n, err := a.h.repo.GetNodeByID(1)
			if err != nil || n == nil || n.BlockTLS || n.ExpiryTime != before.ExpiryTime {
				t.Fatalf("concurrent schedule lost: %+v err=%v", n, err)
			}
			ops := a.commandsOfType("KernelApply")
			if len(ops) != 2 || decodeAppliedRealm(t, ops[0].Data).TCPFilter == nil || decodeAppliedRealm(t, ops[1].Data).TCPFilter != nil {
				t.Fatalf("agent settings not restored, renders=%d", len(ops))
			}
			k, err := a.h.repo.GetNodeKernelByType(1, "realm")
			if err != nil || k == nil || k.AppliedHash != decodeAppliedRealm(t, ops[1].Data).Hash || k.ConfigHash != k.AppliedHash {
				t.Fatalf("stale recorded hash: %+v err=%v", k, err)
			}
		})
	}
}
