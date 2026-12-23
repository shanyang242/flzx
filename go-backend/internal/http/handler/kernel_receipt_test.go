package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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

func receiptPair(epoch string, in, out int64) []agentKernelCounter {
	up, down := auditCounter(31, in), auditCounter(31, out)
	up.Epoch, down.Epoch, down.Dir = epoch, epoch, "out"
	return []agentKernelCounter{up, down}
}

func checkReceiptLedger(t *testing.T, h *Handler, in, out int64) {
	t.Helper()
	db := h.repo.DB()
	var f model.Forward
	var u model.User
	var g model.UserTunnel
	mustWriteFixture(t, db.First(&f, 31).Error)
	mustWriteFixture(t, db.First(&u, 2).Error)
	mustWriteFixture(t, db.First(&g, 51).Error)
	for name, pair := range map[string][2]int64{
		"raw": {f.RawInFlow, f.RawOutFlow}, "forward": {f.InFlow, f.OutFlow},
		"user": {u.InFlow, u.OutFlow}, "grant": {g.InFlow, g.OutFlow},
	} {
		if pair != [2]int64{in, out} {
			t.Errorf("%s: got %v want [%d %d]", name, pair, in, out)
		}
	}
}

func TestKernelReceiptLedgerFailureAndDuplicateAfterRemoval(t *testing.T) {
	const id = "11111111111111111111111111111111"
	a, _, _ := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		if cmd.Type == "KernelApply" {
			return ws.CommandResult{Success: true, Data: map[string]any{
				"receiptId": id, "flushedEpoch": "old", "snapshotStatus": "complete", "snapshotCount": 2,
				"flushedCounters": receiptPair("old-rule", 8192, 4096),
			}}
		}
		return ws.CommandResult{Success: true}
	})
	r := a.h.repo
	db := r.DB()
	a.h.applyRealmCounters(1, "old", receiptPair("old-rule", 1024, 512), time.Now())
	mustWriteFixture(t, db.Exec("UPDATE forward SET status=0 WHERE id=31").Error)
	mustWriteFixture(t, db.Exec("CREATE TRIGGER fail_receipt BEFORE UPDATE OF in_flow ON forward BEGIN SELECT RAISE(FAIL,'blocked'); END").Error)
	_, err := a.h.syncRealmNodes([]int64{1}, realmRenderOptions{})
	mustWriteFixture(t, err)
	if len(a.commandsOfType("KernelReceiptAck")) != 0 || mustQueryInt(t, r, "SELECT count(*) FROM pending_kernel_settlement") != 1 {
		t.Fatal("failed ledger was acknowledged or not staged")
	}
	checkReceiptLedger(t, a.h, 0, 0)
	mustWriteFixture(t, db.Exec("DROP TRIGGER fail_receipt").Error)
	fresh := &Handler{repo: r}
	mustWriteFixture(t, fresh.retryKernelSettlements(1))
	checkReceiptLedger(t, fresh, 7168, 3584)
	// The first receipt marked the baseline removed. Merely comparing bytes
	// would now charge all 8192/4096 again instead of ignoring the replay.
	for range 2 {
		_, err := a.h.syncRealmNodes([]int64{1}, realmRenderOptions{})
		mustWriteFixture(t, err)
	}
	acks := a.commandsOfType("KernelReceiptAck")
	if len(acks) != 2 || !strings.Contains(string(acks[0].Data), id) || mustQueryInt(t, r, "SELECT count(*) FROM pending_kernel_settlement") != 0 {
		t.Fatalf("unexpected ACKs or pending queue: %+v", acks)
	}
	checkReceiptLedger(t, fresh, 7168, 3584)
}

