package handler

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-backend/internal/store/model"
	"go-backend/internal/ws"
)

func finalKernelResponse(cmd cleanupAgentCommand) ws.CommandResult {
	if cmd.Type == "KernelApply" {
		return ws.CommandResult{Success: true, Data: map[string]any{"type": "realm", "flushedEpoch": "prev", "flushedCounters": []agentKernelCounter{auditCounter(31, 1100)}}}
	}
	return ws.CommandResult{Success: true}
}

func TestApplyReceiptRequiresConfirmedCutover(t *testing.T) {
	for _, mode := range []string{"no-state", "wrong-hash", "wrong-type", "wrong-kernel", "stopped", "duplicate", "missing", "partial", "pending", "empty", "complete"} {
		t.Run(mode, func(t *testing.T) {
			a, _, _ := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
				var data struct {
					Hash    string
					Enabled bool
				}
				_ = json.Unmarshal(cmd.Data, &data)
				state := map[string]any{"type": "realm", "configHash": data.Hash, "running": data.Enabled}
				reply := ws.CommandResult{Success: true, Type: "KernelApplyResponse", Data: state}
				switch mode {
				case "no-state":
					reply.Data = nil
				case "wrong-hash":
					state["configHash"] = "not-current"
				case "wrong-type":
					reply.Type = "KernelStatusResponse"
				case "wrong-kernel":
					state["type"] = "other"
					state["snapshotStatus"] = "empty"
				case "stopped":
					state["running"] = !data.Enabled
					state["snapshotStatus"] = "empty"
				case "duplicate":
					state["snapshotStatus"] = "complete"
					state["snapshotCount"] = 2
					state["flushedEpoch"] = "prev"
					state["flushedCounters"] = []agentKernelCounter{auditCounter(31, 1100), auditCounter(31, 1100)}
				case "pending":
					state["snapshotStatus"] = "pending"
					state["nftSyncPending"] = true
				case "empty":
					state["snapshotStatus"] = "empty"
				case "complete", "partial":
					state["snapshotStatus"] = "complete"
					state["snapshotCount"] = 1
					state["flushedEpoch"] = "prev"
					if mode == "complete" {
						state["flushedCounters"] = []agentKernelCounter{auditCounter(31, 1100)}
					}
				}
				return reply
			})
			r := a.h.repo
			mustWriteFixture(t, r.DB().Create(&model.PendingForwardCleanup{NodeID: 1, ForwardID: 31, PreviousUserID: 2, PreviousTunnelID: 10, PreviousUserTunnelID: 51, PreviousTrafficRatio: 1, PreviousTunnelFlow: 1}).Error)
			a.h.applyRealmCounters(1, "prev", []agentKernelCounter{auditCounter(31, 100)}, time.Now())
			warnings, err := a.h.syncRealmNodes([]int64{1}, realmRenderOptions{})
			bound, readErr := r.PendingMigrationBound(1)
			mustWriteFixture(t, readErr)
			confirmed := mode == "empty" || mode == "complete"
			if (bound == 0) != confirmed || (err == nil && len(warnings) == 0) != confirmed {
				t.Fatalf("pending=%d warnings=%v err=%v", bound, warnings, err)
			}
			if !confirmed {
				rows, e := r.GetNftCounterStatesByNode(1)
				if e != nil || len(rows) != 1 || rows[0].Bytes != 100 {
					t.Fatalf("changed baseline: %v %v", rows, e)
				}
			}
		})
	}
}

