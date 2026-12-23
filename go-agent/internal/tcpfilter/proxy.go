package tcpfilter

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"strconv"
	"strings"
)

var errProxy = errors.New("无效的 TCP PROXY Protocol 头")

// Only explicitly configured receive rules get here. Consume exactly one
// framed TCP header and let Realm handle it as before. Never use its claimed
// addresses for balancing or to choose a destination.
func readProxyHeader(r *bufio.Reader) ([]byte, error) {
	first, err := r.Peek(1)
	if err != nil {
		return nil, err
	}
	if first[0] == 'P' {
		line, err := r.ReadSlice('\n')
		if err != nil || len(line) > 108 || !bytes.HasSuffix(line, []byte("\r\n")) {
			return nil, errProxy
		}
		fields := strings.Split(string(line[:len(line)-2]), " ")
		if len(fields) != 6 || fields[0] != "PROXY" || (fields[1] != "TCP4" && fields[1] != "TCP6") {
			return nil, errProxy
		}
		for _, s := range fields[2:4] {
			ip, err := netip.ParseAddr(s)
			if err != nil || ip.Zone() != "" || ip.Is4() != (fields[1] == "TCP4") {
				return nil, errProxy
			}
		}
		for _, s := range fields[4:] {
			if _, err := strconv.ParseUint(s, 10, 16); err != nil {
				return nil, errProxy
			}
		}
		return bytes.Clone(line), nil
	}
	if first[0] != '\r' {
		return nil, errProxy
	}
	var head [16]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	if string(head[:12]) != "\r\n\r\n\x00\r\nQUIT\n" || head[12] != 0x21 {
		return nil, errProxy
	}
	size := int(binary.BigEndian.Uint16(head[14:]))
	if size > 4096 || !(head[13] == 0x11 && size >= 12 || head[13] == 0x21 && size >= 36) {
		return nil, errProxy
	}
	header := make([]byte, 16+size)
	copy(header, head[:])
	_, err = io.ReadFull(r, header[16:])
	return header, err
}
