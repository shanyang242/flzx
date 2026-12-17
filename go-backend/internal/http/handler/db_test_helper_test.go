package handler

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"go-backend/internal/security"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
	"go-backend/internal/ws"
)

type cleanupAgentCommand struct {
	Type      string          `json:"type"`
	Data      json.RawMessage `json:"data"`
	RequestID string          `json:"requestId"`
}

// cleanupAgent exercises the actual command transport. Each command is recorded
// before its ACK, so synchronous handler calls need no sleeps to inspect it.
type cleanupAgent struct {
	h        *Handler
	mu       sync.Mutex
	commands []cleanupAgentCommand
}

func newCleanupAgent(t *testing.T) *cleanupAgent {
	t.Helper()
	return newCleanupAgentWithReply(t, nil)
}

func newCleanupAgentWithReply(t *testing.T, reply func(cleanupAgentCommand) ws.CommandResult) *cleanupAgent {
	t.Helper()
	r, err := repo.Open(filepath.Join(t.TempDir(), "cleanup.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	const secret = "cleanup-regression-node"
	if err := r.DB().Create(&model.Node{ID: 1, Name: "relay", Secret: secret, ServerIP: "127.0.0.1", Port: "30000", Status: 1}).Error; err != nil {
		t.Fatal(err)
	}
	server := ws.NewServer(r, "test-jwt-secret")
	online := make(chan struct{})
	var onlineOnce sync.Once
	server.SetNodeOnlineHook(func(int64) { onlineOnce.Do(func() { close(online) }) })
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
	a.probe(t)
	return a
}

func writeEncryptedNodeJSON(conn *websocket.Conn, crypto *security.AESCrypto, payload interface{}) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	encrypted, err := crypto.Encrypt(raw)
	if err != nil {
		return err
	}
	return conn.WriteJSON(map[string]interface{}{
		"encrypted": true,
		"data":      encrypted,
		"timestamp": time.Now().UnixMilli(),
	})
}

func (a *cleanupAgent) probe(t *testing.T) {
	t.Helper()
	if _, err := a.h.wsServer.SendCommand(1, "CleanupTestProbe", nil, time.Second); err != nil {
		t.Fatalf("mock agent transport unavailable: %v", err)
	}
}

func (a *cleanupAgent) commandsOfType(commandType string) []cleanupAgentCommand {
	a.mu.Lock()
	defer a.mu.Unlock()
	var commands []cleanupAgentCommand
	for _, command := range a.commands {
		if command.Type == commandType {
			commands = append(commands, command)
		}
	}
	return commands
}

func mustLastInsertID(t *testing.T, r *repo.Repository, label string) int64 {
	t.Helper()
	var id int64
	if err := r.DB().Raw("SELECT last_insert_rowid()").Row().Scan(&id); err != nil {
		t.Fatalf("read last_insert_rowid for %s: %v", label, err)
	}
	if id <= 0 {
		t.Fatalf("invalid last_insert_rowid for %s: %d", label, id)
	}
	return id
}

func mustQueryInt(t *testing.T, r *repo.Repository, query string, args ...interface{}) int {
	t.Helper()
	var v int
	if err := r.DB().Raw(query, args...).Row().Scan(&v); err != nil {
		t.Fatalf("query int failed: %v (query=%q)", err, query)
	}
	return v
}

func mustQueryInt64Int64String(t *testing.T, r *repo.Repository, query string, args ...interface{}) (int64, int64, string) {
	t.Helper()
	var a int64
	var b int64
	var c string
	if err := r.DB().Raw(query, args...).Row().Scan(&a, &b, &c); err != nil {
		t.Fatalf("query int64+int64+string failed: %v (query=%q)", err, query)
	}
	return a, b, c
}

func mustQueryInt64Int64Int(t *testing.T, r *repo.Repository, query string, args ...interface{}) (int64, int64, int) {
	t.Helper()
	var a int64
	var b int64
	var c int
	if err := r.DB().Raw(query, args...).Row().Scan(&a, &b, &c); err != nil {
		t.Fatalf("query int64+int64+int failed: %v (query=%q)", err, query)
	}
	return a, b, c
}

func seedRelayTargetNode(t *testing.T, r *repo.Repository, name, ip string) int64 {
	t.Helper()
	now := time.Now().UnixMilli()
	if err := r.DB().Exec(`
		INSERT INTO node(name, secret, server_ip, server_ip_v4, server_ip_v6, port, interface_name, version, created_time, updated_time, status, tcp_listen_addr, udp_listen_addr, inx)
		VALUES(?, ?, ?, ?, '', '30000-30010', '', 'v1', ?, ?, 0, '[::]', '[::]', 0)`, name, name+"-secret", ip, ip, now, now).Error; err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := r.DB().Raw(`SELECT id FROM node WHERE name = ?`, name).Scan(&id).Error; err != nil {
		t.Fatal(err)
	}
	return id
}

func seedTunnelForNftables(t *testing.T, h *Handler, name string, nodeID int64) int64 {
	t.Helper()
	now := time.Now().UnixMilli()
	tx := h.repo.BeginTx()
	if tx == nil {
		t.Fatal("begin tx: nil transaction")
	}
	if tx.Error != nil {
		t.Fatalf("begin tx: %v", tx.Error)
	}
	tunnelID, err := h.repo.CreateTunnelTx(tx, name, 1, 1, now, 1, nil, 1, "")
	if err != nil {
		_ = tx.Rollback().Error
		t.Fatalf("create tunnel: %v", err)
	}
	if err := h.repo.CreateChainTunnelTx(tx, tunnelID, "1", nodeID, sql.NullInt64{}, "", 1, "tls", ""); err != nil {
		_ = tx.Rollback().Error
		t.Fatalf("create chain tunnel: %v", err)
	}
	if err := tx.Commit().Error; err != nil {
		_ = tx.Rollback().Error
		t.Fatalf("commit tx: %v", err)
	}
	return tunnelID
}

func seedForwardForNftables(t *testing.T, h *Handler, tunnelID, nodeID int64, remoteAddr string) *forwardRecord {
	t.Helper()
	now := time.Now().UnixMilli()
	forwardID, err := h.repo.CreateForwardTx(
		1, "admin", "nft-forward", tunnelID, remoteAddr, "fifo", now, 1,
		[]int64{nodeID}, 20000, "", 0, 0, 0,
	)
	if err != nil {
		t.Fatalf("create forward: %v", err)
	}
	forward, err := h.getForwardRecord(forwardID)
	if err != nil {
		t.Fatalf("get forward: %v", err)
	}
	return forward
}

func postJSONToHandler(t *testing.T, fn func(http.ResponseWriter, *http.Request), payload any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	res := httptest.NewRecorder()
	fn(res, req)
	return res
}

func jsonID(id int64) string {
	return strconv.FormatInt(id, 10)
}