func TestMissingSnapshotSurvivesStatusAndSettlesOnceOnRetry(t *testing.T) {
	var ready atomic.Bool
	var hash string
	a, router, tok := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		if cmd.Type == "KernelStatus" {
			return ws.CommandResult{Success: true, Data: map[string]any{"nftAvailable": true, "kernels": []map[string]any{{"type": "realm", "configHash": hash, "running": true}}}}
		}
		if cmd.Type == "KernelApply" {
			var req struct {
				Hash    string
				Enabled bool
			}
			if err := json.Unmarshal(cmd.Data, &req); err != nil {
				t.Error(err)
			}
			hash = req.Hash
			if !ready.Load() {
				return ws.CommandResult{Type: "KernelApplyResponse", Success: true, Data: map[string]any{"type": "realm", "configHash": hash, "running": req.Enabled}}
			}
		}
		return finalKernelResponse(cmd)
	})
	seedMigrationTarget(t, a, true)
	r := a.h.repo
	db := r.DB()
	mustWriteFixture(t, db.Exec("UPDATE tunnel SET traffic_ratio=3 WHERE id=11").Error)
	a.h.applyRealmCounters(1, "prev", []agentKernelCounter{auditCounter(31, 100)}, time.Now())
	res := postJSON(t, router, tok, "/api/v1/forward/update", map[string]any{"id": 31, "tunnelId": 11, "inPort": 30001})
	if res.Code != 0 {
		t.Fatal(res)
	}
	checkPending := func(pending bool) {
		t.Helper()
		a.h.refreshNodeKernelStatus(1)
		bound, err := r.PendingMigrationBound(1)
		mustWriteFixture(t, err)
		var node model.Node
		mustWriteFixture(t, db.First(&node, 1).Error)
		if (bound > 0) != pending || (node.NftError == errSnapshotPending.Error()) != pending {
			t.Fatalf("pending=%v bound=%d nft=%q", pending, bound, node.NftError)
		}
	}
	checkPending(true)
	ready.Store(true)
	a.h.retryForwardCleanups()
	node, err := r.GetNodeByID(1)
	mustWriteFixture(t, err)
	if node.NftError != "" {
		t.Fatalf("confirmed settlement left a warning until the next poll: %q", node.NftError)
	}
	checkPending(false)
	// A repeated apply and an identical sample must not bill the final delta twice.
	if _, err := a.h.syncRealmNodes([]int64{1}, realmRenderOptions{}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		a.h.applyRealmCounters(1, "prev", []agentKernelCounter{auditCounter(31, 1200)}, time.Now())
	}
	var old, next model.UserTunnel
	mustWriteFixture(t, db.First(&old, 51).Error)
	mustWriteFixture(t, db.First(&next, 52).Error)
	if old.InFlow != 1000 || next.InFlow != 300 {
		t.Fatalf("billed old=%d new=%d", old.InFlow, next.InFlow)
	}
}

func TestSettlementPreservesNewerMigrationAndAgentError(t *testing.T) {
	a, _, _ := setupForwardReconciliation(t, nil)
	r := a.h.repo
	first := model.PendingForwardCleanup{NodeID: 1, ForwardID: 31, PreviousUserID: 2}
	second := model.PendingForwardCleanup{NodeID: 1, ForwardID: 32, PreviousUserID: 2}
	mustWriteFixture(t, r.DB().Create(&first).Error)
	mustWriteFixture(t, r.DB().Create(&second).Error)
	for _, tc := range []struct {
		through int64
		message string
	}{{first.ID, errSnapshotPending.Error()}, {second.ID, "nft unavailable"}} {
		_, err := r.SetNodeNftError(1, tc.message)
		mustWriteFixture(t, err)
		receipt := kernelSettlement{ThroughID: tc.through}
		mustWriteFixture(t, a.h.commitKernelApplyCounters(1, receipt, time.Now().UnixMilli()))
		node, err := r.GetNodeByID(1)
		mustWriteFixture(t, err)
		if node.NftError != tc.message {
			t.Fatalf("settling through %d cleared %q", tc.through, tc.message)
		}
	}
}

