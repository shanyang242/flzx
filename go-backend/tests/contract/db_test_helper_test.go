package contract_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-backend/internal/http/handler"
	"go-backend/internal/http/response"
	"go-backend/internal/store/repo"
)

func init() {
	handler.DisableSafeRemoteAddrCheckForTesting = true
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

func mustQueryInt64(t *testing.T, r *repo.Repository, query string, args ...interface{}) int64 {
	t.Helper()
	var v int64
	if err := r.DB().Raw(query, args...).Row().Scan(&v); err != nil {
		t.Fatalf("query int64 failed: %v (query=%q)", err, query)
	}
	return v
}

func mustQueryString(t *testing.T, r *repo.Repository, query string, args ...interface{}) string {
	t.Helper()
	var v string
	if err := r.DB().Raw(query, args...).Row().Scan(&v); err != nil {
		t.Fatalf("query string failed: %v (query=%q)", err, query)
	}
	return v
}

func mustQueryInt64Int(t *testing.T, r *repo.Repository, query string, args ...interface{}) (int64, int) {
	t.Helper()
	var a int64
	var b int
	if err := r.DB().Raw(query, args...).Row().Scan(&a, &b); err != nil {
		t.Fatalf("query int64+int failed: %v (query=%q)", err, query)
	}
	return a, b
}

func tryQueryString(t *testing.T, r *repo.Repository, query string, args ...interface{}) (string, error) {
	t.Helper()
	var v string
	err := r.DB().Raw(query, args...).Row().Scan(&v)
	if err != nil {
		return "", err
	}
	return v, nil
}

func mustQueryNullString(t *testing.T, r *repo.Repository, query string, args ...interface{}) sql.NullString {
	t.Helper()
	var v sql.NullString
	if err := r.DB().Raw(query, args...).Row().Scan(&v); err != nil {
		t.Fatalf("query null string failed: %v (query=%q)", err, query)
	}
	return v
}

func mustQueryTwoNullStrings(t *testing.T, r *repo.Repository, query string, args ...interface{}) (sql.NullString, sql.NullString) {
	t.Helper()
	var a sql.NullString
	var b sql.NullString
	if err := r.DB().Raw(query, args...).Row().Scan(&a, &b); err != nil {
		t.Fatalf("query two null strings failed: %v (query=%q)", err, query)
	}
	return a, b
}

func mustQueryNodePorts(t *testing.T, r *repo.Repository, query string, args ...interface{}) map[int64]int {
	t.Helper()
	rows, err := r.DB().Raw(query, args...).Rows()
	if err != nil {
		t.Fatalf("query node ports failed: %v (query=%q)", err, query)
	}
	defer rows.Close()

	out := make(map[int64]int)
	for rows.Next() {
		var nodeID int64
		var port int
		if err := rows.Scan(&nodeID, &port); err != nil {
			t.Fatalf("scan node ports row failed: %v (query=%q)", err, query)
		}
		out[nodeID] = port
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate node ports rows failed: %v (query=%q)", err, query)
	}
	return out
}

func tryQueryInt(t *testing.T, r *repo.Repository, query string, args ...interface{}) (int, error) {
	t.Helper()
	var v int
	err := r.DB().Raw(query, args...).Row().Scan(&v)
	if err != nil {
		return 0, err
	}
	return v, nil
}

func waitMockNodeRegistered(ready <-chan struct{}) {
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
	}
}

func waitNodeStatus(t *testing.T, r *repo.Repository, nodeID int64, expectedStatus int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		status, err := tryQueryInt(t, r, `SELECT status FROM node WHERE id = ?`, nodeID)
		if err == nil && status == expectedStatus {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("node %d status did not reach %d before timeout", nodeID, expectedStatus)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func requestContractEnvelope(t *testing.T, router http.Handler, token string, path string, body interface{}) response.R {
	t.Helper()

	payload := []byte("{}")
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body for %s: %v", path, err)
		}
		payload = raw
	}

	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
	req.Header.Set("Authorization", token)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("expected http 200 for %s, got %d", path, res.Code)
	}

	var out response.R
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatalf("decode response for %s: %v", path, err)
	}

	return out
}

func mustContractSlice(t *testing.T, data interface{}, label string) []interface{} {
	t.Helper()

	rows, ok := data.([]interface{})
	if !ok {
		t.Fatalf("expected %s to be []interface{}, got %T", label, data)
	}
	return rows
}

func contractValueAsInt64(v interface{}) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return i
		}
		f, err := n.Float64()
		if err == nil {
			return int64(f)
		}
		return 0
	case string:
		i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		if err == nil {
			return i
		}
		return 0
	default:
		return 0
	}
}

func contractValueAsString(v interface{}) string {
	s, _ := v.(string)
	return s
}

func valueAsInt(v interface{}) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return 0
	}
}

func valueAsString(v interface{}) string {
	s, _ := v.(string)
	return s
}

func valueAsBool(v interface{}) bool {
	switch b := v.(type) {
	case bool:
		return b
	case float64:
		return b != 0
	case int:
		return b != 0
	case int64:
		return b != 0
	case string:
		s := strings.TrimSpace(strings.ToLower(b))
		return s == "1" || s == "t" || s == "true" || s == "yes" || s == "y"
	default:
		return false
	}
}

func jsonInt64(v int64) string {
	return strconv.FormatInt(v, 10)
}

func kernelContractPost(t *testing.T, router http.Handler, token, path, body string) response.R {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Authorization", token)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	var out response.R
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return out
}

func seedKernelNode(t *testing.T, r *repo.Repository, name string) int64 {
	t.Helper()
	now := time.Now().UnixMilli()
	if err := r.DB().Exec(`
		INSERT INTO node(name, secret, server_ip, server_ip_v4, server_ip_v6, port, interface_name, version, http, tls, socks, created_time, updated_time, status, tcp_listen_addr, udp_listen_addr, inx)
		VALUES(?, ?, '203.0.113.10', '203.0.113.10', '', '30000-30010', '', 'v1', 0, 0, 0, ?, ?, 0, '[::]', '[::]', 0)
	`, name, name+"-secret", now, now).Error; err != nil {
		t.Fatalf("seed node: %v", err)
	}
	return mustLastInsertID(t, r, "node")
}
