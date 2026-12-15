package repo

import (
	"go-backend/internal/store/model"
	"path/filepath"
	"testing"
	"time"
)

func TestMonthlyFlowCatchUpIsIdempotentAndPreservesLegacyUsage(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "monthly.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	joined := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	id, err := r.CreateUser("cycle-user", "x", 1, 0, 100, 31, 100, 1, 0, joined.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Model(&model.User{}).Where("id = ?", id).Update("in_flow", 1000).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)
	if _, err := r.RollMonthlyFlows(now); err != nil {
		t.Fatal(err)
	}
	var user model.User
	if err := r.DB().First(&user, id).Error; err != nil {
		t.Fatal(err)
	}
	if user.InFlow != 0 || user.FlowResetAt != time.Date(2026, 2, 28, 0, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("missed short-month reset: %+v", user)
	}
	if err := r.DB().Model(&model.User{}).Where("id = ?", id).Update("in_flow", 200).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := r.RollMonthlyFlows(now); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.DB().First(&user, id).Error; err != nil {
		t.Fatal(err)
	}
	if user.InFlow != 200 {
		t.Fatal("retry reset new usage")
	}
	if err := r.DB().Model(&model.User{}).Where("id = ?", id).Update("flow_reset_at", 0).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := r.RollMonthlyFlows(now); err != nil {
		t.Fatal(err)
	}
	if err := r.DB().First(&user, id).Error; err != nil {
		t.Fatal(err)
	}
	if user.InFlow != 200 || user.FlowResetAt != now.UnixMilli() {
		t.Fatal("legacy initialization cleared usage")
	}
}

func TestMonthlyFlowRollsBeforeNewUsage(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "roll.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	now := time.Now()
	day := int64(now.Day())
	id, err := r.CreateUser("missed-job", "x", 1, 0, 100, day, 10, 1, 0, now.AddDate(0, -2, 0).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Model(&model.User{}).Where("id = ?", id).Update("in_flow", 1000).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := r.ApplyTrafficAccounting([]FlowUploadCounterDelta{{UserID: id, InFlow: 100}}, nil, now); err != nil {
		t.Fatal(err)
	}
	var user model.User
	if err := r.DB().First(&user, id).Error; err != nil {
		t.Fatal(err)
	}
	if user.InFlow != 100 {
		t.Fatalf("old cycle survived first upload: %d", user.InFlow)
	}
	if _, err := r.RollMonthlyFlows(now); err != nil {
		t.Fatal(err)
	}
	if err := r.DB().First(&user, id).Error; err != nil {
		t.Fatal(err)
	}
	if user.InFlow != 100 {
		t.Fatal("maintenance erased new-cycle upload")
	}
}

func TestMonthlyFlowRollMarksOnlyQuotaPausedForwardsResumePending(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "resume-pending.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	now := time.Date(2026, 12, 1, 0, 0, 5, 0, time.UTC)
	prev := now.AddDate(0, -1, 0).UnixMilli()
	uid, err := r.CreateUser("reset-user", "x", 1, 0, 100, 1, 10, 1, 0, prev)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []model.Forward{
		{ID: 101, UserID: uid, UserName: "reset-user", Name: "quota", TunnelID: 1, RemoteAddr: "192.0.2.1:80", Strategy: "fifo", Status: 0, PauseReason: model.ForwardPauseReasonQuota, CreatedTime: prev, UpdatedTime: prev},
		{ID: 102, UserID: uid, UserName: "reset-user", Name: "manual", TunnelID: 1, RemoteAddr: "192.0.2.1:81", Strategy: "fifo", Status: 0, PauseReason: model.ForwardPauseReasonManual, CreatedTime: prev, UpdatedTime: prev},
	} {
		if err := r.DB().Create(&f).Error; err != nil {
			t.Fatal(err)
		}
	}
	targets, err := r.RollMonthlyFlows(now)
	if err != nil || len(targets.Users) != 1 || targets.Users[0] != uid {
		t.Fatalf("targets=%+v err=%v", targets, err)
	}
	pending, err := r.ListPendingResumeForwards()
	if err != nil || len(pending) != 1 || pending[0].ID != 101 || pending[0].ResumePending != 1 {
		t.Fatalf("expected only quota-paused forward 101 pending resume, got %+v err=%v", pending, err)
	}
	if err := r.SetManualForwardStatus(uid, 101, 0, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	pending, err = r.ListPendingResumeForwards()
	if err != nil || len(pending) != 0 {
		t.Fatalf("manual pause must clear resume_pending, got %+v err=%v", pending, err)
	}
}