func TestAccountingBoundaryKeepsSourceTariff(t *testing.T) {
	for _, dest := range []string{"same entry", "offline destination"} {
		t.Run(dest, func(t *testing.T) {
			a, router, tok := setupForwardReconciliation(t, finalKernelResponse)
			seedMigrationTarget(t, a, true)
			db := a.h.repo.DB()
			if dest == "offline destination" {
				mustWriteFixture(t, db.Create(&model.Node{ID: 2, Name: "second", Secret: "second-test-node", ServerIP: "192.0.2.2", Port: "30000-30010"}).Error)
				mustWriteFixture(t, db.Exec("UPDATE chain_tunnel SET node_id=2 WHERE tunnel_id=11").Error)
			}
			mustWriteFixture(t, db.Exec("UPDATE tunnel SET traffic_ratio=3 WHERE id=11").Error)
			a.h.applyRealmCounters(1, "prev", []agentKernelCounter{auditCounter(31, 100)}, time.Now())
			res := postJSON(t, router, tok, "/api/v1/forward/update", map[string]any{"id": 31, "tunnelId": 11, "inPort": 30001})
			if res.Code != 0 {
				t.Fatal(res)
			}
			applies := a.commandsOfType("KernelApply")
			if len(applies) == 0 || !strings.Contains(string(applies[0].Data), "snapshotCounters") {
				t.Fatal("migration omitted counter snapshot request")
			}
			var old, next model.UserTunnel
			mustWriteFixture(t, db.First(&old, 51).Error)
			mustWriteFixture(t, db.First(&next, 52).Error)
			if old.InFlow != 1000 || next.InFlow != 0 {
				t.Fatalf("old=%d new=%d", old.InFlow, next.InFlow)
			}
			if dest == "same entry" {
				a.h.applyRealmCounters(1, "prev", []agentKernelCounter{auditCounter(31, 1200)}, time.Now())
				mustWriteFixture(t, db.First(&next, 52).Error)
				if next.InFlow != 300 {
					t.Fatalf("expected 3x after cutover, got %d", next.InFlow)
				}
			}
		})
	}
}

func TestKernelSettlementRetryIsAtomic(t *testing.T) {
	a, router, tok := setupForwardReconciliation(t, finalKernelResponse)
	db := a.h.repo.DB()
	a.h.applyRealmCounters(1, "prev", []agentKernelCounter{auditCounter(31, 100)}, time.Now())
	mustWriteFixture(t, db.Exec("CREATE TRIGGER fail_ledger BEFORE UPDATE OF in_flow ON forward BEGIN SELECT RAISE(FAIL, 'test ledger write failure'); END").Error)
	res := postJSON(t, router, tok, "/api/v1/forward/pause", map[string]any{"id": 31})
	if res.Code != 0 {
		t.Fatal("the service pause should still succeed", res)
	}
	var f model.Forward
	mustWriteFixture(t, db.First(&f, 31).Error)
	pending, err := a.h.repo.OldestKernelSettlement(1)
	mustWriteFixture(t, err)
	if f.Status != 0 || f.InFlow != 0 || pending == nil {
		t.Fatalf("lost failed receipt or reverted pause, status=%d flow=%d receipt=%v", f.Status, f.InFlow, pending != nil)
	}
	mustWriteFixture(t, db.Exec("DROP TRIGGER fail_ledger").Error)
	// A newly constructed handler only has access to persisted state.
	fresh := &Handler{repo: a.h.repo}
	for i := 0; i < 2; i++ {
		mustWriteFixture(t, fresh.retryKernelSettlements(1))
	}
	mustWriteFixture(t, db.First(&f, 31).Error)
	pending, err = a.h.repo.OldestKernelSettlement(1)
	mustWriteFixture(t, err)
	if f.InFlow != 1000 || pending != nil {
		t.Fatalf("retried twice: flow %d, pending %v", f.InFlow, pending != nil)
	}
}

func TestNewRuleFirstIntervalNeedsExplicitZero(t *testing.T) {
	a, router, tok := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		if cmd.Type == "KernelApply" && strings.Contains(string(cmd.Data), ":30001") {
			c := auditCounter(31, 0)
			c.Epoch = "prev"
			return ws.CommandResult{Success: true, Data: map[string]any{"type": "realm", "newCounters": []agentKernelCounter{c}}}
		}
		return finalKernelResponse(cmd)
	})
	_, err := a.h.syncRealmNodes([]int64{1}, realmRenderOptions{})
	mustWriteFixture(t, err)
	res := postJSON(t, router, tok, "/api/v1/forward/pause", map[string]any{"id": 31})
	var f model.Forward
	mustWriteFixture(t, a.h.repo.DB().First(&f, 31).Error)
	if res.Code != 0 || f.InFlow != 1100 {
		t.Fatalf("first interval: code=%d flow=%d", res.Code, f.InFlow)
	}
}

