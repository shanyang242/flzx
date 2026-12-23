package tcpfilter

import (
	"io"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// Set both limits before listen/connect. Accepted sockets inherit the
// listener's limits, including while they are waiting in the accept queue.
func (cfg *Config) socketControl(_, _ string, raw syscall.RawConn) error {
	var sockErr error
	err := raw.Control(func(fd uintptr) {
		for _, option := range []int{unix.SO_RCVBUF, unix.SO_SNDBUF} {
			if sockErr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, option, cfg.SocketBufferBytes); sockErr != nil {
				return
			}
		}
	})
	if err != nil {
		return err
	}
	return sockErr
}

func (cfg *Config) configureConnected(*net.TCPConn) error { return nil }

// TCPConn.ReadFrom recognizes LimitedReader and preserves Linux splice.
// Limit the bytes held in a pipe when its destination is backpressured.
func copyStream(dst, src *net.TCPConn) error {
	r := &io.LimitedReader{R: src}
	for {
		r.N = relayChunk
		if n, err := io.Copy(dst, r); err != nil || n < relayChunk {
			return err
		}
	}
}