func TestKernelReceiptLostAckPreservesFirstInterval(t *testing.T) {
	const id = "22222222222222222222222222222222"
	var acks atomic.Int32
	a, _, _ := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		switch cmd.Type {
		case "KernelApply":
			var req struct{ CounterScope string }
			if err := json.Unmarshal(cmd.Data, &req); err != nil || req.CounterScope == "" {
				t.Error("missing receipt negotiation")
			}
			return ws.CommandResult{Success: true, Data: map[string]any{
				"receiptId": id, "snapshotStatus": "empty", "newCounters": receiptPair("new-rule", 0, 0),
			}}
		case "KernelReceiptAck":
			if acks.Add(1) == 1 {
				return ws.CommandResult{Message: "lost ACK"}
			}
		}
		return ws.CommandResult{Success: true}
	})
	for range 2 {
		_, err := a.h.syncRealmNodes([]int64{1}, realmRenderOptions{})
		mustWriteFixture(t, err)
	}
	if acks.Load() != 2 {
		t.Fatalf("expected a repeat acknowledgement, got %d", acks.Load())
	}
	for range 2 {
		a.h.applyRealmCounters(1, "new", receiptPair("new-rule", 8192, 4096), time.Now())
	}
	checkReceiptLedger(t, a.h, 8192, 4096)
	// Even after another generation starts, a delayed zero must not replace
	// its baseline. Only the extra 8/4 bytes belong to the last sample.
	a.h.applyRealmCounters(1, "next", receiptPair("next-rule", 100, 50), time.Now())
	mustWriteFixture(t, a.h.commitKernelApplyCounters(1, kernelSettlement{
		ReceiptID: id, Active: []int64{31}, NewCounters: receiptPair("new-rule", 0, 0),
	}, time.Now().UnixMilli()))
	a.h.applyRealmCounters(1, "next", receiptPair("next-rule", 108, 54), time.Now())
	checkReceiptLedger(t, a.h, 8300, 4150)
}

func TestKernelPriorReceiptCannotConfirmNewerMigration(t *testing.T) {
	var calls atomic.Int32
	a, _, _ := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		if cmd.Type == "KernelApply" {
			switch calls.Add(1) {
			case 1:
				return ws.CommandResult{Success: true, Data: map[string]any{
					"receiptId": strings.Repeat("3", 32), "priorReceipt": true, "flushedEpoch": "old",
					"flushedCounters": receiptPair("old", 8192, 4096),
				}}
			case 2:
				return ws.CommandResult{Success: true, Data: map[string]any{"nftSyncPending": true}}
			}
		}
		return ws.CommandResult{Success: true}
	})
	r := a.h.repo
	a.h.applyRealmCounters(1, "old", receiptPair("old", 1024, 512), time.Now())
	bound := model.PendingForwardCleanup{NodeID: 1, ForwardID: 31, PreviousUserID: 2,
		PreviousUserTunnelID: 51, PreviousTunnelID: 10, PreviousTunnelFlow: 1, PreviousTrafficRatio: 1}
	mustWriteFixture(t, r.DB().Create(&bound).Error)
	k, err := r.GetNodeKernelByType(1, "realm")
	mustWriteFixture(t, err)
	if err := a.h.applyKernel(k.ID, false); !errors.Is(err, errSnapshotPending) {
		t.Fatalf("expected an outstanding snapshot: %v", err)
	}
	pending, err := r.PendingMigrationBound(1)
	mustWriteFixture(t, err)
	if pending != bound.ID || calls.Load() != 2 || len(a.commandsOfType("KernelReceiptAck")) != 1 {
		t.Fatalf("premature cutover: pending=%d, calls=%d", pending, calls.Load())
	}
	checkReceiptLedger(t, a.h, 7168, 3584)
	mustWriteFixture(t, a.h.applyKernel(k.ID, false))
	if pending, err = r.PendingMigrationBound(1); err != nil || pending != 0 {
		t.Fatalf("empty snapshot did not settle: %d, %v", pending, err)
	}
}

