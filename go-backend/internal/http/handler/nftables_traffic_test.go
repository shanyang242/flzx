package handler

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

func TestBuildNftCounterDeltasSavesFirstBaselineWithoutDelta(t *testing.T) {
	nowMs := int64(1700000000123)
	deltas, states := buildNftCounterDeltas(11, []forwardCounterSample{
		{ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, Bytes: 1000, Packets: 10},
	}, nil, map[int64]string{42: "hash-a"}, nowMs)

	if len(deltas) != 0 {
		t.Fatalf("expected no deltas for first baseline, got %#v", deltas)
	}
	if len(states) != 1 {
		t.Fatalf("expected one state input, got %d", len(states))
	}
	state := states[0]
	if state.NodeID != 11 || state.ForwardID != 42 || state.Protocol != "tcp" || state.Direction != counterDirectionToTarget {
		t.Fatalf("unexpected state identity: %#v", state)
	}
	if state.RuleHash != "hash-a" || state.Bytes != 1000 || state.Packets != 10 || state.CollectedTime != nowMs {
		t.Fatalf("unexpected state values: %#v", state)
	}
}

func TestBuildNftCounterDeltasNormalGrowthProducesDirectionalBytes(t *testing.T) {
	deltas, states := buildNftCounterDeltas(11, []forwardCounterSample{
		{ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, Bytes: 1500, Packets: 15},
		{ForwardID: 42, Protocol: "tcp", Direction: counterDirectionFromTarget, Bytes: 2600, Packets: 26},
	}, []model.NftCounterState{
		{NodeID: 11, ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, RuleHash: "hash-a", Bytes: 1000, Packets: 10},
		{NodeID: 11, ForwardID: 42, Protocol: "tcp", Direction: counterDirectionFromTarget, RuleHash: "hash-a", Bytes: 2000, Packets: 20},
	}, map[int64]string{42: "hash-a"}, 2000)

	if len(deltas) != 1 {
		t.Fatalf("expected one aggregated delta, got %#v", deltas)
	}
	if deltas[0].ForwardID != 42 || deltas[0].BytesIn != 500 || deltas[0].BytesOut != 600 {
		t.Fatalf("unexpected delta: %#v", deltas[0])
	}
	if len(states) != 2 {
		t.Fatalf("expected two state inputs, got %d", len(states))
	}
}

func TestBuildNftCounterDeltasRegressionKeepsPreviousBaseline(t *testing.T) {
	deltas, states := buildNftCounterDeltas(11, []forwardCounterSample{
		{ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, Bytes: 25, Packets: 2},
	}, []model.NftCounterState{
		{NodeID: 11, ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, RuleHash: "hash-a", Bytes: 1000, Packets: 10},
	}, map[int64]string{42: "hash-a"}, 2000)

	if len(deltas) != 0 {
		t.Fatalf("expected reset to produce no deltas, got %#v", deltas)
	}
	if len(states) != 0 {
		t.Fatalf("regressing snapshot advanced the baseline: %#v", states)
	}
}

func TestBuildNftCounterDeltasRuleHashChangeRefreshesBaselineWithoutDelta(t *testing.T) {
	deltas, states := buildNftCounterDeltas(11, []forwardCounterSample{
		{ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, Bytes: 1500, Packets: 15},
	}, []model.NftCounterState{
		{NodeID: 11, ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, RuleHash: "hash-a", Bytes: 1000, Packets: 10},
	}, map[int64]string{42: "hash-b"}, 2000)

	if len(deltas) != 0 {
		t.Fatalf("expected rule hash change to produce no deltas, got %#v", deltas)
	}
	if len(states) != 1 || states[0].Bytes != 1500 || states[0].RuleHash != "hash-b" {
		t.Fatalf("expected refreshed hash baseline state, got %#v", states)
	}
}

func TestBuildNftCounterDeltasEqualBytesRefreshesBaselineWithoutDelta(t *testing.T) {
	deltas, states := buildNftCounterDeltas(11, []forwardCounterSample{
		{ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, Bytes: 1000, Packets: 11},
	}, []model.NftCounterState{
		{NodeID: 11, ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, RuleHash: "hash-a", Bytes: 1000, Packets: 10},
	}, map[int64]string{42: "hash-a"}, 2000)

	if len(deltas) != 0 {
		t.Fatalf("expected equal bytes to produce no deltas, got %#v", deltas)
	}
	if len(states) != 1 || states[0].Bytes != 1000 || states[0].Packets != 11 || states[0].RuleHash != "hash-a" {
		t.Fatalf("expected refreshed baseline state, got %#v", states)
	}
}

