package handler

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"go-backend/internal/authtest"
	"go-backend/internal/http/middleware"
	"go-backend/internal/kernel"
	"go-backend/internal/security"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
	"go-backend/internal/ws"
)

// Audit #1: Fresh DB generates a non-default initial admin password, writes it
// only to a 0600 one-time credentials file (never plaintext logs), enforces
// mandatory password/username change on the backend, and deletes the file once changed.
func TestInitialAdminRandomPasswordAndMandatoryBackendChange(t *testing.T) {
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOut)

	r, err := repo.Open(filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })

	initUser, initPwd, seeded := r.InitialAdminCredentials()
	if !seeded || initUser != "admin_user" || initPwd == "" || initPwd == "admin_user" {
		t.Fatalf("expected non-default random initial admin password, got user=%q pwd=%q seeded=%v", initUser, initPwd, seeded)
	}
	if strings.Contains(logBuf.String(), initPwd) {
		t.Fatalf("initial admin password leaked into log output: %s", logBuf.String())
	}
	credPath := r.InitialAdminCredentialsPath()
	if credPath == "" {
		t.Fatal("expected initial admin credentials file path to be recorded")
	}
	credBytes, err := os.ReadFile(credPath)
	if err != nil {
		t.Fatalf("read initial admin credentials file: %v", err)
	}
	if !strings.Contains(string(credBytes), "username="+initUser) || !strings.Contains(string(credBytes), "password="+initPwd) {
		t.Fatalf("unexpected credentials file content: %q", string(credBytes))
	}

	const secret = "audit-init-secret"
	h := New(r, secret)
	mux := http.NewServeMux()
	h.Register(mux)
	router := middleware.BrowserSession(middleware.AuthOptions{
		BrowserClaims: h.BrowserClaims, SessionSecret: secret,
		GetUserAuthState: h.GetUserAuthState,
	})(mux)

	// Hardcoded default password must fail.
	badLogin := postJSON(t, router, "", "/api/v1/user/login", map[string]string{
		"username": "admin_user",
		"password": "admin_user",
	})
	if badLogin.Code == 0 {
		t.Fatalf("expected hardcoded default admin_user password to fail, got %+v", badLogin)
	}

	// Generated initial password succeeds with requirePasswordChange=true.
	loginRes, token := postWithSession(t, router, "", "/api/v1/user/login", map[string]string{
		"username": initUser,
		"password": initPwd,
	})
	if loginRes.Code != 0 {
		t.Fatalf("login with generated password failed: %+v", loginRes)
	}
	loginMap, _ := loginRes.Data.(map[string]interface{})
	if requireChange, _ := loginMap["requirePasswordChange"].(bool); !requireChange || token == "" {
		t.Fatalf("expected requirePasswordChange=true and cookie, got %+v", loginMap)
	}

	// Backend must block admin APIs until password & username are changed.
	for _, path := range []string{"/api/v1/node/list", "/api/v1/config/list", "/api/v1/user/list"} {
		res := postJSON(t, router, token, path, map[string]any{})
		if res.Code != 403 || !strings.Contains(res.Msg, "默认用户名和密码") {
			t.Fatalf("%s was not blocked before initial password change: %+v", path, res)
		}
	}

	// Keeping admin_user username or same password must be rejected.
	keepUser := postJSON(t, router, token, "/api/v1/user/updatePassword", map[string]string{
		"newUsername":     "admin_user",
		"currentPassword": initPwd,
		"newPassword":     "NewStrongPass123",
		"confirmPassword": "NewStrongPass123",
	})
	if keepUser.Code == 0 {
		t.Fatalf("expected keeping default username admin_user to be rejected")
	}

	// Valid change clears must_change_password and invalidates the old token.
	okChange := postJSON(t, router, token, "/api/v1/user/updatePassword", map[string]string{
		"newUsername":     "ops_admin",
		"currentPassword": initPwd,
		"newPassword":     "NewStrongPass123",
		"confirmPassword": "NewStrongPass123",
	})
	if okChange.Code != 0 {
		t.Fatalf("updatePassword failed: %+v", okChange)
	}
	if _, statErr := os.Stat(credPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected initial admin credentials file to be deleted after password change, stat err=%v", statErr)
	}

	if res := postJSON(t, router, token, "/api/v1/node/list", nil); res.Code != 401 {
		t.Fatal("previous session survived initial password change")
	}
	login2, token2 := postWithSession(t, router, "", "/api/v1/user/login", map[string]string{
		"username": "ops_admin",
		"password": "NewStrongPass123",
	})
	if login2.Code != 0 {
		t.Fatalf("second login failed: %+v", login2)
	}
	login2Map, _ := login2.Data.(map[string]interface{})
	if requireChange, _ := login2Map["requirePasswordChange"].(bool); requireChange {
		t.Fatalf("expected requirePasswordChange=false after change, got %+v", login2Map)
	}
	nodesRes := postJSON(t, router, token2, "/api/v1/node/list", map[string]any{})
	if nodesRes.Code != 0 {
		t.Fatalf("expected node/list to succeed after password change, got %+v", nodesRes)
	}
}

