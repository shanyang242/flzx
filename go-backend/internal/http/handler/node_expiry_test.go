package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-backend/internal/authtest"
	"go-backend/internal/http/response"
)

func postRawJSON(t *testing.T, router http.Handler, token, path, rawBody string) response.R {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(rawBody))
	req.Header.Set("Content-Type", "application/json")
	authtest.Browser(req, token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var out response.R
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode response (%s): %v body=%s", path, err, rec.Body.String())
	}
	return out
}

func TestNodeCreateExpiryTimeValidation(t *testing.T) {
	router, r := setupConfigAccessTestRouter(t)
	adminToken := mustConfigSession(t, r, 1)

	invalidBodies := []struct {
		name string
		body string
	}{
		{"invalid_string", `{"name":"bad-str","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":"invalid"}`},
		{"empty_string", `{"name":"bad-empty","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":""}`},
		{"negative", `{"name":"bad-neg","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":-1}`},
		{"past_form_limit", `{"name":"bad-date","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":253402300800000}`},
		{"max_int64", `{"name":"bad-max","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":9223372036854775807}`},
		{"overflow_int64", `{"name":"bad-overflow","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":9223372036854775808}`},
		{"fractional", `{"name":"bad-frac","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":1900000000000.5}`},
		{"boolean", `{"name":"bad-bool","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":true}`},
	}

	for _, tc := range invalidBodies {
		t.Run(tc.name, func(t *testing.T) {
			res := postRawJSON(t, router, adminToken, "/api/v1/node/create", tc.body)
			if res.Code == 0 {
				t.Fatalf("expected error for %s, got code=0", tc.name)
			}
			nodes, err := r.ListNodes()
			if err != nil {
				t.Fatalf("list nodes: %v", err)
			}
			if len(nodes) != 0 {
				t.Fatalf("expected 0 nodes persisted on invalid input %s, got %d", tc.name, len(nodes))
			}
		})
	}

	validCases := []struct {
		name      string
		body      string
		wantValid bool
		wantMs    int64
	}{
		{"positive_ms", `{"name":"n-valid","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":1900000000000}`, true, 1900000000000},
		{"max_form_date", `{"name":"n-max","serverIp":"192.0.2.2","port":"30000-30010","expiryTime":253402300799999}`, true, 253402300799999},
		{"numeric_string", `{"name":"n-str","serverIp":"192.0.2.6","port":"30000-30010","expiryTime":"1900000000000"}`, true, 1900000000000},
		{"explicit_zero", `{"name":"n-zero","serverIp":"192.0.2.3","port":"30000-30010","expiryTime":0}`, false, 0},
		{"explicit_null", `{"name":"n-null","serverIp":"192.0.2.4","port":"30000-30010","expiryTime":null}`, false, 0},
		{"omitted", `{"name":"n-omit","serverIp":"192.0.2.5","port":"30000-30010"}`, false, 0},
	}

	for i, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			res := postRawJSON(t, router, adminToken, "/api/v1/node/create", tc.body)
			if res.Code != 0 {
				t.Fatalf("expected code=0 for %s, got code=%d msg=%q", tc.name, res.Code, res.Msg)
			}
			node, err := r.GetNodeByID(int64(i + 1))
			if err != nil || node == nil {
				t.Fatalf("get created node %d: node=%+v err=%v", i+1, node, err)
			}
			if node.ExpiryTime.Valid != tc.wantValid || (tc.wantValid && node.ExpiryTime.Int64 != tc.wantMs) {
				t.Fatalf("unexpected expiryTime for %s: got %+v, want valid=%v ms=%d", tc.name, node.ExpiryTime, tc.wantValid, tc.wantMs)
			}
		})
	}
}

