package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"go-backend/internal/http/response"
	"go-backend/internal/kernel"
	"go-backend/internal/security"
	"go-backend/internal/store/model"
	"go-backend/internal/ws"
)

type appliedRealmSnapshot struct {
	Hash      string
	Config    string
	TCPFilter *kernel.TCPFilter
}

func decodeAppliedRealm(t *testing.T, data json.RawMessage) appliedRealmSnapshot {
	t.Helper()
	var p struct {
		Hash      string            `json:"hash"`
		Files     []kernel.File     `json:"files"`
		TCPFilter *kernel.TCPFilter `json:"tcpFilter"`
	}
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatalf("decode KernelApply payload: %v", err)
	}
	cfg := ""
	if len(p.Files) > 0 {
		cfg = p.Files[0].Content
	}
	return appliedRealmSnapshot{Hash: p.Hash, Config: cfg, TCPFilter: p.TCPFilter}
}

func startAsyncMockNode(t *testing.T, h *Handler, nodeID int64, secret string, reply func(cleanupAgentCommand) ws.CommandResult) {
	t.Helper()
	startVersionedMockNode(t, h, nodeID, secret, "", reply)
}

func startVersionedMockNode(t *testing.T, h *Handler, nodeID int64, secret, version string, reply func(cleanupAgentCommand) ws.CommandResult) func(any) error {
	t.Helper()
	ts := httptest.NewServer(h.wsServer)
	t.Cleanup(ts.Close)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"?type=1&version="+url.QueryEscape(version), http.Header{"X-Node-Secret": {secret}})
	if err != nil {
		t.Fatalf("dial node %d: %v", nodeID, err)
	}
	crypto, err := security.NewAESCrypto(secret)
	if err != nil {
		t.Fatal(err)
	}
	var writeMu sync.Mutex
	var cmdWG sync.WaitGroup
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			_, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env struct {
				Encrypted bool   `json:"encrypted"`
				Data      string `json:"data"`
			}
			if json.Unmarshal(payload, &env) == nil && env.Encrypted {
				payload, _ = crypto.Decrypt(env.Data)
			}
			var cmd cleanupAgentCommand
			if json.Unmarshal(payload, &cmd) != nil {
				return
			}
			cmdWG.Add(1)
			go func(c cleanupAgentCommand) {
				defer cmdWG.Done()
				res := reply(c)
				respType := res.Type
				if respType == "" {
					respType = c.Type + "Response"
				}
				writeMu.Lock()
				_ = writeEncryptedNodeJSON(conn, crypto, map[string]any{
					"type":      respType,
					"requestId": c.RequestID,
					"success":   res.Success,
					"message":   res.Message,
					"data":      res.Data,
				})
				writeMu.Unlock()
			}(cmd)
		}
	}()
	t.Cleanup(func() {
		_ = conn.Close()
		<-readerDone
		cmdWG.Wait()
	})
	deadline := time.Now().Add(2 * time.Second)
	for !h.wsServer.IsNodeOnline(nodeID) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !h.wsServer.IsNodeOnline(nodeID) {
		t.Fatalf("mock node %d did not come online", nodeID)
	}
	return func(metric any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return writeEncryptedNodeJSON(conn, crypto, map[string]any{"type": "metric", "data": metric})
	}
}

func waitForNodeUpdateBlockedOnLock(t *testing.T, timeout time.Duration) {
	t.Helper()
	buf := make([]byte, 1<<20)
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		n := runtime.Stack(buf, true)
		stacks := string(buf[:n])
		for _, block := range strings.Split(stacks, "\n\n") {
			if strings.Contains(block, "(*Handler).nodeUpdate") &&
				(strings.Contains(block, "acquireNodeMutationLock") || strings.Contains(block, "lockKernelApply")) &&
				strings.Contains(block, "sync.(*Mutex).Lock") {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for concurrent nodeUpdate goroutine to block on lock")
}

// F03 Scenario A (partial update): Saving remark during another request's
// TCP-filter capability probe must preserve both TLS blocking and the remark.
func TestNodeUpdateConcurrentRemarkDuringCapabilityProbePreservesBoth(t *testing.T) {
	probeEntered := make(chan struct{})
	releaseProbe := make(chan struct{})
	var probeOnce sync.Once
	var (
		mu          sync.Mutex
		lastApplied *appliedRealmSnapshot
	)

	a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		switch c.Type {
		case "KernelStatus":
			probeOnce.Do(func() { close(probeEntered) })
			select {
			case <-releaseProbe:
			case <-time.After(5 * time.Second):
				return ws.CommandResult{Message: "probe fixture timed out"}
			}
			return ws.CommandResult{Success: true, Data: map[string]any{"tcpFilterVersion": 1}}
		case "KernelApply":
			snap := decodeAppliedRealm(t, c.Data)
			mu.Lock()
			lastApplied = &snap
			mu.Unlock()
			data := map[string]any{}
			if snap.TCPFilter != nil {
				data["tcpFilter"] = map[string]any{"listeners": len(snap.TCPFilter.Listeners)}
			}
			return ws.CommandResult{Success: true, Data: data}
		}
		return ws.CommandResult{Success: true}
	})
	defer func() {
		select {
		case <-releaseProbe:
		default:
			close(releaseProbe)
		}
	}()

	resACh := make(chan response.R, 1)
	go func() {
		resACh <- postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
			"id":       1,
			"blockTls": true,
		})
	}()

	select {
	case <-probeEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("request A did not reach KernelStatus capability probe")
	}

	// While A is blocked in capability probe, B saves only remark.
	resB := postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
		"id":     1,
		"remark": "saved-during-probe",
	})
	if resB.Code != 0 {
		t.Fatalf("request B failed during capability probe: %+v", resB)
	}

	close(releaseProbe)

	var resA response.R
	select {
	case resA = <-resACh:
	case <-time.After(3 * time.Second):
		t.Fatal("request A did not finish after releasing probe")
	}
	if resA.Code != 0 {
		t.Fatalf("request A failed: %+v", resA)
	}

	node, err := a.h.repo.GetNodeByID(1)
	if err != nil || node == nil {
		t.Fatalf("read node 1: node=%+v err=%v", node, err)
	}
	if !node.BlockTLS {
		t.Fatalf("expected block_tls=true, got false")
	}
	if !node.Remark.Valid || node.Remark.String != "saved-during-probe" {
		t.Fatalf("concurrent remark was lost: got %+v, want %q", node.Remark, "saved-during-probe")
	}

	mu.Lock()
	applied := lastApplied
	mu.Unlock()
	if applied == nil || applied.TCPFilter == nil || !applied.TCPFilter.Block.TLS {
		t.Fatalf("agent did not receive expected TLS block config: %+v", applied)
	}
}

