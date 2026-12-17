package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stdout pipe: %v", err)
	}
	os.Stdout = w
	defer func() {
		os.Stdout = orig
		_ = w.Close()
		_ = r.Close()
	}()

	fn()

	_ = w.Close()

	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	return buf.String()
}

func TestBareIPv6ReporterAddress(t *testing.T) {
	got, err := buildWebSocketURL("2001:db8::1", "test")
	if err != nil || got != "wss://[2001:db8::1]/system-info?type=1&version=test" {
		t.Fatalf("url=%q err=%v", got, err)
	}
}

func TestBuildWebSocketURLRequiresTLS(t *testing.T) {
	for _, addr := range []string{
		"panel.example.com:443",
		"https://panel.example.com:443/path?q=1",
		"wss://panel.example.com:443",
	} {
		got, err := buildWebSocketURL(addr, "test")
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", addr, err)
		}
		if !strings.HasPrefix(got, "wss://panel.example.com:") || strings.Contains(got, "secret=") {
			t.Fatalf("%s: unexpected url %q", addr, got)
		}
	}

	for _, bad := range []string{
		"",
		"http://panel.example.com:6365",
		"ws://panel.example.com:6365",
		"ftp://panel.example.com:6365",
	} {
		if got, err := buildWebSocketURL(bad, "test"); err == nil {
			t.Fatalf("%q: expected cleartext/invalid scheme to be rejected, got %q", bad, got)
		}
	}
}

func TestConnectDoesNotDowngradeAfterTLSFailure(t *testing.T) {
	orig := wsDial
	defer func() { wsDial = orig }()
	for _, addr := range []string{"https://panel.example.com:443", "panel.example.com:443"} {
		var attempts []string
		var gotHeaders []http.Header
		wsDial = func(_ *websocket.Dialer, raw string, header http.Header) (*websocket.Conn, *http.Response, error) {
			attempts = append(attempts, raw)
			gotHeaders = append(gotHeaders, header.Clone())
			return nil, nil, errors.New("tls certificate rejected")
		}
		reporter := NewWebSocketReporter(addr, "test-secret")
		err := reporter.connect()
		if err == nil || len(attempts) != 1 || !strings.HasPrefix(attempts[0], "wss://") {
			t.Fatalf("unexpected TLS failure handling: %v %v", attempts, err)
		}
		if len(gotHeaders) != 1 || gotHeaders[0].Get("Authorization") != "test-secret" {
			t.Fatalf("expected secret in Authorization header, got %v", gotHeaders)
		}
	}

	// Cleartext addresses fail before dialing anything.
	var dialed int
	wsDial = func(_ *websocket.Dialer, _ string, _ http.Header) (*websocket.Conn, *http.Response, error) {
		dialed++
		return nil, nil, nil
	}
	if err := NewWebSocketReporter("http://panel.example.com:6365", "test-secret").connect(); err == nil || dialed != 0 {
		t.Fatalf("expected cleartext http:// to be rejected before dial, err=%v dialed=%d", err, dialed)
	}
}

func TestSanitizeWebSocketURL(t *testing.T) {
	raw := "wss://panel.example.com/system-info?type=1&secret=abc&version=0.1.0"
	sanitized := sanitizeWebSocketURL(raw)

	if strings.Contains(sanitized, "secret=abc") {
		t.Fatalf("expected secret to be masked, got %s", sanitized)
	}
	if !strings.Contains(sanitized, "secret=%2A%2A%2A") {
		t.Fatalf("expected masked secret in url, got %s", sanitized)
	}
}

func TestNewWebSocketReporterUsesReducedMetricInterval(t *testing.T) {
	reporter := NewWebSocketReporter("panel.example.com:443", "abc")

	if reporter.pingInterval != defaultMetricReportInterval {
		t.Fatalf("expected metric interval %s, got %s", defaultMetricReportInterval, reporter.pingInterval)
	}
}

func TestFormatWebSocketDialErrorIncludesHTTPStatus(t *testing.T) {
	err := errors.New("websocket: bad handshake")
	resp := &http.Response{
		Status: "403 Forbidden",
		Body:   io.NopCloser(strings.NewReader("forbidden")),
	}

	msg := formatWebSocketDialError(err, resp)
	if !strings.Contains(msg, "HTTP 403 Forbidden") {
		t.Fatalf("expected status in message, got %s", msg)
	}
	if !strings.Contains(msg, "forbidden") {
		t.Fatalf("expected response body in message, got %s", msg)
	}
}

