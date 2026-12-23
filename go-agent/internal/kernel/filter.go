package kernel

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"flzx-agent/internal/tcpfilter"
)

const (
	filterTemplate = "config.toml.tmpl"
	filterSlot     = "\nlisten = \"127.0.0.1:{FLZX_TCP}\"\n"
)

type TCPFilter struct {
	Block     tcpfilter.Policy `json:"block"`
	Listeners []TCPListener    `json:"listeners"`
}

type TCPListener struct {
	Listen      string `json:"listen"`
	AcceptProxy bool   `json:"acceptProxy,omitempty"`
	SendProxyV1 bool   `json:"sendProxyV1,omitempty"`
	IPHash      bool   `json:"ipHash,omitempty"`
}

type FilterStats struct {
	Listeners int `json:"listeners"`
	tcpfilter.Stats
}

func filterVersion() int {
	if runtime.GOOS == "linux" {
		return 1
	}
	return 0
}

func (r *ApplyRequest) sameFilter(other ApplyRequest) bool {
	a, b := r.TCPFilter, other.TCPFilter
	if a == nil || b == nil {
		return a == b
	}
	return a.Block == b.Block && slices.Equal(a.Listeners, b.Listeners) && slices.Equal(r.Files, other.Files)
}

func (r *ApplyRequest) validateFilter() error {
	f := r.TCPFilter
	if f == nil {
		return nil
	}
	if filterVersion() == 0 {
		return errors.New("协议屏蔽需要 Linux Agent")
	}
	if !f.Block.Enabled() || len(f.Listeners) == 0 || len(f.Listeners) != len(r.Ports) {
		return errors.New("协议屏蔽参数与转发端口不匹配")
	}
	if len(r.Files) != 1 || r.Files[0].Name != filterTemplate ||
		strings.Count(r.Files[0].Content, filterSlot) != len(f.Listeners) {
		return errors.New("无效的协议屏蔽模板")
	}
	ports := make(map[int]bool, len(r.Ports))
	for _, p := range r.Ports {
		if p.Network == "tcp" || p.Network == "tcp,udp" {
			ports[p.Port] = true
		}
	}
	for _, l := range f.Listeners {
		addr, err := netip.ParseAddrPort(l.Listen)
		if err != nil || !ports[int(addr.Port())] || l.AcceptProxy && l.SendProxyV1 {
			return fmt.Errorf("无效或重复的 TCP 过滤入口 %q", l.Listen)
		}
		delete(ports, int(addr.Port()))
	}
	return nil
}

type filterConfig struct {
	plan     *TCPFilter
	template string
}

// The kernel assigns free loopback ports. Reserve the whole set while expanding
// the template and never reuse public ports, even on a different interface.
func (f *filterConfig) prepare(dir string) ([]tcpfilter.Config, error) {
	used := make(map[int]bool, len(f.plan.Listeners))
	for _, l := range f.plan.Listeners {
		addr, err := netip.ParseAddrPort(l.Listen)
		if err != nil {
			return nil, err
		}
		used[int(addr.Port())] = true
	}
	var reserved []*net.TCPListener
	defer func() {
		for _, ln := range reserved {
			ln.Close()
		}
	}()
	var configs []tcpfilter.Config
	var b strings.Builder
	tail := f.template
	v6 := ipv6Sockets()
	for _, l := range f.plan.Listeners {
		var before string
		var found bool
		before, tail, found = strings.Cut(tail, filterSlot)
		if !found {
			return nil, errors.New("缺少 TCP 过滤入口")
		}
		var upstream string
		for {
			ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				return nil, fmt.Errorf("分配 Realm 回环端口失败: %w", err)
			}
			reserved = append(reserved, ln)
			if !used[ln.Addr().(*net.TCPAddr).Port] {
				upstream = ln.Addr().String()
				break
			}
		}
		b.WriteString(before)
		fmt.Fprintf(&b, "\nlisten = %q\n", upstream)
		if !v6 {
			l.Listen = strings.Replace(l.Listen, "[::]:", "0.0.0.0:", 1)
		}
		configs = append(configs, tcpfilter.Config{
			Listen: l.Listen, Upstream: upstream, Block: f.plan.Block,
			AcceptProxy: l.AcceptProxy, SendProxyV1: l.SendProxyV1,
			RealmIPHash: l.IPHash, GreetingDelay: 200 * time.Millisecond,
		})
	}
	b.WriteString(tail)
	content := realmFixFile("config.toml", b.String())
	return configs, writeFileAtomic(filepath.Join(dir, "config.toml"), []byte(content), 0o600)
}

