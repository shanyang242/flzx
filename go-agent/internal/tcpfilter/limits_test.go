package tcpfilter

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"testing"
)

func TestRealmHashIntervals(t *testing.T) {
	r, err := loadRealmRing()
	if err != nil {
		t.Fatal(err)
	}
	for i, peer := range r.peers {
		ip := peer.AddrPort().Addr()
		if !ip.Is4() || !ip.IsLoopback() || peer.Port != 0 || r.index(ip) != i {
			t.Fatalf("interval %d: wrong loopback peer %v", i, peer)
		}
	}
	for _, tc := range []struct {
		client string
		hash   uint32
		index  int
	}{
		{"127.0.0.1", 1377088961, 39},
		{"192.0.2.1", 285828385, 6},
		{"203.0.113.45", 2262376864, 62},
		{"::1", 3304652050, 93},
		{"2001:db8::41", 1214199617, 35},
	} {
		addr := netip.MustParseAddr(tc.client)
		for _, port := range []int{1234, 56543} {
			client := &net.TCPAddr{IP: net.ParseIP(tc.client), Port: port}
			peer := r.peer(client, addr.Is6())
			if realmHash(addr.AsSlice()) != tc.hash || peer != &r.peers[tc.index] {
				t.Fatalf("%s: got peer %s, want interval %d", client, peer, tc.index)
			}
		}
	}
}

func TestRealmPeerAndProxyAreIndependent(t *testing.T) {
	s, ln := newFilter(t, Config{Block: blockAll, RealmIPHash: true, SendProxyV1: true})
	for range 2 {
		client := dialFilter(t, s)
		if _, err := io.WriteString(client, "hello"); err != nil {
			t.Fatal(err)
		}
		remote := acceptUpstream(t, ln)
		src := client.LocalAddr().(*net.TCPAddr)
		peer := remote.RemoteAddr().(*net.TCPAddr)
		if !peer.IP.Equal(s.ring.peer(src, false).IP) || peer.IP.Equal(src.IP) {
			t.Fatalf("unexpected hash peer %v for %v", peer, src)
		}
		want := fmt.Sprintf("PROXY TCP4 127.0.0.1 127.0.0.1 %d %d\r\nhello", src.Port, s.Addr().(*net.TCPAddr).Port)
		buf := make([]byte, len(want))
		if _, err := io.ReadFull(remote, buf); err != nil || string(buf) != want {
			t.Fatalf("wrong original endpoint or data: %q %v", buf, err)
		}
		client.Close()
		remote.Close()
	}
}

func TestSharedBudgetReleasedOnBlockAndShutdown(t *testing.T) {
	const one = 8*DefaultSocketBuffer + 2*relayChunk
	budget := NewBufferBudget(one)
	cfg := Config{Block: blockAll, Budget: budget}
	first, _ := newFilter(t, cfg)
	second, ln := newFilter(t, cfg)
	if first.Capacity() != 1 || second.Capacity() != 1 {
		t.Fatal("budget not reflected in capacity")
	}
	blocked := dialFilter(t, first)
	waitStats(t, first, func(s Stats) bool { return s.ReservedBytes == one && s.Active == 1 })
	requireClosed(t, dialFilter(t, second))
	if st := second.Stats(); st.BufferLimited != 1 || st.Forwarded != 0 || st.OverLimit != 0 {
		t.Fatalf("budget rejection: %+v", st)
	}
	if _, err := io.WriteString(blocked, "GET /"); err != nil {
		t.Fatal(err)
	}
	requireClosed(t, blocked)
	waitStats(t, first, func(s Stats) bool { return s.BlockedHTTP == 1 && s.ReservedBytes == 0 })
	allowed := dialFilter(t, second)
	if _, err := io.WriteString(allowed, "hello"); err != nil {
		t.Fatal(err)
	}
	acceptUpstream(t, ln)
	waitStats(t, second, func(s Stats) bool { return s.Forwarded == 1 && s.ReservedBytes == one })
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if got := budget.used.Load(); got != 0 {
		t.Fatalf("leaked %d bytes", got)
	}
}

func TestConcurrentBufferReservations(t *testing.T) {
	budget := NewBufferBudget(25)
	var contenders sync.WaitGroup
	var holders sync.WaitGroup
	release := make(chan struct{})
	defer func() {
		close(release)
		holders.Wait()
		if budget.used.Load() != 0 {
			t.Error("budget leaked after concurrent release")
		}
	}()
	contenders.Add(128)
	for range 128 {
		holders.Go(func() {
			ok := budget.acquire(3)
			contenders.Done()
			if ok {
				<-release
				budget.release(3)
			}
		})
	}
	contenders.Wait()
	if got := budget.used.Load(); got != 24 {
		t.Fatalf("reserved %d, want 24", got)
	}
}

func TestBoundedRelayStreamsPastChunkBoundary(t *testing.T) {
	for _, size := range []int{relayChunk, 4 * relayChunk, 8*relayChunk + 3} {
		s, ln := newFilter(t, Config{Block: blockAll, SocketBufferBytes: 16 << 10})
		client := dialFilter(t, s)
		data := bytes.Repeat([]byte{'Z'}, size)
		sent := make(chan error, 1)
		go func() {
			_, err := client.Write(data)
			if err == nil {
				err = client.CloseWrite()
			}
			sent <- err
		}()
		remote := acceptUpstream(t, ln)
		got, err := io.ReadAll(remote)
		if err != nil || !bytes.Equal(data, got) {
			t.Fatalf("read %d bytes, want %d: %v", len(got), size, err)
		}
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
		if err := remote.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		waitStats(t, s, func(st Stats) bool { return st.Active == 0 && st.ReservedBytes == 0 })
	}
}