func attachMockNodeOnRepo(t *testing.T, r *repo.Repository, nodeID int64, secret string, reply func(cleanupAgentCommand) ws.CommandResult) (*cleanupAgent, http.Handler, string) {
	t.Helper()
	server := ws.NewServer(r, "test-jwt-secret")
	online := make(chan struct{})
	var onlineOnce sync.Once
	server.SetNodeOnlineHook(func(id int64) {
		if id == nodeID {
			onlineOnce.Do(func() { close(online) })
		}
	})
	serverDone := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer close(serverDone)
		server.ServeHTTP(w, req)
	}))
	t.Cleanup(ts.Close)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"?type=1", http.Header{"X-Node-Secret": {secret}})
	if err != nil {
		t.Fatal(err)
	}
	crypto, err := security.NewAESCrypto(secret)
	if err != nil {
		t.Fatal(err)
	}
	a := &cleanupAgent{h: &Handler{repo: r, wsServer: server}}
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			_, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var envelope struct {
				Encrypted bool   `json:"encrypted"`
				Data      string `json:"data"`
			}
			if err := json.Unmarshal(payload, &envelope); err != nil {
				t.Errorf("decode command envelope: %v", err)
				return
			}
			if envelope.Encrypted {
				payload, err = crypto.Decrypt(envelope.Data)
				if err != nil {
					t.Errorf("decrypt command: %v", err)
					return
				}
			}
			var command cleanupAgentCommand
			if err := json.Unmarshal(payload, &command); err != nil {
				t.Errorf("decode command: %v", err)
				return
			}
			a.mu.Lock()
			a.commands = append(a.commands, command)
			a.mu.Unlock()
			result := ws.CommandResult{Success: true}
			if reply != nil {
				result = reply(command)
			}
			if result.Type == "" {
				result.Type = command.Type + "Response"
				if command.Type == "KernelApply" && result.Success {
					var req struct {
						Hash                      string
						Enabled, SnapshotCounters bool
					}
					if err := json.Unmarshal(command.Data, &req); err != nil {
						t.Error(err)
						return
					}
					state := map[string]any{"type": "realm", "configHash": req.Hash, "running": req.Enabled}
					for key, value := range result.Data {
						state[key] = value
					}
					if req.SnapshotCounters {
						var snapshot agentKernelState
						raw, _ := json.Marshal(state)
						_ = json.Unmarshal(raw, &snapshot)
						switch {
						case snapshot.NftSyncPending:
							state["snapshotStatus"] = "pending"
						case len(snapshot.FlushedCounters) > 0:
							state["snapshotStatus"] = "complete"
							state["snapshotCount"] = len(snapshot.FlushedCounters)
						default:
							state["snapshotStatus"] = "empty"
						}
					}
					result.Data = state
				}
			}
			if err := writeEncryptedNodeJSON(conn, crypto, map[string]interface{}{"type": result.Type, "requestId": command.RequestID, "success": result.Success, "message": result.Message, "data": result.Data}); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = conn.Close()
		<-readerDone
		<-serverDone
	})
	select {
	case <-online:
	case <-time.After(3 * time.Second):
		t.Fatal("mock node did not come online")
	}
	if _, err := server.SendCommand(nodeID, "CleanupTestProbe", nil, time.Second); err != nil {
		t.Fatalf("mock agent probe failed: %v", err)
	}
	mux := http.NewServeMux()
	a.h.Register(mux)
	const key = "local-review-key"
	token, err := authtest.Session(r, 1, key)
	if err != nil {
		t.Fatal(err)
	}
	router := middleware.BrowserSession(middleware.AuthOptions{BrowserClaims: a.h.BrowserClaims, SessionSecret: key, GetUserAuthState: a.h.GetUserAuthState})(mux)
	return a, router, token
}

func seedRestartableDeleteDB(t *testing.T, dbPath string, ratio float64, flow int64) *repo.Repository {
	t.Helper()
	r, err := repo.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&model.Node{ID: 1, Name: "relay", Secret: "restart-node-secret", ServerIP: "127.0.0.1", Port: "30000-30010", Status: 1},
		&model.Node{ID: 2, Name: "other", Secret: "other-node-secret", ServerIP: "127.0.0.2", Port: "30000-30010", Status: 1},
		&model.NodeKernel{NodeID: 1, KernelType: kernel.TypeRealm, Version: kernel.RealmVersion, Status: kernelStatusRunning, Enabled: 1},
		&model.Tunnel{ID: 10, Name: "line", Type: 1, TrafficRatio: ratio, Flow: flow, Status: 1},
		&model.ChainTunnel{TunnelID: 10, ChainType: "1", NodeID: 1},
		&model.User{ID: 2, User: "review", Pwd: "unused", RoleID: 1, Status: 1},
		&model.UserTunnel{ID: 51, UserID: 2, TunnelID: 10, Status: 1},
		&model.Forward{ID: 31, UserID: 2, UserName: "review", Name: "rule", TunnelID: 10, RemoteAddr: "192.0.2.1:80", Strategy: "round", Status: 1},
		&model.ForwardPort{ForwardID: 31, NodeID: 1, Port: 30001},
	} {
		mustWriteFixture(t, r.DB().Create(row).Error)
	}
	mustWriteFixture(t, r.SetUserMustChangePassword(1, false))
	return r
}

