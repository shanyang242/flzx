package kernel

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"flzx-agent/internal/tcpfilter"
)

func filterRequest(port int) ApplyRequest {
	r := validTrustedRealmApplyRequest()
	r.Ports = []Port{{InboundID: 1, Port: port, Network: "tcp,udp"}}
	r.Files = []File{{Name: filterTemplate, Content: "[[endpoints]]" + filterSlot + "remote = \"127.0.0.1:1234\"\nnetwork = { use_udp = false }\n"}}
	r.TCPFilter = &TCPFilter{Block: tcpfilter.Policy{HTTP: true}, Listeners: []TCPListener{{Listen: fmt.Sprintf("127.0.0.1:%d", port)}}}
	return r
}

func TestFilterTemplateAndPolicy(t *testing.T) {
	r := filterRequest(32222)
	if runtime.GOOS == "linux" {
		if err := r.validate(); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []func(*ApplyRequest){
		func(r *ApplyRequest) { r.Files[0].Name = "config.toml" },
		func(r *ApplyRequest) { r.TCPFilter = nil },
		func(r *ApplyRequest) { r.TCPFilter.Block = tcpfilter.Policy{} },
		func(r *ApplyRequest) { r.TCPFilter.Listeners[0].Listen = "localhost:32222" },
		func(r *ApplyRequest) { r.Ports[0].Port = 32223 },
		func(r *ApplyRequest) { r.Files[0].Content += filterSlot },
		func(r *ApplyRequest) {
			r.TCPFilter.Listeners[0].AcceptProxy = true
			r.TCPFilter.Listeners[0].SendProxyV1 = true
		},
	} {
		invalid := filterRequest(32222)
		bad(&invalid)
		if err := invalid.validate(); err == nil {
			t.Fatal("invalid plan accepted")
		}
	}
	dir := t.TempDir()
	r.TCPFilter.Listeners = append(r.TCPFilter.Listeners, TCPListener{Listen: "127.0.0.1:32223", IPHash: true})
	f := filterConfig{plan: r.TCPFilter, template: strings.Repeat(r.Files[0].Content, 2)}
	configs, err := f.prepare(dir)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "config.toml"))
	if err != nil || bytes.Contains(raw, []byte("{FLZX_TCP}")) || len(configs) != 2 || configs[0].Upstream == configs[1].Upstream || !configs[1].RealmIPHash {
		t.Fatalf("render %q %+v %v", raw, configs, err)
	}
	for _, c := range configs {
		target := netip.MustParseAddrPort(c.Upstream)
		if !target.Addr().IsLoopback() || target.Port() == 32222 || target.Port() == 32223 || !bytes.Contains(raw, []byte(c.Upstream)) {
			t.Fatal(c)
		}
	}
}

// Optional integration test with the pinned official binary. Only binds
// loopback sockets. The metering stub keeps the host's firewall untouched.
func TestFilterRealmLifecycle(t *testing.T) {
	bin := os.Getenv("FLZX_TEST_REALM")
	if runtime.GOOS != "linux" || bin == "" {
		t.Skip("set FLZX_TEST_REALM to the pinned Linux binary")
	}
	stubNft(t)
	m := NewManager(t.TempDir())
	m.pinnedRealm = bin
	defer m.Shutdown()
	bind := func() net.Listener {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		return ln
	}
	echo, entry, occupied := bind(), bind(), bind()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	addr := entry.Addr().String()
	port := entry.Addr().(*net.TCPAddr).Port
	entry.Close()
	check := func(blocked bool) {
		t.Helper()
		for _, input := range []string{"GET / HTTP/1.1\r\n\r\n", "FLZX"} {
			c, err := net.DialTimeout("tcp", addr, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			c.SetDeadline(time.Now().Add(2 * time.Second))
			_, _ = io.WriteString(c, input)
			out := make([]byte, len(input))
			n, err := io.ReadFull(c, out)
			c.Close()
			if blocked && input[0] == 'G' {
				if n != 0 || err == nil || os.IsTimeout(err) {
					t.Fatalf("HTTP not blocked n=%d err=%v", n, err)
				}
			} else if err != nil || string(out) != input {
				t.Fatalf("echo %q %v", out, err)
			}
		}
	}
	filter := filterRequest(port)
	filter.Files[0].Content = strings.Replace(filter.Files[0].Content, "127.0.0.1:1234", echo.Addr().String(), 1)
	direct := validTrustedRealmApplyRequest()
	direct.Files[0].Content = strings.Replace(filter.Files[0].Content, "127.0.0.1:{FLZX_TCP}", addr, 1)
	direct.Ports = filter.Ports
	direct.Hash = "direct"
	filter.Hash = "filtered"
	apply := func(req ApplyRequest) State {
		t.Helper()
		st, err := m.Apply(req)
		if err != nil || !st.Running || (st.TCPFilter != nil) != (req.TCPFilter != nil) {
			t.Fatalf("apply %+v %v", st, err)
		}
		return st
	}
	apply(direct)
	check(false)
	st := apply(filter)
	check(true)
	again := apply(filter)
	if again.Pid != st.Pid || again.TCPFilter.BlockedHTTP != 1 {
		t.Fatalf("replayed apply: %+v", again)
	}
	broken := filterRequest(occupied.Addr().(*net.TCPAddr).Port)
	broken.Hash = "conflict"
	rolled, err := m.Apply(broken)
	if err == nil || !rolled.Running || rolled.ConfigHash != filter.Hash || rolled.TCPFilter == nil || !strings.Contains(err.Error(), "已恢复") {
		t.Fatalf("rollback %+v %v", rolled, err)
	}
	check(true)
	for _, action := range []string{"restart", "stop", "start"} {
		st, err := m.Control("realm", action)
		if err != nil || (st.TCPFilter != nil) != (action != "stop") {
			t.Fatalf("%s %+v %v", action, st, err)
		}
		if action != "stop" {
			check(true)
		}
	}
	apply(direct)
	check(false)
	if _, err := m.Control("realm", "remove"); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		t.Fatal("listener leaked", err)
	}
	ln.Close()
}
