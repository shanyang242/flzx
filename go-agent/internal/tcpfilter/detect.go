// Package tcpfilter screens the beginning of a TCP stream before forwarding it
// to a fixed local listener. It has no dependency on the panel or Agent runtime.
package tcpfilter

import (
	"bytes"
	"encoding/binary"
	"io"
)

// Policy applies to client traffic only. A true field blocks that protocol.
type Policy struct {
	HTTP  bool `json:"http"`
	TLS   bool `json:"tls"`
	SOCKS bool `json:"socks"`
}

func (p Policy) Enabled() bool { return p.HTTP || p.TLS || p.SOCKS }

type decision uint8

const (
	pending decision = iota
	allow
	blockHTTP
	blockTLS
	blockSOCKS
)

// The longest prefix is a SOCKS5 greeting with 255 authentication methods.
const maxPrefix = 2 + 255

var httpPrefixes = [...]string{
	"GET ", "POST ", "PUT ", "DELETE ", "HEAD ", "OPTIONS ", "PATCH ",
	"CONNECT ", "TRACE ", "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n",
}

func (p Policy) classify(b []byte) decision {
	if len(b) == 0 {
		return pending
	}
	switch b[0] {
	case 0x16:
		if p.TLS {
			return tlsHello(b)
		}
	case 4, 5:
		if p.SOCKS {
			return socksHello(b)
		}
	default:
		if p.HTTP {
			for _, prefix := range httpPrefixes {
				if bytes.HasPrefix(b, []byte(prefix)) {
					return blockHTTP
				}
				if bytes.HasPrefix([]byte(prefix), b) {
					return pending
				}
			}
		}
	}
	return allow
}

// Check the record and the first handshake type (ClientHello). No TLS
// termination, key material or parsing of the encrypted stream is needed.
func tlsHello(b []byte) decision {
	if len(b) >= 2 && b[1] != 3 || len(b) >= 3 && (b[2] < 1 || b[2] > 4) {
		return allow
	}
	if len(b) < 5 {
		return pending
	}
	if size := binary.BigEndian.Uint16(b[3:5]); size == 0 || size > 1<<14 {
		return allow
	}
	if len(b) < 6 {
		return pending
	}
	if b[5] == 1 {
		return blockTLS
	}
	return allow
}

func socksHello(b []byte) decision {
	if len(b) < 2 {
		return pending
	}
	if b[0] == 4 {
		if b[1] != 1 && b[1] != 2 {
			return allow
		}
		if len(b) < 8 { // command, destination port and IPv4 address
			return pending
		}
		return blockSOCKS
	}
	n := int(b[1])
	if n == 0 {
		return allow
	}
	if len(b) < 2+n {
		return pending
	}
	for _, method := range b[2 : 2+n] {
		if method <= 2 || method >= 0x80 && method < 0xff {
			return blockSOCKS
		}
	}
	return allow
}

// inspect returns every byte consumed, including any read past the signature.
// The caller sets one absolute deadline for the whole inspection.
func (p Policy) inspect(r io.Reader) ([]byte, decision, error) {
	var buf [maxPrefix]byte
	used := 0
	for used < len(buf) {
		n, err := r.Read(buf[used:])
		used += n
		if d := p.classify(buf[:used]); d != pending {
			return buf[:used], d, nil
		}
		if err == io.EOF && used > 0 {
			// A clean half-close rules out a longer signature.
			return buf[:used], allow, nil
		}
		if err != nil {
			return nil, pending, err
		}
		if n == 0 {
			return nil, pending, io.ErrNoProgress
		}
	}
	return nil, pending, io.ErrShortBuffer
}
