package tcpfilter

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"sync"
)

// Realm 2.9.6 selects a target from the TCP peer before reading PROXY.
// FLZX emits equal weights, so each target contributes the same 129 ring
// positions. Let Realm keep its own tie ordering and select the target:
// choose a local TCP peer in the same interval as the original client.
//
// Hash and virtual-node format adapted from realm_lb (see LICENSE.realm):
// https://github.com/zhboner/realm/blob/v2.9.6/realm_lb/src/ip_hash.rs
const realmPositions = 129

type realmRing struct {
	points [realmPositions]uint32
	peers  [realmPositions]net.TCPAddr
}

func realmHash(data []byte) uint32 {
	const m uint32 = 0xc6a4a793
	h := uint32(0xbc9f1d34) ^ (uint32(len(data)) * m)
	for len(data) >= 4 {
		h = (h + binary.LittleEndian.Uint32(data)) * m
		h ^= h >> 16
		data = data[4:]
	}
	if len(data) != 0 {
		for i, b := range data {
			h += uint32(b) << (8 * i)
		}
		h *= m
		h ^= h >> 24
	}
	return h
}

func (r *realmRing) index(ip netip.Addr) int {
	hash := realmHash(ip.AsSlice())
	i := sort.Search(len(r.points), func(i int) bool { return r.points[i] >= hash })
	return i % len(r.points)
}

// Build the fixed, bounded table once. No per-client state, address
// configuration, transparent proxy privileges or public source binds.
var loadRealmRing = sync.OnceValues(func() (*realmRing, error) {
	r := new(realmRing)
	for i := range r.points {
		r.points[i] = realmHash([]byte(strconv.Itoa(i) + " 114514"))
	}
	sort.Slice(r.points[:], func(i, j int) bool { return r.points[i] < r.points[j] })
	missing := len(r.peers)
	for n := 1; n < 1<<16 && missing > 0; n++ {
		addr := netip.AddrFrom4([4]byte{127, 77, byte(n >> 8), byte(n)})
		idx := r.index(addr)
		if r.peers[idx].IP == nil {
			r.peers[idx].IP = addr.AsSlice()
			missing--
		}
	}
	if missing != 0 {
		return nil, errors.New("无法为全部 Realm IP 哈希区间分配回环地址")
	}
	return r, nil
})

func (r *realmRing) peer(client *net.TCPAddr, ipv6Listener bool) *net.TCPAddr {
	ip := client.AddrPort().Addr()
	if !ipv6Listener {
		ip = ip.Unmap()
	}
	return &r.peers[r.index(ip)]
}
