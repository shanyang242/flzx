package contract_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"go-backend/internal/auth"
	"go-backend/internal/http/response"
	"go-backend/internal/kernel"
	"go-backend/internal/security"
)

func TestForwardCreateRollbackWhenRealmDispatchReturnsAddressInUseContract(t *testing.T) {
	secret := "contract-jwt-secret"
	router, r := setupContractRouter(t, secret)
	server := httptest.NewServer(router)
	defer server.Close()

	adminToken, err := auth.GenerateToken(1, "admin_user", 0, secret)
	if err != nil {
		t.Fatalf("generate admin token: %v", err)
	}

	now := time.Now().UnixMilli()
	if err := r.DB().Exec(`
		INSERT INTO tunnel(name, traffic_ratio, type, flow, created_time, updated_time, status, in_ip, inx)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, "addr-in-use-tunnel", 1.0, 1, 1, now, now, 1, nil, 0).Error; err != nil {
		t.Fatalf("insert tunnel: %v", err)
	}
	tunnelID := mustLastInsertID(t, r, "addr-in-use-tunnel")

	if err := r.DB().Exec(`
		INSERT INTO node(name, secret, server_ip, server_ip_v4, server_ip_v6, port, interface_name, version, created_time, updated_time, status, tcp_listen_addr, udp_listen_addr, inx)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, "addr-in-use-node", "addr-in-use-secret", "10.20.0.11", "10.20.0.11", "", "32100-32110", "", "v1", now, now, 1, "[::]", "[::]", 0).Error; err != nil {
		t.Fatalf("insert node: %v", err)
	}
	nodeID := mustLastInsertID(t, r, "addr-in-use-node")

	if err := r.DB().Exec(`
		INSERT INTO chain_tunnel(tunnel_id, chain_type, node_id, port, strategy, inx)
		VALUES(?, '1', ?, 32101, 'round', 1)
	`, tunnelID, nodeID).Error; err != nil {
		t.Fatalf("insert chain_tunnel: %v", err)
	}

	stopNode := startMockNodeSessionWithCommandFailures(t, server.URL, "addr-in-use-secret", map[string]string{
		"kernelapply": "listen tcp [::]:32101: bind: address already in use",
	})
	defer stopNode()

	payload := map[string]interface{}{
		"name":       "addr-in-use-forward",
		"tunnelId":   tunnelID,
		"remoteAddr": "1.1.1.1:443",
		"strategy":   "round",
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/forward/create", bytes.NewReader(body))
	req.Header.Set("Authorization", adminToken)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)

	var out response.R
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.Code == 0 {
		t.Fatalf("expected create failure on address-in-use realm dispatch, got code=0")
	}

	forwardCount := mustQueryInt(t, r, `SELECT COUNT(1) FROM forward WHERE name = ?`, "addr-in-use-forward")
	if forwardCount != 0 {
		t.Fatalf("expected forward rollback delete on address-in-use failure, got count=%d", forwardCount)
	}
}

