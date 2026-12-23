package kernel

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeKernel prints its version, echoes the config path and then sleeps, or
// exits immediately when the config contains "crash".
const fakeKernel = `#!/bin/sh
if [ "$1" = "-v" ]; then echo "realm 2.9.6 (fake)"; exit 0; fi
echo "starting with $2"
if grep -q crash "$2"; then echo "config error"; exit 1; fi
exec sleep 300
`

func zipWith(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		hdr.SetMode(0o755)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type nftRecorder struct {
	mu      sync.Mutex
	scripts []string
	deleted []string
	listOut string
}

func stubNft(t *testing.T) *nftRecorder {
	t.Helper()
	rec := &nftRecorder{}
	oldRunner, oldAvail := nftRunner, nftAvailable
	nftRunner = func(_ context.Context, stdin string, args ...string) ([]byte, error) {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		joined := strings.Join(args, " ")
		switch {
		case joined == "-f -":
			rec.scripts = append(rec.scripts, stdin)
			return nil, nil
		case joined == "list tables":
			if len(rec.scripts) == 0 {
				return nil, nil
			}
			return []byte("table inet " + nftTable + "\n"), nil
		case strings.HasPrefix(joined, "list counters"):
			return []byte(rec.listOut), nil
		case joined == "delete table inet "+nftTable:
			rec.deleted = append(rec.deleted, nftTable)
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected nft call %q", joined)
	}
	nftAvailable = func() error { return nil }
	t.Cleanup(func() { nftRunner, nftAvailable = oldRunner, oldAvail })
	return rec
}

func serveKernel(t *testing.T, payload []byte) (*httptest.Server, *int) {
	t.Helper()
	sum := sha256.Sum256(payload)
	downloads := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/realm-test.zip":
			downloads++
			_, _ = w.Write(payload)
		case "/realm-test.zip.sha256":
			fmt.Fprintf(w, "%s  realm-test.zip\n", hex.EncodeToString(sum[:]))
		default:
			http.NotFound(w, r)
		}
	}))
	oldClient := fetchHTTPClient
	oldAllowUntrusted := allowUntrustedKernelForTest
	fetchHTTPClient = srv.Client()
	allowUntrustedKernelForTest = true
	t.Cleanup(func() {
		fetchHTTPClient = oldClient
		allowUntrustedKernelForTest = oldAllowUntrusted
		srv.Close()
	})
	return srv, &downloads
}

func applyRequest(srv *httptest.Server, config string, enabled bool) ApplyRequest {
	return ApplyRequest{
		Type:    "realm",
		Version: "2.9.6",
		Download: &Download{
			URL:         srv.URL + "/realm-{ARCH}.zip",
			ChecksumURL: srv.URL + "/realm-{ARCH}.zip.sha256",
			Archive:     "zip",
			BinName:     "realm",
			ArchMap:     map[string]string{runtime.GOARCH: "test"},
		},
		Files:   []File{{Name: "config.toml", Content: config}},
		Args:    []string{"-c", "{RUN_DIR}/config.toml"},
		Hash:    hashString(config),
		Enabled: enabled,
		Ports:   []Port{{InboundID: 7, Port: 443, Network: "tcp"}, {InboundID: 8, Port: 8388, Network: "tcp,udp"}},
	}
}

func TestManagerLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake kernel")
	}
	rec := stubNft(t)
	srv, downloads := serveKernel(t, zipWith(t, map[string]string{
		"realm":       fakeKernel,
		"../evil":     "nope",
		"LICENSE":     "x",
		"README.md":   "x",
		"sub/inner":   "flattened",
		"bad name!.x": "skipped",
	}))
	base := t.TempDir()
	m := NewManager(base)
	defer m.Shutdown()

	st, err := m.Apply(applyRequest(srv, `v = 1`, true))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !st.Running || st.Pid == 0 || st.Version != "realm 2.9.6 (fake)" {
		t.Fatalf("state after apply: %+v", st)
	}
	if *downloads != 1 {
		t.Fatalf("downloads = %d", *downloads)
	}
	binDir := filepath.Join(base, "realm", "bin", "2.9.6")
	for _, name := range []string{"realm", "inner"} {
		if _, err := os.Stat(filepath.Join(binDir, name)); err != nil {
			t.Fatalf("expected %s extracted: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(base, "realm", "bin", "evil")); err == nil {
		t.Fatal("path traversal entry escaped the bin dir")
	}
	cfg, _ := os.ReadFile(filepath.Join(base, "realm", "run", "config.toml"))
	if string(cfg) != `v = 1` {
		t.Fatalf("config = %q", cfg)
	}
	if len(rec.scripts) != 1 || !strings.Contains(rec.scripts[0], "udp dport 8388 counter name in_8_udp") {
		t.Fatalf("nft script: %v", rec.scripts)
	}

	ruleEpoch := m.nft.state.RuleEpochs[7]
	if ruleEpoch == "" {
		t.Fatal("missing counter epoch for rule 7")
	}

	// Same hash: no restart, no new nft script, no re-download.
	pid := st.Pid
	st, err = m.Apply(applyRequest(srv, `v = 1`, true))
	if err != nil || st.Pid != pid {
		t.Fatalf("unchanged apply restarted the kernel: %+v %v", st, err)
	}
	if len(rec.scripts) != 1 || *downloads != 1 {
		t.Fatalf("unchanged apply must be a no-op: scripts=%d downloads=%d", len(rec.scripts), *downloads)
	}

	// New config: restart.
	st, err = m.Apply(applyRequest(srv, `v = 2`, true))
	if err != nil || st.Pid == pid || !st.Running {
		t.Fatalf("changed apply must restart: %+v %v", st, err)
	}

	// Broken config: reported with the kernel's output, and rolled back.
	st, err = m.Apply(applyRequest(srv, `crash = true`, true))
	if err == nil || !strings.Contains(err.Error(), "config error") || !strings.Contains(err.Error(), "已恢复") {
		t.Fatalf("crashing kernel must surface its log, got %v", err)
	}
	cfg, _ = os.ReadFile(filepath.Join(base, "realm", "run", "config.toml"))
	if !st.Running || string(cfg) != `v = 2` {
		t.Fatalf("broken config must roll back: %+v %q", st, cfg)
	}
	pid = st.Pid
	if st, err = m.Apply(applyRequest(srv, `v = 2`, true)); err != nil || st.Pid != pid {
		t.Fatalf("re-applying the running config: %+v %v", st, err)
	}

	// Disable stops the process.
	st, err = m.Apply(applyRequest(srv, `v = 3`, false))
	if err != nil || st.Running {
		t.Fatalf("disabled kernel still running: %+v %v", st, err)
	}

	rec.listOut = `table inet flzx_kernel {
	counter in_7_tcp {
		packets 3 bytes 1200
	}
	counter out_7_tcp {
		packets 1 bytes 99
	}
}
table inet other {
	counter in_9_tcp {
		packets 1 bytes 5
	}
}
`
	status := m.Status("realm")
	if !status.NftAvailable || len(status.Counters) != 2 || status.Epoch == "" {
		t.Fatalf("status counters: %+v", status)
	}
	// The ports survived every apply, so both directions keep the original rule epoch.
	if status.Counters[0] != (Counter{InboundID: 7, Proto: "tcp", Dir: "in", Bytes: 1200, Epoch: ruleEpoch}) ||
		status.Counters[1] != (Counter{InboundID: 7, Proto: "tcp", Dir: "out", Bytes: 99, Epoch: ruleEpoch}) {
		t.Fatalf("unexpected counters for rule 7: %+v, want epoch %q", status.Counters, ruleEpoch)
	}
	if len(status.Kernels) != 1 || len(status.Kernels[0].Logs) == 0 {
		t.Fatalf("logs missing: %+v", status.Kernels)
	}

	// Restore on a fresh manager re-uses the installed binary.
	m2 := NewManager(base)
	defer m2.Shutdown()
	m2.Restore()
	if *downloads != 1 {
		t.Fatalf("restore must not re-download: %d", *downloads)
	}
	if st := m2.Status("").Kernels; len(st) != 1 || st[0].ConfigHash != hashString(`v = 3`) || st[0].Running {
		t.Fatalf("restored state: %+v", st)
	}
	if _, err := m2.Control("realm", "start"); err != nil {
		t.Fatalf("start: %v", err)
	}
	if st := m2.Status("").Kernels[0]; !st.Running {
		t.Fatalf("start did not run kernel: %+v", st)
	}

	// Final settlement needs the complete output for this table, including
	// the idle TCP/UDP rule omitted from the mixed-table status fixture.
	rec.listOut = `table inet flzx_kernel {
	counter in_7_tcp { packets 3 bytes 1200 }
	counter out_7_tcp { packets 1 bytes 99 }
	counter in_8_tcp { packets 0 bytes 0 }
	counter out_8_tcp { packets 0 bytes 0 }
	counter in_8_udp { packets 0 bytes 0 }
	counter out_8_udp { packets 0 bytes 0 }
}
`
	if _, err := m2.Control("realm", "remove"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, "realm")); !os.IsNotExist(err) {
		t.Fatal("remove must delete kernel files")
	}
	last := rec.scripts[len(rec.scripts)-1]
	if strings.Contains(last, "chain input") {
		t.Fatalf("after removing the only kernel the table must be dropped: %s", last)
	}
}

