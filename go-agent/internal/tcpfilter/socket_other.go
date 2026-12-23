//go:build !linux

package tcpfilter

import (
	"io"
	"net"
	"syscall"
)

func (cfg *Config) socketControl(string, string, syscall.RawConn) error { return nil }

func (cfg *Config) configureConnected(c *net.TCPConn) error {
	if err := c.SetReadBuffer(cfg.SocketBufferBytes); err != nil {
		return err
	}
	return c.SetWriteBuffer(cfg.SocketBufferBytes)
}

func copyStream(dst, src *net.TCPConn) error {
	_, err := io.Copy(dst, src)
	return err
}