func TestDeleteForwardNormalAndFaultRecoveryAccountExactlyOnce(t *testing.T) {
	t.Run("normal delete accounts 8192 in and 4096 out once with clean tables", func(t *testing.T) {
		const (
			createID = "12121212121212121212121212121212"
			deleteID = "34343434343434343434343434343434"
		)
		var deleted atomic.Bool
		a, router, tok := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
			if cmd.Type == "KernelApply" {
				if strings.Contains(string(cmd.Data), ":30001") {
					return ws.CommandResult{Success: true, Data: map[string]any{
						"receiptId":      createID,
						"snapshotStatus": "empty",
						"newCounters":    receiptPair("ep-normal", 0, 0),
					}}
				}
				deleted.Store(true)
				return ws.CommandResult{Success: true, Data: map[string]any{
					"receiptId":       deleteID,
					"flushedEpoch":    "table-normal",
					"snapshotStatus":  "complete",
					"snapshotCount":   2,
					"flushedCounters": receiptPair("ep-normal", 8192, 4096),
				}}
			}
			return ws.CommandResult{Success: true}
		})
		if _, err := a.h.syncRealmNodes([]int64{1}, realmRenderOptions{}); err != nil {
			t.Fatalf("initial deploy: %v", err)
		}
		res := postJSON(t, router, tok, "/api/v1/forward/delete", map[string]any{"id": 31})
		if res.Code != 0 || !deleted.Load() {
			t.Fatalf("normal delete failed: %+v", res)
		}
		// Replay the same final receipt to verify deduplication.
		mustWriteFixture(t, a.h.commitKernelApplyCounters(1, kernelSettlement{
			ReceiptID: deleteID, Epoch: "table-normal", Flushed: receiptPair("ep-normal", 8192, 4096),
		}, time.Now().UnixMilli()))

		r := a.h.repo
		db := r.DB()
		var u model.User
		var g model.UserTunnel
		mustWriteFixture(t, db.First(&u, 2).Error)
		mustWriteFixture(t, db.First(&g, 51).Error)
		if u.InFlow != 8192 || u.OutFlow != 4096 || u.InFlow+u.OutFlow != 12288 {
			t.Fatalf("user ledger = (%d, %d) total=%d, want (8192, 4096) total=12288", u.InFlow, u.OutFlow, u.InFlow+u.OutFlow)
		}
		if g.InFlow != 8192 || g.OutFlow != 4096 || g.InFlow+g.OutFlow != 12288 {
			t.Fatalf("grant ledger = (%d, %d) total=%d, want (8192, 4096) total=12288", g.InFlow, g.OutFlow, g.InFlow+g.OutFlow)
		}
		for _, table := range []string{"forward", "forward_port", "nft_counter_state", "pending_forward_cleanup", "pending_kernel_settlement"} {
			if count := mustQueryInt(t, r, "SELECT count(*) FROM "+table); count != 0 {
				t.Errorf("%s rows=%d, want 0", table, count)
			}
		}
	})

	t.Run("normal delete with lost ack and restart deduplicates and cleans up", func(t *testing.T) {
		const (
			createID = "78787878787878787878787878787878"
			deleteID = "90909090909090909090909090909090"
		)
		dbPath := filepath.Join(t.TempDir(), "p1-normal-lost-ack.db")
		r1 := seedRestartableDeleteDB(t, dbPath, 1, 1)
		t.Cleanup(func() { _ = r1.Close() })

		var deleteAcked atomic.Bool
		var failFirstDeleteAck atomic.Bool
		failFirstDeleteAck.Store(true)
		reply := func(cmd cleanupAgentCommand) ws.CommandResult {
			switch cmd.Type {
			case "KernelApply":
				if strings.Contains(string(cmd.Data), ":30001") {
					return ws.CommandResult{Success: true, Data: map[string]any{
						"receiptId":      createID,
						"snapshotStatus": "empty",
						"newCounters":    receiptPair("ep-ack", 0, 0),
					}}
				}
				if !deleteAcked.Load() {
					var req struct {
						CounterScope string `json:"counterScope"`
					}
					_ = json.Unmarshal(cmd.Data, &req)
					prior := !strings.HasSuffix(req.CounterScope, ":0")
					return ws.CommandResult{Success: true, Data: map[string]any{
						"receiptId":       deleteID,
						"priorReceipt":    prior,
						"flushedEpoch":    "table-ack",
						"snapshotStatus":  "complete",
						"snapshotCount":   2,
						"flushedCounters": receiptPair("ep-ack", 8192, 4096),
					}}
				}
				return ws.CommandResult{Success: true, Data: map[string]any{"snapshotStatus": "empty"}}
			case "KernelReceiptAck":
				var req struct {
					ReceiptID string `json:"receiptId"`
				}
				_ = json.Unmarshal(cmd.Data, &req)
				if req.ReceiptID == deleteID {
					if failFirstDeleteAck.Swap(false) {
						return ws.CommandResult{Message: "lost delete ack"}
					}
					deleteAcked.Store(true)
				}
			}
			return ws.CommandResult{Success: true}
		}

		a1, router1, tok1 := attachMockNodeOnRepo(t, r1, 1, "restart-node-secret", reply)
		if _, err := a1.h.syncRealmNodes([]int64{1}, realmRenderOptions{}); err != nil {
			t.Fatalf("initial deploy: %v", err)
		}
		res := postJSON(t, router1, tok1, "/api/v1/forward/delete", map[string]any{"id": 31})
		if res.Code != 0 {
			t.Fatalf("delete with lost ack failed: %+v", res)
		}
		// Because delete ACK was lost, cleanup row must stay queued until agent confirms.
		if got := mustQueryInt(t, r1, "SELECT count(*) FROM pending_forward_cleanup"); got != 1 {
			t.Fatalf("expected 1 pending cleanup after lost delete ACK, got %d", got)
		}
		mustWriteFixture(t, r1.Close())

		r2, err := repo.Open(dbPath)
		if err != nil {
			t.Fatalf("reopen db: %v", err)
		}
		defer func() { _ = r2.Close() }()
		a2, _, _ := attachMockNodeOnRepo(t, r2, 1, "restart-node-secret", reply)
		mustWriteFixture(t, a2.h.flushForwardCleanups(1))

		var u model.User
		var g model.UserTunnel
		mustWriteFixture(t, r2.DB().First(&u, 2).Error)
		mustWriteFixture(t, r2.DB().First(&g, 51).Error)
		if u.InFlow != 8192 || u.OutFlow != 4096 || u.InFlow+u.OutFlow != 12288 {
			t.Fatalf("user ledger = (%d, %d) total=%d, want (8192, 4096) total=12288", u.InFlow, u.OutFlow, u.InFlow+u.OutFlow)
		}
		if g.InFlow != 8192 || g.OutFlow != 4096 || g.InFlow+g.OutFlow != 12288 {
			t.Fatalf("grant ledger = (%d, %d) total=%d, want (8192, 4096) total=12288", g.InFlow, g.OutFlow, g.InFlow+g.OutFlow)
		}
		for _, table := range []string{"forward", "forward_port", "nft_counter_state", "pending_forward_cleanup", "pending_kernel_settlement"} {
			if count := mustQueryInt(t, r2, "SELECT count(*) FROM "+table); count != 0 {
				t.Errorf("%s rows=%d, want 0", table, count)
			}
		}
	})

	for _, deletePath := range []string{"/api/v1/forward/delete", "/api/v1/forward/force-delete"} {
		t.Run("fault recovery with restart lost ack duplicate replay and isolation via "+deletePath, func(t *testing.T) {
			const (
				createID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
				deleteID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
			)
			dbPath := filepath.Join(t.TempDir(), "p1-fault.db")
			r1 := seedRestartableDeleteDB(t, dbPath, 1, 1)
			t.Cleanup(func() { _ = r1.Close() })

			var recovered atomic.Bool
			var createAcked atomic.Bool
			var deleteAcked atomic.Bool
			var failNextDeleteAck atomic.Bool
			var deleteAckCalls atomic.Int32
			reply := func(cmd cleanupAgentCommand) ws.CommandResult {
				switch cmd.Type {
				case "KernelApply":
					if !recovered.Load() {
						return ws.CommandResult{Success: true, Data: map[string]any{
							"nftSyncPending": true,
							"nftError":       "保存计费周期失败: unwritable",
						}}
					}
					if !createAcked.Load() {
						return ws.CommandResult{Success: true, Data: map[string]any{
							"receiptId":      createID,
							"priorReceipt":   true,
							"snapshotStatus": "empty",
							"newCounters":    receiptPair("rule-1", 0, 0),
						}}
					}
					if !deleteAcked.Load() {
						var req struct {
							CounterScope string `json:"counterScope"`
						}
						_ = json.Unmarshal(cmd.Data, &req)
						// Once previous_user_id is cleared, a retry scope has throughID=0,
						// so the still-pending receipt arrives as PriorReceipt=true.
						prior := strings.HasSuffix(req.CounterScope, ":0")
						return ws.CommandResult{Success: true, Data: map[string]any{
							"receiptId":       deleteID,
							"priorReceipt":    prior,
							"flushedEpoch":    "table-1",
							"snapshotStatus":  "complete",
							"snapshotCount":   2,
							"flushedCounters": receiptPair("rule-1", 8192, 4096),
						}}
					}
					return ws.CommandResult{Success: true, Data: map[string]any{"snapshotStatus": "empty"}}
				case "KernelReceiptAck":
					var req struct {
						ReceiptID string `json:"receiptId"`
					}
					_ = json.Unmarshal(cmd.Data, &req)
					switch req.ReceiptID {
					case createID:
						createAcked.Store(true)
					case deleteID:
						deleteAckCalls.Add(1)
						if failNextDeleteAck.Swap(false) {
							return ws.CommandResult{Message: "simulated lost ACK"}
						}
						deleteAcked.Store(true)
					}
				}
				return ws.CommandResult{Success: true}
			}

			a1, router1, tok1 := attachMockNodeOnRepo(t, r1, 1, "restart-node-secret", reply)
			// 1. Initial table creation succeeded in kernel, then nft.json write failed.
			if _, err := a1.h.syncRealmNodes([]int64{1}, realmRenderOptions{}); err != nil {
				t.Fatalf("initial sync: %v", err)
			}
			if got := mustQueryInt(t, r1, "SELECT count(*) FROM nft_counter_state"); got != 0 {
				t.Fatalf("expected 0 counter states before recovery, got %d", got)
			}
			if got := mustQueryInt(t, r1, "SELECT count(*) FROM pending_kernel_settlement"); got != 0 {
				t.Fatalf("expected 0 pending settlements before recovery, got %d", got)
			}

			// 2. User deletes forward while fault persists.
			res := postJSON(t, router1, tok1, deletePath, map[string]any{"id": 31})
			if res.Code != 0 {
				t.Fatalf("%s failed during nft fault: %+v", deletePath, res)
			}
			if got := mustQueryInt(t, r1, "SELECT count(*) FROM forward"); got != 0 {
				t.Fatalf("forward still exists: %d", got)
			}
			if got := mustQueryInt(t, r1, "SELECT count(*) FROM pending_forward_cleanup WHERE node_id = 1 AND forward_id = 31 AND previous_user_id = 2 AND previous_user_tunnel_id = 51"); got != 1 {
				t.Fatalf("expected 1 preserved ownership row in pending_forward_cleanup, got %d", got)
			}
			// Mutate tunnel tariff after delete to ensure settlement uses original parameters.
			mustWriteFixture(t, r1.DB().Exec("UPDATE tunnel SET traffic_ratio = 5, flow = 2 WHERE id = 10").Error)
			// Simulate panel restart before recovery.
			mustWriteFixture(t, r1.Close())

			r2, err := repo.Open(dbPath)
			if err != nil {
				t.Fatalf("reopen db after restart #1: %v", err)
			}
			t.Cleanup(func() { _ = r2.Close() })
			a2, _, _ := attachMockNodeOnRepo(t, r2, 1, "restart-node-secret", reply)

			// 3. Node ownership isolation: another node cannot bill node 1's deleted forward.
			a2.h.applyRealmCounters(2, "forged-table", receiptPair("forged-rule", 8192, 4096), time.Now())
			var uCheck model.User
			mustWriteFixture(t, r2.DB().First(&uCheck, 2).Error)
			if uCheck.InFlow != 0 || uCheck.OutFlow != 0 {
				t.Fatalf("node 2 forged billing for node 1 deleted forward: %+v", uCheck)
			}

			// 4. Recovery with lost ACK on deleteID: ledger commits once, pending cleanup stays until ACK succeeds.
			recovered.Store(true)
			failNextDeleteAck.Store(true)
			if err := a2.h.flushForwardCleanups(1); err == nil {
				t.Fatal("expected flushForwardCleanups error on lost delete ACK")
			}
			if got := mustQueryInt(t, r2, "SELECT count(*) FROM pending_forward_cleanup"); got != 1 {
				t.Fatalf("pending_forward_cleanup cleared before ACK completed: %d", got)
			}
			mustWriteFixture(t, r2.Close())

			// 5. Second panel restart + duplicate receipt replay + final ACK completion.
			r3, err := repo.Open(dbPath)
			if err != nil {
				t.Fatalf("reopen db after restart #2: %v", err)
			}
			defer func() { _ = r3.Close() }()
			a3, _, _ := attachMockNodeOnRepo(t, r3, 1, "restart-node-secret", reply)
			for i := 0; i < 2; i++ {
				mustWriteFixture(t, a3.h.flushForwardCleanups(1))
			}
			// Explicit duplicate receipt replay must not double-bill.
			mustWriteFixture(t, a3.h.commitKernelApplyCounters(1, kernelSettlement{
				ReceiptID: deleteID, Epoch: "table-1", Flushed: receiptPair("rule-1", 8192, 4096),
			}, time.Now().UnixMilli()))

			var u model.User
			var g model.UserTunnel
			mustWriteFixture(t, r3.DB().First(&u, 2).Error)
			mustWriteFixture(t, r3.DB().First(&g, 51).Error)
			if u.InFlow != 8192 || u.OutFlow != 4096 || u.InFlow+u.OutFlow != 12288 {
				t.Fatalf("user ledger = (%d, %d) total=%d, want (8192, 4096) total=12288", u.InFlow, u.OutFlow, u.InFlow+u.OutFlow)
			}
			if g.InFlow != 8192 || g.OutFlow != 4096 || g.InFlow+g.OutFlow != 12288 {
				t.Fatalf("grant ledger = (%d, %d) total=%d, want (8192, 4096) total=12288", g.InFlow, g.OutFlow, g.InFlow+g.OutFlow)
			}
			if deleteAckCalls.Load() != 2 {
				t.Fatalf("expected 2 delete ACK attempts (1 lost + 1 ok), got %d", deleteAckCalls.Load())
			}
			for _, table := range []string{"forward", "forward_port", "nft_counter_state", "pending_forward_cleanup", "pending_kernel_settlement"} {
				if count := mustQueryInt(t, r3, "SELECT count(*) FROM "+table); count != 0 {
					t.Errorf("%s rows=%d, want 0", table, count)
				}
			}
		})
	}
}

