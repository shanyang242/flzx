package tcpfilter

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"
)

// ErrDisabled tells the caller to leave the original listener in place.
var ErrDisabled = errors.New("未开启协议屏蔽，无需启动过滤器")

// Config describes one TCP entry point. Upstream is a dedicated loopback
// listener, never a destination supplied by the client.
type Config struct {
	Listen            string
	Upstream          string
	Block             Policy
	InspectTimeout    time.Duration // zero defaults to 5s
	DialTimeout       time.Duration // zero defaults to 3s
	MaxConnections    int           // zero defaults to 1024
	ServerFirst       bool          // let the upstream send a greeting before inspection
	GreetingDelay     time.Duration // if silent this long, allow a server greeting
	AcceptProxy       bool          // preserve one required inbound PROXY header
	SendProxyV1       bool          // upstream must expect a PROXY protocol v1 header
	RealmIPHash       bool          // match FLZX's equal-weight Realm 2.9.6 IP hash
	SocketBufferBytes int           // per socket, per direction
	Budget            *BufferBudget // nil shares the default process-wide budget
}

type Stats struct {
	Accepted      uint64 `json:"accepted"`
	Active        int    `json:"active"`
	Forwarded     uint64 `json:"forwarded"`
	BlockedHTTP   uint64 `json:"blockedHttp"`
	BlockedTLS    uint64 `json:"blockedTls"`
	BlockedSOCKS  uint64 `json:"blockedSocks"`
	Timeouts      uint64 `json:"timeouts"`
	OverLimit     uint64 `json:"overLimit"`
	BufferLimited uint64 `json:"bufferLimited"`
	ReservedBytes int64  `json:"reservedBytes"`
	Errors        uint64 `json:"errors"`
}

type Server struct {
	cfg          Config
	listener     *net.TCPListener
	cancel       context.CancelFunc
	done         chan struct{}
	err          error // published by closing done
	ring         *realmRing
	ipv6Listener bool
	reservation  int64

	mu     sync.Mutex
	policy Policy
	stats  Stats
}