// F03 Scenario A (full-form payload): When request A submits the full form
// (including empty remark) and B updates remark during A's capability probe,
// both cannot silently succeed while losing B's remark.
func TestNodeUpdateFullFormDuringCapabilityProbeDoesNotLoseRemark(t *testing.T) {
	probeEntered := make(chan struct{})
	releaseProbe := make(chan struct{})
	var probeOnce sync.Once

	a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		switch c.Type {
		case "KernelStatus":
			probeOnce.Do(func() { close(probeEntered) })
			select {
			case <-releaseProbe:
			case <-time.After(5 * time.Second):
				return ws.CommandResult{Message: "probe fixture timed out"}
			}
			return ws.CommandResult{Success: true, Data: map[string]any{"tcpFilterVersion": 1}}
		case "KernelApply":
			snap := decodeAppliedRealm(t, c.Data)
			data := map[string]any{}
			if snap.TCPFilter != nil {
				data["tcpFilter"] = map[string]any{"listeners": len(snap.TCPFilter.Listeners)}
			}
			return ws.CommandResult{Success: true, Data: data}
		}
		return ws.CommandResult{Success: true}
	})
	defer func() {
		select {
		case <-releaseProbe:
		default:
			close(releaseProbe)
		}
	}()

	resACh := make(chan response.R, 1)
	go func() {
		resACh <- postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
			"id":            1,
			"name":          "relay",
			"serverIp":      "127.0.0.1",
			"port":          "30000-30010,31000-31010",
			"remark":        "",
			"tcpListenAddr": "[::]",
			"udpListenAddr": "[::]",
			"blockHttp":     false,
			"blockTls":      true,
			"blockSocks":    false,
		})
	}()

	select {
	case <-probeEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("request A did not reach KernelStatus capability probe")
	}

	resB := postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
		"id":     1,
		"remark": "remark-from-B",
	})
	if resB.Code != 0 {
		t.Fatalf("request B failed: %+v", resB)
	}

	close(releaseProbe)

	var resA response.R
	select {
	case resA = <-resACh:
	case <-time.After(3 * time.Second):
		t.Fatal("request A did not finish")
	}

	node, err := a.h.repo.GetNodeByID(1)
	if err != nil || node == nil {
		t.Fatalf("read node 1: node=%+v err=%v", node, err)
	}
	if !node.Remark.Valid || node.Remark.String != "remark-from-B" {
		t.Fatalf("request B's remark was overwritten: resA=%+v node.Remark=%+v", resA, node.Remark)
	}
	if resA.Code == 0 {
		if !node.BlockTLS {
			t.Fatalf("resA returned 0 without enabling block_tls")
		}
	} else {
		if node.BlockTLS {
			t.Fatalf("resA returned conflict/error %+v but DB has block_tls=true", resA)
		}
		if len(a.commandsOfType("KernelApply")) != 0 {
			t.Fatalf("conflicting request A must not dispatch KernelApply, got %d", len(a.commandsOfType("KernelApply")))
		}
	}
}