func TestKernelNftPendingPreservesOldBaseline(t *testing.T) {
	a, router, tok := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		return ws.CommandResult{Success: true, Data: map[string]any{"type": "realm", "nftSyncPending": true, "nftError": "sync failed"}}
	})
	a.h.applyRealmCounters(1, "prev", []agentKernelCounter{auditCounter(31, 100)}, time.Now())
	res := postJSON(t, router, tok, "/api/v1/forward/pause", map[string]any{"id": 31})
	rows, err := a.h.repo.GetNftCounterStatesByNode(1)
	mustWriteFixture(t, err)
	if res.Code != 0 || len(rows) != 1 || rows[0].Bytes != 100 {
		t.Fatalf("lost counters: code=%d states=%+v", res.Code, rows)
	}
}

func TestRetiredReceiptDoesNotBlockCurrentGeneration(t *testing.T) {
	a, _, _ := setupForwardReconciliation(t, nil)
	// A known realm reset counts the entire new generation. A delayed
	// sample from the old one must neither contribute nor reset it again.
	for i, epoch := range []string{"prev", "next", "prev", "next"} {
		c := auditCounter(31, []int64{100, 250, 900, 260}[i])
		c.Epoch = epoch
		mustWriteFixture(t, a.h.commitKernelApplyCounters(1, kernelSettlement{Active: []int64{31}, Epoch: epoch, Flushed: []agentKernelCounter{c}}, time.Now().UnixMilli()))
	}
	row, err := a.h.repo.OldestKernelSettlement(1)
	mustWriteFixture(t, err)
	if row != nil {
		t.Fatal("retired receipt blocked the queue")
	}
	var f model.Forward
	mustWriteFixture(t, a.h.repo.DB().First(&f, 31).Error)
	if f.InFlow != 260 || f.RawInFlow != 260 {
		t.Fatalf("expected 260 bytes in current generation, got billed=%d raw=%d", f.InFlow, f.RawInFlow)
	}
}

func TestForwardRawFlowAndBilledFlow(t *testing.T) {
	for _, ratio := range []int64{0, 2} {
		a, _, _ := setupForwardReconciliation(t, nil)
		db := a.h.repo.DB()
		mustWriteFixture(t, db.Exec("UPDATE tunnel SET traffic_ratio=? WHERE id=10", ratio).Error)
		for _, n := range []int64{100, 1100} {
			a.h.applyRealmCounters(1, "prev", []agentKernelCounter{auditCounter(31, n)}, time.Now())
		}
		check := func(raw, billed int64) {
			t.Helper()
			items, err := a.h.repo.ListForwards(0)
			mustWriteFixture(t, err)
			for _, item := range items {
				if item["id"] == int64(31) {
					if item["rawInFlow"] != raw || item["inFlow"] != billed {
						t.Fatalf("ratio %d got raw=%v billed=%v", ratio, item["rawInFlow"], item["inFlow"])
					}
					return
				}
			}
			t.Fatal("missing forward")
		}
		check(1000, ratio*1000)
		mustWriteFixture(t, a.h.repo.ResetForwardFlow(31, time.Now().UnixMilli()))
		check(0, 0)
	}
}

func TestForceDeleteSettlesFinalTrafficExactlyOnce(t *testing.T) {
	a, router, tok := setupForwardReconciliation(t, finalKernelResponse)
	a.h.applyRealmCounters(1, "prev", []agentKernelCounter{auditCounter(31, 100)}, time.Now())
	res := postJSON(t, router, tok, "/api/v1/forward/force-delete", map[string]any{"id": 31})
	if res.Code != 0 {
		t.Fatal(res)
	}
	for i := 0; i < 2; i++ {
		mustWriteFixture(t, a.h.flushForwardCleanups(1))
	}
	db := a.h.repo.DB()
	var u model.User
	var g model.UserTunnel
	mustWriteFixture(t, db.First(&u, 2).Error)
	mustWriteFixture(t, db.First(&g, 51).Error)
	if u.InFlow != 1000 || g.InFlow != 1000 {
		t.Fatalf("user=%d grant=%d", u.InFlow, g.InFlow)
	}
	for _, table := range []string{"forward", "nft_counter_state", "pending_forward_cleanup", "pending_kernel_settlement"} {
		var count int64
		mustWriteFixture(t, db.Table(table).Count(&count).Error)
		if count != 0 {
			t.Errorf("%s rows=%d", table, count)
		}
	}
}
