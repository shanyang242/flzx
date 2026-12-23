package tcpfilter

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
	"testing/iotest"
)

var blockAll = Policy{HTTP: true, TLS: true, SOCKS: true}

func TestFragmentedSignatures(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
		want decision
	}{
		{"get", "GET / HTTP/1.1\r\n", blockHTTP},
		{"post", "POST / HTTP/1.0\r\n", blockHTTP},
		{"put", "PUT /", blockHTTP},
		{"delete", "DELETE /", blockHTTP},
		{"head", "HEAD /", blockHTTP},
		{"options", "OPTIONS *", blockHTTP},
		{"patch", "PATCH /", blockHTTP},
		{"connect", "CONNECT example.test:443 HTTP/1.1\r\n", blockHTTP},
		{"trace", "TRACE /", blockHTTP},
		{"http2", "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n", blockHTTP},
		{"tls", "\x16\x03\x01\x01\x00\x01", blockTLS},
		{"tls short record", "\x16\x03\x03\x00\x01\x01", blockTLS},
		{"socks4", "\x04\x01\x00\x50\xc0\x00\x02\x01\x00", blockSOCKS},
		{"socks4a", "\x04\x02\x00\x50\x00\x00\x00\x01\x00example.test\x00", blockSOCKS},
		{"socks5", "\x05\x01\x00", blockSOCKS},
		{"socks5 auth", "\x05\x02\x01\x02", blockSOCKS},
		{"socks5 private", "\x05\x01\x80", blockSOCKS},
		{"socks5 maximum", "\x05\xff" + string(make([]byte, 255)), blockSOCKS},
		{"ssh", "SSH-2.0-test\r\n", allow},
		{"http lookalike", "GETTING", allow},
		{"http2 lookalike", "PRI * HTTP/2.0\r\n\r\nABCD", allow},
		{"non TLS version", "\x16\x02\x03\x01\x00\x01", allow},
		{"zero TLS length", "\x16\x03\x03\x00\x00\x01", allow},
		{"invalid TLS length", "\x16\x03\x03\x40\x01\x01", allow},
		{"non ClientHello", "\x16\x03\x03\x01\x00\x02", allow},
		{"invalid SOCKS4 command", "\x04\x03\x00\x50\xc0\x00\x02\x01", allow},
		{"empty SOCKS5 methods", "\x05\x00", allow},
		{"invalid SOCKS5 method", "\x05\x01\xff", allow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte(tc.data)
			for cut := 0; cut <= len(data); cut++ {
				r := io.MultiReader(bytes.NewReader(data[:cut]), bytes.NewReader(data[cut:]))
				consumed, got, err := blockAll.inspect(r)
				if err != nil || got != tc.want {
					t.Fatalf("split at %d: decision %d, err %v, want %d", cut, got, err, tc.want)
				}
				rest, err := io.ReadAll(r)
				if err != nil || !bytes.Equal(append(consumed, rest...), data) {
					t.Fatalf("split at %d: lost or duplicated bytes", cut)
				}
			}
			_, got, err := blockAll.inspect(iotest.OneByteReader(bytes.NewReader(data)))
			if err != nil || got != tc.want {
				t.Fatalf("one byte per read: decision %d, err %v", got, err)
			}
		})
	}
}

func TestIndependentSwitches(t *testing.T) {
	for mask := range 8 {
		p := Policy{HTTP: mask&1 != 0, TLS: mask&2 != 0, SOCKS: mask&4 != 0}
		for i, data := range []string{"GET /", "\x16\x03\x03\x00\x10\x01", "\x05\x01\x02"} {
			want := allow
			if mask&(1<<i) != 0 {
				want = []decision{blockHTTP, blockTLS, blockSOCKS}[i]
			}
			if got := p.classify([]byte(data)); got != want {
				t.Errorf("%+v, %q: got %d, want %d", p, data, got, want)
			}
		}
	}
}

func TestInspectionStopsAtDecision(t *testing.T) {
	for _, tc := range []struct {
		policy Policy
		data   string
		want   decision
	}{
		{blockAll, "GE", pending},
		{blockAll, "\x16\x03\x03", pending},
		{blockAll, "\x05\x02\x01", pending},
		{blockAll, "S", allow},
		{Policy{TLS: true}, "G", allow},
		{blockAll, "GET ", blockHTTP},
	} {
		r := io.MultiReader(bytes.NewBufferString(tc.data), iotest.ErrReader(os.ErrDeadlineExceeded))
		_, got, err := tc.policy.inspect(r)
		if got != tc.want || (err != nil) != (tc.want == pending) ||
			(tc.want == pending && !errors.Is(err, os.ErrDeadlineExceeded)) {
			t.Errorf("%q: got %d, err %v", tc.data, got, err)
		}
	}
}

func FuzzInspection(f *testing.F) {
	for _, data := range []string{"GET /", "GE", "\x05\x01\x00", "\x16\x03\x01\x00\x0a\x01", "SSH", "PONG"} {
		f.Add([]byte(data))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 {
			return
		}
		_, whole, err := blockAll.inspect(bytes.NewReader(data))
		prefix, split, splitErr := blockAll.inspect(iotest.OneByteReader(bytes.NewReader(data)))
		if err != nil || splitErr != nil || whole != split || len(prefix) > maxPrefix || !bytes.HasPrefix(data, prefix) {
			t.Fatalf("inconsistent decisions: %d/%v vs %d/%v", whole, err, split, splitErr)
		}
	})
}
