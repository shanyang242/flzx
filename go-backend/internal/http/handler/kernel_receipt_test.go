package handler

import (
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-backend/internal/store/model"
	"go-backend/internal/ws"
)

func receiptPair(epoch string, in, out int64) []agentKernelCounter {
	up, down := auditCounter(31, in), auditCounter(31, out)
	up.Epoch, down.Epoch, down.Dir = epoch, epoch, "out"
	return []agentKernelCounter{up, down}
}

func checkReceiptLedger(t *testing.T, h *Handler, in, out int64) {
	t.Helper()
	db := h.repo.DB()
	var f model.Forward
	var u model.User
	var g model.UserTunnel
	mustWriteFixture(t, db.First(&f, 31).Error)
	mustWriteFixture(t, db.First(&u, 2).Error)
	mustWriteFixture(t, db.First(&g, 51).Error)
	for name, pair := range map[string][2]int64{
		"raw": {f.RawInFlow, f.RawOutFlow}, "forward": {f.InFlow, f.OutFlow},
		"user": {u.InFlow, u.OutFlow}, "grant": {g.InFlow, g.OutFlow},
	} {
		if pair != [2]int64{in, out} {
			t.Errorf("%s: got %v want [%d %d]", name, pair, in, out)
		}
	}
}

func TestKernelReceiptLedgerFailureAndDuplicateAfterRemoval(t *testing.T) {
	const id = "11111111111111111111111111111111"
	a, _, _ := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		if cmd.Type == "KernelApply" {
			return ws.CommandResult{Success: true, Data: map[string]any{
				"receiptId": id, "flushedEpoch": "old", "snapshotStatus": "complete", "snapshotCount": 2,
				"flushedCounters": receiptPair("old-rule", 8192, 4096),
			}}
		}
		return ws.CommandResult{Success: true}
	})
	r := a.h.repo
	db := r.DB()
	a.h.applyRealmCounters(1, "old", receiptPair("old-rule", 1024, 512), time.Now())
	mustWriteFixture(t, db.Exec("UPDATE forward SET status=0 WHERE id=31").Error)
	mustWriteFixture(t, db.Exec("CREATE TRIGGER fail_receipt BEFORE UPDATE OF in_flow ON forward BEGIN SELECT RAISE(FAIL,'blocked'); END").Error)
	_, err := a.h.syncRealmNodes([]int64{1}, realmRenderOptions{})
	mustWriteFixture(t, err)
	if len(a.commandsOfType("KernelReceiptAck")) != 0 || mustQueryInt(t, r, "SELECT count(*) FROM pending_kernel_settlement") != 1 {
		t.Fatal("failed ledger was acknowledged or not staged")
	}
	checkReceiptLedger(t, a.h, 0, 0)
	mustWriteFixture(t, db.Exec("DROP TRIGGER fail_receipt").Error)
	fresh := &Handler{repo: r}
	mustWriteFixture(t, fresh.retryKernelSettlements(1))
	checkReceiptLedger(t, fresh, 7168, 3584)
	// The first receipt marked the baseline removed. Merely comparing bytes
	// would now charge all 8192/4096 again instead of ignoring the replay.
	for range 2 {
		_, err := a.h.syncRealmNodes([]int64{1}, realmRenderOptions{})
		mustWriteFixture(t, err)
	}
	acks := a.commandsOfType("KernelReceiptAck")
	if len(acks) != 2 || !strings.Contains(string(acks[0].Data), id) || mustQueryInt(t, r, "SELECT count(*) FROM pending_kernel_settlement") != 0 {
		t.Fatalf("unexpected ACKs or pending queue: %+v", acks)
	}
	checkReceiptLedger(t, fresh, 7168, 3584)
}

func TestKernelReceiptLostAckPreservesFirstInterval(t *testing.T) {
	const id = "22222222222222222222222222222222"
	var acks atomic.Int32
	a, _, _ := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		switch cmd.Type {
		case "KernelApply":
			var req struct{ CounterScope string }
			if err := json.Unmarshal(cmd.Data, &req); err != nil || req.CounterScope == "" {
				t.Error("missing receipt negotiation")
			}
			return ws.CommandResult{Success: true, Data: map[string]any{
				"receiptId": id, "snapshotStatus": "empty", "newCounters": receiptPair("new-rule", 0, 0),
			}}
		case "KernelReceiptAck":
			if acks.Add(1) == 1 {
				return ws.CommandResult{Message: "lost ACK"}
			}
		}
		return ws.CommandResult{Success: true}
	})
	for range 2 {
		_, err := a.h.syncRealmNodes([]int64{1}, realmRenderOptions{})
		mustWriteFixture(t, err)
	}
	if acks.Load() != 2 {
		t.Fatalf("expected a repeat acknowledgement, got %d", acks.Load())
	}
	for range 2 {
		a.h.applyRealmCounters(1, "new", receiptPair("new-rule", 8192, 4096), time.Now())
	}
	checkReceiptLedger(t, a.h, 8192, 4096)
	// Even after another generation starts, a delayed zero must not replace
	// its baseline. Only the extra 8/4 bytes belong to the last sample.
	a.h.applyRealmCounters(1, "next", receiptPair("next-rule", 100, 50), time.Now())
	mustWriteFixture(t, a.h.commitKernelApplyCounters(1, kernelSettlement{
		ReceiptID: id, Active: []int64{31}, NewCounters: receiptPair("new-rule", 0, 0),
	}, time.Now().UnixMilli()))
	a.h.applyRealmCounters(1, "next", receiptPair("next-rule", 108, 54), time.Now())
	checkReceiptLedger(t, a.h, 8300, 4150)
}

func TestKernelPriorReceiptCannotConfirmNewerMigration(t *testing.T) {
	var calls atomic.Int32
	a, _, _ := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		if cmd.Type == "KernelApply" {
			switch calls.Add(1) {
			case 1:
				return ws.CommandResult{Success: true, Data: map[string]any{
					"receiptId": strings.Repeat("3", 32), "priorReceipt": true, "flushedEpoch": "old",
					"flushedCounters": receiptPair("old", 8192, 4096),
				}}
			case 2:
				return ws.CommandResult{Success: true, Data: map[string]any{"nftSyncPending": true}}
			}
		}
		return ws.CommandResult{Success: true}
	})
	r := a.h.repo
	a.h.applyRealmCounters(1, "old", receiptPair("old", 1024, 512), time.Now())
	bound := model.PendingForwardCleanup{NodeID: 1, ForwardID: 31, PreviousUserID: 2,
		PreviousUserTunnelID: 51, PreviousTunnelID: 10, PreviousTunnelFlow: 1, PreviousTrafficRatio: 1}
	mustWriteFixture(t, r.DB().Create(&bound).Error)
	k, err := r.GetNodeKernelByType(1, "realm")
	mustWriteFixture(t, err)
	if err := a.h.applyKernel(k.ID, false); !errors.Is(err, errSnapshotPending) {
		t.Fatalf("expected an outstanding snapshot: %v", err)
	}
	pending, err := r.PendingMigrationBound(1)
	mustWriteFixture(t, err)
	if pending != bound.ID || calls.Load() != 2 || len(a.commandsOfType("KernelReceiptAck")) != 1 {
		t.Fatalf("premature cutover: pending=%d, calls=%d", pending, calls.Load())
	}
	checkReceiptLedger(t, a.h, 7168, 3584)
	mustWriteFixture(t, a.h.applyKernel(k.ID, false))
	if pending, err = r.PendingMigrationBound(1); err != nil || pending != 0 {
		t.Fatalf("empty snapshot did not settle: %d, %v", pending, err)
	}
}