func TestBuildNftCounterDeltasAggregatesProtocolsAndDirections(t *testing.T) {
	deltas, _ := buildNftCounterDeltas(11, []forwardCounterSample{
		{ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, Bytes: 1100, Packets: 11},
		{ForwardID: 42, Protocol: "udp", Direction: counterDirectionToTarget, Bytes: 2200, Packets: 22},
		{ForwardID: 42, Protocol: "tcp", Direction: counterDirectionFromTarget, Bytes: 3300, Packets: 33},
		{ForwardID: 42, Protocol: "udp", Direction: counterDirectionFromTarget, Bytes: 4400, Packets: 44},
	}, []model.NftCounterState{
		{NodeID: 11, ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, RuleHash: "hash-a", Bytes: 1000},
		{NodeID: 11, ForwardID: 42, Protocol: "udp", Direction: counterDirectionToTarget, RuleHash: "hash-a", Bytes: 2000},
		{NodeID: 11, ForwardID: 42, Protocol: "tcp", Direction: counterDirectionFromTarget, RuleHash: "hash-a", Bytes: 3000},
		{NodeID: 11, ForwardID: 42, Protocol: "udp", Direction: counterDirectionFromTarget, RuleHash: "hash-a", Bytes: 4000},
	}, map[int64]string{42: "hash-a"}, 2000)

	if len(deltas) != 1 {
		t.Fatalf("expected one aggregated delta, got %#v", deltas)
	}
	if deltas[0].ForwardID != 42 || deltas[0].BytesIn != 300 || deltas[0].BytesOut != 700 {
		t.Fatalf("unexpected aggregated delta: %#v", deltas[0])
	}
}

func TestBuildNftCounterDeltasSkipsInvalidProtocolBeforeStateAndDelta(t *testing.T) {
	deltas, states := buildNftCounterDeltas(11, []forwardCounterSample{
		{ForwardID: 42, Protocol: "icmp", Direction: counterDirectionToTarget, Bytes: 1500, Packets: 15},
	}, []model.NftCounterState{
		{NodeID: 11, ForwardID: 42, Protocol: "icmp", Direction: counterDirectionToTarget, RuleHash: "hash-a", Bytes: 1000, Packets: 10},
	}, map[int64]string{42: "hash-a"}, 2000)

	if len(deltas) != 0 {
		t.Fatalf("expected invalid protocol to produce no deltas, got %#v", deltas)
	}
	if len(states) != 0 {
		t.Fatalf("expected invalid protocol to produce no state inputs, got %#v", states)
	}
}

func TestBuildNftCounterDeltasSkipsOversizedPacketsBeforeStateAndDelta(t *testing.T) {
	deltas, states := buildNftCounterDeltas(11, []forwardCounterSample{
		{ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, Bytes: 1500, Packets: uint64(math.MaxInt64) + 1},
	}, []model.NftCounterState{
		{NodeID: 11, ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, RuleHash: "hash-a", Bytes: 1000, Packets: 10},
	}, map[int64]string{42: "hash-a"}, 2000)

	if len(deltas) != 0 {
		t.Fatalf("expected oversized packets to produce no deltas, got %#v", deltas)
	}
	if len(states) != 0 {
		t.Fatalf("expected oversized packets to produce no state inputs, got %#v", states)
	}
}

func TestBuildNftCounterDeltasSkipsOversizedBytesBeforeStateAndDelta(t *testing.T) {
	deltas, states := buildNftCounterDeltas(11, []forwardCounterSample{
		{ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, Bytes: uint64(math.MaxInt64) + 1, Packets: 10},
	}, []model.NftCounterState{
		{NodeID: 11, ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, RuleHash: "hash-a", Bytes: 1000, Packets: 10},
	}, map[int64]string{42: "hash-a"}, 2000)

	if len(deltas) != 0 {
		t.Fatalf("expected oversized bytes to produce no deltas, got %#v", deltas)
	}
	if len(states) != 0 {
		t.Fatalf("expected oversized bytes to produce no state inputs, got %#v", states)
	}
}

