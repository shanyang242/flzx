package socket

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"runtime"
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

func TestBuildWebSocketCandidatesNeverDowngrades(t *testing.T) {
	for _, tc := range []struct{ addr, preferred, scheme string }{
		{"panel.example.com:443", "", "wss"},
		{"panel.example.com:443", "ws", "wss"},
		{"https://panel.example.com:443/path?q=1", "ws", "wss"},
		{"wss://panel.example.com:443", "ws", "wss"},
		{"http://panel.example.com:6365", "", "ws"},
		{"ws://panel.example.com:6365", "wss", "ws"},
	} {
		candidates := buildWebSocketCandidates(tc.addr, "a&b", "test", 1, 0, 1, tc.preferred)
		if len(candidates) != 1 || !strings.HasPrefix(candidates[0], tc.scheme+"://panel.example.com:") || !strings.Contains(candidates[0], "secret=a%26b") {
			t.Fatalf("%s: unexpected candidates %v", tc.addr, candidates)
		}
	}
}

func TestDialWebSocketDoesNotDowngradeAfterTLSFailure(t *testing.T) {
	orig := wsDial
	defer func() { wsDial = orig }()
	for _, addr := range []string{"https://panel.example.com:443", "panel.example.com:443"} {
		var attempts []string
		wsDial = func(_ *websocket.Dialer, raw string) (*websocket.Conn, *http.Response, error) {
			attempts = append(attempts, raw)
			return nil, nil, errors.New("tls certificate rejected")
		}
		candidates := buildWebSocketCandidates(addr, "test-secret", "test", 1, 0, 1, "ws")
		conn, _, err := dialWebSocketWithFallback(&websocket.Dialer{}, candidates)
		if err == nil || conn != nil || len(attempts) != 1 || !strings.HasPrefix(attempts[0], "wss://") {
			t.Fatalf("unexpected TLS failure handling: %v %v", attempts, err)
		}
	}
}

func TestDetectWebSocketScheme(t *testing.T) {
	if detectWebSocketScheme("wss://panel.example.com/system-info") != "wss" {
		t.Fatalf("expected wss detection")
	}
	if detectWebSocketScheme("ws://panel.example.com/system-info") != "ws" {
		t.Fatalf("expected ws detection")
	}
	if detectWebSocketScheme("http://panel.example.com/system-info") != "" {
		t.Fatalf("expected empty detection for non-websocket scheme")
	}
}

func TestSanitizeWebSocketURL(t *testing.T) {
	raw := "wss://panel.example.com/system-info?type=1&secret=abc&version=2.0.2"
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

func TestAgentUpgradeRestartScriptStopsLegacyGostService(t *testing.T) {
	script := buildAgentRestartScript("/tmp/flux_agent.new", "/etc/flux_agent/flux_agent")

	if !strings.Contains(script, "systemctl stop flux_agent") {
		t.Fatalf("expected script to stop flux_agent, got %s", script)
	}
	if !strings.Contains(script, "mv '/tmp/flux_agent.new' '/etc/flux_agent/flux_agent'") {
		t.Fatalf("expected script to replace the flux_agent binary, got %s", script)
	}
	if !strings.Contains(script, "systemctl stop gost") {
		t.Fatalf("expected script to stop the legacy gost service, got %s", script)
	}
	if !strings.Contains(script, "systemctl disable gost") {
		t.Fatalf("expected script to disable the legacy gost service, got %s", script)
	}
	if !strings.Contains(script, "rm -f /usr/local/bin/gost") {
		t.Fatalf("expected script to remove the legacy gost binary, got %s", script)
	}
	if !strings.Contains(script, "WorkingDirectory=/etc/gost") {
		t.Fatalf("expected script to scope cleanup to the legacy FLVX gost service definition, got %s", script)
	}
	if !strings.Contains(script, "systemctl start flux_agent") {
		t.Fatalf("expected script to restart flux_agent, got %s", script)
	}
	if strings.Contains(script, "systemctl stop flux_agent && systemctl stop gost 2>/dev/null || true") {
		t.Fatalf("expected legacy gost cleanup fallback to be scoped, got %s", script)
	}
	if runtime.GOARCH == "" {
		t.Fatalf("unexpected empty runtime arch")
	}
}

func TestStartWebSocketReporterWithConfigPreservesProtocolDefaultsWithoutConfigFile(t *testing.T) {
	origDial := wsDial
	defer func() { wsDial = origDial }()

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWD)
	})
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatalf("change working directory: %v", err)
	}

	urls := make(chan string, 1)
	wsDial = func(_ *websocket.Dialer, rawURL string) (*websocket.Conn, *http.Response, error) {
		select {
		case urls <- rawURL:
		default:
		}
		return nil, nil, errors.New("dial failed")
	}

	reporter := StartWebSocketReporterWithConfig("panel.example.com:443", "abc", 1, 0, 1, "2.0.2")
	defer reporter.Stop()

	select {
	case rawURL := <-urls:
		if !strings.Contains(rawURL, "http=1&tls=0&socks=1") {
			t.Fatalf("expected reconnect URL to preserve startup protocol values, got %s", rawURL)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for websocket dial")
	}
}

func TestStartWebSocketReporterWithConfigLogsSanitizedURL(t *testing.T) {
	origDial := wsDial
	defer func() { wsDial = origDial }()

	ready := make(chan struct{}, 1)
	wsDial = func(_ *websocket.Dialer, rawURL string) (*websocket.Conn, *http.Response, error) {
		select {
		case ready <- struct{}{}:
		default:
		}
		return nil, nil, errors.New("dial failed")
	}

	output := captureStdout(t, func() {
		reporter := StartWebSocketReporterWithConfig("panel.example.com:443", "abc123", 1, 0, 1, "2.0.2")
		select {
		case <-ready:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for websocket dial")
		}
		reporter.Stop()
	})

	if strings.Contains(output, "secret=abc123") {
		t.Fatalf("expected logged websocket URL to mask the node secret, got %s", output)
	}
	if !strings.Contains(output, "secret=%2A%2A%2A") {
		t.Fatalf("expected logged websocket URL to include masked secret, got %s", output)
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
