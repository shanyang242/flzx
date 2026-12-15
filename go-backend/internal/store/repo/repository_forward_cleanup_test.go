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
	if ok, err := r.ForwardExists(20); err != nil || !ok {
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
	if err != nil || len(rows) != 1 || rows[0].ForwardID != 20 || rows[0].UserID != 2 || rows[0].UserTunnelID != 10 {
		t.Fatalf("pending cleanup after restart: %+v %v", rows, err)
	}
	next := model.PendingForwardCleanup{NodeID: 11, ForwardID: 21, UserID: 2, UserTunnelID: 10}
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