// Audit #4: One user's broken/unsafe forward target on a shared node must not
// break another user's operations or leak the first user's target address.
func TestRealmRenderIsolatesCrossUserInvalidTargetErrors(t *testing.T) {
	a, router, _ := setupForwardReconciliation(t, nil)
	r := a.h.repo

	// Seed User 3 with a forward pointing to an unresolvable/private target on shared Node 1.
	for _, row := range []any{
		&model.User{ID: 3, User: "victim", Pwd: "unused", RoleID: 1, Status: 1},
		&model.UserTunnel{ID: 52, UserID: 3, TunnelID: 10, Status: 1},
		&model.Forward{ID: 32, UserID: 3, UserName: "victim", Name: "broken", TunnelID: 10, RemoteAddr: "127.0.0.1:9999", Strategy: "round", Status: 1},
		&model.ForwardPort{ForwardID: 32, NodeID: 1, Port: 30005},
	} {
		if err := r.DB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	// User 2 updates their own forward on the same node.
	user2Token, err := authtest.Session(a.h.repo, 2, "local-review-key")
	if err != nil {
		t.Fatal(err)
	}
	res := postJSON(t, router, user2Token, "/api/v1/forward/update", map[string]any{
		"id":         31,
		"name":       "updated-rule",
		"remoteAddr": "198.51.100.20:443",
	})
	if res.Code != 0 {
		t.Fatalf("user 2 update failed due to user 3's broken forward: %+v", res)
	}
	if strings.Contains(res.Msg, "127.0.0.1") || strings.Contains(res.Msg, "9999") {
		t.Fatalf("user 2 response leaked user 3's target address: %+v", res)
	}
	cmds := a.commandsOfType("KernelApply")
	if len(cmds) != 1 {
		t.Fatalf("expected 1 KernelApply, got %d", len(cmds))
	}
	payload := string(cmds[0].Data)
	if !strings.Contains(payload, "198.51.100.20:443") {
		t.Fatalf("expected user 2's forward in rendered config: %s", payload)
	}
	if strings.Contains(payload, "127.0.0.1:9999") {
		t.Fatalf("invalid user 3 forward must be skipped from realm config: %s", payload)
	}
}

// A disabled tunnel must exclude active rules and reject both resume paths.
func TestDisabledTunnelBlocksForwardResumeAndRender(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, nil)
	r := a.h.repo

	if err := r.DB().Model(&model.Tunnel{}).Where("id = ?", 10).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	endpoints, _, err := a.h.realmNodeEndpoints(1, realmRenderOptions{})
	if err != nil {
		t.Fatalf("realmNodeEndpoints: %v", err)
	}
	if len(endpoints) != 0 {
		t.Fatalf("active rule on disabled tunnel rendered: %+v", endpoints)
	}
	if err := r.SetManualForwardStatus(2, 31, 0, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}

	res := postJSON(t, router, token, "/api/v1/forward/resume", map[string]any{"id": 31})
	if res.Code == 0 || !strings.Contains(res.Msg, "隧道已禁用") {
		t.Fatalf("expected forward/resume rejected for disabled tunnel, got %+v", res)
	}

	batchRes := postJSON(t, router, token, "/api/v1/forward/batch-resume", map[string]any{"ids": []int64{31}})
	if batchRes.Code != 0 {
		t.Fatalf("batch-resume envelope error: %+v", batchRes)
	}
	data, _ := batchRes.Data.(map[string]interface{})
	if failCount, _ := data["failCount"].(float64); failCount != 1 {
		t.Fatalf("expected batch-resume failCount=1 for disabled tunnel, got %+v", data)
	}
	if cmds := a.commandsOfType("KernelApply"); len(cmds) != 0 {
		t.Fatalf("disabled tunnel resume must not push KernelApply, got %d", len(cmds))
	}
}