// F03 Scenario B: When agent rejects request A and triggers rollback, a
// concurrent expiry-reminder dismissal (B) must be fully preserved.
func TestNodeUpdateRejectRollbackPreservesConcurrentExpiryReminderDismissal(t *testing.T) {
	t.Run("unrelated_tls_rollback_keeps_concurrent_dismissal", func(t *testing.T) {
		applyEntered := make(chan struct{})
		releaseApply := make(chan struct{})
		var applyOnce sync.Once

		a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
			switch c.Type {
			case "KernelStatus":
				return ws.CommandResult{Success: true, Data: map[string]any{"tcpFilterVersion": 1}}
			case "KernelApply":
				applyOnce.Do(func() { close(applyEntered) })
				select {
				case <-releaseApply:
				case <-time.After(5 * time.Second):
					return ws.CommandResult{Message: "apply fixture timed out"}
				}
				return ws.CommandResult{Success: false, Message: "agent rejected tls filter"}
			}
			return ws.CommandResult{Success: true}
		})
		defer func() {
			select {
			case <-releaseApply:
			default:
				close(releaseApply)
			}
		}()

		const initialExpiry int64 = 1900000000000
		if err := a.h.repo.DB().Model(&model.Node{}).Where("id = ?", 1).Updates(map[string]any{
			"expiry_time":               initialExpiry,
			"renewal_cycle":             "year",
			"expiry_reminder_dismissed": 0,
		}).Error; err != nil {
			t.Fatal(err)
		}

		resACh := make(chan response.R, 1)
		go func() {
			resACh <- postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
				"id":       1,
				"blockTls": true,
			})
		}()

		select {
		case <-applyEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("request A did not reach KernelApply")
		}

		// B dismisses expiry reminder while A is waiting on KernelApply.
		resB := postJSON(t, router, tok, "/api/v1/node/dismiss-expiry-reminder", map[string]any{"id": 1})
		if resB.Code != 0 {
			t.Fatalf("dismiss-expiry-reminder failed: %+v", resB)
		}

		close(releaseApply)

		var resA response.R
		select {
		case resA = <-resACh:
		case <-time.After(3 * time.Second):
			t.Fatal("request A did not complete")
		}
		if resA.Code == 0 {
			t.Fatalf("expected request A to fail on agent reject, got %+v", resA)
		}

		node, err := a.h.repo.GetNodeByID(1)
		if err != nil || node == nil {
			t.Fatalf("read node 1: %v", err)
		}
		if node.BlockTLS {
			t.Fatalf("expected block_tls rolled back to false, got true")
		}
		if node.ExpiryReminderDismissed != 1 {
			t.Fatalf("rollback clobbered concurrent reminder dismissal: got %d, want 1", node.ExpiryReminderDismissed)
		}
		if !node.ExpiryTime.Valid || node.ExpiryTime.Int64 != initialExpiry {
			t.Fatalf("expiry_time corrupted: got %+v, want %d", node.ExpiryTime, initialExpiry)
		}
		if !node.RenewalCycle.Valid || node.RenewalCycle.String != "year" {
			t.Fatalf("renewal_cycle corrupted: got %+v, want year", node.RenewalCycle)
		}
	})

	t.Run("schedule_plus_tls_rollback_keeps_concurrent_dismissal", func(t *testing.T) {
		applyEntered := make(chan struct{})
		releaseApply := make(chan struct{})
		var applyOnce sync.Once

		a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
			switch c.Type {
			case "KernelStatus":
				return ws.CommandResult{Success: true, Data: map[string]any{"tcpFilterVersion": 1}}
			case "KernelApply":
				applyOnce.Do(func() { close(applyEntered) })
				select {
				case <-releaseApply:
				case <-time.After(5 * time.Second):
					return ws.CommandResult{Message: "apply fixture timed out"}
				}
				return ws.CommandResult{Success: false, Message: "agent rejected"}
			}
			return ws.CommandResult{Success: true}
		})
		defer func() {
			select {
			case <-releaseApply:
			default:
				close(releaseApply)
			}
		}()

		const initialExpiry int64 = 1900000000000
		if err := a.h.repo.DB().Model(&model.Node{}).Where("id = ?", 1).Updates(map[string]any{
			"expiry_time":               initialExpiry,
			"renewal_cycle":             "year",
			"expiry_reminder_dismissed": 0,
		}).Error; err != nil {
			t.Fatal(err)
		}

		resACh := make(chan response.R, 1)
		go func() {
			resACh <- postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
				"id":         1,
				"expiryTime": int64(1910000000000),
				"blockTls":   true,
			})
		}()

		select {
		case <-applyEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("request A did not reach KernelApply")
		}

		resB := postJSON(t, router, tok, "/api/v1/node/dismiss-expiry-reminder", map[string]any{"id": 1})
		if resB.Code != 0 {
			t.Fatalf("dismiss-expiry-reminder failed: %+v", resB)
		}

		close(releaseApply)

		var resA response.R
		select {
		case resA = <-resACh:
		case <-time.After(3 * time.Second):
			t.Fatal("request A did not complete")
		}
		if resA.Code == 0 {
			t.Fatalf("expected request A to fail, got %+v", resA)
		}

		node, err := a.h.repo.GetNodeByID(1)
		if err != nil || node == nil {
			t.Fatalf("read node 1: %v", err)
		}
		if node.BlockTLS || !node.ExpiryTime.Valid || node.ExpiryTime.Int64 != initialExpiry {
			t.Fatalf("A's fields were not rolled back properly: blockTls=%v expiry=%+v", node.BlockTLS, node.ExpiryTime)
		}
		if node.ExpiryReminderDismissed != 1 {
			t.Fatalf("concurrent dismissal lost on schedule+tls rollback: got %d, want 1", node.ExpiryReminderDismissed)
		}
	})

	t.Run("schedule_rollback_restores_prior_dismissed_flag_when_not_modified", func(t *testing.T) {
		a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
			switch c.Type {
			case "KernelStatus":
				return ws.CommandResult{Success: true, Data: map[string]any{"tcpFilterVersion": 1}}
			case "KernelApply":
				return ws.CommandResult{Success: false, Message: "agent rejected"}
			}
			return ws.CommandResult{Success: true}
		})

		const initialExpiry int64 = 1900000000000
		if err := a.h.repo.DB().Model(&model.Node{}).Where("id = ?", 1).Updates(map[string]any{
			"expiry_time":               initialExpiry,
			"renewal_cycle":             "year",
			"expiry_reminder_dismissed": 1,
		}).Error; err != nil {
			t.Fatal(err)
		}

		res := postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
			"id":         1,
			"expiryTime": int64(1910000000000),
			"blockTls":   true,
		})
		if res.Code == 0 {
			t.Fatalf("expected failure, got %+v", res)
		}

		node, err := a.h.repo.GetNodeByID(1)
		if err != nil || node == nil {
			t.Fatalf("read node 1: %v", err)
		}
		if node.BlockTLS || !node.ExpiryTime.Valid || node.ExpiryTime.Int64 != initialExpiry || node.ExpiryReminderDismissed != 1 {
			t.Fatalf("expected prior dismissed=1 and expiry restored after rollback, got blockTls=%v expiry=%+v dismissed=%d",
				node.BlockTLS, node.ExpiryTime, node.ExpiryReminderDismissed)
		}
	})
}

