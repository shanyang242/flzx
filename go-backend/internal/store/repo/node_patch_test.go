package repo

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"go-backend/internal/store/model"

	"gorm.io/gorm"
)

func openTestNodeRepo(t *testing.T) *Repository {
	t.Helper()
	r, err := Open(filepath.Join(t.TempDir(), "node-patch.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if err := r.CreateNode(
		"edge-1", "secret-1", "198.51.100.1",
		"198.51.100.1", nil, "30000-30010", nil, "v1",
		"init-remark", int64(1900000000000), "year",
		1000, 1, "[::]", "[::]", 0, nil,
	); err != nil {
		t.Fatalf("create node: %v", err)
	}
	return r
}

func TestApplyAndRollbackNodePatchConditionalFieldProtection(t *testing.T) {
	r := openTestNodeRepo(t)

	// Patch A changes block_tls (false -> true) and tcp_listen_addr ([::] -> 192.0.2.10).
	tlsOn := true
	tcpA := "192.0.2.10"
	rbA, err := r.ApplyNodePatch(1, NodePatch{
		BlockTLS:      &tlsOn,
		TCPListenAddr: &tcpA,
	}, 2000)
	if err != nil {
		t.Fatalf("ApplyNodePatch A: %v", err)
	}
	if !rbA.Changed.BlockTLS || !rbA.Changed.TCPListenAddr || rbA.Changed.Remark || rbA.ScheduleResetReminder {
		t.Fatalf("unexpected changed mask: %+v reset=%v", rbA.Changed, rbA.ScheduleResetReminder)
	}

	// Simulate concurrent writes before A rolls back:
	// 1. Unrelated column: dismiss expiry reminder (does not update updated_time).
	if err := r.UpdateNodeExpiryReminderDismissed(1, 1); err != nil {
		t.Fatalf("dismiss reminder: %v", err)
	}
	// 2. Unrelated column: remark updated via another partial patch.
	remarkB := sql.NullString{String: "concurrent-remark", Valid: true}
	// 3. Same column as A: tcp_listen_addr updated to a newer value 192.0.2.20.
	tcpB := "192.0.2.20"
	if _, err := r.ApplyNodePatch(1, NodePatch{
		Remark:        &remarkB,
		TCPListenAddr: &tcpB,
	}, 3000); err != nil {
		t.Fatalf("ApplyNodePatch B: %v", err)
	}

	// Now A rolls back:
	// - block_tls is still true (A's value) -> MUST revert to false.
	// - tcp_listen_addr is now 192.0.2.20 (!= A's 192.0.2.10) -> MUST stay 192.0.2.20.
	// - remark was untouched by A -> MUST stay "concurrent-remark".
	// - expiry_reminder_dismissed was untouched by A -> MUST stay 1.
	// - updated_time is now 3000 (!= A's 2000) -> MUST stay 3000.
	if err := r.RollbackNodePatch(rbA); err != nil {
		t.Fatalf("RollbackNodePatch A: %v", err)
	}

	got, err := r.GetNodeByID(1)
	if err != nil || got == nil {
		t.Fatalf("GetNodeByID(1): %v", err)
	}
	if got.BlockTLS {
		t.Fatalf("block_tls should have reverted to false, got true")
	}
	if got.TCPListenAddr != "192.0.2.20" {
		t.Fatalf("rollback clobbered newer tcp_listen_addr: got %q, want 192.0.2.20", got.TCPListenAddr)
	}
	if !got.Remark.Valid || got.Remark.String != "concurrent-remark" {
		t.Fatalf("rollback clobbered unrelated remark: got %+v", got.Remark)
	}
	if got.ExpiryReminderDismissed != 1 {
		t.Fatalf("rollback clobbered expiry_reminder_dismissed: got %d, want 1", got.ExpiryReminderDismissed)
	}
	if !got.UpdatedTime.Valid || got.UpdatedTime.Int64 != 3000 {
		t.Fatalf("rollback clobbered newer updated_time: got %+v, want 3000", got.UpdatedTime)
	}
}

func TestRollbackNodePatchScheduleReminderGuard(t *testing.T) {
	r := openTestNodeRepo(t)
	if err := r.UpdateNodeExpiryReminderDismissed(1, 1); err != nil {
		t.Fatalf("dismiss reminder: %v", err)
	}

	// Patch A updates expiry_time (resetting expiry_reminder_dismissed from 1 to 0).
	newExp := sql.NullInt64{Int64: 1910000000000, Valid: true}
	rbA, err := r.ApplyNodePatch(1, NodePatch{ExpiryTime: &newExp}, 2000)
	if err != nil {
		t.Fatalf("ApplyNodePatch A: %v", err)
	}
	if !rbA.ScheduleResetReminder {
		t.Fatalf("expected ScheduleResetReminder=true")
	}

	// Another operation advances expiry_time to a newer date (1920000000000).
	newerExp := sql.NullInt64{Int64: 1920000000000, Valid: true}
	if _, err := r.ApplyNodePatch(1, NodePatch{ExpiryTime: &newerExp}, 3000); err != nil {
		t.Fatalf("ApplyNodePatch B: %v", err)
	}

	// A rolling back must NOT revert expiry_time AND must NOT restore dismissed=1
	// for B's newer expiry schedule.
	if err := r.RollbackNodePatch(rbA); err != nil {
		t.Fatalf("RollbackNodePatch A: %v", err)
	}
	got, err := r.GetNodeByID(1)
	if err != nil || got == nil {
		t.Fatalf("GetNodeByID(1): %v", err)
	}
	if !got.ExpiryTime.Valid || got.ExpiryTime.Int64 != 1920000000000 {
		t.Fatalf("rollback overwrote newer expiry_time: got %+v", got.ExpiryTime)
	}
	if got.ExpiryReminderDismissed != 0 {
		t.Fatalf("rollback unexpectedly restored dismissed flag for newer schedule: got %d, want 0", got.ExpiryReminderDismissed)
	}

	// Verify RollbackNodePatch on a deleted node is a safe no-op.
	if err := r.DB().Where("id = ?", 1).Delete(&model.Node{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.RollbackNodePatch(rbA); err != nil {
		t.Fatalf("RollbackNodePatch on deleted node returned error: %v", err)
	}
}

func TestAdvanceNodeRenewalCyclesRejectsStaleScan(t *testing.T) {
	for _, field := range []string{"expiry", "cycle"} {
		t.Run(field, func(t *testing.T) {
			r := openTestNodeRepo(t)
			const expiry = int64(1900000000000)
			now := time.UnixMilli(expiry).Add(time.Hour).UnixMilli()
			wantExpiry, wantCycle := expiry, "year"
			var edit NodePatch
			if field == "expiry" {
				wantExpiry = time.UnixMilli(now).AddDate(2, 0, 0).UnixMilli()
				edit.ExpiryTime = &sql.NullInt64{Int64: wantExpiry, Valid: true}
			} else {
				wantCycle = "month"
				edit.RenewalCycle = &sql.NullString{String: wantCycle, Valid: true}
			}
			// Save after the scan, before the job conditionally advances the row.
			edited := false
			err := r.DB().Callback().Query().After("gorm:after_query").Register("test:edit_schedule", func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*[]model.Node); !ok || edited {
					return
				}
				edited = true
				if _, err := r.ApplyNodePatch(1, edit, now); err != nil {
					t.Fatal(err)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if advanced, err := r.AdvanceNodeRenewalCycles(now); err != nil || advanced != 0 || !edited {
				t.Fatalf("advanced=%d edited=%v err=%v", advanced, edited, err)
			}
			got, err := r.GetNodeByID(1)
			if err != nil || got == nil || got.ExpiryTime.Int64 != wantExpiry || got.RenewalCycle.String != wantCycle {
				t.Fatalf("stale scan replaced the saved schedule: %+v err=%v", got, err)
			}
		})
	}
}