// Audit #6: Multi-entry resume failure rolls back already-applied entry node,
// and tunnelUpdate sync failure rolls back DB and already-applied nodes.
func TestMultiEntryPartialResumeAndTunnelUpdateRollback(t *testing.T) {
	// Node 1 is online via cleanupAgent; Node 2 is registered in DB as offline.
	a, router, token := setupForwardReconciliation(t, nil)
	r := a.h.repo
	if err := r.DB().Create(&model.Node{ID: 2, Name: "entry-offline", Secret: "s2", ServerIP: "198.51.100.2", Port: "30000-30010", Status: 0, TCPListenAddr: "[::]", UDPListenAddr: "[::]"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.ChainTunnel{TunnelID: 10, ChainType: "1", NodeID: 2}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.ForwardPort{ForwardID: 31, NodeID: 2, Port: 30001}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Model(&model.Forward{}).Where("id = ?", 31).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}

	// Resume on multi-entry tunnel where Node 1 is online and Node 2 is offline:
	// must fail AND roll back Node 1 so Node 1 does not stay running while DB is paused.
	res := postJSON(t, router, token, "/api/v1/forward/resume", map[string]any{"id": 31})
	if res.Code == 0 {
		t.Fatalf("expected resume to fail when second entry node is offline")
	}
	cmds := a.commandsOfType("KernelApply")
	if len(cmds) < 2 {
		t.Fatalf("expected apply + rollback KernelApply on node 1, got %d", len(cmds))
	}
	lastPayload := string(cmds[len(cmds)-1].Data)
	if strings.Contains(lastPayload, ":30001") {
		t.Fatalf("node 1 was not rolled back after node 2 failed: %s", lastPayload)
	}

	// Tunnel update failure rollback: bring a 2nd mock node online that rejects KernelApply.
	node2Secret := "rejecting-node-2"
	if err := r.DB().Model(&model.Node{}).Where("id = ?", 2).Updates(map[string]any{"secret": node2Secret, "status": 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Model(&model.Forward{}).Where("id = ?", 31).Update("status", 1).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := a.h.ensureRealmKernel(2, true); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(a.h.wsServer)
	defer ts.Close()
	conn2, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"?type=1", http.Header{"X-Node-Secret": {node2Secret}})
	if err != nil {
		t.Fatalf("dial node 2: %v", err)
	}
	defer conn2.Close()
	crypto2, _ := security.NewAESCrypto(node2Secret)
	go func() {
		for {
			_, payload, err := conn2.ReadMessage()
			if err != nil {
				return
			}
			var env struct {
				Encrypted bool   `json:"encrypted"`
				Data      string `json:"data"`
			}
			if json.Unmarshal(payload, &env) == nil && env.Encrypted {
				payload, _ = crypto2.Decrypt(env.Data)
			}
			var cmd cleanupAgentCommand
			if json.Unmarshal(payload, &cmd) != nil {
				return
			}
			_ = writeEncryptedNodeJSON(conn2, crypto2, map[string]any{
				"type":      cmd.Type + "Response",
				"requestId": cmd.RequestID,
				"success":   false,
				"message":   "simulated node 2 failure",
			})
		}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for !a.h.wsServer.IsNodeOnline(2) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	updRes := postJSON(t, router, token, "/api/v1/tunnel/update", map[string]any{
		"id":           10,
		"name":         "renamed-should-rollback",
		"type":         1,
		"flow":         1,
		"trafficRatio": 1,
		"status":       0,
		"inNodeId": []map[string]any{
			{"nodeId": 1, "strategy": "round"},
			{"nodeId": 2, "strategy": "round"},
		},
	})
	if updRes.Code == 0 {
		t.Fatalf("expected tunnel/update to fail when node 2 rejects KernelApply")
	}
	restored, err := r.GetTunnelModel(10)
	if err != nil || restored == nil {
		t.Fatalf("get tunnel: %v", err)
	}
	if restored.Name != "line" || restored.Status != 1 {
		t.Fatalf("tunnel DB row was not rolled back after sync failure: name=%q status=%d", restored.Name, restored.Status)
	}
}

// Audit #7: Distinct TCP and UDP listen addresses render separate TCP-only and
// UDP-only realm endpoints.
func TestRealmSeparateTCPAndUDPListenAddresses(t *testing.T) {
	a, _, _ := setupForwardReconciliation(t, nil)
	r := a.h.repo
	if err := r.DB().Model(&model.Node{}).Where("id = ?", 1).Updates(map[string]any{
		"tcp_listen_addr": "127.0.0.1",
		"udp_listen_addr": "10.0.0.2",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Model(&model.Forward{}).Where("id = ?", 31).Updates(map[string]any{
		"proxy_protocol_receive": 1,
		"proxy_protocol_send":    2,
	}).Error; err != nil {
		t.Fatal(err)
	}

	endpoints, _, err := a.h.realmNodeEndpoints(1, realmRenderOptions{})
	if err != nil {
		t.Fatalf("realmNodeEndpoints: %v", err)
	}
	if len(endpoints) != 2 {
		t.Fatalf("expected 2 endpoints (TCP + UDP), got %+v", endpoints)
	}
	rendered, err := kernel.RenderRealm(endpoints)
	if err != nil {
		t.Fatalf("RenderRealm: %v", err)
	}
	toml := rendered.Files[0].Content
	if !strings.Contains(toml, `listen = "127.0.0.1:30001"`) || !strings.Contains(toml, `use_udp = false, accept_proxy = true, send_proxy = true, send_proxy_version = 2`) {
		t.Fatalf("TCP endpoint missing expected listen or network flags:\n%s", toml)
	}
	if !strings.Contains(toml, `listen = "10.0.0.2:30001"`) || !strings.Contains(toml, `network = { no_tcp = true, use_udp = true }`) {
		t.Fatalf("UDP endpoint missing expected listen or network flags:\n%s", toml)
	}
}

// Audit #10: KernelApply carrying flushedCounters immediately credits final
// pre-rebuild traffic delta in the database.
func TestKernelApplyAccountsFlushedCounters(t *testing.T) {
	a, _, _ := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		if cmd.Type == "KernelApply" {
			return ws.CommandResult{
				Success: true,
				Data: map[string]interface{}{
					"type":         "realm",
					"running":      true,
					"flushedEpoch": "epoch-before-rebuild",
					"flushedCounters": []map[string]interface{}{
						{"inboundId": kernel.RealmCounterID(31), "proto": "tcp", "dir": "in", "bytes": 5096},
						{"inboundId": kernel.RealmCounterID(31), "proto": "tcp", "dir": "out", "bytes": 10192},
					},
				},
			}
		}
		return ws.CommandResult{Success: true}
	})
	// Establish the prior poll baseline in epoch-before-rebuild.
	a.h.applyRealmCounters(1, "epoch-before-rebuild", []agentKernelCounter{
		{InboundID: kernel.RealmCounterID(31), Proto: "tcp", Dir: "in", Bytes: 1000},
		{InboundID: kernel.RealmCounterID(31), Proto: "tcp", Dir: "out", Bytes: 2000},
	}, time.Now().Add(-10*time.Second))

	if _, err := a.h.syncRealmNodes([]int64{1}, realmRenderOptions{}); err != nil {
		t.Fatalf("syncRealmNodes: %v", err)
	}
	var f model.Forward
	if err := a.h.repo.DB().First(&f, 31).Error; err != nil {
		t.Fatal(err)
	}
	if f.InFlow != 4096 || f.OutFlow != 8192 {
		t.Fatalf("expected flushed counters delta credited (in=4096, out=8192), got in=%d out=%d", f.InFlow, f.OutFlow)
	}
}

func auditCounter(id int64, bytes int64) agentKernelCounter {
	return agentKernelCounter{InboundID: kernel.RealmCounterID(id), Proto: "tcp", Dir: "in", Bytes: bytes}
}

// Re-audit #1: Manual pause receiving flushed traffic delta must never deadlock
// on quotaControlMu / lockKernelApply and must credit the final delta.
func TestManualPauseWithFlushedTrafficDoesNotDeadlock(t *testing.T) {
	a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		if c.Type == "KernelApply" {
			return ws.CommandResult{Success: true, Data: map[string]any{
				"type":            "realm",
				"flushedEpoch":    "node-epoch",
				"flushedCounters": []agentKernelCounter{auditCounter(31, 1500)},
			}}
		}
		return ws.CommandResult{Success: true}
	})
	a.h.applyRealmCounters(1, "node-epoch", []agentKernelCounter{auditCounter(31, 1000)}, time.Now())

	done := make(chan int, 1)
	go func() {
		res := postJSON(t, router, tok, "/api/v1/forward/pause", map[string]any{"id": 31})
		done <- res.Code
	}()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("pause failed: code=%d", code)
		}
	case <-time.After(2500 * time.Millisecond):
		t.Fatalf("pause deadlocked after 2500ms; KernelApply count=%d", len(a.commandsOfType("KernelApply")))
	}
	if got := mustQueryInt(t, a.h.repo, "select status from forward where id=31"); got != 0 {
		t.Fatalf("expected forward 31 paused in DB, got status=%d", got)
	}
	if got := mustQueryInt(t, a.h.repo, "select in_flow from forward where id=31"); got != 500 {
		t.Fatalf("expected flushed delta 500 credited, got in_flow=%d", got)
	}
}