func TestChecksumMismatchRejected(t *testing.T) {
	stubNft(t)
	srv, _ := serveKernel(t, zipWith(t, map[string]string{"realm": fakeKernel}))
	req := applyRequest(srv, ``, true)
	req.Download.ChecksumURL = srv.URL + "/missing.sha256"
	m := NewManager(t.TempDir())
	if _, err := m.Apply(req); err == nil || !strings.Contains(err.Error(), "校验") {
		t.Fatalf("missing checksum must fail: %v", err)
	}
}

func TestApplyValidation(t *testing.T) {
	m := NewManager(t.TempDir())
	base := ApplyRequest{Type: "realm", Version: "2.9.6", Download: &Download{BinName: "realm", Archive: "tar.gz"}}
	cases := map[string]func(r *ApplyRequest){
		"unknown type":  func(r *ApplyRequest) { r.Type = "xray" },
		"bad version":   func(r *ApplyRequest) { r.Version = "../../etc" },
		"file escape":   func(r *ApplyRequest) { r.Files = []File{{Name: "../x"}} },
		"bad bin name":  func(r *ApplyRequest) { r.Download.BinName = "a/b" },
		"bad archive":   func(r *ApplyRequest) { r.Download.Archive = "rar" },
		"bad port":      func(r *ApplyRequest) { r.Ports = []Port{{InboundID: 1, Port: 0}} },
		"no download":   func(r *ApplyRequest) { r.Download = nil },
		"hidden config": func(r *ApplyRequest) { r.Files = []File{{Name: ".."}} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := base
			d := *base.Download
			r.Download = &d
			mutate(&r)
			if _, err := m.Apply(r); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestParseChecksum(t *testing.T) {
	h := strings.Repeat("a1", 32)
	cases := map[string]string{
		h + "  realm-linux.tar.gz\n":                                        h,
		"MD5= d41d8cd98f00b204e9800998ecf8427e\nSHA2-256= " + h + "\n":      h,
		"SHA2-512= " + strings.Repeat("cd", 64) + "\nSHA2-256= " + h + "\n": h,
	}
	for in, want := range cases {
		if got, ok := parseChecksum(in); !ok || got != want {
			t.Fatalf("parseChecksum(%q) = %q %v", in, got, ok)
		}
	}
	if _, ok := parseChecksum("nothing"); ok {
		t.Fatal("expected no checksum")
	}
}

func TestNftScriptOnlyCounts(t *testing.T) {
	script := nftScript(expandPorts([]Port{{InboundID: 2, Port: 80, Network: "tcp,udp"}, {InboundID: 1, Port: 443, Network: "tcp"}}))
	for _, bad := range []string{"drop", "reject", "policy drop"} {
		if strings.Contains(script, bad) {
			t.Fatalf("counting table must never filter: %s", script)
		}
	}
	if strings.Index(script, "in_1_tcp") > strings.Index(script, "in_2_tcp") {
		t.Fatal("rules must be sorted for a stable signature")
	}
	if !strings.HasPrefix(script, "table inet flzx_kernel {}\ndelete table inet flzx_kernel\n") {
		t.Fatalf("script must recreate the table atomically: %s", script)
	}
}

func TestNftCountersParseAndRemove(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "nft-list-counters.txt"))
	if err != nil {
		t.Fatal(err)
	}
	counters, err := parseCounters(raw)
	if err != nil {
		t.Fatalf("parseCounters: %v", err)
	}
	if len(counters) != 6 {
		t.Fatalf("expected 6 counters, got %+v", counters)
	}
	if counters[4] != (Counter{InboundID: 2, Proto: "udp", Dir: "in", Bytes: 102}) {
		t.Fatalf("unexpected counter[4]: %+v", counters[4])
	}
	if _, err := parseCounters([]byte("table inet flzx_kernel {\n\tcounter in_1_tcp {\n\t\tpackets 1 bytes x\n\t}\n}\n")); err == nil {
		t.Fatal("malformed byte count must fail")
	}

	rec := stubNft(t)
	n := newNftCounters(t.TempDir())
	if _, _, err := n.sync([]Port{{InboundID: 1, Port: 31001, Network: "tcp"}}); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if err := n.removeTables(); err != nil {
		t.Fatalf("removeTables: %v", err)
	}
	if len(rec.deleted) != 1 || rec.deleted[0] != nftTable {
		t.Fatalf("expected %s deleted, got %v", nftTable, rec.deleted)
	}
}

func TestProcessBackoffRestarts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sh")
	}
	logs := &logRing{}
	p := newProcess("/bin/sh", []string{"-c", "echo boom; exit 3"}, t.TempDir(), logs)
	p.start()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, _, restarts, _, _ := p.snapshot(); restarts >= 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	p.stop()
	_, _, restarts, lastErr, _ := p.snapshot()
	if restarts < 2 || !strings.Contains(lastErr, "exit status 3") {
		t.Fatalf("restarts=%d lastErr=%q", restarts, lastErr)
	}
	if !strings.Contains(strings.Join(logs.tail(0), "\n"), "boom") {
		t.Fatal("process output not captured")
	}
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestInstallIntegrityRules(t *testing.T) {
	payload := []byte("#!/bin/sh\nexec sleep 300\n")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bin-test":
			_, _ = w.Write(payload)
		case "/repos/o/r/releases/latest":
			fmt.Fprintf(w, `{"tag_name":"v1.2.3","assets":[{"name":"tool-1.2.3-test","digest":"sha256:%s","browser_download_url":"%s/bin-test"},{"name":"nodigest-1.2.3-test","browser_download_url":"x"}]}`, sha(payload), "https://"+r.Host)
		default:
			http.NotFound(w, r)
		}
	}))
	oldClient := fetchHTTPClient
	oldAllowUntrusted := allowUntrustedKernelForTest
	fetchHTTPClient = srv.Client()
	allowUntrustedKernelForTest = true
	defer func() {
		fetchHTTPClient = oldClient
		allowUntrustedKernelForTest = oldAllowUntrusted
		srv.Close()
	}()
	old := githubAPIBase
	githubAPIBase = srv.URL
	defer func() { githubAPIBase = old }()
	arch := map[string]string{runtime.GOARCH: "test"}

	cases := []struct {
		name    string
		d       Download
		wantErr string
	}{
		{"pinned ok", Download{URL: srv.URL + "/bin-{ARCH}", Archive: "raw", BinName: "tool", ArchMap: arch, SHA256: map[string]string{"test": sha(payload)}}, ""},
		{"pinned mismatch", Download{URL: srv.URL + "/bin-{ARCH}", Archive: "raw", BinName: "tool", ArchMap: arch, SHA256: map[string]string{"test": strings.Repeat("0", 64)}}, "校验失败"},
		{"cleartext http refused", Download{URL: "http://example.com/bin-{ARCH}", Archive: "raw", BinName: "tool", ArchMap: arch, SHA256: map[string]string{"test": sha(payload)}}, "仅支持 HTTPS"},
		{"no checksum refused", Download{URL: srv.URL + "/bin-{ARCH}", Archive: "raw", BinName: "tool", ArchMap: arch}, "拒绝安装"},
		{"github digest", Download{URL: "{VERSION}", Archive: "raw", BinName: "tool", ArchMap: arch, GitHub: &GitHubRelease{Repo: "o/r", Asset: "tool-{VERSION}-{ARCH}"}}, ""},
		{"github without digest", Download{Archive: "raw", BinName: "tool", ArchMap: arch, GitHub: &GitHubRelease{Repo: "o/r", Asset: "nodigest-{VERSION}-{ARCH}"}}, "校验值"},
		{"github missing asset", Download{Archive: "raw", BinName: "tool", ArchMap: arch, GitHub: &GitHubRelease{Repo: "o/r", Asset: "missing-{ARCH}"}}, "没有文件"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "bin")
			err := install(&tc.d, dir)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("install: %v", err)
				}
				if _, err := os.Stat(filepath.Join(dir, "tool")); err != nil {
					t.Fatal("binary not installed")
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want error %q, got %v", tc.wantErr, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "tool")); err == nil {
				t.Fatal("failed install must not leave a binary")
			}
		})
	}
}