func TestNodeUpdateExpiryTimeStrictAndPreservesOmitted(t *testing.T) {
	router, r := setupConfigAccessTestRouter(t)
	adminToken := mustConfigSession(t, r, 1)

	createRes := postRawJSON(t, router, adminToken, "/api/v1/node/create",
		`{"name":"review","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":1900000000000}`)
	if createRes.Code != 0 {
		t.Fatalf("create node failed: code=%d msg=%q", createRes.Code, createRes.Msg)
	}

	assertExpiry := func(wantValid bool, wantMs int64) {
		t.Helper()
		node, err := r.GetNodeByID(1)
		if err != nil || node == nil {
			t.Fatalf("get node: node=%+v err=%v", node, err)
		}
		if node.ExpiryTime.Valid != wantValid || (wantValid && node.ExpiryTime.Int64 != wantMs) {
			t.Fatalf("got ExpiryTime=%+v, want valid=%v ms=%d", node.ExpiryTime, wantValid, wantMs)
		}
	}
	assertExpiry(true, 1900000000000)

	invalidUpdates := []struct {
		name string
		body string
	}{
		{"invalid_string", `{"id":1,"name":"review","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":"invalid"}`},
		{"empty_string", `{"id":1,"name":"review","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":""}`},
		{"negative", `{"id":1,"name":"review","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":-100}`},
		{"past_form_limit", `{"id":1,"name":"review","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":"253402300800000"}`},
		{"overflow_int64", `{"id":1,"name":"review","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":9223372036854775808}`},
		{"fractional", `{"id":1,"name":"review","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":12.34}`},
		{"array", `{"id":1,"name":"review","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":[]}`},
	}

	for _, tc := range invalidUpdates {
		t.Run(tc.name, func(t *testing.T) {
			res := postRawJSON(t, router, adminToken, "/api/v1/node/update", tc.body)
			if res.Code == 0 {
				t.Fatalf("expected error for %s, got code=0", tc.name)
			}
			assertExpiry(true, 1900000000000)
		})
	}

	// Omitted expiryTime on update preserves existing date.
	omitRes := postRawJSON(t, router, adminToken, "/api/v1/node/update",
		`{"id":1,"name":"review-renamed","serverIp":"192.0.2.1","port":"30000-30010"}`)
	if omitRes.Code != 0 {
		t.Fatalf("omitted expiryTime update failed: code=%d msg=%q", omitRes.Code, omitRes.Msg)
	}
	assertExpiry(true, 1900000000000)

	// Valid positive timestamp updates date.
	updRes := postRawJSON(t, router, adminToken, "/api/v1/node/update",
		`{"id":1,"name":"review-renamed","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":1950000000000}`)
	if updRes.Code != 0 {
		t.Fatalf("valid expiryTime update failed: code=%d msg=%q", updRes.Code, updRes.Msg)
	}
	assertExpiry(true, 1950000000000)

	// Explicit 0 clears date.
	zeroRes := postRawJSON(t, router, adminToken, "/api/v1/node/update",
		`{"id":1,"name":"review-renamed","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":0}`)
	if zeroRes.Code != 0 {
		t.Fatalf("explicit 0 clear failed: code=%d msg=%q", zeroRes.Code, zeroRes.Msg)
	}
	assertExpiry(false, 0)

	// Set again and clear with explicit null.
	setAgain := postRawJSON(t, router, adminToken, "/api/v1/node/update",
		`{"id":1,"name":"review-renamed","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":1960000000000}`)
	if setAgain.Code != 0 {
		t.Fatalf("set expiryTime again failed: code=%d msg=%q", setAgain.Code, setAgain.Msg)
	}
	assertExpiry(true, 1960000000000)

	nullRes := postRawJSON(t, router, adminToken, "/api/v1/node/update",
		`{"id":1,"name":"review-renamed","serverIp":"192.0.2.1","port":"30000-30010","expiryTime":null}`)
	if nullRes.Code != 0 {
		t.Fatalf("explicit null clear failed: code=%d msg=%q", nullRes.Code, nullRes.Msg)
	}
	assertExpiry(false, 0)
}

func TestNodeEditOnlyReopensReminderWhenScheduleChanges(t *testing.T) {
	router, r := setupConfigAccessTestRouter(t)
	token := mustConfigSession(t, r, 1)
	post := func(path, body string) {
		t.Helper()
		if res := postRawJSON(t, router, token, "/api/v1/node/"+path, body); res.Code != 0 {
			t.Fatalf("%s failed: %s", path, res.Msg)
		}
	}
	post("create", `{"name":"edge","serverIp":"192.0.2.1","expiryTime":1900000000000,"renewalCycle":"year"}`)

	for _, tc := range []struct {
		edit string
		want int
	}{
		{`{"id":1,"name":"renamed"}`, 1},
		{`{"id":1,"remark":"new","expiryTime":"1900000000000","renewalCycle":"12m"}`, 1},
		{`{"id":1,"expiryTime":1910000000000}`, 0},
		{`{"id":1,"renewalCycle":"month"}`, 0},
		{`{"id":1,"renewalCycle":null}`, 0},
		{`{"id":1,"remark":"no cycle"}`, 1},
		{`{"id":1,"expiryTime":0}`, 0},
		{`{"id":1,"expiryTime":null,"renewalCycle":""}`, 1},
	} {
		post("dismiss-expiry-reminder", `{"id":1}`)
		post("update", tc.edit)
		node, err := r.GetNodeByID(1)
		if err != nil || node == nil {
			t.Fatalf("read node: %v", err)
		}
		if node.ExpiryReminderDismissed != tc.want {
			t.Errorf("%s: dismissed=%d, want %d", tc.edit, node.ExpiryReminderDismissed, tc.want)
		}
	}
}
