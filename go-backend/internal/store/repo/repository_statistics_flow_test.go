package repo

import (
	"path/filepath"
	"testing"
	"time"

	"go-backend/internal/store/model"
)

func TestStatisticsFlowRecordsHourlyBucketsAndPrunes(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "stats-flow.db"))
	if err != nil {
		t.Fatalf("open repo: %v", err)
	}
	defer r.Close()

	base := time.Date(2026, 12, 1, 14, 15, 0, 0, time.UTC)
	nowMs := base.UnixMilli()
	seedFlowBatchRows(t, r, nowMs)

	// Two uploads in the same hour merge into one bucket.
	if _, err := r.ApplyTrafficAccounting([]FlowUploadCounterDelta{
		{ForwardID: 20, UserID: 2, InFlow: 400, OutFlow: 600},
	}, nil, base); err != nil {
		t.Fatalf("first upload: %v", err)
	}
	if _, err := r.ApplyTrafficAccounting([]FlowUploadCounterDelta{
		{ForwardID: 20, UserID: 2, InFlow: 200, OutFlow: 300},
	}, nil, base.Add(20*time.Minute)); err != nil {
		t.Fatalf("second upload: %v", err)
	}

	// Next hour creates a separate bucket.
	nextHour := base.Add(time.Hour)
	if _, err := r.ApplyTrafficAccounting([]FlowUploadCounterDelta{
		{ForwardID: 20, UserID: 2, InFlow: 100, OutFlow: 150},
	}, nil, nextHour); err != nil {
		t.Fatalf("next hour upload: %v", err)
	}

	// Seed an expired (>48h old) record and verify pruning removes only expired rows.
	oldTime := base.Add(-49 * time.Hour)
	if err := r.InsertStatisticsFlows([]model.StatisticsFlow{{
		UserID:      2,
		Flow:        999,
		TotalFlow:   999,
		Time:        oldTime.Format("15:00"),
		CreatedTime: oldTime.UnixMilli(),
	}}); err != nil {
		t.Fatalf("insert old stat: %v", err)
	}
	if err := r.DeleteStatisticsFlowsBefore(nextHour.Add(-48 * time.Hour).UnixMilli()); err != nil {
		t.Fatalf("prune old stats: %v", err)
	}

	rows, err := r.ListStatisticsFlowsByUserSince(2, base.Add(-24*time.Hour).UnixMilli())
	if err != nil {
		t.Fatalf("list user stats: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 hourly rows, got %d: %+v", len(rows), rows)
	}
	if rows[0].Time != "14:00" || rows[0].Flow != 1500 || rows[0].TotalFlow != 1500 {
		t.Fatalf("unexpected 14:00 bucket: %+v", rows[0])
	}
	if rows[1].Time != "15:00" || rows[1].Flow != 250 || rows[1].TotalFlow != 1750 {
		t.Fatalf("unexpected 15:00 bucket: %+v", rows[1])
	}

	// DeleteUserCascade cleans up statistics_flow rows for that user.
	if _, err := r.DeleteUserCascade(2); err != nil {
		t.Fatalf("DeleteUserCascade: %v", err)
	}
	afterDelete, err := r.ListStatisticsFlowsSince(0)
	if err != nil {
		t.Fatalf("list all stats after delete: %v", err)
	}
	if len(afterDelete) != 0 {
		t.Fatalf("expected statistics_flow rows deleted with user, got %+v", afterDelete)
	}
}