// F03 Scenario C: Two concurrent requests modifying the SAME field must never
// allow an older failed or delayed request to overwrite a newer successful edit.
func TestNodeUpdateSameFieldConcurrentConflictAndRollbackProtection(t *testing.T) {
	t.Run("delayed_same_remark_during_probe_does_not_overwrite_newer_save", func(t *testing.T) {
		probeEntered := make(chan struct{})
		releaseProbe := make(chan struct{})
		var probeOnce sync.Once

		a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
			switch c.Type {
			case "KernelStatus":
				probeOnce.Do(func() { close(probeEntered) })
				select {
				case <-releaseProbe:
				case <-time.After(5 * time.Second):
					return ws.CommandResult{Message: "probe timeout"}
				}
				return ws.CommandResult{Success: true, Data: map[string]any{"tcpFilterVersion": 1}}
			case "KernelApply":
				snap := decodeAppliedRealm(t, c.Data)
				data := map[string]any{}
				if snap.TCPFilter != nil {
					data["tcpFilter"] = map[string]any{"listeners": len(snap.TCPFilter.Listeners)}
				}
				return ws.CommandResult{Success: true, Data: data}
			}
			return ws.CommandResult{Success: true}
		})
		defer func() {
			select {
			case <-releaseProbe:
			default:
				close(releaseProbe)
			}
		}()

		resACh := make(chan response.R, 1)
		go func() {
			resACh <- postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
				"id":       1,
				"remark":   "older-A",
				"blockTls": true,
			})
		}()

		select {
		case <-probeEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("request A did not reach KernelStatus")
		}

		resB := postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
			"id":     1,
			"remark": "newer-B",
		})
		if resB.Code != 0 {
			t.Fatalf("request B failed: %+v", resB)
		}

		close(releaseProbe)

		var resA response.R
		select {
		case resA = <-resACh:
		case <-time.After(3 * time.Second):
			t.Fatal("request A did not finish")
		}
		if resA.Code == 0 {
			t.Fatalf("expected delayed request A to fail with conflict instead of overwriting newer remark, got %+v", resA)
		}

		node, err := a.h.repo.GetNodeByID(1)
		if err != nil || node == nil {
			t.Fatalf("read node 1: %v", err)
		}
		if !node.Remark.Valid || node.Remark.String != "newer-B" {
			t.Fatalf("delayed request A overwrote newer remark: got %+v, want newer-B", node.Remark)
		}
		if node.BlockTLS {
			t.Fatalf("conflicting request A left block_tls=true in DB")
		}
		if len(a.commandsOfType("KernelApply")) != 0 {
			t.Fatalf("conflicting request A must not send KernelApply, got %d", len(a.commandsOfType("KernelApply")))
		}
	})

	t.Run("same_realm_field_failed_old_request_does_not_overwrite_newer_save", func(t *testing.T) {
		apply1Entered := make(chan struct{})
		releaseApply1 := make(chan struct{})
		var applyCount atomic.Int32
		var (
			mu         sync.Mutex
			appliedCfg string
		)

		a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
			if c.Type == "KernelApply" {
				snap := decodeAppliedRealm(t, c.Data)
				n := applyCount.Add(1)
				if n == 1 {
					close(apply1Entered)
					select {
					case <-releaseApply1:
					case <-time.After(5 * time.Second):
						return ws.CommandResult{Message: "apply1 timeout"}
					}
					return ws.CommandResult{Success: false, Message: "reject 192.0.2.10"}
				}
				mu.Lock()
				appliedCfg = snap.Config
				mu.Unlock()
				return ws.CommandResult{Success: true}
			}
			return ws.CommandResult{Success: true}
		})
		defer func() {
			select {
			case <-releaseApply1:
			default:
				close(releaseApply1)
			}
		}()

		resACh := make(chan response.R, 1)
		go func() {
			resACh <- postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
				"id":            1,
				"tcpListenAddr": "192.0.2.10",
			})
		}()

		select {
		case <-apply1Entered:
		case <-time.After(3 * time.Second):
			t.Fatal("request A did not reach KernelApply")
		}

		resBCh := make(chan response.R, 1)
		go func() {
			resBCh <- postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
				"id":            1,
				"tcpListenAddr": "192.0.2.20",
			})
		}()
		waitForNodeUpdateBlockedOnLock(t, 3*time.Second)

		close(releaseApply1)

		var resA, resB response.R
		select {
		case resA = <-resACh:
		case <-time.After(3 * time.Second):
			t.Fatal("request A did not finish")
		}
		select {
		case resB = <-resBCh:
		case <-time.After(3 * time.Second):
			t.Fatal("request B did not finish")
		}

		if resA.Code == 0 {
			t.Fatalf("expected request A to fail, got %+v", resA)
		}
		if resB.Code != 0 {
			t.Fatalf("expected request B to succeed, got %+v", resB)
		}

		node, err := a.h.repo.GetNodeByID(1)
		if err != nil || node == nil {
			t.Fatalf("read node 1: %v", err)
		}
		if node.TCPListenAddr != "192.0.2.20" {
			t.Fatalf("old failed request A overwrote newer tcp_listen_addr: got %q, want %q", node.TCPListenAddr, "192.0.2.20")
		}
		mu.Lock()
		finalCfg := appliedCfg
		mu.Unlock()
		if !strings.Contains(finalCfg, `listen = "192.0.2.20:30001"`) || strings.Contains(finalCfg, `192.0.2.10`) {
			t.Fatalf("agent final config inconsistent with DB: %s", finalCfg)
		}
	})

	t.Run("timeout_compensation_finishes_before_subsequent_update", func(t *testing.T) {
		origTimeout := kernelCommandTimeout
		kernelCommandTimeout = 150 * time.Millisecond
		t.Cleanup(func() { kernelCommandTimeout = origTimeout })

		apply1Entered := make(chan struct{})
		releaseApply1 := make(chan struct{})
		var applyCount atomic.Int32
		var (
			mu             sync.Mutex
			appliedConfigs []string
			lastAppliedCfg string
		)

		a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
			if c.Type == "KernelApply" {
				snap := decodeAppliedRealm(t, c.Data)
				n := applyCount.Add(1)
				if n == 1 {
					close(apply1Entered)
					// Hold longer than kernelCommandTimeout so A times out,
					// then return so subsequent compensation & B commands are processed.
					select {
					case <-releaseApply1:
					case <-time.After(300 * time.Millisecond):
					}
					return ws.CommandResult{Success: true}
				}
				mu.Lock()
				appliedConfigs = append(appliedConfigs, snap.Config)
				lastAppliedCfg = snap.Config
				mu.Unlock()
				return ws.CommandResult{Success: true}
			}
			return ws.CommandResult{Success: true}
		})
		defer close(releaseApply1)

		// Mark realm already installed so applyKernelInternal uses kernelCommandTimeout (150ms).
		if err := a.h.repo.DB().Model(&model.NodeKernel{}).Where("node_id = ?", 1).
			Update("installed_version", kernel.RealmVersion).Error; err != nil {
			t.Fatal(err)
		}

		resACh := make(chan response.R, 1)
		go func() {
			resACh <- postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
				"id":            1,
				"tcpListenAddr": "192.0.2.10",
			})
		}()

		select {
		case <-apply1Entered:
		case <-time.After(3 * time.Second):
			t.Fatal("request A did not reach KernelApply")
		}

		resBCh := make(chan response.R, 1)
		go func() {
			resBCh <- postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
				"id":            1,
				"tcpListenAddr": "192.0.2.20",
			})
		}()
		waitForNodeUpdateBlockedOnLock(t, 3*time.Second)

		var resA, resB response.R
		select {
		case resA = <-resACh:
		case <-time.After(5 * time.Second):
			t.Fatal("request A did not finish after timeout + compensation")
		}
		select {
		case resB = <-resBCh:
		case <-time.After(5 * time.Second):
			t.Fatal("request B did not finish")
		}

		if resA.Code == 0 {
			t.Fatalf("expected timed-out request A to fail, got %+v", resA)
		}
		if resB.Code != 0 {
			t.Fatalf("expected request B to succeed, got %+v", resB)
		}

		node, err := a.h.repo.GetNodeByID(1)
		if err != nil || node == nil {
			t.Fatalf("read node 1: %v", err)
		}
		if node.TCPListenAddr != "192.0.2.20" {
			t.Fatalf("DB tcp_listen_addr = %q, want 192.0.2.20", node.TCPListenAddr)
		}

		mu.Lock()
		finalCfg := lastAppliedCfg
		countAfterFirst := len(appliedConfigs)
		mu.Unlock()
		if countAfterFirst < 2 {
			t.Fatalf("expected compensation apply + request B apply (>=2), got %d", countAfterFirst)
		}
		if !strings.Contains(finalCfg, `listen = "192.0.2.20:30001"`) {
			t.Fatalf("stale compensation overwrote agent config; final config:\n%s", finalCfg)
		}
	})

	t.Run("same_protocol_block_ABA_during_probe_detected", func(t *testing.T) {
		// Use an independent async mock agent on node 2 so B's KernelStatus and
		// KernelApply can complete while A's KernelStatus is deterministically held.
		a, router, tok := setupForwardReconciliation(t, nil)
		r := a.h.repo
		const node2Secret = "aba-async-node-2"
		for _, row := range []any{
			&model.Node{ID: 2, Name: "relay-aba", Secret: node2Secret, ServerIP: "198.51.100.2", Port: "30000-30010", Status: 1, TCPListenAddr: "[::]", UDPListenAddr: "[::]"},
			&model.NodeKernel{NodeID: 2, KernelType: kernel.TypeRealm, Version: kernel.RealmVersion, InstalledVersion: kernel.RealmVersion, Status: kernelStatusRunning, Enabled: 1},
			&model.Tunnel{ID: 11, Name: "line-aba", Type: 1, TrafficRatio: 1, Flow: 1, Status: 1},
			&model.ChainTunnel{TunnelID: 11, ChainType: "1", NodeID: 2},
			&model.UserTunnel{ID: 52, UserID: 2, TunnelID: 11, Status: 1},
			&model.Forward{ID: 32, UserID: 2, UserName: "review", Name: "rule-aba", TunnelID: 11, RemoteAddr: "192.0.2.2:80", Strategy: "round", Status: 1},
			&model.ForwardPort{ForwardID: 32, NodeID: 2, Port: 30002},
		} {
			if err := r.DB().Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}

		probeAEntered := make(chan struct{})
		releaseProbeA := make(chan struct{})
		var statusCount atomic.Int32
		var (
			mu          sync.Mutex
			lastApplied *appliedRealmSnapshot
		)

		startAsyncMockNode(t, a.h, 2, node2Secret, func(cmd cleanupAgentCommand) ws.CommandResult {
			switch cmd.Type {
			case "KernelStatus":
				if statusCount.Add(1) == 1 {
					close(probeAEntered)
					select {
					case <-releaseProbeA:
					case <-time.After(5 * time.Second):
						return ws.CommandResult{Message: "probe A timeout"}
					}
				}
				return ws.CommandResult{Success: true, Data: map[string]any{"tcpFilterVersion": 1}}
			case "KernelApply":
				snap := decodeAppliedRealm(t, cmd.Data)
				mu.Lock()
				lastApplied = &snap
				mu.Unlock()
				var req struct {
					Hash    string `json:"hash"`
					Enabled bool   `json:"enabled"`
				}
				_ = json.Unmarshal(cmd.Data, &req)
				data := map[string]any{"type": "realm", "configHash": req.Hash, "running": req.Enabled}
				if snap.TCPFilter != nil {
					data["tcpFilter"] = map[string]any{"listeners": len(snap.TCPFilter.Listeners)}
				}
				return ws.CommandResult{Success: true, Data: data}
			}
			return ws.CommandResult{Success: true}
		})
		defer func() {
			select {
			case <-releaseProbeA:
			default:
				close(releaseProbeA)
			}
		}()

		resACh := make(chan response.R, 1)
		go func() {
			resACh <- postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
				"id":       2,
				"blockTls": true,
			})
		}()

		select {
		case <-probeAEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("request A did not enter KernelStatus")
		}

		// B enables TLS, then C disables TLS (ABA transition false -> true -> false).
		if resB := postJSON(t, router, tok, "/api/v1/node/update", map[string]any{"id": 2, "blockTls": true}); resB.Code != 0 {
			t.Fatalf("request B failed: %+v", resB)
		}
		if resC := postJSON(t, router, tok, "/api/v1/node/update", map[string]any{"id": 2, "blockTls": false}); resC.Code != 0 {
			t.Fatalf("request C failed: %+v", resC)
		}

		close(releaseProbeA)

		var resA response.R
		select {
		case resA = <-resACh:
		case <-time.After(3 * time.Second):
			t.Fatal("request A did not finish")
		}
		if resA.Code == 0 {
			t.Fatalf("expected stale request A to fail after ABA change on blockTls, got %+v", resA)
		}

		node, err := a.h.repo.GetNodeByID(2)
		if err != nil || node == nil {
			t.Fatalf("read node 2: %v", err)
		}
		if node.BlockTLS {
			t.Fatalf("stale request A re-enabled block_tls over C's disable")
		}
		mu.Lock()
		applied := lastApplied
		mu.Unlock()
		if applied == nil || applied.TCPFilter != nil {
			t.Fatalf("agent final config should remain direct (no filter) after C disabled TLS: %+v", applied)
		}
	})
}