// Re-audit #2: Concurrent redeploy of another rule on the same node must never
// re-enable a rule that is being paused.
func TestConcurrentRedeployDoesNotReenablePausedForward(t *testing.T) {
	start := make(chan struct{})
	release := make(chan struct{})
	first := true
	a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		if c.Type == "KernelApply" && first {
			first = false
			close(start)
			select {
			case <-release:
			case <-time.After(8 * time.Second):
				return ws.CommandResult{Message: "fixture timed out"}
			}
		}
		return ws.CommandResult{Success: true}
	})
	for _, row := range []any{
		&model.Forward{ID: 32, UserID: 2, UserName: "review", Name: "other", TunnelID: 10, RemoteAddr: "192.0.2.2:80", Strategy: "round", Status: 1},
		&model.ForwardPort{ForwardID: 32, NodeID: 1, Port: 30002},
	} {
		if err := a.h.repo.DB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	pauseCh, redeployCh := make(chan int, 1), make(chan int, 1)
	go func() {
		pauseCh <- postJSON(t, router, tok, "/api/v1/forward/pause", map[string]any{"id": 31}).Code
	}()
	select {
	case <-start:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("pause did not send KernelApply")
	}

	go func() {
		redeployCh <- postJSON(t, router, tok, "/api/v1/forward/batch-redeploy", map[string]any{"ids": []int64{32}}).Code
	}()
	buf := make([]byte, 1<<20)
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		n := runtime.Stack(buf, true)
		if strings.Contains(string(buf[:n]), "forwardBatchRedeploy") && strings.Contains(string(buf[:n]), "lockKernelApply") {
			break
		}
		time.Sleep(time.Millisecond)
	}
	close(release)

	pCode, rCode := <-pauseCh, <-redeployCh
	cmds := a.commandsOfType("KernelApply")
	if pCode != 0 || rCode != 0 || len(cmds) < 2 {
		t.Fatalf("unexpected concurrent results: pause=%d redeploy=%d cmds=%d", pCode, rCode, len(cmds))
	}
	if status := mustQueryInt(t, a.h.repo, "select status from forward where id=31"); status != 0 {
		t.Fatalf("expected forward 31 paused in DB, got %d", status)
	}
	if strings.Contains(string(cmds[0].Data), ":30001") {
		t.Fatalf("initial pause payload still contained forward 31: %s", cmds[0].Data)
	}
	last := string(cmds[len(cmds)-1].Data)
	if strings.Contains(last, ":30001") || !strings.Contains(last, ":30002") {
		t.Fatalf("final payload inconsistent with paused DB rule: %s", last)
	}
}