func TestBuildNftCounterDeltasSkipsOverflowingAggregateSampleWithoutState(t *testing.T) {
	deltas, states := buildNftCounterDeltas(11, []forwardCounterSample{
		{ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, Bytes: uint64(math.MaxInt64), Packets: 10},
		{ForwardID: 42, Protocol: "udp", Direction: counterDirectionToTarget, Bytes: 10, Packets: 1},
	}, []model.NftCounterState{
		{NodeID: 11, ForwardID: 42, Protocol: "tcp", Direction: counterDirectionToTarget, RuleHash: "hash-a", Bytes: 1, Packets: 1},
		{NodeID: 11, ForwardID: 42, Protocol: "udp", Direction: counterDirectionToTarget, RuleHash: "hash-a", Bytes: 1, Packets: 1},
	}, map[int64]string{42: "hash-a"}, 2000)

	if len(deltas) != 1 {
		t.Fatalf("expected only non-overflowing aggregate delta, got %#v", deltas)
	}
	if deltas[0].ForwardID != 42 || deltas[0].BytesIn != math.MaxInt64-1 || deltas[0].BytesOut != 0 {
		t.Fatalf("unexpected aggregate delta: %#v", deltas[0])
	}
	if len(states) != 1 {
		t.Fatalf("expected only the accounted safe sample to advance baseline, got %#v", states)
	}
	if states[0].ForwardID != 42 || states[0].Protocol != "tcp" || states[0].Bytes != uint64(math.MaxInt64) {
		t.Fatalf("expected safe sample state input to be preserved, got %#v", states)
	}
}

func TestBuildNftCounterDeltasSkipsUnknownDirectionAndOversizedDelta(t *testing.T) {
	deltas, states := buildNftCounterDeltas(11, []forwardCounterSample{
		{ForwardID: 42, Protocol: "tcp", Direction: "sideways", Bytes: 1500, Packets: 15},
		{ForwardID: 43, Protocol: "tcp", Direction: counterDirectionToTarget, Bytes: uint64(math.MaxInt64) + 1, Packets: 1},
	}, []model.NftCounterState{
		{NodeID: 11, ForwardID: 43, Protocol: "tcp", Direction: counterDirectionToTarget, RuleHash: "hash-b", Bytes: 100},
	}, map[int64]string{42: "hash-a", 43: "hash-b"}, 2000)

	if len(deltas) != 0 {
		t.Fatalf("expected no delta for skipped/oversized samples, got %#v", deltas)
	}
	if len(states) != 0 {
		t.Fatalf("expected no state inputs for skipped/oversized samples, got %#v", states)
	}
}

func TestBuildNftFlowUploadBatchCountsRawBytesAndTunnelTraffic(t *testing.T) {
	batch := buildNftFlowUploadBatch([]nftTrafficDelta{
		{ForwardID: 20, BytesIn: 80, BytesOut: 110},
		{ForwardID: 21, BytesIn: 7, BytesOut: 11},
		{ForwardID: 20, BytesIn: 20, BytesOut: 10},
	}, map[int64]repo.FlowUploadForwardMeta{
		20: {ForwardID: 20, UserID: 2, UserTunnelID: 10, TunnelID: 1, TrafficRatio: 2, TunnelFlow: 2},
		21: {ForwardID: 21, UserID: 2, UserTunnelID: 10, TunnelID: 1, TrafficRatio: 1.5, TunnelFlow: 2},
	})

	if len(batch.flowDeltas) != 2 {
		t.Fatalf("expected two flow deltas, got %#v", batch.flowDeltas)
	}
	// Forward 20: raw (100,120) * ratio 2 * dual 2 = (400,480); UserTunnelID=10.
	if batch.flowDeltas[0].ForwardID != 20 || batch.flowDeltas[0].InFlow != 400 || batch.flowDeltas[0].OutFlow != 480 || batch.flowDeltas[0].UserTunnelID != 10 {
		t.Fatalf("unexpected first flow delta: %#v", batch.flowDeltas[0])
	}
	// Forward 21: floor(7*1.5)*2 = 20, floor(11*1.5)*2 = 32; UserTunnelID=10.
	if batch.flowDeltas[1].ForwardID != 21 || batch.flowDeltas[1].InFlow != 20 || batch.flowDeltas[1].OutFlow != 32 || batch.flowDeltas[1].UserTunnelID != 10 {
		t.Fatalf("unexpected second flow delta: %#v", batch.flowDeltas[1])
	}
	if traffic := batch.forwardTraffic[20]; traffic.bytesIn != 100 || traffic.bytesOut != 120 {
		t.Fatalf("expected raw traffic for forward 20, got %#v", traffic)
	}
	if traffic := batch.forwardTraffic[21]; traffic.bytesIn != 7 || traffic.bytesOut != 11 {
		t.Fatalf("expected raw traffic for forward 21, got %#v", traffic)
	}
}