func TestTunnelUpdateChangesEntryNodeAndCleansOldRealmRuntimeContract(t *testing.T) {
	secret := "contract-jwt-secret"
	router, r := setupContractRouter(t, secret)
	server := httptest.NewServer(router)
	defer server.Close()

	adminToken, err := auth.GenerateToken(1, "admin_user", 0, secret)
	if err != nil {
		t.Fatalf("generate admin token: %v", err)
	}

	now := time.Now().UnixMilli()
	if err := r.DB().Exec(`
		INSERT INTO user(id, user, pwd, role_id, exp_time, flow, in_flow, out_flow, flow_reset_time, num, created_time, updated_time, status)
		VALUES(2, 'issue281_user', 'pwd', 1, 2727251700000, 99999, 0, 0, 1, 99999, ?, ?, 1)
	`, now, now).Error; err != nil {
		t.Fatalf("insert user: %v", err)
	}

	if err := r.DB().Exec(`
		INSERT INTO tunnel(name, traffic_ratio, type, flow, created_time, updated_time, status, in_ip, inx)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, "issue281-tunnel", 1.0, 1, 1, now, now, 1, nil, 0).Error; err != nil {
		t.Fatalf("insert tunnel: %v", err)
	}
	tunnelID := mustLastInsertID(t, r, "issue281-tunnel")

	insertNode := func(name, secretValue, ip, portRange string, inx int) int64 {
		if err := r.DB().Exec(`
			INSERT INTO node(name, secret, server_ip, server_ip_v4, server_ip_v6, port, interface_name, version, created_time, updated_time, status, tcp_listen_addr, udp_listen_addr, inx)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, name, secretValue, ip, ip, "", portRange, "", "v1", now, now, 1, "[::]", "[::]", inx).Error; err != nil {
			t.Fatalf("insert node %s: %v", name, err)
		}
		return mustLastInsertID(t, r, name)
	}

	oldEntryNodeID := insertNode("issue281-old-entry", "issue281-old-entry-secret", "10.51.0.1", "51000-51010", 0)
	newEntryNodeID := insertNode("issue281-new-entry", "issue281-new-entry-secret", "10.51.0.2", "51000-51010", 1)

	if err := r.DB().Exec(`INSERT INTO node_kernel(node_id, kernel_type, version, status, enabled, created_time, updated_time) VALUES(?, ?, ?, 1, 1, ?, ?)`,
		oldEntryNodeID, kernel.TypeRealm, kernel.RealmVersion, now, now).Error; err != nil {
		t.Fatalf("seed old node_kernel: %v", err)
	}
	if err := r.DB().Exec(`INSERT INTO chain_tunnel(tunnel_id, chain_type, node_id, port, strategy, inx) VALUES(?, '1', ?, 51001, 'round', 1)`, tunnelID, oldEntryNodeID).Error; err != nil {
		t.Fatalf("insert old entry chain_tunnel: %v", err)
	}
	if err := r.DB().Exec(`INSERT INTO user_tunnel(id, user_id, tunnel_id, num, flow, in_flow, out_flow, flow_reset_time, exp_time, status) VALUES(281, 2, ?, 999, 99999, 0, 0, 1, 2727251700000, 1)`, tunnelID).Error; err != nil {
		t.Fatalf("insert user_tunnel: %v", err)
	}
	if err := r.DB().Exec(`
		INSERT INTO forward(user_id, user_name, name, tunnel_id, remote_addr, strategy, in_flow, out_flow, created_time, updated_time, status, inx)
		VALUES(2, 'issue281_user', 'issue281-forward', ?, '8.8.8.8:53', 'round', 0, 0, ?, ?, 1, 0)
	`, tunnelID, now, now).Error; err != nil {
		t.Fatalf("insert forward: %v", err)
	}
	forwardID := mustLastInsertID(t, r, "issue281-forward")
	if err := r.DB().Exec(`INSERT INTO forward_port(forward_id, node_id, port) VALUES(?, ?, ?)`, forwardID, oldEntryNodeID, 51001).Error; err != nil {
		t.Fatalf("insert forward_port: %v", err)
	}

	var commandMu sync.Mutex
	oldApplies := make([]string, 0)
	newApplies := make([]string, 0)
	stopOldEntry := startMockNodeSessionWithCommandRecorder(t, server.URL, "issue281-old-entry-secret", func(cmdType string, data json.RawMessage) (bool, string) {
		if strings.EqualFold(strings.TrimSpace(cmdType), "KernelApply") {
			commandMu.Lock()
			oldApplies = append(oldApplies, string(data))
			commandMu.Unlock()
		}
		return false, ""
	})
	defer stopOldEntry()

	stopNewEntry := startMockNodeSessionWithCommandRecorder(t, server.URL, "issue281-new-entry-secret", func(cmdType string, data json.RawMessage) (bool, string) {
		if strings.EqualFold(strings.TrimSpace(cmdType), "KernelApply") {
			commandMu.Lock()
			newApplies = append(newApplies, string(data))
			commandMu.Unlock()
		}
		return false, ""
	})
	defer stopNewEntry()

	waitNodeStatus(t, r, oldEntryNodeID, 1)
	waitNodeStatus(t, r, newEntryNodeID, 1)
	time.Sleep(150 * time.Millisecond)

	commandMu.Lock()
	oldApplies = nil
	newApplies = nil
	commandMu.Unlock()

	payload := map[string]interface{}{
		"id":           tunnelID,
		"name":         "issue281-tunnel",
		"type":         1,
		"flow":         2,
		"trafficRatio": 1.0,
		"status":       1,
		"inNodeId": []map[string]interface{}{
			{"nodeId": newEntryNodeID},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tunnel/update", bytes.NewReader(body))
	req.Header.Set("Authorization", adminToken)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	assertCode(t, res, 0)

	nodeAfter, portAfter := mustQueryInt64Int(t, r, `SELECT node_id, port FROM forward_port WHERE forward_id = ? LIMIT 1`, forwardID)
	if nodeAfter != newEntryNodeID || portAfter != 51001 {
		t.Fatalf("expected forward_port rebound to node=%d port=51001, got node=%d port=%d", newEntryNodeID, nodeAfter, portAfter)
	}

	commandMu.Lock()
	defer commandMu.Unlock()
	if len(newApplies) == 0 || !strings.Contains(newApplies[len(newApplies)-1], ":51001") {
		t.Fatalf("expected new entry node to receive realm config with :51001, got %v", newApplies)
	}
	if len(oldApplies) == 0 || strings.Contains(oldApplies[len(oldApplies)-1], ":51001") {
		t.Fatalf("expected old entry node to receive realm cleanup without :51001, got %v", oldApplies)
	}
}

func TestTunnelUpdateEntryTransitionsCleanupRealmRuntimeContract(t *testing.T) {
	secret := "contract-jwt-secret"
	router, r := setupContractRouter(t, secret)
	server := httptest.NewServer(router)
	defer server.Close()

	adminToken, err := auth.GenerateToken(1, "admin_user", 0, secret)
	if err != nil {
		t.Fatalf("generate admin token: %v", err)
	}

	now := time.Now().UnixMilli()
	if err := r.DB().Exec(`
		INSERT INTO user(id, user, pwd, role_id, exp_time, flow, in_flow, out_flow, flow_reset_time, num, created_time, updated_time, status)
		VALUES(2, 'issue281_transition_user', 'pwd', 1, 2727251700000, 99999, 0, 0, 1, 99999, ?, ?, 1)
	`, now, now).Error; err != nil {
		t.Fatalf("insert user: %v", err)
	}

	if err := r.DB().Exec(`
		INSERT INTO tunnel(name, traffic_ratio, type, flow, created_time, updated_time, status, in_ip, inx)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, "issue281-transition-tunnel", 1.0, 1, 1, now, now, 1, nil, 0).Error; err != nil {
		t.Fatalf("insert tunnel: %v", err)
	}
	tunnelID := mustLastInsertID(t, r, "issue281-transition-tunnel")

	insertNode := func(name, secretValue, ip, portRange string, inx int) int64 {
		if err := r.DB().Exec(`
			INSERT INTO node(name, secret, server_ip, server_ip_v4, server_ip_v6, port, interface_name, version, created_time, updated_time, status, tcp_listen_addr, udp_listen_addr, inx)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, name, secretValue, ip, ip, "", portRange, "", "v1", now, now, 1, "[::]", "[::]", inx).Error; err != nil {
			t.Fatalf("insert node %s: %v", name, err)
		}
		return mustLastInsertID(t, r, name)
	}

	entryA := insertNode("issue281-transition-entry-a", "issue281-transition-entry-a-secret", "10.52.0.1", "54000-54010", 0)
	entryB := insertNode("issue281-transition-entry-b", "issue281-transition-entry-b-secret", "10.52.0.2", "54000-54010", 1)
	entryC := insertNode("issue281-transition-entry-c", "issue281-transition-entry-c-secret", "10.52.0.3", "54000-54010", 2)

	if err := r.DB().Exec(`INSERT INTO node_kernel(node_id, kernel_type, version, status, enabled, created_time, updated_time) VALUES(?, ?, ?, 1, 1, ?, ?)`,
		entryA, kernel.TypeRealm, kernel.RealmVersion, now, now).Error; err != nil {
		t.Fatalf("seed entryA node_kernel: %v", err)
	}
	if err := r.DB().Exec(`INSERT INTO chain_tunnel(tunnel_id, chain_type, node_id, port, strategy, inx) VALUES(?, '1', ?, 54001, 'round', 1)`, tunnelID, entryA).Error; err != nil {
		t.Fatalf("insert initial entry chain_tunnel: %v", err)
	}
	if err := r.DB().Exec(`INSERT INTO user_tunnel(id, user_id, tunnel_id, num, flow, in_flow, out_flow, flow_reset_time, exp_time, status) VALUES(282, 2, ?, 999, 99999, 0, 0, 1, 2727251700000, 1)`, tunnelID).Error; err != nil {
		t.Fatalf("insert user_tunnel: %v", err)
	}
	if err := r.DB().Exec(`
		INSERT INTO forward(user_id, user_name, name, tunnel_id, remote_addr, strategy, in_flow, out_flow, created_time, updated_time, status, inx)
		VALUES(2, 'issue281_transition_user', 'issue281-transition-forward', ?, '1.1.1.1:443', 'round', 0, 0, ?, ?, 1, 0)
	`, tunnelID, now, now).Error; err != nil {
		t.Fatalf("insert forward: %v", err)
	}
	forwardID := mustLastInsertID(t, r, "issue281-transition-forward")
	if err := r.DB().Exec(`INSERT INTO forward_port(forward_id, node_id, port) VALUES(?, ?, ?)`, forwardID, entryA, 54001).Error; err != nil {
		t.Fatalf("insert forward_port: %v", err)
	}

	var mu sync.Mutex
	applies := map[string][]string{}
	record := func(node string) func(string, json.RawMessage) (bool, string) {
		return func(cmdType string, data json.RawMessage) (bool, string) {
			if strings.EqualFold(strings.TrimSpace(cmdType), "KernelApply") {
				mu.Lock()
				applies[node] = append(applies[node], string(data))
				mu.Unlock()
			}
			return false, ""
		}
	}

	stopEntryA := startMockNodeSessionWithCommandRecorder(t, server.URL, "issue281-transition-entry-a-secret", record("entry-a"))
	defer stopEntryA()
	stopEntryB := startMockNodeSessionWithCommandRecorder(t, server.URL, "issue281-transition-entry-b-secret", record("entry-b"))
	defer stopEntryB()
	stopEntryC := startMockNodeSessionWithCommandRecorder(t, server.URL, "issue281-transition-entry-c-secret", record("entry-c"))
	defer stopEntryC()

	waitNodeStatus(t, r, entryA, 1)
	waitNodeStatus(t, r, entryB, 1)
	waitNodeStatus(t, r, entryC, 1)
	time.Sleep(150 * time.Millisecond)

	mu.Lock()
	applies = map[string][]string{}
	mu.Unlock()

	updateTunnelEntries := func(entries []map[string]interface{}) {
		payload := map[string]interface{}{
			"id":           tunnelID,
			"name":         "issue281-transition-tunnel",
			"type":         1,
			"flow":         2,
			"trafficRatio": 1.0,
			"status":       1,
			"inNodeId":     entries,
		}
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tunnel/update", bytes.NewReader(body))
		req.Header.Set("Authorization", adminToken)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		assertCode(t, res, 0)
	}

	updateTunnelEntries([]map[string]interface{}{
		{"nodeId": entryA},
		{"nodeId": entryB},
	})

	afterMulti := mustQueryNodePorts(t, r, `SELECT node_id, port FROM forward_port WHERE forward_id = ? ORDER BY id ASC`, forwardID)
	if len(afterMulti) != 2 || afterMulti[entryA] != 54001 || afterMulti[entryB] != 54001 {
		t.Fatalf("expected forward_port on entryA+entryB with port 54001, got %v", afterMulti)
	}
	mu.Lock()
	if len(applies["entry-b"]) == 0 || !strings.Contains(applies["entry-b"][len(applies["entry-b"])-1], ":54001") {
		mu.Unlock()
		t.Fatalf("expected entry-b to receive realm config with :54001")
	}
	applies = map[string][]string{}
	mu.Unlock()

	updateTunnelEntries([]map[string]interface{}{
		{"nodeId": entryC},
	})

	afterSingle := mustQueryNodePorts(t, r, `SELECT node_id, port FROM forward_port WHERE forward_id = ? ORDER BY id ASC`, forwardID)
	if len(afterSingle) != 1 || afterSingle[entryC] != 54001 {
		t.Fatalf("expected forward_port on entryC with port 54001, got %v", afterSingle)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(applies["entry-a"]) == 0 || strings.Contains(applies["entry-a"][len(applies["entry-a"])-1], ":54001") {
		t.Fatalf("expected cleanup on removed entry-a, got %v", applies["entry-a"])
	}
	if len(applies["entry-b"]) == 0 || strings.Contains(applies["entry-b"][len(applies["entry-b"])-1], ":54001") {
		t.Fatalf("expected cleanup on removed entry-b, got %v", applies["entry-b"])
	}
	if len(applies["entry-c"]) == 0 || !strings.Contains(applies["entry-c"][len(applies["entry-c"])-1], ":54001") {
		t.Fatalf("expected entry-c to receive realm config with :54001, got %v", applies["entry-c"])
	}
}

func startMockNodeSession(t *testing.T, baseURL string, nodeSecret string) func() {
	t.Helper()
	return startMockNodeSessionWithCommandFailures(t, baseURL, nodeSecret, nil)
}

func startMockNodeSessionWithCommandFailures(t *testing.T, baseURL string, nodeSecret string, failCommands map[string]string) func() {
	t.Helper()

	u, err := url.Parse(baseURL)
	if err != nil {
		t.Fatalf("parse provider url: %v", err)
	}
	if strings.EqualFold(u.Scheme, "https") {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = "/system-info"
	q := u.Query()
	q.Set("type", "1")
	q.Set("version", "v1")
	u.RawQuery = q.Encode()

	conn, _, err := websocket.DefaultDialer.Dial(u.String(), http.Header{"X-Node-Secret": {nodeSecret}})
	if err != nil {
		t.Fatalf("dial mock node websocket: %v", err)
	}

	ready := make(chan struct{})
	var readyOnce sync.Once
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			_, raw, readErr := conn.ReadMessage()
			if readErr != nil {
				return
			}
			readyOnce.Do(func() { close(ready) })

			plain := raw
			var wrap struct {
				Encrypted bool   `json:"encrypted"`
				Data      string `json:"data"`
			}
			if err := json.Unmarshal(raw, &wrap); err == nil && wrap.Encrypted && strings.TrimSpace(wrap.Data) != "" {
				crypto, cryptoErr := security.NewAESCrypto(nodeSecret)
				if cryptoErr == nil {
					if dec, decErr := crypto.Decrypt(wrap.Data); decErr == nil {
						plain = []byte(dec)
					}
				}
			}

			var cmd struct {
				Type      string          `json:"type"`
				RequestID string          `json:"requestId"`
				Data      json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(plain, &cmd); err != nil {
				continue
			}
			if strings.TrimSpace(cmd.RequestID) == "" {
				continue
			}

			cmdType := strings.TrimSpace(cmd.Type)
			failMsg, shouldFail := failCommands[strings.ToLower(cmdType)]

			respType := fmt.Sprintf("%sResponse", cmdType)
			respPayload := map[string]interface{}{
				"type":      respType,
				"success":   !shouldFail,
				"message":   "OK",
				"requestId": cmd.RequestID,
			}
			if cmd.Type == "KernelApply" && !shouldFail {
				var data struct {
					Hash                      string
					Enabled, SnapshotCounters bool
				}
				_ = json.Unmarshal(cmd.Data, &data)
				state := map[string]any{"type": "realm", "configHash": data.Hash, "running": data.Enabled}
				if data.SnapshotCounters {
					state["snapshotStatus"] = "empty"
				}
				respPayload["data"] = state
			}
			if shouldFail {
				if strings.TrimSpace(failMsg) == "" {
					failMsg = "mock command failed"
				}
				respPayload["message"] = failMsg
			}

			respBytes, err := json.Marshal(respPayload)
			if err != nil {
				continue
			}
			if crypto, cryptoErr := security.NewAESCrypto(nodeSecret); cryptoErr == nil {
				if enc, encErr := crypto.Encrypt(respBytes); encErr == nil {
					if wrapped, wErr := json.Marshal(map[string]interface{}{"encrypted": true, "data": enc, "timestamp": time.Now().UnixMilli()}); wErr == nil {
						respBytes = wrapped
					}
				}
			}
			_ = conn.WriteMessage(websocket.TextMessage, respBytes)
		}
	}()
	waitMockNodeRegistered(ready)

	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			_ = conn.Close()
			wg.Wait()
		})
	}
}