// Re-audit #3: Pausing and resuming one forward while sibling forwards keep
// running in the same table epoch must credit post-resume traffic accurately
// without breaking out-of-order protection.
func TestPauseAndResumeRuleCreditsPostResumeTraffic(t *testing.T) {
	a, router, tok := setupForwardReconciliation(t, nil)
	r := a.h.repo
	for _, row := range []any{
		&model.Forward{ID: 32, UserID: 2, UserName: "review", Name: "stays", TunnelID: 10, RemoteAddr: "192.0.2.2:80", Strategy: "round", Status: 1},
		&model.ForwardPort{ForwardID: 32, NodeID: 1, Port: 30002},
	} {
		if err := r.DB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	sample := func(cs ...agentKernelCounter) { a.h.applyRealmCounters(1, "same-epoch", cs, time.Now()) }
	count31 := func() int { return mustQueryInt(t, r, "select in_flow from forward where id=31") }
	count32 := func() int { return mustQueryInt(t, r, "select in_flow from forward where id=32") }

	sample(auditCounter(31, 0), auditCounter(32, 0))
	sample(auditCounter(31, 1000), auditCounter(32, 100))
	if res := postJSON(t, router, tok, "/api/v1/forward/pause", map[string]any{"id": 31}); res.Code != 0 {
		t.Fatalf("pause failed: %+v", res)
	}
	sample(auditCounter(32, 200))
	if res := postJSON(t, router, tok, "/api/v1/forward/resume", map[string]any{"id": 31}); res.Code != 0 {
		t.Fatalf("resume failed: %+v", res)
	}
	before := count31()
	sample(auditCounter(31, 0), auditCounter(32, 300))
	sample(auditCounter(31, 200), auditCounter(32, 400))
	if after := count31(); after-before != 200 {
		t.Fatalf("re-added rule delta = %d, want 200 (before=%d after=%d)", after-before, before, after)
	}
	if got32 := count32(); got32 != 400 {
		t.Fatalf("unaffected sibling forward 32 in_flow = %d, want 400", got32)
	}
	// Regressing sample while active must still be ignored.
	sample(auditCounter(31, 50), auditCounter(32, 400))
	if got := count31(); got != 1200 {
		t.Fatalf("regressing sample corrupted active forward 31 in_flow = %d, want 1200", got)
	}
	// Direct traffic before a 0 poll after pause/resume must also be credited.
	if res := postJSON(t, router, tok, "/api/v1/forward/pause", map[string]any{"id": 31}); res.Code != 0 {
		t.Fatalf("second pause failed: %+v", res)
	}
	if res := postJSON(t, router, tok, "/api/v1/forward/resume", map[string]any{"id": 31}); res.Code != 0 {
		t.Fatalf("second resume failed: %+v", res)
	}
	sample(auditCounter(31, 250), auditCounter(32, 450))
	if got := count31(); got != 1450 {
		t.Fatalf("direct post-resume sample not credited: in_flow = %d, want 1450", got)
	}
}

// Re-audit #4: Multiple quota-paused forwards sharing online + offline entries
// must not overwrite each other on the online node during monthly reset resume.
func TestMonthlyResetTwoPendingForwardsDoNotOverwriteEachOther(t *testing.T) {
	a, now := setupPartialForward(t, false)
	r := a.h.repo
	for _, row := range []any{
		&model.Forward{ID: 32, UserID: 2, UserName: "review", Name: "other", TunnelID: 10, RemoteAddr: "192.0.2.2:80", Strategy: "round", Status: 1},
		&model.ForwardPort{ForwardID: 32, NodeID: 1, Port: 30002},
		&model.ForwardPort{ForwardID: 32, NodeID: 2, Port: 30002},
	} {
		if err := r.DB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []int64{31, 32} {
		if err := r.UpdateForwardStatusWithReason(id, 0, model.ForwardPauseReasonQuota, now.Add(-time.Hour).UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}

	a.h.runResetAndExpiryJob(now)
	cmds := a.commandsOfType("KernelApply")
	if len(cmds) == 0 {
		t.Fatal("missing online node KernelApply")
	}
	pending, err := r.ListPendingResumeForwards()
	if err != nil {
		t.Fatal(err)
	}
	final := string(cmds[len(cmds)-1].Data)
	if len(pending) != 2 || !strings.Contains(final, ":30001") || !strings.Contains(final, ":30002") {
		t.Fatalf("online node missing a rule after monthly reset: pending=%d cmds=%d final=%s", len(pending), len(cmds), final)
	}
}

// Re-audit #5: When a node rejects a listen address update, node/update must
// roll back the database, return an error, and allow retrying the same payload.
func TestNodeUpdateRollsBackOnKernelRejectAndAllowsRetry(t *testing.T) {
	a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		if c.Type == "KernelApply" {
			return ws.CommandResult{Success: false, Message: "fixture rejected"}
		}
		return ws.CommandResult{Success: true}
	})
	args := map[string]any{
		"id":            1,
		"name":          "relay",
		"serverIp":      "127.0.0.1",
		"port":          "30000-30010",
		"tcpListenAddr": "192.0.2.10",
		"udpListenAddr": "192.0.2.11",
	}
	res := postJSON(t, router, tok, "/api/v1/node/update", args)
	if res.Code == 0 {
		t.Fatalf("expected node/update error when agent rejects KernelApply, got %+v", res)
	}
	n, err := a.h.repo.GetNodeRecord(1)
	if err != nil {
		t.Fatal(err)
	}
	if n.TCPListenAddr != "[::]" || n.UDPListenAddr != "[::]" {
		t.Fatalf("node listen addresses were not rolled back: tcp=%q udp=%q", n.TCPListenAddr, n.UDPListenAddr)
	}

	second := postJSON(t, router, tok, "/api/v1/node/update", args)
	if second.Code == 0 {
		t.Fatalf("expected retry node/update to fail again, got %+v", second)
	}
	if applies := len(a.commandsOfType("KernelApply")); applies != 2 {
		t.Fatalf("expected retry to dispatch a second KernelApply, got %d", applies)
	}
}

// Re-audit S2: Install commands always fetch install.sh directly from GitHub
// (no mirror proxy) and verify its SHA-256 digest before execution.
func TestNodeInstallScriptDirectGitHubAndChecksumVerification(t *testing.T) {
	r, err := repo.Open(filepath.Join(t.TempDir(), "install-verify.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	h := New(r, "test-secret")
	nodeID := seedRelayTargetNode(t, r, "verify-node", "198.51.100.20")
	if err := r.UpsertConfig("ip", "https://panel.example.com", 0); err != nil {
		t.Fatal(err)
	}

	fetchCmd := func() string {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/node/install", strings.NewReader(`{"id":1,"mode":"script"}`))
		rec := httptest.NewRecorder()
		h.nodeInstall(rec, req)
		var out struct {
			Code int    `json:"code"`
			Data string `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.Code != 0 {
			t.Fatalf("nodeInstall failed (node=%d): %s", nodeID, rec.Body.String())
		}
		return out.Data
	}

	// Unpinned dev build: both script and checksum are fetched directly from GitHub.
	oldPinnedVer, oldPinnedSHA := pinnedReleaseVersion, pinnedInstallScriptSHA256
	pinnedReleaseVersion, pinnedInstallScriptSHA256 = "", ""
	defer func() {
		pinnedReleaseVersion = oldPinnedVer
		pinnedInstallScriptSHA256 = oldPinnedSHA
	}()
	devCmd := fetchCmd()
	if strings.Contains(devCmd, "PROXY_ENABLED") || strings.Contains(devCmd, "PROXY_URL") || strings.Contains(devCmd, "gcode.hostcentral.cc") {
		t.Fatalf("dev install command unexpectedly references download proxy: %s", devCmd)
	}
	if !strings.Contains(devCmd, "curl -fsSL https://github.com/"+githubRepo+"/releases/latest/download/install.sh -o ./install.sh") {
		t.Fatalf("dev install command did not fetch script directly from GitHub: %s", devCmd)
	}
	if !strings.Contains(devCmd, "curl -fsSL https://github.com/"+githubRepo+"/releases/latest/download/install.sh.sha256 -o ./install.sh.sha256") {
		t.Fatalf("dev install command did not fetch checksum directly from GitHub: %s", devCmd)
	}

	// Release build with embedded digest: inline trusted SHA-256 verification.
	const digest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	pinnedReleaseVersion = "0.0.3"
	pinnedInstallScriptSHA256 = digest
	relCmd := fetchCmd()
	if strings.Contains(relCmd, ".sha256") {
		t.Fatalf("pinned release command should verify inline digest rather than fetching .sha256: %s", relCmd)
	}
	if !strings.Contains(relCmd, "curl -fsSL https://github.com/"+githubRepo+"/releases/download/0.0.3/install.sh -o ./install.sh") ||
		!strings.Contains(relCmd, digest) {
		t.Fatalf("pinned release command missing pinned URL or trusted digest: %s", relCmd)
	}
}

func TestForwardStrategyRejectsUnsupportedValues(t *testing.T) {
	_, router, tok := setupForwardReconciliation(t, nil)
	res := postJSON(t, router, tok, "/api/v1/forward/create", map[string]any{
		"tunnelId":   10,
		"name":       "bad-strategy",
		"remoteAddr": "198.51.100.30:443",
		"strategy":   "fifo",
	})
	if res.Code == 0 || !strings.Contains(res.Msg, "round") {
		t.Fatalf("expected fifo strategy to be rejected, got %+v", res)
	}
}

func TestKernelPollDoesNotConfirmLastAttemptWhenRenderFails(t *testing.T) {
	a, _, _ := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		return ws.CommandResult{Success: true, Data: map[string]any{
			"kernels": []map[string]any{{"type": kernel.TypeRealm, "configHash": "attempted", "running": true}},
		}}
	})
	// An unsupported version prevents the panel from rendering a valid payload.
	r := a.h.repo
	if err := r.DB().Model(&model.NodeKernel{}).Where("node_id = ?", 1).Updates(map[string]any{
		"version": "unsupported", "config_hash": "attempted", "applied_hash": "confirmed", "status": kernelStatusPending,
	}).Error; err != nil {
		t.Fatal(err)
	}
	a.h.refreshNodeKernelStatus(1)
	k, err := r.GetNodeKernelByType(1, kernel.TypeRealm)
	if err != nil || k == nil || k.AppliedHash != "confirmed" || k.Status != kernelStatusPending {
		t.Fatalf("failed render confirmed a stale attempt: %+v, %v", k, err)
	}
	if len(a.commandsOfType("KernelStatus")) != 1 || len(a.commandsOfType("KernelApply")) != 0 {
		t.Fatal("expected just one status poll and no reapply")
	}
}

// Re-audit round 3 #1: A timed-out resume whose command actually applied on the
// node must be rolled back (and, even if rollback itself temporarily fails,
// status polling must detect drift against the DB render and repair it).
func TestDelayedResumeAckCompensatesAndHealsDrift(t *testing.T) {
	origTimeout := kernelCommandTimeout
	kernelCommandTimeout = 200 * time.Millisecond
	t.Cleanup(func() { kernelCommandTimeout = origTimeout })

	for _, tc := range []struct {
		name         string
		failRollback bool
	}{
		{name: "immediate_compensation"},
		{name: "failed_compensation_healed_by_status_poll", failRollback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu             sync.Mutex
				installedHash  string
				onlineEnabled  atomic.Bool
				ruleOnNode     atomic.Bool
				applyCallCount atomic.Int64
			)
			a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
				switch c.Type {
				case "KernelApply":
					n := applyCallCount.Add(1)
					if tc.failRollback && n == 2 {
						return ws.CommandResult{Success: false, Message: "temporary rollback error"}
					}
					var payload struct {
						Hash    string
						Enabled bool
						Ports   []struct {
							InboundID int64
							Port      int
						}
					}
					if err := json.Unmarshal(c.Data, &payload); err != nil {
						return ws.CommandResult{Message: "fixture payload error"}
					}
					mu.Lock()
					installedHash = payload.Hash
					mu.Unlock()
					onlineEnabled.Store(payload.Enabled)
					active := false
					for _, p := range payload.Ports {
						if p.InboundID == kernel.RealmCounterID(31) && p.Port == 30001 {
							active = true
						}
					}
					ruleOnNode.Store(active && payload.Enabled)
					if n == 1 {
						time.Sleep(kernelCommandTimeout + 120*time.Millisecond)
					}
					return ws.CommandResult{Success: true, Data: map[string]any{
						"type": "realm", "running": payload.Enabled, "configHash": payload.Hash, "version": kernel.RealmVersion,
					}}
				case "KernelStatus":
					mu.Lock()
					h := installedHash
					mu.Unlock()
					return ws.CommandResult{Success: true, Data: map[string]any{
						"kernels": []map[string]any{{
							"type": "realm", "configHash": h, "running": onlineEnabled.Load(), "version": kernel.RealmVersion,
						}},
					}}
				}
				return ws.CommandResult{Success: true}
			})
			r := a.h.repo
			if err := r.SetManualForwardStatus(2, 31, 0, time.Now().UnixMilli()); err != nil {
				t.Fatal(err)
			}
			if err := r.DB().Model(&model.NodeKernel{}).Where("node_id=1").Update("installed_version", kernel.RealmVersion).Error; err != nil {
				t.Fatal(err)
			}

			res := postJSON(t, router, tok, "/api/v1/forward/resume", map[string]any{"id": 31})
			if res.Code == 0 {
				t.Fatalf("expected timed-out resume to fail, got %+v", res)
			}
			for i := 0; i < 2; i++ {
				a.h.refreshNodeKernelStatus(1)
			}
			k, err := r.GetNodeKernelByType(1, kernel.TypeRealm)
			if err != nil || k == nil {
				t.Fatalf("kernel missing: %v", err)
			}
			_, desiredHash, err := a.h.buildKernelApplyPayload(k)
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				k, err = r.GetNodeKernelByType(1, kernel.TypeRealm)
				if err == nil && k != nil && !ruleOnNode.Load() && k.AppliedHash == desiredHash {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			f, err := r.GetForwardRecord(31)
			if err != nil || f == nil {
				t.Fatalf("forward 31 missing: %v", err)
			}
			if f.Status != 0 || ruleOnNode.Load() || k.AppliedHash != desiredHash {
				t.Fatalf("post-timeout state drifted: db_status=%d ruleOnNode=%t appliedHash=%q desiredHash=%q calls=%d",
					f.Status, ruleOnNode.Load(), k.AppliedHash, desiredHash, applyCallCount.Load())
			}
		})
	}
}

// Re-audit round 3 #1 (multi-entry): When entry node 1 ACKs immediately and
// entry node 2 times out after applying, both nodes must be compensated.
func TestPartialEntryTimeoutCompensatesBothNodes(t *testing.T) {
	origTimeout := kernelCommandTimeout
	kernelCommandTimeout = 200 * time.Millisecond
	t.Cleanup(func() { kernelCommandTimeout = origTimeout })

	var node1Active, node2Active atomic.Bool
	var node2Calls atomic.Int64
	a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		if c.Type == "KernelApply" {
			var payload struct {
				Hash    string
				Enabled bool
				Ports   []struct{ InboundID int64 }
			}
			_ = json.Unmarshal(c.Data, &payload)
			node1Active.Store(payload.Enabled && len(payload.Ports) > 0)
			return ws.CommandResult{Success: true, Data: map[string]any{"type": "realm", "running": payload.Enabled, "configHash": payload.Hash, "version": kernel.RealmVersion}}
		}
		return ws.CommandResult{Success: true}
	})
	r := a.h.repo
	const node2Secret = "timeout-entry-node-2"
	for _, row := range []any{
		&model.Node{ID: 2, Name: "entry-slow", Secret: node2Secret, ServerIP: "198.51.100.2", Port: "30000-30010", Status: 1, TCPListenAddr: "[::]", UDPListenAddr: "[::]"},
		&model.NodeKernel{NodeID: 2, KernelType: kernel.TypeRealm, Version: kernel.RealmVersion, InstalledVersion: kernel.RealmVersion, Status: kernelStatusRunning, Enabled: 1},
		&model.ChainTunnel{TunnelID: 10, ChainType: "1", NodeID: 2},
		&model.ForwardPort{ForwardID: 31, NodeID: 2, Port: 30001},
	} {
		if err := r.DB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := r.SetManualForwardStatus(2, 31, 0, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Model(&model.NodeKernel{}).Where("node_id=1").Update("installed_version", kernel.RealmVersion).Error; err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(a.h.wsServer)
	defer ts.Close()
	conn2, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"?type=1", http.Header{"X-Node-Secret": {node2Secret}})
	if err != nil {
		t.Fatalf("dial node 2: %v", err)
	}
	defer conn2.Close()
	crypto2, _ := security.NewAESCrypto(node2Secret)
	go func() {
		for {
			_, payload, err := conn2.ReadMessage()
			if err != nil {
				return
			}
			var env struct {
				Encrypted bool   `json:"encrypted"`
				Data      string `json:"data"`
			}
			if json.Unmarshal(payload, &env) == nil && env.Encrypted {
				payload, _ = crypto2.Decrypt(env.Data)
			}
			var cmd cleanupAgentCommand
			if json.Unmarshal(payload, &cmd) != nil {
				return
			}
			var body struct {
				Hash    string
				Enabled bool
				Ports   []struct{ InboundID int64 }
			}
			_ = json.Unmarshal(cmd.Data, &body)
			node2Active.Store(body.Enabled && len(body.Ports) > 0)
			if cmd.Type == "KernelApply" && node2Calls.Add(1) == 1 {
				time.Sleep(kernelCommandTimeout + 120*time.Millisecond)
			}
			_ = writeEncryptedNodeJSON(conn2, crypto2, map[string]any{
				"type":      cmd.Type + "Response",
				"requestId": cmd.RequestID,
				"success":   true,
				"data":      map[string]any{"type": "realm", "running": body.Enabled, "configHash": body.Hash, "version": kernel.RealmVersion},
			})
		}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for !a.h.wsServer.IsNodeOnline(2) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	res := postJSON(t, router, tok, "/api/v1/forward/resume", map[string]any{"id": 31})
	if res.Code == 0 {
		t.Fatalf("expected multi-entry resume to fail on node 2 timeout, got %+v", res)
	}
	if status := mustQueryInt(t, r, "select status from forward where id=31"); status != 0 {
		t.Fatalf("expected DB rolled back to status=0, got %d", status)
	}
	if node1Active.Load() || node2Active.Load() {
		t.Fatalf("expected both entry nodes rolled back to inactive, got node1=%t node2=%t", node1Active.Load(), node2Active.Load())
	}
}

// Re-audit round 3 #2: If writing the initial admin credentials file fails on
// first boot, repo.Open must roll back admin creation and abort startup so a
// subsequent restart after fixing the filesystem initializes cleanly.
func TestInitialAdminCredentialsFileFailureRollsBackAndRecoversOnRestart(t *testing.T) {
	t.Setenv("FLZX_INIT_ADMIN_USER", "")
	t.Setenv("FLZX_INIT_ADMIN_PASSWORD", "")
	dir := t.TempDir()
	blocker := filepath.Join(dir, "initial-admin-credentials.txt")
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	dbFile := filepath.Join(dir, "panel.db")
	if r, err := repo.Open(dbFile); err == nil {
		_ = r.Close()
		t.Fatal("expected repo.Open to fail when initial-admin-credentials.txt cannot be written")
	}

	// Remove the blocker and reopen: seed must recover cleanly and deliver credentials.
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	retry, err := repo.Open(dbFile)
	if err != nil {
		t.Fatalf("reopen after clearing blocker failed: %v", err)
	}
	defer retry.Close()
	user, pwd, seeded := retry.InitialAdminCredentials()
	if !seeded || user != "admin_user" || pwd == "" {
		t.Fatalf("expected fresh seed on restart, got user=%q pwd=%q seeded=%v", user, pwd, seeded)
	}
	content, err := os.ReadFile(blocker)
	if err != nil || !strings.Contains(string(content), "password="+pwd) {
		t.Fatalf("expected credentials file written after recovery: err=%v content=%q", err, string(content))
	}
}
