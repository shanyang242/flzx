package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-backend/internal/auth"
	"go-backend/internal/authtest"
	"go-backend/internal/http/middleware"
	"go-backend/internal/http/response"
	"go-backend/internal/store/model"
)

type nonFlusherResponseWriter struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func newNonFlusherResponseWriter() *nonFlusherResponseWriter {
	return &nonFlusherResponseWriter{header: make(http.Header)}
}

func (w *nonFlusherResponseWriter) Header() http.Header { return w.header }

func (w *nonFlusherResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(p)
}

func (w *nonFlusherResponseWriter) WriteHeader(statusCode int) {
	w.status = statusCode
}

func (h *Handler) diagnosisInFlightCount(userID int64) int {
	h.diagnosisLimiterMu.Lock()
	defer h.diagnosisLimiterMu.Unlock()
	return h.diagnosisInFlight[userID]
}

func TestWriteDiagnosisErrorClassifiesSentinelsAndInternalErrors(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode int
		wantMsg  string
	}{
		{
			name:     "rate limited",
			err:      errDiagnosisRateLimited,
			wantCode: 429,
			wantMsg:  "诊断任务过多，请等待当前诊断完成",
		},
		{
			name:     "forward not found",
			err:      errForwardNotFound,
			wantCode: -1,
			wantMsg:  "转发不存在",
		},
		{
			name:     "tunnel not found",
			err:      errTunnelNotFound,
			wantCode: -1,
			wantMsg:  "隧道不存在",
		},
		{
			name:     "diagnosis client error",
			err:      newDiagnosisClientError("隧道配置不完整"),
			wantCode: -1,
			wantMsg:  "隧道配置不完整",
		},
		{
			name:     "runtime target invalid",
			err:      forwardRuntimeInvalidError{msg: "普通用户的目标地址 \"127.0.0.1:80\" 不允许指向本机、内网或特殊用途地址"},
			wantCode: -1,
			wantMsg:  "普通用户的目标地址 \"127.0.0.1:80\" 不允许指向本机、内网或特殊用途地址",
		},
		{
			name:     "quota denied business error stays -1",
			err:      newForwardActionDeniedError("中转流量已用完，无法诊断转发"),
			wantCode: -1,
			wantMsg:  "中转流量已用完，无法诊断转发",
		},
		{
			name:     "stream unsupported",
			err:      errDiagnosisStreamUnsupported,
			wantCode: -1,
			wantMsg:  "当前服务不支持流式响应",
		},
		{
			name:     "unclassified internal error with Chinese keywords is sanitized to -2",
			err:      errors.New("sqlite 内部错误：表不存在"),
			wantCode: -2,
			wantMsg:  response.InternalErrorMessage,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeDiagnosisError(rec, "test.diagnose", tc.err)
			var out response.R
			if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if out.Code != tc.wantCode || out.Msg != tc.wantMsg {
				t.Fatalf("got code=%d msg=%q, want code=%d msg=%q", out.Code, out.Msg, tc.wantCode, tc.wantMsg)
			}
			if strings.Contains(out.Msg, "sqlite") {
				t.Fatalf("leaked internal error details in response: %q", out.Msg)
			}
		})
	}
}