func startMockNodeSessionWithCommandRecorder(t *testing.T, baseURL string, nodeSecret string, onCommand func(cmdType string, data json.RawMessage) (bool, string)) func() {
	t.Helper()

	u, err := url.Parse(baseURL)
	if err != nil {
		t.Fatalf("parse provider url: %v", err)
	}
	if strings.EqualFold(u.Scheme, "https") {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = "/system-info"
	q := u.Query()
	q.Set("type", "1")
	q.Set("version", "v1")
	u.RawQuery = q.Encode()

	conn, _, err := websocket.DefaultDialer.Dial(u.String(), http.Header{"X-Node-Secret": {nodeSecret}})
	if err != nil {
		t.Fatalf("dial mock node websocket: %v", err)
	}

	ready := make(chan struct{})
	var readyOnce sync.Once
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			_, raw, readErr := conn.ReadMessage()
			if readErr != nil {
				return
			}
			readyOnce.Do(func() { close(ready) })

			plain := raw
			var wrap struct {
				Encrypted bool   `json:"encrypted"`
				Data      string `json:"data"`
			}
			if err := json.Unmarshal(raw, &wrap); err == nil && wrap.Encrypted && strings.TrimSpace(wrap.Data) != "" {
				crypto, cryptoErr := security.NewAESCrypto(nodeSecret)
				if cryptoErr == nil {
					if dec, decErr := crypto.Decrypt(wrap.Data); decErr == nil {
						plain = []byte(dec)
					}
				}
			}

			var cmd struct {
				Type      string          `json:"type"`
				RequestID string          `json:"requestId"`
				Data      json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(plain, &cmd); err != nil {
				continue
			}
			if strings.TrimSpace(cmd.RequestID) == "" {
				continue
			}

			shouldFail := false
			failMsg := ""
			if onCommand != nil {
				shouldFail, failMsg = onCommand(strings.TrimSpace(cmd.Type), cmd.Data)
			}

			respType := fmt.Sprintf("%sResponse", cmd.Type)
			respPayload := map[string]interface{}{
				"type":      respType,
				"success":   !shouldFail,
				"message":   "OK",
				"requestId": cmd.RequestID,
			}
			if cmd.Type == "KernelApply" && !shouldFail {
				var data struct {
					Hash                      string
					Enabled, SnapshotCounters bool
				}
				_ = json.Unmarshal(cmd.Data, &data)
				state := map[string]any{"type": "realm", "configHash": data.Hash, "running": data.Enabled}
				if data.SnapshotCounters {
					state["snapshotStatus"] = "empty"
				}
				respPayload["data"] = state
			}
			if shouldFail {
				if strings.TrimSpace(failMsg) == "" {
					failMsg = "mock command failed"
				}
				respPayload["message"] = failMsg
			}

			respBytes, err := json.Marshal(respPayload)
			if err != nil {
				continue
			}
			if crypto, cryptoErr := security.NewAESCrypto(nodeSecret); cryptoErr == nil {
				if enc, encErr := crypto.Encrypt(respBytes); encErr == nil {
					if wrapped, wErr := json.Marshal(map[string]interface{}{"encrypted": true, "data": enc, "timestamp": time.Now().UnixMilli()}); wErr == nil {
						respBytes = wrapped
					}
				}
			}
			_ = conn.WriteMessage(websocket.TextMessage, respBytes)
		}
	}()
	waitMockNodeRegistered(ready)

	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			_ = conn.Close()
			wg.Wait()
		})
	}
}

func sortedCommandCounts(counts map[string]int) []string {
	items := make([]string, 0, len(counts))
	for key, value := range counts {
		items = append(items, fmt.Sprintf("%s=%d", key, value))
	}
	sort.Strings(items)
	return items
}