func TestKernelPriorReceiptAcceptedWhileNewConfigWithheld(t *testing.T) {
	t.Run("withheld prior receipt settles then second apply opens new port and accounts first interval", func(t *testing.T) {
		const priorID = "44444444444444444444444444444444"
		const nextID = "55555555555555555555555555555555"
		var priorAcked atomic.Bool
		var applyCalls atomic.Int32
		a, _, _ := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
			switch cmd.Type {
			case "KernelApply":
				applyCalls.Add(1)
				var req struct {
					Hash    string
					Enabled bool
				}
				_ = json.Unmarshal(cmd.Data, &req)
				if !priorAcked.Load() {
					return ws.CommandResult{
						Success: true,
						Type:    "KernelApplyResponse",
						Data: map[string]any{
							"type":            "realm",
							"configHash":      "old-config-hash",
							"running":         false,
							"receiptId":       priorID,
							"priorReceipt":    true,
							"snapshotStatus":  "complete",
							"snapshotCount":   2,
							"flushedEpoch":    "old",
							"flushedCounters": receiptPair("old", 8192, 4096),
						},
					}
				}
				cIn := auditCounter(32, 0)
				cIn.Epoch = "new-32"
				cOut := auditCounter(32, 0)
				cOut.Dir, cOut.Epoch = "out", "new-32"
				return ws.CommandResult{
					Success: true,
					Type:    "KernelApplyResponse",
					Data: map[string]any{
						"type":           "realm",
						"configHash":     req.Hash,
						"running":        req.Enabled,
						"receiptId":      nextID,
						"snapshotStatus": "empty",
						"newCounters":    []agentKernelCounter{cIn, cOut},
					},
				}
			case "KernelReceiptAck":
				var req struct {
					ReceiptID string `json:"receiptId"`
				}
				_ = json.Unmarshal(cmd.Data, &req)
				if req.ReceiptID == priorID {
					priorAcked.Store(true)
				}
			}
			return ws.CommandResult{Success: true}
		})
		r := a.h.repo
		mustWriteFixture(t, r.DB().Create(&model.Forward{
			ID: 32, UserID: 2, UserName: "review", Name: "new-port", TunnelID: 10, RemoteAddr: "192.0.2.2:80", Strategy: "round", Status: 1,
		}).Error)
		mustWriteFixture(t, r.DB().Create(&model.ForwardPort{ForwardID: 32, NodeID: 1, Port: 30002}).Error)
		a.h.applyRealmCounters(1, "old", receiptPair("old", 1024, 512), time.Now())
		k, err := r.GetNodeKernelByType(1, "realm")
		mustWriteFixture(t, err)
		if err := a.h.applyKernel(k.ID, false); err != nil {
			t.Fatalf("applyKernel deadlocked or failed on withheld prior receipt: %v", err)
		}
		if applyCalls.Load() != 2 || len(a.commandsOfType("KernelReceiptAck")) != 2 {
			t.Fatalf("expected 2 applies and 2 acks, got applies=%d acks=%d", applyCalls.Load(), len(a.commandsOfType("KernelReceiptAck")))
		}
		// First interval traffic on the newly added forward 32 must be fully accounted against its zero baseline.
		f32In := auditCounter(32, 8192)
		f32In.Epoch = "new-32"
		f32Out := auditCounter(32, 4096)
		f32Out.Dir, f32Out.Epoch = "out", "new-32"
		a.h.applyRealmCounters(1, "new", []agentKernelCounter{f32In, f32Out}, time.Now())

		var f32 model.Forward
		var u model.User
		var g model.UserTunnel
		mustWriteFixture(t, r.DB().First(&f32, 32).Error)
		mustWriteFixture(t, r.DB().First(&u, 2).Error)
		mustWriteFixture(t, r.DB().First(&g, 51).Error)
		if f32.InFlow != 8192 || f32.OutFlow != 4096 {
			t.Fatalf("new forward first interval = (%d, %d), want (8192, 4096)", f32.InFlow, f32.OutFlow)
		}
		if u.InFlow != 7168+8192 || u.OutFlow != 3584+4096 || g.InFlow != 7168+8192 || g.OutFlow != 3584+4096 {
			t.Fatalf("unexpected total ledger user=(%d,%d) grant=(%d,%d)", u.InFlow, u.OutFlow, g.InFlow, g.OutFlow)
		}
	})

	t.Run("withheld prior receipt failure does not confirm new config or new migration", func(t *testing.T) {
		const priorID = "66666666666666666666666666666666"
		var failAck atomic.Bool
		failAck.Store(true)
		var priorAcked atomic.Bool
		a, _, _ := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
			switch cmd.Type {
			case "KernelApply":
				var req struct {
					Hash    string
					Enabled bool
				}
				_ = json.Unmarshal(cmd.Data, &req)
				if !priorAcked.Load() {
					return ws.CommandResult{
						Success: true,
						Type:    "KernelApplyResponse",
						Data: map[string]any{
							"type":            "realm",
							"configHash":      "old-config-hash",
							"running":         false,
							"receiptId":       priorID,
							"priorReceipt":    true,
							"snapshotStatus":  "complete",
							"snapshotCount":   2,
							"flushedEpoch":    "old",
							"flushedCounters": receiptPair("old", 8192, 4096),
						},
					}
				}
				return ws.CommandResult{
					Success: true,
					Type:    "KernelApplyResponse",
					Data: map[string]any{
						"type":           "realm",
						"configHash":     req.Hash,
						"running":        req.Enabled,
						"snapshotStatus": "empty",
					},
				}
			case "KernelReceiptAck":
				if failAck.Load() {
					return ws.CommandResult{Message: "ack dropped"}
				}
				priorAcked.Store(true)
			}
			return ws.CommandResult{Success: true}
		})
		r := a.h.repo
		a.h.applyRealmCounters(1, "old", receiptPair("old", 1024, 512), time.Now())
		bound := model.PendingForwardCleanup{
			NodeID: 1, ForwardID: 31, PreviousUserID: 2,
			PreviousUserTunnelID: 51, PreviousTunnelID: 10, PreviousTunnelFlow: 1, PreviousTrafficRatio: 1,
		}
		mustWriteFixture(t, r.DB().Create(&bound).Error)
		k, err := r.GetNodeKernelByType(1, "realm")
		mustWriteFixture(t, err)
		mustWriteFixture(t, r.UpdateNodeKernelFields(k.ID, map[string]any{"applied_hash": "old-config-hash"}))

		err = a.h.applyKernel(k.ID, false)
		if !errors.Is(err, errUnconfirmedApply) {
			t.Fatalf("expected errUnconfirmedApply when withheld prior ACK fails, got %v", err)
		}
		kAfter, err := r.GetNodeKernel(k.ID)
		mustWriteFixture(t, err)
		if kAfter.AppliedHash != "old-config-hash" || kAfter.Status != kernelStatusPending {
			t.Fatalf("must not advance applied_hash before new config runs: %+v", kAfter)
		}
		if pending, err := r.PendingMigrationBound(1); err != nil || pending != bound.ID {
			t.Fatalf("prior receipt prematurely confirmed migration: pending=%d err=%v", pending, err)
		}
		checkReceiptLedger(t, a.h, 7168, 3584)

		// Once ACK succeeds, retry replays prior receipt without double-billing and completes apply + migration.
		failAck.Store(false)
		mustWriteFixture(t, a.h.applyKernel(k.ID, false))
		kFinal, err := r.GetNodeKernel(k.ID)
		mustWriteFixture(t, err)
		if kFinal.AppliedHash == "old-config-hash" || kFinal.Status != kernelStatusRunning {
			t.Fatalf("retry did not converge kernel: %+v", kFinal)
		}
		if pending, err := r.PendingMigrationBound(1); err != nil || pending != 0 {
			t.Fatalf("migration did not settle after retry: pending=%d err=%v", pending, err)
		}
		checkReceiptLedger(t, a.h, 7168, 3584)
	})
}
