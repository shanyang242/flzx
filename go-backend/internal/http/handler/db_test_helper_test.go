package handler

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"go-backend/internal/store/repo"
)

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
		INSERT INTO node(name, secret, server_ip, server_ip_v4, server_ip_v6, port, interface_name, version, http, tls, socks, created_time, updated_time, status, tcp_listen_addr, udp_listen_addr, inx)
		VALUES(?, ?, ?, ?, '', '30000-30010', '', 'v1', 0, 0, 0, ?, ?, 0, '[::]', '[::]', 0)`, name, name+"-secret", ip, ip, now, now).Error; err != nil {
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
	tunnelID, err := h.repo.CreateTunnelTx(tx, name, 1, 1, 1, now, 1, nil, 1, "")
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
