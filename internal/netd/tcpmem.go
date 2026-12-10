package netd

// The memory a machine's TCP flows hold in netd. A stalled flow fills its
// buffers (gVisor's two, pipe's two); unbounded that is ~4 MiB a flow,
// GiBs at maxTCP. So each flow takes its buffers from the machine's
// budget (limits.tcpMem) when it opens: full size while there is room, a
// share of what is left as it runs out, the least past it. All flows hold
// at most the budget plus maxTCP times the least.

import (
	"math/bits"
	"sync"
)

const (
	maxStackBuf = 1 << 20  // gVisor's buffers of a flow with room: the forwarder's window
	minStackBuf = 16 << 10 // past the budget
	maxPipeBuf  = 128 << 10
	minPipeBuf  = 8 << 10
	// shareOf: a new flow takes at most 1/shareOf of what is left.
	shareOf = 16
)

// tcpBudget is what a machine's TCP flows' buffers may hold.
type tcpBudget struct {
	mu          sync.Mutex
	used, total int64
}

// flowBufs are a flow's buffer sizes: gVisor's receive and send buffer
// (stack, each) and pipe's (pipe, each way).
type flowBufs struct {
	stack, pipe int
	release     func()
}

// reserve takes a new flow's buffers; release gives them back.
func (b *tcpBudget) reserve() flowBufs {
	b.mu.Lock()
	defer b.mu.Unlock()
	stack := pow2Floor((b.total - b.used) / shareOf)
	stack = min(max(stack, minStackBuf), maxStackBuf)
	pipe := min(max(stack/8, minPipeBuf), maxPipeBuf)
	cost := int64(2*stack + 2*pipe)
	b.used += cost
	return flowBufs{stack: stack, pipe: pipe, release: sync.OnceFunc(func() {
		b.mu.Lock()
		b.used -= cost
		b.mu.Unlock()
	})}
}

// pow2Floor is the largest power of two not above v (0 for v < 1).
func pow2Floor(v int64) int {
	if v < 1 {
		return 0
	}
	return 1 << (63 - bits.LeadingZeros64(uint64(v)))
}

// bufPools are pipe's buffers, by size: minPipeBuf << i.
var bufPools [5]sync.Pool

func poolOf(size int) *sync.Pool {
	i := bits.Len(uint(size/minPipeBuf)) - 1
	return &bufPools[min(max(i, 0), len(bufPools)-1)]
}

// getBuf is a buffer of size (a power of two from minPipeBuf to
// maxPipeBuf).
func getBuf(size int) *[]byte {
	if b, ok := poolOf(size).Get().(*[]byte); ok && len(*b) == size {
		return b
	}
	b := make([]byte, size)
	return &b
}

func putBuf(b *[]byte) { poolOf(len(*b)).Put(b) }