// Start binds synchronously. Canceling ctx or calling Close terminates active
// connections, including ones still waiting for their first byte.
func Start(ctx context.Context, cfg Config) (*Server, error) {
	if !cfg.Block.Enabled() {
		return nil, ErrDisabled
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	local, err := netip.ParseAddrPort(cfg.Listen)
	if err != nil {
		return nil, errors.New("监听地址须为 IP:端口")
	}
	target, err := netip.ParseAddrPort(cfg.Upstream)
	if err != nil || !target.Addr().IsLoopback() || target.Port() == 0 {
		return nil, errors.New("上游须为本机回环 IP 和非零端口")
	}
	var ring *realmRing
	if cfg.RealmIPHash {
		if !target.Addr().Is4() {
			return nil, errors.New("Realm IP 哈希需要 IPv4 回环上游")
		}
		ring, err = loadRealmRing()
		if err != nil {
			return nil, err
		}
	}
	reservation, err := cfg.prepareBuffers()
	if err != nil {
		return nil, err
	}
	if cfg.AcceptProxy && cfg.SendProxyV1 {
		return nil, errors.New("不能同时透传和生成 PROXY 头")
	}
	if cfg.InspectTimeout < 0 || cfg.DialTimeout < 0 || cfg.MaxConnections < 0 || cfg.GreetingDelay < 0 {
		return nil, errors.New("超时和连接上限不能为负数")
	}
	if cfg.InspectTimeout == 0 {
		cfg.InspectTimeout = 5 * time.Second
	}
	if cfg.DialTimeout == 0 {
		cfg.DialTimeout = 3 * time.Second
	}
	if cfg.MaxConnections == 0 {
		cfg.MaxConnections = 1024
	}
	network := "tcp"
	if local.Addr().Is4() {
		network = "tcp4"
	}
	lc := net.ListenConfig{Control: cfg.socketControl}
	listener, err := lc.Listen(ctx, network, local.String())
	if err != nil {
		return nil, err
	}
	ln := listener.(*net.TCPListener)
	// Also check the actual port selected for a :0 listener.
	if ln.Addr().(*net.TCPAddr).Port == int(target.Port()) {
		ln.Close()
		return nil, errors.New("监听端口与上游端口不能相同")
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Server{
		cfg: cfg, listener: ln, cancel: cancel, done: make(chan struct{}),
		policy: cfg.Block, ring: ring, ipv6Listener: local.Addr().Is6(),
		reservation: reservation,
	}
	go s.serve(ctx)
	return s, nil
}

func (s *Server) Addr() net.Addr { return s.listener.Addr() }

// Capacity is the connection ceiling with no other users of the same budget.
func (s *Server) Capacity() int {
	return int(min(int64(s.cfg.MaxConnections), s.cfg.Budget.limit/s.reservation))
}

func (s *Server) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// UpdatePolicy affects only subsequently accepted connections. Switching
// everything off requires the caller to restore the original TCP listener.
func (s *Server) UpdatePolicy(p Policy) error {
	if !p.Enabled() {
		return ErrDisabled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policy = p
	return nil
}

func (s *Server) Wait() error {
	<-s.done
	return s.err
}

func (s *Server) Close() error {
	s.cancel()
	return s.Wait()
}

func (s *Server) serve(ctx context.Context) {
	var clients sync.WaitGroup
	defer close(s.done)
	defer clients.Wait()
	defer s.cancel()
	defer s.listener.Close()
	context.AfterFunc(ctx, func() { s.listener.Close() })
	for {
		client, err := s.listener.AcceptTCP()
		if err != nil {
			if ctx.Err() == nil {
				s.err = err
			}
			return
		}
		s.mu.Lock()
		s.stats.Accepted++
		if s.stats.Active >= s.cfg.MaxConnections {
			s.stats.OverLimit++
			s.mu.Unlock()
			client.Close()
			continue
		}
		if !s.cfg.Budget.acquire(s.reservation) {
			s.stats.BufferLimited++
			s.mu.Unlock()
			client.Close()
			continue
		}
		s.stats.Active++
		s.stats.ReservedBytes += s.reservation
		policy := s.policy
		s.mu.Unlock()
		clients.Go(func() {
			err := s.handle(ctx, client, policy)
			s.mu.Lock()
			defer s.mu.Unlock()
			s.stats.Active--
			s.stats.ReservedBytes -= s.reservation
			s.cfg.Budget.release(s.reservation)
			if err != nil && ctx.Err() == nil {
				if errors.Is(err, os.ErrDeadlineExceeded) {
					s.stats.Timeouts++
				} else {
					s.stats.Errors++
				}
			}
		})
	}
}

// A nil prefix with no error means the connection was blocked or empty.
func (s *Server) screen(client *net.TCPConn, r *bufio.Reader, policy Policy, deadline time.Time) ([]byte, error) {
	if err := client.SetReadDeadline(deadline); err != nil {
		return nil, err
	}
	prefix, d, err := policy.inspect(r)
	if err == io.EOF {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if d == allow {
		// The relay switches back to the raw TCP socket for splice.
		if n := r.Buffered(); n > 0 {
			tail, _ := r.Peek(n)
			prefix = append(prefix, tail...)
		}
		return prefix, client.SetReadDeadline(time.Time{})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch d {
	case blockHTTP:
		s.stats.BlockedHTTP++
	case blockTLS:
		s.stats.BlockedTLS++
	case blockSOCKS:
		s.stats.BlockedSOCKS++
	}
	return nil, nil
}

func (s *Server) handle(ctx context.Context, client *net.TCPConn, policy Policy) error {
	defer client.Close()
	stopClient := context.AfterFunc(ctx, func() { client.Close() })
	defer stopClient()
	if err := s.cfg.configureConnected(client); err != nil {
		return err
	}

	var prefix, header []byte
	var err error
	r := bufio.NewReaderSize(client, maxPrefix)
	deadline := time.Now().Add(s.cfg.InspectTimeout)
	if s.cfg.AcceptProxy {
		if err := client.SetReadDeadline(deadline); err != nil {
			return err
		}
		header, err = readProxyHeader(r)
		if err != nil {
			return err
		}
	}
	serverFirst := s.cfg.ServerFirst
	if delay := s.cfg.GreetingDelay; !serverFirst && delay > 0 && time.Now().Add(delay).Before(deadline) {
		if err := client.SetReadDeadline(time.Now().Add(delay)); err != nil {
			return err
		}
		// Only silence permits an early dial. An ambiguous partial signature
		// must still pass inspection before any bytes are sent to Realm.
		_, err = r.Peek(1)
		serverFirst = errors.Is(err, os.ErrDeadlineExceeded)
		if err == io.EOF {
			return nil
		}
		if err != nil && !serverFirst {
			return err
		}
	}
	if !serverFirst {
		prefix, err = s.screen(client, r, policy, deadline)
		if err != nil || prefix == nil {
			return err
		}
	}
	dialer := net.Dialer{Timeout: s.cfg.DialTimeout, Control: s.cfg.socketControl}
	if s.ring != nil {
		dialer.LocalAddr = s.ring.peer(client.RemoteAddr().(*net.TCPAddr), s.ipv6Listener)
	}
	conn, err := dialer.DialContext(ctx, "tcp", s.cfg.Upstream)
	if err != nil {
		return err
	}
	upstream := conn.(*net.TCPConn)
	defer upstream.Close()
	stopUpstream := context.AfterFunc(ctx, func() { upstream.Close() })
	defer stopUpstream()
	if err := s.cfg.configureConnected(upstream); err != nil {
		return err
	}

	if len(header) > 0 {
		if _, err := upstream.Write(header); err != nil {
			return err
		}
	} else if s.cfg.SendProxyV1 {
		if err := writeProxyV1(upstream, client.RemoteAddr().(*net.TCPAddr), client.LocalAddr().(*net.TCPAddr)); err != nil {
			return err
		}
	}
	download := make(chan error, 1)
	go func() { download <- copyHalf(client, upstream) }()
	if serverFirst {
		prefix, err = s.screen(client, r, policy, deadline)
	}
	// Replay exactly once before copying the remaining stream.
	if err == nil && prefix != nil {
		_, err = upstream.Write(prefix)
	}
	if err != nil || prefix == nil {
		client.Close()
		upstream.Close()
		<-download
		return err
	}
	s.mu.Lock()
	s.stats.Forwarded++
	s.mu.Unlock()
	err = copyHalf(upstream, client)
	return errors.Join(err, <-download)
}

// Use only addresses reported by the accepted socket. Never derive the
// advertised source from bytes sent by the peer.
func writeProxyV1(w io.Writer, src, dst *net.TCPAddr) error {
	family := "TCP6"
	if src.IP.To4() != nil {
		family = "TCP4"
	}
	_, err := fmt.Fprintf(w, "PROXY %s %s %s %d %d\r\n", family, src.IP, dst.IP, src.Port, dst.Port)
	return err
}

// Preserve request EOF for protocols which respond only after a half-close.
// On a hard error interrupt the other copy instead of leaving it blocked.
func copyHalf(dst, src *net.TCPConn) error {
	err := copyStream(dst, src)
	if err == nil {
		err = dst.CloseWrite()
	}
	if err != nil {
		dst.Close()
		src.Close()
	}
	return err
}
