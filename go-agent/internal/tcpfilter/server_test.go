package tcpfilter

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

const testTimeout = 5 * time.Second

func newFilter(t *testing.T, cfg Config) (*Server, *net.TCPListener) {
	t.Helper()
	upstream, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { upstream.Close() })
	cfg.Listen, cfg.Upstream = "127.0.0.1:0", upstream.Addr().String()
	s, err := Start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s, upstream
}

func dialFilter(t *testing.T, s *Server) *net.TCPConn {
	t.Helper()
	c, err := net.DialTimeout("tcp", s.Addr().String(), testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.SetDeadline(time.Now().Add(testTimeout)); err != nil {
		t.Fatal(err)
	}
	return c.(*net.TCPConn)
}

func acceptUpstream(t *testing.T, ln *net.TCPListener) *net.TCPConn {
	t.Helper()
	if err := ln.SetDeadline(time.Now().Add(testTimeout)); err != nil {
		t.Fatal(err)
	}
	c, err := ln.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.SetDeadline(time.Now().Add(testTimeout)); err != nil {
		t.Fatal(err)
	}
	return c
}

func requireClosed(t *testing.T, c net.Conn) {
	t.Helper()
	// A blocked socket can report either a clean EOF or a reset.
	if n, err := c.Read(make([]byte, 1)); n != 0 || err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected connection closed without payload, read %d, err %v", n, err)
	}
}

