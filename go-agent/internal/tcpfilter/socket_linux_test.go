package tcpfilter

import (
	"net"
	"testing"

	"golang.org/x/sys/unix"
)

// Check the effective kernel values, including inheritance from ListenConfig.
func TestLinuxSocketBuffers(t *testing.T) {
	const size = 32 << 10
	cfg := Config{SocketBufferBytes: size}
	lc := net.ListenConfig{Control: cfg.socketControl}
	ln, err := lc.Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	d := net.Dialer{Control: cfg.socketControl}
	client, err := d.DialContext(t.Context(), "tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	accepted, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()
	for _, c := range []net.Conn{client, accepted} {
		raw, err := c.(*net.TCPConn).SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		err = raw.Control(func(fd uintptr) {
			for _, option := range []int{unix.SO_RCVBUF, unix.SO_SNDBUF} {
				n, err := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, option)
				if err != nil || n <= 0 || n > 2*size {
					t.Errorf("socket option %d: got %d, err %v", option, n, err)
				}
			}
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