// F03 Scenario D: Normal partial updates, explicit zero/empty/false values, and
// normal multi-field rollback semantics continue to work cleanly.
func TestNodeUpdateNormalPartialAndExplicitClearAndRollback(t *testing.T) {
	var reject atomic.Bool
	var (
		mu          sync.Mutex
		lastApplied *appliedRealmSnapshot
	)

	a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		switch c.Type {
		case "KernelStatus":
			return ws.CommandResult{Success: true, Data: map[string]any{"tcpFilterVersion": 1}}
		case "KernelApply":
			if reject.Load() {
				return ws.CommandResult{Success: false, Message: "rejected by agent"}
			}
			snap := decodeAppliedRealm(t, c.Data)
			mu.Lock()
			lastApplied = &snap
			mu.Unlock()
			data := map[string]any{}
			if snap.TCPFilter != nil {
				data["tcpFilter"] = map[string]any{"listeners": len(snap.TCPFilter.Listeners)}
			}
			return ws.CommandResult{Success: true, Data: data}
		}
		return ws.CommandResult{Success: true}
	})

	// Seed rich initial state.
	if res := postRawJSON(t, router, tok, "/api/v1/node/update", `{
		"id": 1,
		"remark": "initial-note",
		"expiryTime": 1900000000000,
		"renewalCycle": "year",
		"tcpListenAddr": "127.0.0.1",
		"blockTls": true
	}`); res.Code != 0 {
		t.Fatalf("seed update failed: %+v", res)
	}

	// Partial update omitting fields must keep them intact.
	if res := postRawJSON(t, router, tok, "/api/v1/node/update", `{"id":1,"name":"relay-v2"}`); res.Code != 0 {
		t.Fatalf("partial rename failed: %+v", res)
	}
	n, err := a.h.repo.GetNodeByID(1)
	if err != nil || n == nil {
		t.Fatalf("read node 1: %v", err)
	}
	if n.Name != "relay-v2" || !n.Remark.Valid || n.Remark.String != "initial-note" ||
		!n.ExpiryTime.Valid || n.ExpiryTime.Int64 != 1900000000000 ||
		!n.RenewalCycle.Valid || n.RenewalCycle.String != "year" ||
		n.TCPListenAddr != "127.0.0.1" || !n.BlockTLS {
		t.Fatalf("partial update dropped omitted fields: %+v", n)
	}

	// Failed multi-field update rolls back all fields changed by this request.
	reject.Store(true)
	if res := postRawJSON(t, router, tok, "/api/v1/node/update", `{
		"id": 1,
		"remark": "should-rollback",
		"tcpListenAddr": "192.0.2.55",
		"blockHttp": true
	}`); res.Code == 0 {
		t.Fatalf("expected rejected update to fail, got %+v", res)
	}
	n, err = a.h.repo.GetNodeByID(1)
	if err != nil || n == nil {
		t.Fatalf("read node 1 after rollback: %v", err)
	}
	if !n.Remark.Valid || n.Remark.String != "initial-note" ||
		n.TCPListenAddr != "127.0.0.1" || n.BlockHTTP || !n.BlockTLS {
		t.Fatalf("failed multi-field update did not roll back cleanly: %+v", n)
	}

	// Explicit empty string, 0, false values clear/reset fields cleanly.
	reject.Store(false)
	if res := postRawJSON(t, router, tok, "/api/v1/node/update", `{
		"id": 1,
		"remark": "",
		"expiryTime": 0,
		"renewalCycle": "",
		"tcpListenAddr": "",
		"blockTls": false
	}`); res.Code != 0 {
		t.Fatalf("explicit clear failed: %+v", res)
	}
	n, err = a.h.repo.GetNodeByID(1)
	if err != nil || n == nil {
		t.Fatalf("read node 1 after clear: %v", err)
	}
	if n.Remark.Valid || n.ExpiryTime.Valid || n.RenewalCycle.Valid || n.TCPListenAddr != "[::]" || n.BlockTLS {
		t.Fatalf("explicit zero/empty/false values were not applied: %+v", n)
	}
	mu.Lock()
	applied := lastApplied
	mu.Unlock()
	if applied == nil || applied.TCPFilter != nil || !strings.Contains(applied.Config, `listen = "[::]:30001"`) {
		t.Fatalf("agent config did not reflect cleared listen addr and disabled filter: %+v", applied)
	}
}