func waitStats(t *testing.T, s *Server, ready func(Stats) bool) Stats {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for {
		stats := s.Stats()
		if ready(stats) {
			return stats
		}
		if time.Now().After(deadline) {
			t.Fatalf("unexpected filter stats: %+v", stats)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestBlockBeforeDial(t *testing.T) {
	s, ln := newFilter(t, Config{Block: blockAll})
	for _, parts := range [][]string{{"CO", "NNE", "CT test:443 HTTP/1.1\r\n"}, {"\x04", "\x01\x00\x50\xc0\x00\x02\x01\x00"}, {"\x05\x02", "\x00", "\x02"}} {
		c := dialFilter(t, s)
		for _, part := range parts {
			if _, err := io.WriteString(c, part); err != nil {
				t.Fatal(err)
			}
		}
		requireClosed(t, c)
	}
	// Exercise a real TLS ClientHello in addition to the synthetic unit cases.
	c := dialFilter(t, s)
	client := tls.Client(c, &tls.Config{ServerName: "localhost", MinVersion: tls.VersionTLS12})
	if err := client.HandshakeContext(t.Context()); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected handshake to be interrupted: %v", err)
	}
	stats := waitStats(t, s, func(st Stats) bool { return st.Active == 0 })
	if stats != (Stats{Accepted: 4, BlockedHTTP: 1, BlockedSOCKS: 2, BlockedTLS: 1}) {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if err := ln.SetDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if c, err := ln.Accept(); !errors.Is(err, os.ErrDeadlineExceeded) {
		if c != nil {
			c.Close()
		}
		t.Fatalf("blocked connection reached upstream: %v", err)
	}
}

func TestForwardPreservesBytesAndHalfClose(t *testing.T) {
	s, ln := newFilter(t, Config{Block: blockAll})
	for _, data := range [][]byte{
		[]byte("GE"), // incomplete signature followed by clean EOF
		append([]byte("GETTING\x00"), bytes.Repeat([]byte("GET / HTTP/1.1\r\n\xff"), 1024)...),
	} {
		c := dialFilter(t, s)
		if _, err := c.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := c.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		remote := acceptUpstream(t, ln)
		if got, err := io.ReadAll(remote); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("request: %d bytes, want %d, err %v", len(got), len(data), err)
		}
		reply := append([]byte("HTTP/1.1 200 OK\r\n\r\n"), data...)
		if _, err := remote.Write(reply); err != nil {
			t.Fatal(err)
		}
		if err := remote.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(c); err != nil || !bytes.Equal(got, reply) {
			t.Fatalf("response: %d bytes, want %d, err %v", len(got), len(reply), err)
		}
	}
	stats := waitStats(t, s, func(st Stats) bool { return st.Active == 0 })
	if stats != (Stats{Accepted: 2, Forwarded: 2}) {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestServerFirstStillScreensClient(t *testing.T) {
	s, ln := newFilter(t, Config{Block: blockAll, ServerFirst: true})
	c := dialFilter(t, s)
	remote := acceptUpstream(t, ln)
	const greeting = "220 ready\r\n"
	if _, err := io.WriteString(remote, greeting); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(greeting))
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != greeting {
		t.Fatalf("missing greeting %q: %v", buf, err)
	}
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\n"); err != nil {
		t.Fatal(err)
	}
	requireClosed(t, c)
	requireClosed(t, remote)
	if st := s.Stats(); st.BlockedHTTP != 1 || st.Forwarded != 0 {
		t.Fatalf("unexpected stats: %+v", st)
	}
}

func TestProxyV1UsesSocketAddresses(t *testing.T) {
	s, ln := newFilter(t, Config{Block: blockAll, SendProxyV1: true})
	client := dialFilter(t, s)
	const payload = "SSH-2.0-test\r\n"
	if _, err := io.WriteString(client, payload); err != nil {
		t.Fatal(err)
	}
	upstream := acceptUpstream(t, ln)
	src := client.LocalAddr().(*net.TCPAddr)
	dst := client.RemoteAddr().(*net.TCPAddr)
	want := fmt.Sprintf("PROXY TCP4 127.0.0.1 127.0.0.1 %d %d\r\n%s", src.Port, dst.Port, payload)
	got := make([]byte, len(want))
	if _, err := io.ReadFull(upstream, got); err != nil || string(got) != want {
		t.Fatalf("got %q, want %q: %v", got, want, err)
	}

	var buf bytes.Buffer
	src6 := &net.TCPAddr{IP: net.ParseIP("2001:db8::1"), Port: 14000}
	dst6 := &net.TCPAddr{IP: net.ParseIP("2001:db8::2"), Port: 15000}
	if err := writeProxyV1(&buf, src6, dst6); err != nil || buf.String() != "PROXY TCP6 2001:db8::1 2001:db8::2 14000 15000\r\n" {
		t.Fatalf("IPv6 header %q: %v", buf.String(), err)
	}
}

func TestPolicySnapshotAndClose(t *testing.T) {
	s, ln := newFilter(t, Config{Block: Policy{HTTP: true}})
	old := dialFilter(t, s)
	waitStats(t, s, func(st Stats) bool { return st.Active == 1 })
	if err := s.UpdatePolicy(Policy{SOCKS: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdatePolicy(Policy{}); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabling all filters requires direct forwarding: %v", err)
	}
	const request = "GET / HTTP/1.1\r\n"
	if _, err := io.WriteString(old, request); err != nil {
		t.Fatal(err)
	}
	requireClosed(t, old)
	next := dialFilter(t, s)
	if _, err := io.WriteString(next, request); err != nil {
		t.Fatal(err)
	}
	remote := acceptUpstream(t, ln)
	buf := make([]byte, len(request))
	if _, err := io.ReadFull(remote, buf); err != nil || string(buf) != request {
		t.Fatalf("new policy should allow HTTP: %q, %v", buf, err)
	}
	idle := dialFilter(t, s)
	waitStats(t, s, func(st Stats) bool { return st.Active == 2 && st.Forwarded == 1 && st.Accepted == 3 })
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	requireClosed(t, next)
	requireClosed(t, remote)
	requireClosed(t, idle)
	if st := s.Stats(); st.Active != 0 || st.BlockedHTTP != 1 || st.Errors != 0 {
		t.Fatalf("unexpected stats after shutdown: %+v", st)
	}
}

func TestTimeoutAndCapacity(t *testing.T) {
	s, _ := newFilter(t, Config{Block: blockAll, MaxConnections: 1, InspectTimeout: 500 * time.Millisecond})
	first := dialFilter(t, s)
	if _, err := io.WriteString(first, "GE"); err != nil {
		t.Fatal(err)
	}
	waitStats(t, s, func(st Stats) bool { return st.Active == 1 })
	requireClosed(t, dialFilter(t, s))
	requireClosed(t, first)
	stats := waitStats(t, s, func(st Stats) bool { return st.Active == 0 })
	if stats != (Stats{Accepted: 2, OverLimit: 1, Timeouts: 1}) {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestStartValidation(t *testing.T) {
	if _, err := Start(t.Context(), Config{}); !errors.Is(err, ErrDisabled) {
		t.Fatalf("empty policy: %v", err)
	}
	base := Config{Listen: "127.0.0.1:0", Upstream: "127.0.0.1:1", Block: blockAll}
	for _, change := range []func(*Config){
		func(c *Config) { c.Listen = ":1234" },
		func(c *Config) { c.Upstream = "localhost:28080" },
		func(c *Config) { c.Upstream = "192.0.2.1:28080" },
		func(c *Config) { c.Upstream = "[::1]:0" },
		func(c *Config) { c.Upstream = "[::]:10000" },
		func(c *Config) { c.Listen, c.Upstream = "127.0.0.1:28080", "127.0.0.1:28080" },
		func(c *Config) { c.MaxConnections = -1 },
		func(c *Config) { c.InspectTimeout = -time.Second },
		func(c *Config) { c.DialTimeout = -time.Second },
		func(c *Config) { c.SocketBufferBytes = -1 },
		func(c *Config) { c.SocketBufferBytes = 4<<20 + 1 },
		func(c *Config) { c.Budget = NewBufferBudget(1) },
		func(c *Config) { c.RealmIPHash, c.Upstream = true, "[::1]:28080" },
	} {
		cfg := base
		change(&cfg)
		if s, err := Start(t.Context(), cfg); err == nil {
			s.Close()
			t.Fatalf("accepted invalid config %+v", cfg)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Start(ctx, base); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled start: %v", err)
	}
}