func TestDiagnosisNormalAndStreamReturnIdenticalAuthAndValidationErrors(t *testing.T) {
	router, h, r, secret := setupUsersTestRouter(t)
	now := time.Now().UnixMilli()

	// Seed two normal users (id=10, id=11).
	for _, u := range []struct {
		id   int64
		name string
	}{
		{10, "diag_alice"},
		{11, "diag_bob"},
	} {
		if err := r.DB().Exec(`
			INSERT INTO user(id, user, pwd, role_id, exp_time, flow, flow_mib, in_flow, out_flow, flow_reset_time, num, created_time, updated_time, status)
			VALUES(?, ?, '$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy', 1, ?, 10, 10240, 0, 0, 0, 5, ?, ?, 1)
		`, u.id, u.name, now+86_400_000, now, now).Error; err != nil {
			t.Fatalf("insert user %s: %v", u.name, err)
		}
	}

	nodeID := seedRelayTargetNode(t, r, "diag-r02-node", "198.51.100.20")
	activeTunnelID := seedTunnelForNftables(t, h, "diag-r02-active", nodeID)

	// Disabled tunnel (status=0).
	disabledTunnel := model.Tunnel{Name: "diag-r02-disabled", Type: 1, Flow: 1, TrafficRatio: 1, Status: 0, CreatedTime: now, UpdatedTime: now}
	if err := r.DB().Create(&disabledTunnel).Error; err != nil {
		t.Fatal(err)
	}

	// Incomplete tunnel (active, but no chain_tunnel entries).
	incompleteTunnel := model.Tunnel{Name: "diag-r02-incomplete", Type: 1, Flow: 1, TrafficRatio: 1, Status: 1, CreatedTime: now, UpdatedTime: now}
	if err := r.DB().Create(&incompleteTunnel).Error; err != nil {
		t.Fatal(err)
	}

	for _, tid := range []int64{activeTunnelID, disabledTunnel.ID, incompleteTunnel.ID} {
		if err := r.DB().Create(&model.UserTunnel{UserID: 10, TunnelID: tid, Flow: 10, FlowMiB: 10240, Num: 5, Status: 1}).Error; err != nil {
			t.Fatal(err)
		}
	}

	aliceActiveFwd, err := r.CreateForwardTx(10, "diag_alice", "alice-ok", activeTunnelID, "192.0.2.10:443", "round", now, 1, []int64{nodeID}, 30001, "", 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	aliceDisabledFwd, err := r.CreateForwardTx(10, "diag_alice", "alice-disabled-tun", disabledTunnel.ID, "192.0.2.11:443", "round", now, 1, []int64{nodeID}, 30002, "", 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	aliceIncompleteFwd, err := r.CreateForwardTx(10, "diag_alice", "alice-incomplete-tun", incompleteTunnel.ID, "192.0.2.12:443", "round", now, 1, []int64{nodeID}, 30003, "", 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	aliceUnsafeFwd, err := r.CreateForwardTx(10, "diag_alice", "alice-unsafe", activeTunnelID, "127.0.0.1:80", "round", now, 1, []int64{nodeID}, 30004, "", 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}

	// Admin forward with >64 targets (hits resolveDiagnosisTargets upper bound).
	manyTargets := make([]string, 0, maxForwardResolvedIPs+1)
	for i := 0; i <= maxForwardResolvedIPs; i++ {
		manyTargets = append(manyTargets, "192.0.2.10:"+strconv.Itoa(1000+i))
	}
	adminTooManyTargetsFwd, err := r.CreateForwardTx(1, "admin_user", "admin-many", activeTunnelID, strings.Join(manyTargets, ","), "round", now, 1, []int64{nodeID}, 30005, "", 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}

	adminTok, err := authtest.Session(r, 1, secret)
	if err != nil {
		t.Fatal(err)
	}
	aliceTok, err := authtest.Session(r, 10, secret)
	if err != nil {
		t.Fatal(err)
	}
	bobTok, err := authtest.Session(r, 11, secret)
	if err != nil {
		t.Fatal(err)
	}

	assertSameError := func(t *testing.T, tok string, normalPath, streamPath string, body map[string]any, actorID int64, wantCode int, wantSubstr string) {
		t.Helper()
		normalRes := postJSON(t, router, tok, normalPath, body)
		streamRes := postJSON(t, router, tok, streamPath, body)
		if normalRes.Code != wantCode || !strings.Contains(normalRes.Msg, wantSubstr) {
			t.Fatalf("%s got code=%d msg=%q, want code=%d containing %q", normalPath, normalRes.Code, normalRes.Msg, wantCode, wantSubstr)
		}
		if streamRes.Code != normalRes.Code || streamRes.Msg != normalRes.Msg {
			t.Fatalf("mismatch between normal (%d %q) and stream (%d %q)", normalRes.Code, normalRes.Msg, streamRes.Code, streamRes.Msg)
		}
		if got := h.diagnosisInFlightCount(actorID); got != 0 {
			t.Fatalf("expected diagnosis slot released for user %d, got inFlight=%d", actorID, got)
		}
	}

	t.Run("cross-user forward access denied identically", func(t *testing.T) {
		assertSameError(t, bobTok, "/api/v1/forward/diagnose", "/api/v1/forward/diagnose/stream",
			map[string]any{"forwardId": aliceActiveFwd}, 11, -1, "转发不存在")
	})

	t.Run("disabled tunnel rejected identically for normal user", func(t *testing.T) {
		assertSameError(t, aliceTok, "/api/v1/forward/diagnose", "/api/v1/forward/diagnose/stream",
			map[string]any{"forwardId": aliceDisabledFwd}, 10, -1, "隧道已禁用，无法诊断转发")
	})

	t.Run("incomplete tunnel returns client error code -1 on forward diagnose", func(t *testing.T) {
		assertSameError(t, aliceTok, "/api/v1/forward/diagnose", "/api/v1/forward/diagnose/stream",
			map[string]any{"forwardId": aliceIncompleteFwd}, 10, -1, "隧道配置不完整")
	})

	t.Run("unsafe private target returns client error code -1 for normal user", func(t *testing.T) {
		assertSameError(t, aliceTok, "/api/v1/forward/diagnose", "/api/v1/forward/diagnose/stream",
			map[string]any{"forwardId": aliceUnsafeFwd}, 10, -1, "不允许指向本机")
	})

	t.Run("too many targets returns client error code -1", func(t *testing.T) {
		assertSameError(t, adminTok, "/api/v1/forward/diagnose", "/api/v1/forward/diagnose/stream",
			map[string]any{"forwardId": adminTooManyTargetsFwd}, 1, -1, "目标地址数量超过上限")
	})

	t.Run("missing tunnel rejected identically on tunnel diagnose", func(t *testing.T) {
		assertSameError(t, adminTok, "/api/v1/tunnel/diagnose", "/api/v1/tunnel/diagnose/stream",
			map[string]any{"tunnelId": 999999}, 1, -1, "隧道不存在")
	})

	t.Run("incomplete tunnel rejected identically on tunnel diagnose", func(t *testing.T) {
		assertSameError(t, adminTok, "/api/v1/tunnel/diagnose", "/api/v1/tunnel/diagnose/stream",
			map[string]any{"tunnelId": incompleteTunnel.ID}, 1, -1, "隧道配置不完整")
	})
}

func TestDiagnosisConcurrencyLimitAndSlotReleaseOnFailureAndCancel(t *testing.T) {
	router, h, r, secret := setupUsersTestRouter(t)
	now := time.Now().UnixMilli()

	if err := r.DB().Exec(`
		INSERT INTO user(id, user, pwd, role_id, exp_time, flow, flow_mib, in_flow, out_flow, flow_reset_time, num, created_time, updated_time, status)
		VALUES(20, 'diag_slot_user', '$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy', 1, ?, 10, 10240, 0, 0, 0, 5, ?, ?, 1)
	`, now+86_400_000, now, now).Error; err != nil {
		t.Fatal(err)
	}
	nodeID := seedRelayTargetNode(t, r, "diag-slot-node", "198.51.100.30")
	tunnelID := seedTunnelForNftables(t, h, "diag-slot-tunnel", nodeID)
	if err := r.DB().Create(&model.UserTunnel{UserID: 20, TunnelID: tunnelID, Flow: 10, FlowMiB: 10240, Num: 5, Status: 1}).Error; err != nil {
		t.Fatal(err)
	}
	fwdID, err := r.CreateForwardTx(20, "diag_slot_user", "slot-fwd", tunnelID, "192.0.2.30:443", "round", now, 1, []int64{nodeID}, 30006, "", 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}

	adminTok, err := authtest.Session(r, 1, secret)
	if err != nil {
		t.Fatal(err)
	}
	userTok, err := authtest.Session(r, 20, secret)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("rate limit 429 matches across normal and stream", func(t *testing.T) {
		for i := 0; i < maxConcurrentDiagnosisPerUser; i++ {
			if !h.acquireDiagnosisSlot(20, 1) {
				t.Fatalf("failed to pre-fill slot %d", i+1)
			}
		}
		defer func() {
			for i := 0; i < maxConcurrentDiagnosisPerUser; i++ {
				h.releaseDiagnosisSlot(20)
			}
		}()

		normalRes := postJSON(t, router, userTok, "/api/v1/forward/diagnose", map[string]any{"forwardId": fwdID})
		streamRes := postJSON(t, router, userTok, "/api/v1/forward/diagnose/stream", map[string]any{"forwardId": fwdID})
		if normalRes.Code != 429 || streamRes.Code != 429 || normalRes.Msg != streamRes.Msg {
			t.Fatalf("expected matching 429, got normal=%+v stream=%+v", normalRes, streamRes)
		}
	})

	t.Run("tunnel rate limit 429 matches across normal and stream", func(t *testing.T) {
		for i := 0; i < maxConcurrentDiagnosisAdmin; i++ {
			if !h.acquireDiagnosisSlot(1, 0) {
				t.Fatalf("failed to pre-fill admin slot %d", i+1)
			}
		}
		defer func() {
			for i := 0; i < maxConcurrentDiagnosisAdmin; i++ {
				h.releaseDiagnosisSlot(1)
			}
		}()

		normalRes := postJSON(t, router, adminTok, "/api/v1/tunnel/diagnose", map[string]any{"tunnelId": tunnelID})
		streamRes := postJSON(t, router, adminTok, "/api/v1/tunnel/diagnose/stream", map[string]any{"tunnelId": tunnelID})
		if normalRes.Code != 429 || streamRes.Code != 429 || normalRes.Msg != streamRes.Msg {
			t.Fatalf("expected matching 429, got normal=%+v stream=%+v", normalRes, streamRes)
		}
	})

	t.Run("non-flusher writer returns stream unsupported sentinel and releases slot", func(t *testing.T) {
		withClaims := func(req *http.Request, userID int64, roleID int) *http.Request {
			ctx := context.WithValue(req.Context(), middleware.ClaimsContextKey, auth.Claims{
				Sub:    strconv.FormatInt(userID, 10),
				RoleID: roleID,
			})
			return req.WithContext(ctx)
		}

		fw := newNonFlusherResponseWriter()
		fReq := withClaims(httptest.NewRequest(http.MethodPost, "/api/v1/forward/diagnose/stream", bytes.NewBufferString(`{"forwardId":`+strconv.FormatInt(fwdID, 10)+`}`)), 20, 1)
		h.forwardDiagnoseStream(fw, fReq)
		var fOut response.R
		if err := json.NewDecoder(&fw.body).Decode(&fOut); err != nil {
			t.Fatalf("decode forward stream error: %v", err)
		}
		if fOut.Code != -1 || fOut.Msg != errDiagnosisStreamUnsupported.Error() {
			t.Fatalf("unexpected forward non-flusher response: %+v", fOut)
		}
		if got := h.diagnosisInFlightCount(20); got != 0 {
			t.Fatalf("expected user 20 slot released, got %d", got)
		}

		tw := newNonFlusherResponseWriter()
		tReq := withClaims(httptest.NewRequest(http.MethodPost, "/api/v1/tunnel/diagnose/stream", bytes.NewBufferString(`{"tunnelId":`+strconv.FormatInt(tunnelID, 10)+`}`)), 1, 0)
		h.tunnelDiagnoseStream(tw, tReq)
		var tOut response.R
		if err := json.NewDecoder(&tw.body).Decode(&tOut); err != nil {
			t.Fatalf("decode tunnel stream error: %v", err)
		}
		if tOut.Code != -1 || tOut.Msg != errDiagnosisStreamUnsupported.Error() {
			t.Fatalf("unexpected tunnel non-flusher response: %+v", tOut)
		}
		if got := h.diagnosisInFlightCount(1); got != 0 {
			t.Fatalf("expected admin 1 slot released, got %d", got)
		}
	})

	t.Run("canceled context releases concurrency slot on both normal and stream", func(t *testing.T) {
		for _, tc := range []struct {
			path string
			tok  string
			body string
			uid  int64
		}{
			{"/api/v1/forward/diagnose", userTok, `{"forwardId":` + strconv.FormatInt(fwdID, 10) + `}`, 20},
			{"/api/v1/forward/diagnose/stream", userTok, `{"forwardId":` + strconv.FormatInt(fwdID, 10) + `}`, 20},
			{"/api/v1/tunnel/diagnose", adminTok, `{"tunnelId":` + strconv.FormatInt(tunnelID, 10) + `}`, 1},
			{"/api/v1/tunnel/diagnose/stream", adminTok, `{"tunnelId":` + strconv.FormatInt(tunnelID, 10) + `}`, 1},
		} {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body)).WithContext(ctx)
			authtest.Browser(req, tc.tok)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if got := h.diagnosisInFlightCount(tc.uid); got != 0 {
				t.Fatalf("%s left diagnosis slot unreleased for user %d: %d", tc.path, tc.uid, got)
			}
		}
	})
}

func TestDiagnosisStorageErrorsAreSanitizedOnNormalAndStreamEndpoints(t *testing.T) {
	router, h, r, secret := setupUsersTestRouter(t)
	now := time.Now().UnixMilli()

	if err := r.DB().Exec(`
		INSERT INTO user(id, user, pwd, role_id, exp_time, flow, flow_mib, in_flow, out_flow, flow_reset_time, num, created_time, updated_time, status)
		VALUES(30, 'diag_db_user', '$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy', 1, ?, 10, 10240, 0, 0, 0, 5, ?, ?, 1)
	`, now+86_400_000, now, now).Error; err != nil {
		t.Fatal(err)
	}
	nodeID := seedRelayTargetNode(t, r, "diag-db-node", "198.51.100.40")
	tunnelID := seedTunnelForNftables(t, h, "diag-db-tunnel", nodeID)
	if err := r.DB().Create(&model.UserTunnel{UserID: 30, TunnelID: tunnelID, Flow: 10, FlowMiB: 10240, Num: 5, Status: 1}).Error; err != nil {
		t.Fatal(err)
	}
	fwdID, err := r.CreateForwardTx(30, "diag_db_user", "db-err-fwd", tunnelID, "192.0.2.40:443", "round", now, 1, []int64{nodeID}, 30009, "", 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}

	adminTok, err := authtest.Session(r, 1, secret)
	if err != nil {
		t.Fatal(err)
	}
	userTok, err := authtest.Session(r, 30, secret)
	if err != nil {
		t.Fatal(err)
	}

	assertSanitizedInternalError := func(t *testing.T, tok, path string, body map[string]any, actorID int64) {
		t.Helper()
		res := postJSON(t, router, tok, path, body)
		if res.Code != -2 || res.Msg != response.InternalErrorMessage {
			t.Fatalf("%s expected sanitized internal error (-2 %q), got code=%d msg=%q", path, response.InternalErrorMessage, res.Code, res.Msg)
		}
		lower := strings.ToLower(res.Msg)
		for _, leaked := range []string{"sql", "no such table", "tunnel", "forward"} {
			if strings.Contains(lower, leaked) {
				t.Fatalf("%s leaked internal keyword %q in msg=%q", path, leaked, res.Msg)
			}
		}
		if got := h.diagnosisInFlightCount(actorID); got != 0 {
			t.Fatalf("%s leaked diagnosis concurrency slot for user %d: %d", path, actorID, got)
		}
	}

	withBrokenTable := func(t *testing.T, table string, fn func()) {
		t.Helper()
		broken := table + "_broken_diag_test"
		if err := r.DB().Exec("ALTER TABLE " + table + " RENAME TO " + broken).Error; err != nil {
			t.Fatalf("rename %s: %v", table, err)
		}
		t.Cleanup(func() {
			_ = r.DB().Exec("ALTER TABLE " + broken + " RENAME TO " + table).Error
		})
		fn()
		if err := r.DB().Exec("ALTER TABLE " + broken + " RENAME TO " + table).Error; err != nil {
			t.Fatalf("restore %s: %v", table, err)
		}
	}

	t.Run("normal user tunnel query failure is sanitized on both forward endpoints", func(t *testing.T) {
		withBrokenTable(t, "tunnel", func() {
			assertSanitizedInternalError(t, userTok, "/api/v1/forward/diagnose", map[string]any{"forwardId": fwdID}, 30)
			assertSanitizedInternalError(t, userTok, "/api/v1/forward/diagnose/stream", map[string]any{"forwardId": fwdID}, 30)
			assertSanitizedInternalError(t, adminTok, "/api/v1/tunnel/diagnose", map[string]any{"tunnelId": tunnelID}, 1)
			assertSanitizedInternalError(t, adminTok, "/api/v1/tunnel/diagnose/stream", map[string]any{"tunnelId": tunnelID}, 1)
		})
	})

	t.Run("normal user quota query failure is not misclassified as client error", func(t *testing.T) {
		withBrokenTable(t, "user_tunnel", func() {
			assertSanitizedInternalError(t, userTok, "/api/v1/forward/diagnose", map[string]any{"forwardId": fwdID}, 30)
			assertSanitizedInternalError(t, userTok, "/api/v1/forward/diagnose/stream", map[string]any{"forwardId": fwdID}, 30)
		})
	})

	t.Run("chain lookup failure after lease acquisition releases slot and sanitizes error", func(t *testing.T) {
		withBrokenTable(t, "chain_tunnel", func() {
			assertSanitizedInternalError(t, userTok, "/api/v1/forward/diagnose", map[string]any{"forwardId": fwdID}, 30)
			assertSanitizedInternalError(t, userTok, "/api/v1/forward/diagnose/stream", map[string]any{"forwardId": fwdID}, 30)
			assertSanitizedInternalError(t, adminTok, "/api/v1/tunnel/diagnose", map[string]any{"tunnelId": tunnelID}, 1)
			assertSanitizedInternalError(t, adminTok, "/api/v1/tunnel/diagnose/stream", map[string]any{"tunnelId": tunnelID}, 1)
		})
	})
}