func TestLogRingStripsANSI(t *testing.T) {
	r := &logRing{}
	r.add("\x1b[2m2026-10-14T16:14:14Z\x1b[0m \x1b[31mERROR\x1b[0m bind failed")
	if got := r.tail(1)[0]; got != "2026-10-14T16:14:14Z ERROR bind failed" {
		t.Fatalf("got %q", got)
	}
}

func TestRealmFixFileWithoutIPv6(t *testing.T) {
	orig := ipv6Sockets
	defer func() { ipv6Sockets = orig }()
	cfg := "[[endpoints]]\nlisten = \"[::]:31001\"\nremote = \"[2001:db8::1]:80\"\n"

	ipv6Sockets = func() bool { return true }
	if got := realmFixFile("config.toml", cfg); got != cfg {
		t.Fatalf("changed with IPv6: %q", got)
	}
	ipv6Sockets = func() bool { return false }
	want := "[[endpoints]]\nlisten = \"0.0.0.0:31001\"\nremote = \"[2001:db8::1]:80\"\n"
	if got := realmFixFile("config.toml", cfg); got != want {
		t.Fatalf("got %q", got)
	}
	if got := realmFixFile("other.txt", cfg); got != cfg {
		t.Fatalf("other files must stay: %q", got)
	}
}

func TestProcessStopRightAfterStartDoesNotWaitStopGrace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sleep")
	}
	sleepBin, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("sleep not found")
	}
	dir := t.TempDir()
	for i := 0; i < 10; i++ {
		p := newProcess(sleepBin, []string{"30"}, dir, &logRing{})
		p.start()
		if i%2 == 1 {
			time.Sleep(time.Duration(i) * time.Millisecond)
		}
		start := time.Now()
		p.stop()
		if elapsed := time.Since(start); elapsed >= 2*time.Second {
			t.Fatalf("iter %d: stop() stalled for %v (missed SIGTERM during start)", i, elapsed)
		}
	}
}
