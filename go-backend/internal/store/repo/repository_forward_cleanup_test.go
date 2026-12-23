package repo

import (
	"path/filepath"
	"testing"
	"time"

	"go-backend/internal/store/model"
)

func TestForwardCleanupSurvivesRestartAndRollback(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "cleanup.db")
	r, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	seedFlowBatchRows(t, r, time.Now().UnixMilli())
	if err := r.db.Create(&model.ForwardPort{ForwardID: 20, NodeID: 11, Port: 30001}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.db.Exec("CREATE TRIGGER reject_delete BEFORE DELETE ON tunnel BEGIN SELECT RAISE(FAIL, 'blocked'); END").Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteTunnelCascade(1); err == nil {
		t.Fatal("expected rollback")
	}
	if rows, err := r.PendingForwardCleanups(11); err != nil || len(rows) != 0 {
		t.Fatalf("queued rejected deletion: %+v %v", rows, err)
	}
	if fwd, err := r.GetForwardRecord(20); err != nil || fwd == nil {
		t.Fatal("lost original forward")
	}
	if err := r.db.Exec("DROP TRIGGER reject_delete").Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteTunnelCascade(1); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r, err = Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := r.PendingForwardCleanups(11)
	if err != nil || len(rows) != 1 || rows[0].NodeID != 11 || rows[0].ForwardID != 20 {
		t.Fatalf("pending cleanup after restart: %+v %v", rows, err)
	}
	next := model.PendingForwardCleanup{NodeID: 11, ForwardID: 21}
	if err := r.db.Create(&next).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.FinishForwardCleanups(11, rows[0].ID); err != nil {
		t.Fatal(err)
	}
	if pending, err := r.PendingForwardCleanups(11); err != nil || len(pending) != 1 || pending[0].ID != next.ID {
		t.Fatalf("cleared a newer request: %+v %v", pending, err)
	}
}

func TestDeleteForwardCascadeSettledKeepsUnsettledNodeOwnershipOnly(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "delete-settled.db")
	r, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	now := time.Now().UnixMilli()
	for _, row := range []any{
		&model.Node{ID: 1, Name: "n1", Secret: "s1", ServerIP: "192.0.2.1", Port: "30000-30010", Status: 1},
		&model.Node{ID: 2, Name: "n2", Secret: "s2", ServerIP: "192.0.2.2", Port: "30000-30010", Status: 1},
		&model.NodeKernel{NodeID: 1, KernelType: "realm", Version: "2.9.6", Status: "running", Enabled: 1, CreatedTime: now, UpdatedTime: now},
		&model.NodeKernel{NodeID: 2, KernelType: "realm", Version: "2.9.6", Status: "pending", Enabled: 1, CreatedTime: now, UpdatedTime: now},
		&model.Tunnel{ID: 10, Name: "multi", Type: 1, TrafficRatio: 1.5, Flow: 2, Status: 1, CreatedTime: now, UpdatedTime: now},
		&model.User{ID: 2, User: "alice", Pwd: "x", RoleID: 1, Status: 1, CreatedTime: now},
		&model.UserTunnel{ID: 51, UserID: 2, TunnelID: 10, Status: 1},
		&model.Forward{ID: 31, UserID: 2, UserName: "alice", Name: "f31", TunnelID: 10, RemoteAddr: "192.0.2.9:80", Strategy: "round", Status: 1, CreatedTime: now, UpdatedTime: now},
		&model.ForwardPort{ForwardID: 31, NodeID: 1, Port: 30001},
		&model.ForwardPort{ForwardID: 31, NodeID: 2, Port: 30001},
	} {
		if err := r.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Node 1 was confirmed settled (no active realm counter); node 2 had no
	// nft_counter_state row yet because its initial nft.json write failed.
	if err := r.DeleteForwardCascadeSettled(31, []int64{1}); err != nil {
		t.Fatalf("DeleteForwardCascadeSettled: %v", err)
	}
	if rows, err := r.PendingForwardCleanups(1); err != nil || len(rows) != 0 {
		t.Fatalf("settled node 1 should have 0 pending cleanups, got %+v err=%v", rows, err)
	}
	rows2, err := r.PendingForwardCleanups(2)
	if err != nil || len(rows2) != 1 {
		t.Fatalf("unsettled node 2 should have 1 pending cleanup, got %+v err=%v", rows2, err)
	}
	got := rows2[0]
	if got.ForwardID != 31 || got.PreviousUserID != 2 || got.PreviousUserTunnelID != 51 ||
		got.PreviousTunnelID != 10 || got.PreviousTrafficRatio != 1.5 || got.PreviousTunnelFlow != 2 {
		t.Fatalf("unexpected preserved billing meta: %+v", got)
	}
	// Node isolation: node 1 cannot resolve billing metadata for forward 31, node 2 can.
	metas1, err := r.NodeAccountingMetas(1, []int64{31})
	if err != nil || len(metas1) != 0 {
		t.Fatalf("node 1 must not resolve node 2 pending cleanup: %+v %v", metas1, err)
	}
	metas2, err := r.NodeAccountingMetas(2, []int64{31})
	if err != nil || len(metas2) != 1 || metas2[31].UserID != 2 || metas2[31].UserTunnelID != 51 ||
		metas2[31].TrafficRatio != 1.5 || metas2[31].TunnelFlow != 2 {
		t.Fatalf("node 2 failed to resolve original billing meta: %+v %v", metas2, err)
	}
}