func TestBuildNftFlowUploadBatchSkipsRawForwardTrafficOverflow(t *testing.T) {
	batch := buildNftFlowUploadBatch([]nftTrafficDelta{
		{ForwardID: 20, BytesIn: math.MaxInt64, BytesOut: 0},
		{ForwardID: 20, BytesIn: 1, BytesOut: 0},
	}, map[int64]repo.FlowUploadForwardMeta{
		20: {ForwardID: 20, UserID: 2, UserTunnelID: 10, TrafficRatio: 0.5, TunnelFlow: 1},
	})

	traffic := batch.forwardTraffic[20]
	if traffic.bytesIn != math.MaxInt64 || traffic.bytesOut != 0 {
		t.Fatalf("expected overflowing raw delta to be skipped without negative traffic, got %#v", traffic)
	}
	if len(batch.flowDeltas) != 1 || batch.flowDeltas[0].ForwardID != 20 {
		t.Fatalf("expected only the safe flow delta, got %#v", batch.flowDeltas)
	}
}

func TestBuildNftFlowUploadBatchSkipsMissingMeta(t *testing.T) {
	batch := buildNftFlowUploadBatch([]nftTrafficDelta{
		{ForwardID: 20, BytesIn: 80, BytesOut: 110},
		{ForwardID: 99, BytesIn: 1, BytesOut: 2},
	}, map[int64]repo.FlowUploadForwardMeta{
		20: {ForwardID: 20, UserID: 2, UserTunnelID: 10, TrafficRatio: 1, TunnelFlow: 1},
	})

	if len(batch.flowDeltas) != 1 || batch.flowDeltas[0].ForwardID != 20 {
		t.Fatalf("expected only forward 20 delta, got %#v", batch.flowDeltas)
	}
	if _, ok := batch.forwardTraffic[99]; ok {
		t.Fatalf("expected missing meta forward to be skipped from raw traffic")
	}
}

func TestNftBatchCoversDeltasRequiresRawAndFlowEntries(t *testing.T) {
	deltas := []nftTrafficDelta{{ForwardID: 20, BytesIn: 1, BytesOut: 0}}
	batch := flowUploadBatch{
		forwardTraffic: map[int64]tunnelTrafficDelta{20: {bytesIn: 1}},
		flowDeltas:     []repo.FlowUploadCounterDelta{{ForwardID: 20, UserID: 2, UserTunnelID: 10, InFlow: 1}},
	}
	if missing, ok := firstNftBatchMissingDelta(deltas, batch); ok || missing != 0 {
		t.Fatalf("expected batch to cover delta, missing=%d ok=%v", missing, ok)
	}

	delete(batch.forwardTraffic, 20)
	if missing, ok := firstNftBatchMissingDelta(deltas, batch); !ok || missing != 20 {
		t.Fatalf("expected missing raw traffic for forward 20, got missing=%d ok=%v", missing, ok)
	}

	batch.forwardTraffic[20] = tunnelTrafficDelta{bytesIn: 1}
	batch.flowDeltas = nil
	if missing, ok := firstNftBatchMissingDelta(deltas, batch); !ok || missing != 20 {
		t.Fatalf("expected missing flow delta for forward 20, got missing=%d ok=%v", missing, ok)
	}
}

func TestNftBatchCoversDeltasRequiresAggregateRawTotals(t *testing.T) {
	deltas := []nftTrafficDelta{
		{ForwardID: 20, BytesIn: math.MaxInt64, BytesOut: 0},
		{ForwardID: 20, BytesIn: 1, BytesOut: 0},
	}
	batch := buildNftFlowUploadBatch(deltas, map[int64]repo.FlowUploadForwardMeta{
		20: {ForwardID: 20, UserID: 2, UserTunnelID: 10, TrafficRatio: 0.5, TunnelFlow: 1},
	})

	if missing, ok := firstNftBatchMissingDelta(deltas, batch); !ok || missing != 20 {
		t.Fatalf("expected aggregate raw overflow/mismatch for forward 20, got missing=%d ok=%v", missing, ok)
	}
}

type nftablesCollectionFixture struct {
	handler      *Handler
	nodeID       int64
	forwardID    int64
	userTunnelID int64
}