// Verify the child owns every loopback listener, without dialing a probe that
// would create real upstream traffic or advance round-robin balancing.
func realmOwnsListeners(pid int, expected map[string]bool) (bool, error) {
	root := filepath.Join("/proc", strconv.Itoa(pid))
	fds, err := os.ReadDir(filepath.Join(root, "fd"))
	if err != nil {
		return false, err
	}
	sockets := make(map[string]bool)
	for _, fd := range fds {
		target, err := os.Readlink(filepath.Join(root, "fd", fd.Name()))
		if err == nil && strings.HasPrefix(target, "socket:[") {
			sockets[target] = true
		}
	}
	file, err := os.Open(filepath.Join(root, "net/tcp"))
	if err != nil {
		return false, err
	}
	defer file.Close()
	found := 0
	sc := bufio.NewScanner(file)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 10 && fields[3] == "0A" && expected[fields[1]] && sockets["socket:["+fields[9]+"]"] {
			found++
			if found == len(expected) {
				return true, nil
			}
		}
	}
	return false, sc.Err()
}

func (p *process) startFilters(pid int, configs []tcpfilter.Config) error {
	expected := make(map[string]bool, len(configs))
	for _, c := range configs {
		addr := netip.MustParseAddrPort(c.Upstream)
		expected[fmt.Sprintf("0100007F:%04X", addr.Port())] = true
	}
	deadline := time.Now().Add(time.Second)
	for {
		ok, err := realmOwnsListeners(pid, expected)
		if err != nil {
			return fmt.Errorf("确认 Realm 回环监听失败: %w", err)
		}
		if ok {
			break
		}
		if time.Now().After(deadline) {
			return errors.New("Realm 回环监听未就绪")
		}
		select {
		case <-p.stopCh:
			return context.Canceled
		case <-time.After(25 * time.Millisecond):
		}
	}
	for _, c := range configs {
		s, err := tcpfilter.Start(context.Background(), c)
		if err != nil {
			return fmt.Errorf("启动 TCP 过滤入口 %s 失败: %w", c.Listen, err)
		}
		p.mu.Lock()
		p.filters = append(p.filters, s)
		p.mu.Unlock()
		go func() {
			if err := s.Wait(); err != nil {
				p.logs.add(fmt.Sprintf("[flzx] TCP 过滤入口 %s 异常停止: %v", c.Listen, err))
				p.mu.Lock()
				if p.pid == pid && slices.Contains(p.filters, s) {
					signalGroup(pid, syscall.SIGTERM)
				}
				p.mu.Unlock()
			}
		}()
	}
	return nil
}

func (p *process) stopFilters() {
	p.mu.Lock()
	p.running = false
	servers := p.filters
	p.filters = nil
	p.mu.Unlock()
	for _, s := range servers {
		_ = s.Close()
	}
}

func (p *process) filterStats() *FilterStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.running || len(p.filters) == 0 {
		return nil
	}
	out := &FilterStats{Listeners: len(p.filters)}
	for _, s := range p.filters {
		st := s.Stats()
		out.Accepted += st.Accepted
		out.Active += st.Active
		out.Forwarded += st.Forwarded
		out.BlockedHTTP += st.BlockedHTTP
		out.BlockedTLS += st.BlockedTLS
		out.BlockedSOCKS += st.BlockedSOCKS
		out.Timeouts += st.Timeouts
		out.OverLimit += st.OverLimit
		out.BufferLimited += st.BufferLimited
		out.ReservedBytes += st.ReservedBytes
		out.Errors += st.Errors
	}
	return out
}
