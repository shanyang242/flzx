package handler

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-backend/internal/authtest"
	"go-backend/internal/kernel"
	"go-backend/internal/store/model"
	"go-backend/internal/ws"
)

const (
	statusPath = "/api/v1/node/agent-status"
	updatePath = "/api/v1/node/agent-update"
)

func TestAgentStableVersion(t *testing.T) {
	for _, tc := range []struct {
		target, current string
		want            bool
	}{
		{"1.10.0", "1.9.9", true},
		{"1.9.9", "1.10.0", false},
		{"1.9.9", "1.9.9", false},
		{"1.9.10", "1.9.9", true},
		{"2.0.0", "1.99.99", true},
		{"2.0.0", "dev", false},
		{"2.01.0", "1.0.0", false},
		{"1.0.0-beta", "0.9.9", false},
		{"1.0.1234567890", "1.0.0", false},
	} {
		if newerAgentVersion(tc.target, tc.current) != tc.want {
			t.Errorf("unexpected comparison %s > %s", tc.target, tc.current)
		}
	}
}

func TestAgentUpdatePermissionsAndManualFallback(t *testing.T) {
	router, h, r, key := setupUsersTestRouter(t)
	h.wsServer = nil // startup before a transport is available
	mustWriteFixture(t, r.DB().Create(&model.User{ID: 2, User: "viewer", RoleID: 1, Status: 1}).Error)
	admin, err := authtest.Session(r, 1, key)
	mustWriteFixture(t, err)
	viewer, err := authtest.Session(r, 2, key)
	mustWriteFixture(t, err)
	for _, path := range []string{statusPath, updatePath} {
		if res := postJSON(t, router, viewer, path, struct{}{}); res.Code != 403 {
			t.Fatalf("non-admin %s: %+v", path, res)
		}
	}
	const secret = "private-node-key-for-updates"
	mustWriteFixture(t, r.CreateNode("docker", secret, "127.0.0.1", nil, nil, "30001", nil,
		"1.0.2 (docker/amd64)", nil, nil, nil, 1, 0, "[::]", "[::]", 0, nil))
	t.Setenv("FLZX_AGENT_VERSION", "agent-1.2.3")
	t.Setenv("FLZX_INSTALL_SCRIPT_SHA256", strings.Repeat("b", 64))
	result := postJSON(t, router, admin, statusPath, struct{}{})
	raw, err := json.Marshal(result.Data)
	mustWriteFixture(t, err)
	var out agentReleaseStatus
	mustWriteFixture(t, json.Unmarshal(raw, &out))
	if result.Code != 0 || out.TargetVersion != "1.2.3" || out.TargetTag != "agent-1.2.3" ||
		!strings.Contains(out.ManualCommand, "/releases/download/agent-1.2.3/install.sh") ||
		!strings.Contains(out.ManualCommand, strings.Repeat("b", 64)) || !strings.Contains(out.ManualCommand, "sha256sum -c -") ||
		!strings.Contains(out.ManualCommand, "FLZX_KEEP_CONFIG=1") || strings.Contains(string(raw), secret) ||
		len(out.Nodes) != 1 || out.Nodes[0].Mode != "docker" || out.Nodes[0].Version != "1.0.2" || out.Nodes[0].Supported {
		t.Fatalf("invalid fallback: %+v", out)
	}
	for _, body := range []string{
		`{"id":1,"action":"upgrade","targetVersion":"1.2.3"}`,
		`{"id":1,"action":"upgrade","targetVersion":"1.2.3","tag":"other"}`,
		`{"id":1,"action":"upgrade","targetVersion":"1.2.3","installerSHA256":"other"}`,
		`{"id":1,"action":"upgrade","targetVersion":"1.2.3","url":"https://example.com"}`,
		`{"id":1,"action":"upgrade","targetVersion":"../other"}`,
	} {
		if res := postRawJSON(t, router, admin, updatePath, body); res.Code == 0 {
			t.Fatalf("accepted %s", body)
		}
	}
	t.Setenv("FLZX_INSTALL_SCRIPT_SHA256", "")
	result = postJSON(t, router, admin, statusPath, struct{}{})
	data := result.Data.(map[string]any)
	if data["manualCommand"] != "" || data["targetVersion"] != "" || data["reason"] == nil {
		t.Fatalf("invalid pin: %+v", result)
	}
}

