package tcpfilter

import (
	"errors"
	"sync/atomic"
)

const (
	DefaultSocketBuffer = 128 << 10
	DefaultBufferBudget = 256 << 20
	relayChunk          = 64 << 10
)

// BufferBudget bounds the sum of reservations for filter-owned buffers.
// It can be shared across several listeners. This is not an RSS limit.
type BufferBudget struct {
	limit int64
	used  atomic.Int64
}

func NewBufferBudget(bytes int64) *BufferBudget { return &BufferBudget{limit: bytes} }

var processBudget = NewBufferBudget(DefaultBufferBudget)

func (b *BufferBudget) acquire(n int64) bool {
	for {
		used := b.used.Load()
		if n > b.limit-used {
			return false
		}
		if b.used.CompareAndSwap(used, used+n) {
			return true
		}
	}
}

func (b *BufferBudget) release(n int64) { b.used.Add(-n) }

func (cfg *Config) prepareBuffers() (int64, error) {
	if cfg.SocketBufferBytes == 0 {
		cfg.SocketBufferBytes = DefaultSocketBuffer
	}
	if cfg.SocketBufferBytes < 8<<10 || cfg.SocketBufferBytes > 4<<20 {
		return 0, errors.New("TCP 缓冲区须在 8 KiB 到 4 MiB 之间")
	}
	if cfg.Budget == nil {
		cfg.Budget = processBudget
	}
	// Two sockets, both directions. Linux doubles each requested socket
	// buffer for bookkeeping. Also reserve one copy chunk per direction.
	reservation := 8*int64(cfg.SocketBufferBytes) + 2*relayChunk
	if cfg.Budget.limit < reservation {
		return 0, errors.New("缓冲区总预算不足以承载一条连接")
	}
	return reservation, nil
}
