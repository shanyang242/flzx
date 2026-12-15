package handler

import (
	"errors"
	"log"
	"path/filepath"
	"testing"
	"time"

	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

func TestBuildFlowUploadBatchAggregatesForwardAndCleanupTargets(t *testing.T) {
	h := &Handler{}
	metas := map[int64]repo.FlowUploadForwardMeta{
		20: {
			ForwardID:    20,
			UserID:       2,
			UserTunnelID: 10,
			TunnelID:     1,
			TrafficRatio: 2,
			TunnelFlow:   2,
		},
	}

	batch := h.buildFlowUploadBatch([]flowItem{
		{N: "20_2_10", U: 70, D: 50},
		{N: "20_2_10_tcp", U: 40, D: 30},
		{N: "99_2_10", U: 12, D: 8},
	}, metas)

	if len(batch.flowDeltas) != 1 {
		t.Fatalf("expected 1 flow delta, got %d", len(batch.flowDeltas))
	}
	delta := batch.flowDeltas[0]
	if delta.ForwardID != 20 || delta.UserID != 2 || delta.UserTunnelID != 10 {
		t.Fatalf("unexpected flow delta identity: %#v", delta)
	}
	// TrafficRatio=2 and TunnelFlow=2 (dual-direction): raw in=80 -> 320, raw out=110 -> 440.
	if delta.InFlow != 320 || delta.OutFlow != 440 {
		t.Fatalf("expected billed flow in=320 out=440, got in=%d out=%d", delta.InFlow, delta.OutFlow)
	}
	traffic := batch.forwardTraffic[20]
	if traffic.bytesIn != 80 || traffic.bytesOut != 110 {
		t.Fatalf("expected raw traffic in=80 out=110, got in=%d out=%d", traffic.bytesIn, traffic.bytesOut)
	}
	if _, ok := batch.orphanServices["99_2_10"]; !ok {
		t.Fatalf("expected orphan service cleanup target for 99_2_10")
	}
}

func TestCalculateBilledFlowModesAndRatios(t *testing.T) {
	cases := []struct {
		name     string
		rawIn    int64
		rawOut   int64
		flowType int64
		ratio    float64
		wantIn   int64
		wantOut  int64
	}{
		{name: "single 1x", rawIn: 100, rawOut: 250, flowType: 1, ratio: 1.0, wantIn: 100, wantOut: 250},
		{name: "dual 1x", rawIn: 100, rawOut: 250, flowType: 2, ratio: 1.0, wantIn: 200, wantOut: 500},
		{name: "decimal exact 0.29", rawIn: 100, rawOut: 100, flowType: 1, ratio: 0.29, wantIn: 29, wantOut: 29},
		{name: "dual 1.5x floor", rawIn: 7, rawOut: 11, flowType: 2, ratio: 1.5, wantIn: 20, wantOut: 32},
		{name: "zero ratio free", rawIn: 500, rawOut: 600, flowType: 2, ratio: 0.0, wantIn: 0, wantOut: 0},
	}
	for _, tc := range cases {
		gotIn, gotOut := calculateBilledFlow(tc.rawIn, tc.rawOut, tc.flowType, tc.ratio)
		if gotIn != tc.wantIn || gotOut != tc.wantOut {
			t.Fatalf("%s: got (%d, %d), want (%d, %d)", tc.name, gotIn, gotOut, tc.wantIn, tc.wantOut)
		}
	}
}

func TestApplyFlowUploadBatchRollsBackWhenFlowBatchFails(t *testing.T) {
	r, err := repo.Open(filepath.Join(t.TempDir(), "flow-upload-batch-flow-fail.db"))
	if err != nil {
		t.Fatalf("open repo: %v", err)
	}
	defer r.Close()

	now := time.Now()
	nowMs := now.UnixMilli()
	if err := r.DB().Create(&model.User{ID: 2, User: "flow-user", Pwd: "pwd", RoleID: 1, ExpTime: 2727251700000, Flow: 99999, Num: 99999, CreatedTime: nowMs, Status: 1}).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := r.DB().Create(&model.Tunnel{ID: 1, Name: "tunnel-1", TrafficRatio: 1, Type: 1, Protocol: "tls", Flow: 1, CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1}).Error; err != nil {
		t.Fatalf("seed tunnel: %v", err)
	}
	if err := r.DB().Create(&model.UserTunnel{ID: 10, UserID: 2, TunnelID: 1, Num: 99999, Flow: 0, ExpTime: 2727251700000, Status: 1}).Error; err != nil {
		t.Fatalf("seed user tunnel: %v", err)
	}
	if err := r.DB().Create(&model.Forward{ID: 20, UserID: 2, UserName: "flow-user", Name: "forward-20", TunnelID: 1, RemoteAddr: "1.1.1.1:80", Strategy: "fifo", CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1}).Error; err != nil {
		t.Fatalf("seed forward: %v", err)
	}
	if err := r.DB().Create(&model.Forward{ID: 21, UserID: 2, UserName: "flow-user", Name: "forward-21", TunnelID: 1, RemoteAddr: "1.1.1.1:81", Strategy: "fifo", CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1}).Error; err != nil {
		t.Fatalf("seed second forward: %v", err)
	}
	if err := r.DB().Exec(`
		CREATE TRIGGER fail_forward_flow_update
		BEFORE UPDATE ON forward
		WHEN NEW.id = 21 AND (NEW.in_flow != OLD.in_flow OR NEW.out_flow != OLD.out_flow)
		BEGIN
			SELECT RAISE(FAIL, 'forward flow update blocked for test');
		END;
	`).Error; err != nil {
		t.Fatalf("create flow failure trigger: %v", err)
	}

	h := &Handler{repo: r}
	h.applyFlowUploadBatch(1, flowUploadBatch{
		flowDeltas: []repo.FlowUploadCounterDelta{
			{ForwardID: 20, UserID: 2, InFlow: 80, OutFlow: 120},
			{ForwardID: 21, UserID: 2, InFlow: 30, OutFlow: 40},
		},
	}, now)

	if got := mustQueryInt(t, r, `SELECT status FROM forward WHERE id = 20`); got != 1 {
		t.Fatalf("expected no flow-policy side effect to pause forward after flow batch failure, got status=%d", got)
	}
	if got := mustQueryInt(t, r, `SELECT in_flow FROM forward WHERE id = 20`); got != 0 {
		t.Fatalf("expected transaction to roll back forward 20, got %d", got)
	}
	if got := mustQueryInt(t, r, `SELECT in_flow FROM forward WHERE id = 21`); got != 0 {
		t.Fatalf("expected failed forward 21 delta to remain unapplied, got %d", got)
	}
	if got := mustQueryInt(t, r, `SELECT in_flow FROM user WHERE id = 2`); got != 0 {
		t.Fatalf("expected user totals to roll back, got %d", got)
	}
}

// Drive individual reports and synthetic batches through the same commit and
// enforcement steps as the HTTP upload handler.
func (h *Handler) processFlowItem(nodeID int64, item flowItem) {
	if h == nil || h.repo == nil || nodeID <= 0 {
		return
	}
	metas, err := h.repo.GetFlowUploadForwardMetas(collectFlowUploadForwardIDs([]flowItem{item}))
	if err != nil {
		log.Printf("flow metadata read failed node_id=%d err=%v", nodeID, err)
		return
	}
	if err := validateFlowUploadItems([]flowItem{item}); err != nil {
		log.Printf("flow upload rejected node_id=%d err=%v", nodeID, err)
		return
	}
	h.applyFlowUploadBatch(nodeID, h.buildNodeFlowUploadBatch(nodeID, []flowItem{item}, metas), time.Now())
}

func (h *Handler) applyFlowUploadBatch(nodeID int64, batch flowUploadBatch, now time.Time) error {
	if h == nil || h.repo == nil {
		return errors.New("repository unavailable")
	}
	err := h.repo.Transaction(func(tx *repo.Repository) error {
		return (&Handler{repo: tx}).commitFlowUploadBatch(&batch, now)
	})
	if err != nil {
		return err
	}
	h.enforceFlowUploadBatch(nodeID, batch)
	return nil
}