func waitAgentReport(t *testing.T, h *Handler, want func(ws.AgentUpdateStatus) bool) ws.AgentUpdateStatus {
	t.Helper()
	until := time.Now().Add(5 * time.Second)
	for {
		state, online := h.wsServer.AgentStatus(1)
		if online && want(state) {
			return state
		}
		if time.Now().After(until) {
			t.Fatalf("unexpected agent state: online=%v, %+v", online, state)
		}
		time.Sleep(time.Millisecond * 5)
	}
}

// Exercise encrypted commands, a new WebSocket and a metric-driven ACK. No
// browser requests are made after dispatch until confirmation is complete.
func TestAgentUpdateReconnectAndRollback(t *testing.T) {
	router, h, r, key := setupUsersTestRouter(t)
	admin, err := authtest.Session(r, 1, key)
	mustWriteFixture(t, err)
	t.Setenv("FLZX_AGENT_VERSION", "agent-1.10.0")
	sha := strings.Repeat("1", 64)
	t.Setenv("FLZX_INSTALL_SCRIPT_SHA256", sha)
	const secret = "agent-update-test"
	mustWriteFixture(t, r.DB().Create(&model.Node{ID: 1, Name: "script", Secret: secret, ServerIP: "127.0.0.1", Port: "30000"}).Error)
	var updates, confirms atomic.Int32
	connect := func(version string, initial ws.AgentUpdateStatus) {
		t.Helper()
		metric := startVersionedMockNode(t, h, 1, secret, version+" (debian/arm64)", func(c cleanupAgentCommand) ws.CommandResult {
			state := initial
			switch c.Type {
			case "AgentUpdateStatus":
			case "KernelStatus":
				return ws.CommandResult{Success: true, Data: map[string]any{"kernels": []any{}, "nftAvailable": false}}
			case "AgentUpdate":
				var body map[string]string
				if json.Unmarshal(c.Data, &body) != nil || !agentJobID.MatchString(body["jobId"]) || len(body) != 4 {
					t.Errorf("invalid status request: %s", c.Data)
					return ws.CommandResult{}
				}
				updates.Add(1)
				switch body["action"] {
				case "upgrade":
					if body["tag"] != "agent-1.10.0" || body["installerSHA256"] != sha {
						t.Errorf("unpinned upgrade %v", body)
					}
					state.TargetVersion, state.Phase = "1.10.0", "downloading"
				case "rollback":
					if body["tag"] != "1.9.9" || body["installerSHA256"] != "" {
						t.Errorf("invalid rollback %v", body)
					}
					state.TargetVersion, state.Phase = "1.9.9", "verifying"
				default:
					t.Errorf("invalid action %v", body)
				}
				state.JobID = body["jobId"]
			case "AgentUpdateConfirm":
				var body map[string]string
				if json.Unmarshal(c.Data, &body) != nil || body["jobId"] != initial.JobID || len(body) != 1 {
					t.Errorf("invalid confirm %s", c.Data)
					return ws.CommandResult{}
				}
				confirms.Add(1)
				state.Phase, state.PreviousVersion = "succeeded", "1.9.9"
			default:
				t.Errorf("unexpected command %s", c.Type)
				return ws.CommandResult{}
			}
			raw, _ := json.Marshal(state)
			var data map[string]any
			_ = json.Unmarshal(raw, &data)
			return ws.CommandResult{Success: true, Data: data}
		})
		mustWriteFixture(t, metric(ws.SystemInfo{AgentUpdate: &initial}))
	}
	initial := ws.AgentUpdateStatus{Mode: "script", Supported: true, Version: "1.9.9", Phase: "idle"}
	connect("1.9.9", initial)
	waitAgentReport(t, h, func(s ws.AgentUpdateStatus) bool { return s == initial })
	req := agentUpdateRequest{ID: 1, Action: "upgrade", TargetVersion: "1.10.0"}
	bad := req
	bad.TargetVersion = "1.10.1"
	if res := postJSON(t, router, admin, updatePath, bad); res.Code == 0 || updates.Load() != 0 {
		t.Fatalf("unapproved version dispatched: %+v", res)
	}
	lock := h.acquireNodeMutationLock(1)
	res := postJSON(t, router, admin, updatePath, req)
	lock.Release()
	if res.Code != 409 || updates.Load() != 0 {
		t.Fatalf("busy node accepted: %+v", res)
	}
	res = postJSON(t, router, admin, updatePath, req)
	if res.Code != 0 || updates.Load() != 1 {
		t.Fatalf("dispatch: %+v", res)
	}
	state := waitAgentReport(t, h, func(s ws.AgentUpdateStatus) bool { return s.Phase == "downloading" })
	if res.Data.(map[string]any)["jobId"] != state.JobID || state.TargetVersion != "1.10.0" {
		t.Fatalf("wrong job returned: %+v", res)
	}
	state.Version, state.Phase = state.TargetVersion, "checking"
	connect("1.10.0", state)
	confirmed := waitAgentReport(t, h, func(s ws.AgentUpdateStatus) bool {
		_, pending := h.agentChecks.Load(int64(1))
		return s.Phase == "succeeded" && !pending
	})
	if confirms.Load() != 1 || confirmed.PreviousVersion != "1.9.9" || confirmed.JobID != state.JobID {
		t.Fatalf("unconfirmed update: %+v", confirmed)
	}
	// Force a different report to prove the new session is in use.
	confirmed.Message = "ready"
	connect("1.10.0", confirmed)
	waitAgentReport(t, h, func(s ws.AgentUpdateStatus) bool { return s == confirmed })
	req.Action, req.TargetVersion = "rollback", "1.9.8"
	if res = postJSON(t, router, admin, updatePath, req); res.Code == 0 || updates.Load() != 1 {
		t.Fatalf("wrong rollback target: %+v", res)
	}
	req.TargetVersion = "1.9.9"
	if res = postJSON(t, router, admin, updatePath, req); res.Code != 0 || updates.Load() != 2 {
		t.Fatalf("rollback: %+v", res)
	}
	connect("1.10.0", ws.AgentUpdateStatus{Mode: "docker", Version: "1.10.0", Phase: "idle", Supported: true})
	waitAgentReport(t, h, func(s ws.AgentUpdateStatus) bool { return s.Mode == "docker" && !s.Supported })
	if res = postJSON(t, router, admin, updatePath, req); res.Code == 0 || updates.Load() != 2 {
		t.Fatalf("container dispatched: %+v", res)
	}
}