// F03 Scenario E: Concurrent mutations on different nodes must not globally
// block each other while one node is waiting on network I/O.
func TestNodeUpdateDifferentNodesDoNotGloballyBlockEachOther(t *testing.T) {
	node1ApplyEntered := make(chan struct{})
	releaseNode1Apply := make(chan struct{})
	var node1Once sync.Once

	a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		if c.Type == "KernelApply" {
			node1Once.Do(func() { close(node1ApplyEntered) })
			select {
			case <-releaseNode1Apply:
			case <-time.After(5 * time.Second):
				return ws.CommandResult{Message: "node 1 apply timeout"}
			}
			return ws.CommandResult{Success: true}
		}
		return ws.CommandResult{Success: true}
	})
	defer func() {
		select {
		case <-releaseNode1Apply:
		default:
			close(releaseNode1Apply)
		}
	}()

	// Bring online a second independent mock node (node 2) with its own forward.
	r := a.h.repo
	const node2Secret = "concurrent-node-2-secret"
	for _, row := range []any{
		&model.Node{ID: 2, Name: "relay-2", Secret: node2Secret, ServerIP: "198.51.100.2", Port: "30000-30010", Status: 1, TCPListenAddr: "[::]", UDPListenAddr: "[::]"},
		&model.NodeKernel{NodeID: 2, KernelType: kernel.TypeRealm, Version: kernel.RealmVersion, Status: kernelStatusRunning, Enabled: 1},
		&model.Tunnel{ID: 11, Name: "line-2", Type: 1, TrafficRatio: 1, Flow: 1, Status: 1},
		&model.ChainTunnel{TunnelID: 11, ChainType: "1", NodeID: 2},
		&model.UserTunnel{ID: 52, UserID: 2, TunnelID: 11, Status: 1},
		&model.Forward{ID: 32, UserID: 2, UserName: "review", Name: "rule-2", TunnelID: 11, RemoteAddr: "192.0.2.2:80", Strategy: "round", Status: 1},
		&model.ForwardPort{ForwardID: 32, NodeID: 2, Port: 30002},
	} {
		if err := r.DB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	var (
		node2Mu      sync.Mutex
		node2Applied string
	)
	ts2 := httptest.NewServer(a.h.wsServer)
	defer ts2.Close()
	conn2, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts2.URL, "http")+"?type=1", http.Header{"X-Node-Secret": {node2Secret}})
	if err != nil {
		t.Fatalf("dial node 2: %v", err)
	}
	crypto2, err := security.NewAESCrypto(node2Secret)
	if err != nil {
		t.Fatal(err)
	}
	node2ReaderDone := make(chan struct{})
	go func() {
		defer close(node2ReaderDone)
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
			respData := map[string]any{}
			if cmd.Type == "KernelApply" {
				var req struct {
					Hash    string        `json:"hash"`
					Enabled bool          `json:"enabled"`
					Files   []kernel.File `json:"files"`
				}
				_ = json.Unmarshal(cmd.Data, &req)
				if len(req.Files) > 0 {
					node2Mu.Lock()
					node2Applied = req.Files[0].Content
					node2Mu.Unlock()
				}
				respData = map[string]any{"type": "realm", "configHash": req.Hash, "running": req.Enabled}
			}
			_ = writeEncryptedNodeJSON(conn2, crypto2, map[string]any{
				"type":      cmd.Type + "Response",
				"requestId": cmd.RequestID,
				"success":   true,
				"data":      respData,
			})
		}
	}()
	t.Cleanup(func() {
		_ = conn2.Close()
		<-node2ReaderDone
	})
	deadline := time.Now().Add(2 * time.Second)
	for !a.h.wsServer.IsNodeOnline(2) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !a.h.wsServer.IsNodeOnline(2) {
		t.Fatal("mock node 2 did not come online")
	}

	// Start node 1 update and pause it inside KernelApply.
	res1Ch := make(chan response.R, 1)
	go func() {
		res1Ch <- postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
			"id":            1,
			"tcpListenAddr": "192.0.2.10",
		})
	}()
	select {
	case <-node1ApplyEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("node 1 did not reach KernelApply")
	}

	// While node 1 is blocked inside KernelApply, node 2 must complete
	// immediately without waiting for releaseNode1Apply.
	res2Ch := make(chan response.R, 1)
	go func() {
		res2Ch <- postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
			"id":            2,
			"remark":        "node2-independent",
			"tcpListenAddr": "192.0.2.20",
		})
	}()

	select {
	case res2 := <-res2Ch:
		if res2.Code != 0 {
			t.Fatalf("node 2 update failed while node 1 blocked: %+v", res2)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("node 2 update was blocked by node 1's in-flight update")
	}

	// Also verify dismiss-expiry-reminder on node 2 completes immediately.
	if resDismiss := postJSON(t, router, tok, "/api/v1/node/dismiss-expiry-reminder", map[string]any{"id": 2}); resDismiss.Code != 0 {
		t.Fatalf("node 2 dismiss failed: %+v", resDismiss)
	}

	// Now release node 1 and verify both nodes converged independently.
	close(releaseNode1Apply)

	select {
	case res1 := <-res1Ch:
		if res1.Code != 0 {
			t.Fatalf("node 1 update failed: %+v", res1)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("node 1 update did not finish after release")
	}

	n1, err := r.GetNodeByID(1)
	if err != nil || n1 == nil || n1.TCPListenAddr != "192.0.2.10" {
		t.Fatalf("unexpected node 1 final state: %+v err=%v", n1, err)
	}
	n2, err := r.GetNodeByID(2)
	if err != nil || n2 == nil || n2.TCPListenAddr != "192.0.2.20" || !n2.Remark.Valid || n2.Remark.String != "node2-independent" || n2.ExpiryReminderDismissed != 1 {
		t.Fatalf("unexpected node 2 final state: %+v err=%v", n2, err)
	}
	node2Mu.Lock()
	cfg2 := node2Applied
	node2Mu.Unlock()
	if !strings.Contains(cfg2, `listen = "192.0.2.20:30002"`) {
		t.Fatalf("node 2 agent config missing expected listen address: %s", cfg2)
	}

	// Verify per-node lock entries are cleaned up after all updates complete.
	a.h.nodeLocksMu.Lock()
	leaked := len(a.h.nodeLocks)
	a.h.nodeLocksMu.Unlock()
	if leaked != 0 {
		t.Fatalf("expected 0 active node mutation lock entries after completion, got %d", leaked)
	}
}

// Verify per-node lock reference counting releases entries even when a request
// returns early during an unlocked capability probe failure.
func TestNodeMutationLockReleasesOnProbeError(t *testing.T) {
	a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		if c.Type == "KernelStatus" {
			return ws.CommandResult{Success: true, Data: map[string]any{"tcpFilterVersion": 0}}
		}
		return ws.CommandResult{Success: true}
	})
	res := postJSON(t, router, tok, "/api/v1/node/update", map[string]any{
		"id":       1,
		"blockTls": true,
	})
	if res.Code == 0 {
		t.Fatalf("expected unsupported tcpFilter probe error, got %+v", res)
	}
	a.h.nodeLocksMu.Lock()
	leaked := len(a.h.nodeLocks)
	a.h.nodeLocksMu.Unlock()
	if leaked != 0 {
		t.Fatalf("expected 0 leaked node lock entries after probe failure, got %d", leaked)
	}
}