func setupNftablesCollectionFixture(t *testing.T) nftablesCollectionFixture {
	t.Helper()
	r, err := repo.Open(filepath.Join(t.TempDir(), "counter-accounting.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	h := New(r, "test-secret")
	now := time.Now().UnixMilli()
	if _, err := r.CreateUser("admin", "hash", 0, now+86400000, 1, 1, 100, 1, now); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := r.CreateNode("counter-node", "secret", "198.51.100.10", nil, nil, "1000-65535", nil, nil, nil, nil, nil, now, 1, "", "", 1, nil); err != nil {
		t.Fatalf("create node: %v", err)
	}
	node, err := r.GetNodeRecord(1)
	if err != nil || node == nil {
		t.Fatalf("get node: %v", err)
	}
	nodeID := node.ID
	tunnelID := seedTunnelForNftables(t, h, "realm-traffic-tunnel", nodeID)
	if err := h.repo.DB().Exec("UPDATE tunnel SET flow = 1 WHERE id = ?", tunnelID).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.repo.DB().Exec(`
		INSERT INTO user_tunnel(user_id, tunnel_id, num, flow, in_flow, out_flow, flow_reset_time, exp_time, status)
		VALUES(1, ?, 99999, 99999, 0, 0, 1, 2727251700000, 1)
	`, tunnelID).Error; err != nil {
		t.Fatalf("seed user_tunnel: %v", err)
	}
	forward := seedForwardForNftables(t, h, tunnelID, nodeID, "203.0.113.9:8080")
	userTunnelID := mustHandlerCount(t, h, `SELECT id FROM user_tunnel WHERE user_id = 1 AND tunnel_id = ?`, tunnelID)
	return nftablesCollectionFixture{
		handler:      h,
		nodeID:       nodeID,
		forwardID:    forward.ID,
		userTunnelID: userTunnelID,
	}
}

func mustHandlerCount(t *testing.T, h *Handler, query string, args ...interface{}) int64 {
	t.Helper()
	var value int64
	if err := h.repo.DB().Raw(query, args...).Row().Scan(&value); err != nil {
		t.Fatalf("query %q failed: %v", query, err)
	}
	return value
}

func TestForwardCounterAccountingIsolatesMissingMetadata(t *testing.T) {
	f := setupNftablesCollectionFixture(t)
	h := f.handler
	now := time.Now()
	// A formerly assigned rule may still have an old baseline. It must
	// stay frozen, while a never-assigned rule (998) gets no baseline.
	if err := h.repo.UpsertNftCounterStates([]repo.NftCounterStateInput{{
		NodeID: f.nodeID, ForwardID: 999, Protocol: "tcp", Direction: counterDirectionToTarget,
		RuleHash: "realm:test", Bytes: 100, CollectedTime: now.UnixMilli(),
	}}, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	hashes := map[int64]string{f.forwardID: "realm:test", 999: "realm:test", 998: "realm:test"}
	sample := func(n uint64) []forwardCounterSample {
		return []forwardCounterSample{
			{ForwardID: f.forwardID, Protocol: "tcp", Direction: counterDirectionToTarget, Bytes: n},
			{ForwardID: 999, Protocol: "tcp", Direction: counterDirectionToTarget, Bytes: n},
			{ForwardID: 998, Protocol: "tcp", Direction: counterDirectionToTarget, Bytes: n},
		}
	}
	h.accountForwardCounterSamples(f.nodeID, sample(100), hashes, now)
	h.accountForwardCounterSamples(f.nodeID, sample(150), hashes, now.Add(time.Minute))
	h.accountForwardCounterSamples(f.nodeID, sample(200), hashes, now.Add(2*time.Minute))
	for _, query := range []string{"SELECT in_flow FROM forward", "SELECT in_flow FROM user WHERE id=1"} {
		if got := mustHandlerCount(t, h, query); got != 100 {
			t.Errorf("%s: got %d want 100", query, got)
		}
	}
	states, err := h.repo.GetNftCounterStatesByNode(f.nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 2 {
		t.Fatalf("counter state count = %d", len(states))
	}
	for _, state := range states {
		want := int64(200)
		if state.ForwardID == 999 {
			want = 100
		}
		if state.Bytes != want {
			t.Errorf("forward=%d baseline=%d want=%d", state.ForwardID, state.Bytes, want)
		}
	}
	// Repeating a successful sample must not debit the healthy forward again.
	h.accountForwardCounterSamples(f.nodeID, sample(200), hashes, now.Add(3*time.Minute))
	if got := mustHandlerCount(t, h, "SELECT in_flow FROM forward"); got != 100 {
		t.Fatalf("healthy sample counted twice: %d", got)
	}
}

func TestManagedNftGenerationCreditsFirstPostUpgradeSample(t *testing.T) {
	old := []model.NftCounterState{{NodeID: 1, ForwardID: 2, Protocol: "tcp", Direction: counterDirectionToTarget, RuleHash: "legacy-config-hash", Bytes: 900}}
	samples := []forwardCounterSample{{ForwardID: 2, Protocol: "tcp", Direction: counterDirectionToTarget, Bytes: 50}}
	deltas, states := buildNftCounterDeltas(1, samples, old, map[int64]string{2: "nft:new-table-generation"}, 1000)
	if len(deltas) != 1 || deltas[0].BytesIn != 50 || len(states) != 1 {
		t.Fatalf("deltas=%+v states=%+v", deltas, states)
	}
}