func TestAgentUpdateRequiresVerifiedTraffic(t *testing.T) {
	var sample atomic.Value
	a, _, _ := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		if c.Type != "KernelStatus" {
			return ws.CommandResult{Success: true}
		}
		return ws.CommandResult{Success: true, Data: sample.Load().(map[string]any)}
	})
	k, err := a.h.repo.GetNodeKernelByType(1, kernel.TypeRealm)
	mustWriteFixture(t, err)
	_, hash, active, err := a.h.buildKernelApplyPayloadInternal(k, realmRenderOptions{})
	mustWriteFixture(t, err)
	if len(active) != 1 {
		t.Fatalf("fixture missing forwarding: %v", active)
	}
	var counters []agentKernelCounter
	for _, proto := range []string{"tcp", "udp"} {
		for _, dir := range []string{"in", "out"} {
			counters = append(counters, agentKernelCounter{InboundID: kernel.RealmCounterID(active[0]), Dir: dir, Proto: proto})
		}
	}
	for _, tc := range []struct {
		hash                  string
		running, nft, pending bool
		count                 int
		want                  bool
	}{
		{hash, true, true, false, 4, true},
		{hash, true, true, false, 3, false},
		{hash, false, true, false, 4, false},
		{hash, true, false, false, 4, false},
		{hash, true, true, true, 4, false},
		{"wrong", true, true, false, 4, false},
	} {
		sample.Store(map[string]any{
			"kernels":      []agentKernelState{{Type: kernel.TypeRealm, Running: tc.running, ConfigHash: tc.hash}},
			"nftAvailable": tc.nft, "nftSyncPending": tc.pending, "counters": counters[:tc.count],
		})
		if a.h.agentHealthy(context.Background(), 1) != tc.want {
			t.Errorf("unexpected health: %+v", tc)
		}
	}
}
