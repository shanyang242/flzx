package tcpfilter

import (
	"bufio"
	"bytes"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

const (
	proxy1 = "PROXY TCP4 192.0.2.1 192.0.2.2 11234 443\r\n"
	proxy2 = "\r\n\r\n\x00\r\nQUIT\n\x21\x11\x00\x0c\xc0\x00\x02\x01\xc0\x00\x02\x02\x2b\xe2\x01\xbb"
)

func TestProxyFraming(t *testing.T) {
	for _, header := range []string{proxy1, proxy2, "PROXY TCP6 2001:db8::1 ::1 321 443\r\n"} {
		r := bufio.NewReader(iotest.OneByteReader(strings.NewReader(header + "GET ")))
		got, err := readProxyHeader(r)
		if err != nil || string(got) != header {
			t.Fatalf("header %q %v", got, err)
		}
		tail, _ := io.ReadAll(r)
		if string(tail) != "GET " {
			t.Fatalf("lost bytes %q", tail)
		}
	}
	for _, bad := range []string{"GET /", "PROXY UNKNOWN\r\n", "PROXY TCP6 192.0.2.1 ::1 1 2\r\n", proxy1[:len(proxy1)-1], "PROXY " + strings.Repeat("x", 200) + "\r\n", proxy2[:12] + "\x21\x11\xff\xff", proxy2[:21]} {
		if _, err := readProxyHeader(bufio.NewReader(strings.NewReader(bad))); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestProxyThenInspect(t *testing.T) {
	s, ln := newFilter(t, Config{Block: blockAll, AcceptProxy: true, GreetingDelay: 200 * time.Millisecond})
	for _, header := range []string{proxy1, proxy2} {
		blocked := dialFilter(t, s)
		_, _ = io.WriteString(blocked, header+"GE")
		_, _ = io.WriteString(blocked, "T / HTTP/1.1\r\n\r\n")
		requireClosed(t, blocked)
		c := dialFilter(t, s)
		data := append([]byte(header+"GE"), bytes.Repeat([]byte("X"), 8192)...)
		if _, err := c.Write(data); err != nil {
			t.Fatal(err)
		}
		c.CloseWrite()
		up := acceptUpstream(t, ln)
		got, err := io.ReadAll(up)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("replay: %d vs %d err=%v", len(got), len(data), err)
		}
		up.Close()
	}
	waitStats(t, s, func(st Stats) bool { return st.BlockedHTTP == 2 && st.Forwarded == 2 })
}

func TestDelayedGreetingStillScreens(t *testing.T) {
	s, ln := newFilter(t, Config{Block: blockAll, GreetingDelay: 20 * time.Millisecond})
	c := dialFilter(t, s)
	up := acceptUpstream(t, ln)
	_, _ = io.WriteString(up, "hello")
	var got [5]byte
	if _, err := io.ReadFull(c, got[:]); err != nil || string(got[:]) != "hello" {
		t.Fatalf("%q %v", got, err)
	}
	_, _ = io.WriteString(c, "GET / HTTP/1.1\r\n\r\n")
	requireClosed(t, up)
	waitStats(t, s, func(st Stats) bool { return st.BlockedHTTP == 1 && st.Active == 0 })
}