func TestStartWebSocketReporterSendsSecretInHeaderNotURLOrLogs(t *testing.T) {
	origDial := wsDial
	defer func() { wsDial = origDial }()

	ready := make(chan struct{}, 1)
	var dialedURL string
	var dialedHeader http.Header
	wsDial = func(_ *websocket.Dialer, rawURL string, header http.Header) (*websocket.Conn, *http.Response, error) {
		dialedURL = rawURL
		dialedHeader = header.Clone()
		select {
		case ready <- struct{}{}:
		default:
		}
		return nil, nil, errors.New("dial failed")
	}

	output := captureStdout(t, func() {
		reporter := StartWebSocketReporter("panel.example.com:443", "abc123", "0.1.0")
		select {
		case <-ready:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for websocket dial")
		}
		reporter.Stop()
	})

	if strings.Contains(dialedURL, "abc123") || strings.Contains(dialedURL, "secret=") {
		t.Fatalf("expected secret not in websocket URL, got %s", dialedURL)
	}
	if dialedHeader.Get("X-Node-Secret") != "abc123" || dialedHeader.Get("Authorization") != "abc123" {
		t.Fatalf("expected secret in websocket headers, got %v", dialedHeader)
	}
	if strings.Contains(output, "abc123") {
		t.Fatalf("expected node secret never in stdout logs, got %s", output)
	}
}

func TestRouteCommandLogsSummaryWithoutForwardConfig(t *testing.T) {
	reporter := NewWebSocketReporter("wss://panel.example.com/system-info?type=1", "node-secret")
	cmd := CommandMessage{
		Type:      "KernelApply",
		RequestId: "req-42",
		Data: map[string]interface{}{
			"type": "invalid-kernel",
			"files": []map[string]interface{}{
				{"name": "config.toml", "content": `remote = "secret.internal.example:8443"`},
			},
		},
	}

	output := captureStdout(t, func() {
		reporter.routeCommand(context.Background(), cmd)
	})

	if !strings.Contains(output, "type=KernelApply") || !strings.Contains(output, "requestId=req-42") {
		t.Fatalf("expected concise command summary in logs, got %s", output)
	}
	if strings.Contains(output, "secret.internal.example") || strings.Contains(output, "config.toml") {
		t.Fatalf("command payload leaked into agent logs: %s", output)
	}
}

func TestCollectSystemInfoReportsCapacity(t *testing.T) {
	info := (&WebSocketReporter{}).collectSystemInfo()
	if info.CPUCores <= 0 {
		t.Fatalf("cpu_cores = %d", info.CPUCores)
	}
	if info.MemTotal == 0 || info.MemUsed > info.MemTotal {
		t.Fatalf("memory = %d / %d", info.MemUsed, info.MemTotal)
	}
	if info.DiskTotal == 0 || info.DiskUsed > info.DiskTotal {
		t.Fatalf("disk = %d / %d", info.DiskUsed, info.DiskTotal)
	}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"cpu_cores"`, `"mem_used"`, `"mem_total"`, `"disk_used"`, `"disk_total"`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("report lacks %s: %s", key, raw)
		}
	}
}

func TestEncryptPayloadFailsClosedWithoutCrypto(t *testing.T) {
	reporter := NewWebSocketReporter("panel.example.com:443", "")
	if _, err := reporter.encryptPayload([]byte(`{"type":"metric"}`)); err == nil {
		t.Fatal("expected encryptPayload to fail closed when aesCrypto is nil")
	}
	if err := reporter.connect(); err == nil {
		t.Fatal("expected connect to fail closed when secret/crypto is empty")
	}
}

func TestHandleReceivedMessageRejectsPlaintextCommands(t *testing.T) {
	reporter := NewWebSocketReporter("panel.example.com:443", "strict-secret")
	plainCmd := []byte(`{"type":"TcpPing","requestId":"plain-1","data":{"ip":"127.0.0.1","port":80}}`)
	reporter.handleReceivedMessage(websocket.TextMessage, plainCmd)
	if got := len(reporter.tcpPingQueue); got != 0 {
		t.Fatalf("plaintext command was enqueued instead of rejected: queue len=%d", got)
	}
}

func TestEnqueueTCPPingCapsExcessiveTimeoutBudget(t *testing.T) {
	reporter := NewWebSocketReporter("panel.example.com:443", "strict-secret")
	defer reporter.Stop()
	before := time.Now()
	reporter.enqueueTCPPing(CommandMessage{
		Type:      "TcpPing",
		RequestId: "huge-budget",
		TimeoutMS: int64((24 * time.Hour) / time.Millisecond),
	})
	select {
	case task := <-reporter.tcpPingQueue:
		defer task.cancel()
		deadline, ok := task.ctx.Deadline()
		if !ok {
			t.Fatal("expected queued task to have a deadline")
		}
		if remaining := deadline.Sub(before); remaining > maxTCPPingBudget+time.Second {
			t.Fatalf("timeout budget was not capped: got %v > %v", remaining, maxTCPPingBudget)
		}
	default:
		t.Fatal("expected task to be queued")
	}
}
