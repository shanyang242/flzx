package contract_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-backend/internal/auth"
	"go-backend/internal/http/response"
)

func TestTunnelCreatePortForwardAndRejectType2Contract(t *testing.T) {
	secret := "contract-jwt-secret"
	router, repo := setupContractRouter(t, secret)
	now := time.Now().UnixMilli()

	adminToken, err := auth.GenerateToken(1, "admin_user", 0, secret)
	if err != nil {
		t.Fatalf("generate admin token: %v", err)
	}

	insertNode := func(name, ip, portRange string) int64 {
		if err := repo.DB().Exec(`
			INSERT INTO node(name, secret, server_ip, server_ip_v4, server_ip_v6, port, interface_name, version, created_time, updated_time, status, tcp_listen_addr, udp_listen_addr, inx)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, name, name+"-secret", ip, ip, "", portRange, "", "v1", now, now, 1, "[::]", "[::]", 0).Error; err != nil {
			t.Fatalf("insert node %s: %v", name, err)
		}
		return mustLastInsertID(t, repo, name)
	}

	entryID := insertNode("create-entry", "10.20.0.1", "30000-30010")
	exitID := insertNode("create-exit", "10.20.0.3", "32000-32010")

	// Type 2 (multi-hop encrypted tunnel) is removed and must be rejected.
	badPayload := `{"name":"legacy-type2-tunnel","type":2,"flow":2,"status":1,"inNodeId":[{"nodeId":` + jsonInt(entryID) + `}],"outNodeId":[{"nodeId":` + jsonInt(exitID) + `}]}`
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/tunnel/create", bytes.NewBufferString(badPayload))
	badReq.Header.Set("Authorization", adminToken)
	badReq.Header.Set("Content-Type", "application/json")
	badRes := httptest.NewRecorder()
	router.ServeHTTP(badRes, badReq)
	var badOut response.R
	if err := json.NewDecoder(badRes.Body).Decode(&badOut); err != nil {
		t.Fatalf("decode bad response: %v", err)
	}
	if badOut.Code == 0 {
		t.Fatalf("expected type=2 tunnel creation to be rejected, got code=0")
	}
	if count := mustQueryInt(t, repo, `SELECT COUNT(1) FROM tunnel WHERE name = ?`, "legacy-type2-tunnel"); count != 0 {
		t.Fatalf("expected rejected type=2 tunnel not persisted, found %d", count)
	}

	// Type 1 (single-hop port forwarding) succeeds.
	payload := `{"name":"port-forward-tunnel","type":1,"flow":2,"status":1,"inNodeId":[{"nodeId":` + jsonInt(entryID) + `}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tunnel/create", bytes.NewBufferString(payload))
	req.Header.Set("Authorization", adminToken)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()

	router.ServeHTTP(res, req)

	var out response.R
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.Code != 0 {
		t.Fatalf("expected create success, got code=%d msg=%q", out.Code, out.Msg)
	}

	if tunnelCount := mustQueryInt(t, repo, `SELECT COUNT(1) FROM tunnel WHERE name = ?`, "port-forward-tunnel"); tunnelCount != 1 {
		t.Fatalf("expected 1 tunnel record, found %d", tunnelCount)
	}
	if chainCount := mustQueryInt(t, repo, `SELECT COUNT(1) FROM chain_tunnel WHERE chain_type = '1'`); chainCount != 1 {
		t.Fatalf("expected 1 entry chain_tunnel record, found %d", chainCount)
	}
}

func TestTunnelUpdatePersistsEntriesAndRejectsType2Contract(t *testing.T) {
	secret := "contract-jwt-secret"
	router, repo := setupContractRouter(t, secret)
	now := time.Now().UnixMilli()

	adminToken, err := auth.GenerateToken(1, "admin_user", 0, secret)
	if err != nil {
		t.Fatalf("generate admin token: %v", err)
	}

	insertNode := func(name, ip, portRange string) int64 {
		if err := repo.DB().Exec(`
			INSERT INTO node(name, secret, server_ip, server_ip_v4, server_ip_v6, port, interface_name, version, created_time, updated_time, status, tcp_listen_addr, udp_listen_addr, inx)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, name, name+"-secret", ip, ip, "", portRange, "", "v1", now, now, 1, "[::]", "[::]", 0).Error; err != nil {
			t.Fatalf("insert node %s: %v", name, err)
		}
		return mustLastInsertID(t, repo, name)
	}

	entryA := insertNode("update-entry-a", "10.30.0.1", "40000-40010")
	entryB := insertNode("update-entry-b", "10.30.0.2", "41000-41010")

	if err := repo.DB().Exec(`
		INSERT INTO tunnel(name, traffic_ratio, type, flow, created_time, updated_time, status, in_ip, inx)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, "update-port-tunnel", 1.0, 1, 1, now, now, 1, nil, 0).Error; err != nil {
		t.Fatalf("insert tunnel: %v", err)
	}
	tunnelID := mustLastInsertID(t, repo, "update-port-tunnel")

	badPayload := `{"id":` + jsonInt(tunnelID) + `,"name":"update-port-tunnel","type":2,"flow":2,"trafficRatio":1.0,"status":1,"inNodeId":[{"nodeId":` + jsonInt(entryA) + `}]}`
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/tunnel/update", bytes.NewBufferString(badPayload))
	badReq.Header.Set("Authorization", adminToken)
	badReq.Header.Set("Content-Type", "application/json")
	badRes := httptest.NewRecorder()
	router.ServeHTTP(badRes, badReq)
	var badOut response.R
	if err := json.NewDecoder(badRes.Body).Decode(&badOut); err != nil {
		t.Fatalf("decode bad update: %v", err)
	}
	if badOut.Code == 0 {
		t.Fatalf("expected type=2 update to be rejected")
	}

	payload := `{"id":` + jsonInt(tunnelID) + `,"name":"update-port-tunnel","type":1,"flow":2,"trafficRatio":1.0,"status":1,"inNodeId":[{"nodeId":` + jsonInt(entryA) + `},{"nodeId":` + jsonInt(entryB) + `}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tunnel/update", bytes.NewBufferString(payload))
	req.Header.Set("Authorization", adminToken)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()

	router.ServeHTTP(res, req)
	assertCode(t, res, 0)

	if entryCount := mustQueryInt(t, repo, `SELECT COUNT(1) FROM chain_tunnel WHERE tunnel_id = ? AND chain_type = '1'`, tunnelID); entryCount != 2 {
		t.Fatalf("expected 2 entry chain_tunnel rows, got %d", entryCount)
	}

	entryStrategy := mustQueryNullString(t, repo, `SELECT strategy FROM chain_tunnel WHERE tunnel_id = ? AND chain_type = '1' LIMIT 1`, tunnelID)
	if !entryStrategy.Valid || strings.TrimSpace(entryStrategy.String) == "" {
		t.Fatalf("expected entry strategy to be non-null and non-empty")
	}
	if entryStrategy.String != "round" {
		t.Fatalf("expected entry strategy round, got %q", entryStrategy.String)
	}
}

func jsonInt(v int64) string {
	return strconv.FormatInt(v, 10)
}
