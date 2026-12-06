package netd

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

const dialTimeout = 30 * time.Second

// The guest's flows on the host, per VM: each holds a host socket and
// buffers (UDP ~130 KiB, TCP see tcpBudget), so a guest that opened
// them without end would take the host's memory. Past the TCP cap a new
// connection is refused (and logged): an open one may be busy. Past the
// UDP cap the flow idle the longest is closed for the new one: UDP has
// no end, and a DNS checker (a new source port per query) would fill
// the cap with flows that wait out udpIdle. Idle ones end. A Net takes
// them as New finds them: tests set them before.
var limits = flowLimits{
	maxUDP:        1024,
	maxTCP:        4096,
	udpIdle:       90 * time.Second,
	udpUnanswered: 30 * time.Second,            // nothing came back yet, as from a blackhole
	tcpIdle:       2*time.Hour + 4*time.Minute, // RFC 5382's floor for a NAT's established connections
	tcpMem:        128 << 20,
	maxDNSTCP:     64,
}

type flowLimits struct {
	maxUDP, maxTCP                  int32
	udpIdle, udpUnanswered, tcpIdle time.Duration
	// tcpMem is what the buffers of a machine's TCP flows may hold in
	// netd (tcpBudget); past it each new flow gets the least.
	tcpMem int64
	// maxDNSTCP: DNS over TCP connections to the gateway open at once;
	// past it the oldest is closed for the new one.
	maxDNSTCP int
}

var (
	loopback       = netip.MustParseAddr("127.0.0.1")
	broadcast      = netip.MustParseAddr("255.255.255.255")
	errLocal       = errors.New("in the VM's subnet")
	errNot4        = errors.New("not an IPv4 address")
	errLoopback    = errors.New("a loopback address")
	errUnspec      = errors.New("an unspecified address (0.0.0.0/8)")
	errForwardPort = errors.New("a forward of a vmchamp machine on the host (its ssh or vmchamp-forward)")
)

// target is where a guest flow to dst goes on the host; ok false: refused
// (and logged).
func (n *Net) target(dst netip.AddrPort, proto string) (netip.AddrPort, bool) {
	to, err := n.route(n.mode.Load(), dst, proto, true)
	if err != nil {
		n.refused(proto, dst, err)
		return dst, false
	}
	return to, true
}

// route is where a guest flow to dst goes on the host in mode m, or why
// m refuses it. ports: refuse a forward of a machine on the host (ssh,
// vmchamp-forward)
// (Config.Ports) behind the host alias.
func (n *Net) route(m *mode, dst netip.AddrPort, proto string, ports bool) (netip.AddrPort, error) {
	a := dst.Addr()
	switch {
	case !a.Is4():
		return dst, errNot4
	case a.As4()[0] == 0:
		// 0.0.0.0 is the host itself to Linux; the rest of 0.0.0.0/8
		// is no destination either. gVisor drops TCP and UDP to them
		// before a forwarder, not ICMP (and no path should depend on it).
		return dst, errUnspec
	case a.IsLoopback():
		// The guest's own; the host's is at the host alias.
		return dst, errLoopback
	case a == n.cfg.Network.HostAlias() && m.hostAlias:
		a = loopback
		if ports && proto == "tcp" && n.forwardPort(dst.Port()) {
			return dst, errForwardPort
		}
	case n.cfg.Network.Contains(a):
		return dst, errLocal
	}
	to := netip.AddrPortFrom(a, dst.Port())
	if err := m.policy.VetAddr(to, proto); err != nil {
		return dst, err
	}
	return to, nil
}

func (n *Net) refused(proto string, dst netip.AddrPort, err error) {
	n.recordFlow(proto, dst, err)
	if proto == "icmp" {
		n.deny.Deny("deny icmp %s: %v", dst.Addr(), err)
		return
	}
	n.deny.Deny("deny %s %s: %v", proto, dst, err)
}

// take counts a new flow in c; false (refused and logged): max are open.
func (n *Net) take(c *atomic.Int32, max int32, proto string, dst netip.AddrPort) bool {
	if c.Add(1) > max {
		c.Add(-1)
		n.deny.Deny("deny %s %s: %d %s flows open, the most a machine gets", proto, dst, max, proto)
		return false
	}
	return true
}

// forwardTCP dials the destination first, so a refused or failed dial
// resets the guest's connection. The flow is open (n.open) from the
// start, also while it dials or shows its name: a mode switch then
// ends it too (the dial is cancelled, the guest's connection reset).
func (n *Net) forwardTCP(r *tcp.ForwarderRequest) {
	id := r.ID()
	dst := netip.AddrPortFrom(netipAddr(id.LocalAddress), id.LocalPort)
	fl := newTCPFlow()
	defer fl.close()
	m, to, untrack, ok := n.admit(dst, "tcp", fl.close)
	if !ok {
		r.Complete(true)
		return
	}
	defer untrack()
	if !n.take(&n.tcpFlows, n.lim.maxTCP, "tcp", dst) {
		r.Complete(true)
		return
	}
	defer n.tcpFlows.Add(-1)
	if f, _ := m.policy.(*egress.Filter); f != nil {
		// Network mode filtered: maybe the name the flow carries first.
		need, err := f.Flow(to, "tcp")
		if err != nil {
			n.refused("tcp", dst, err)
			r.Complete(true)
			return
		}
		if need != egress.Pass {
			n.forwardPeek(r, fl, f, need, dst, to)
			return
		}
	}
	out, err := n.dialTCP(fl.ctx, dst, to)
	if err != nil || !fl.add(out) {
		r.Complete(true)
		return
	}
	in, bufs, ok := n.acceptGuest(r, fl)
	if !ok {
		return
	}
	defer bufs.release()
	pipe(in, out, n.lim.tcpIdle, bufs.pipe, nil)
}

// tcpFlow is a guest TCP flow from its first packet on: close cancels
// its dial (ctx) and closes its connections, also those added later.
type tcpFlow struct {
	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	conns  []net.Conn
	closed bool
}

func newTCPFlow() *tcpFlow {
	ctx, cancel := context.WithCancel(context.Background())
	return &tcpFlow{ctx: ctx, cancel: cancel}
}

// add makes c one of f's connections; false (c closed): f is closed.
func (f *tcpFlow) add(c net.Conn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		c.Close()
		return false
	}
	f.conns = append(f.conns, c)
	return true
}

func (f *tcpFlow) close() {
	f.cancel()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	for _, c := range f.conns {
		c.Close()
	}
	f.conns = nil
}

// acceptGuest completes the guest's connection of r, with buffers from the
// machine's budget (tcpBudget; bufs.release gives them back), as one
// of fl's connections; false: it failed, or fl ended meanwhile.
func (n *Net) acceptGuest(r *tcp.ForwarderRequest, fl *tcpFlow) (in net.Conn, bufs flowBufs, ok bool) {
	var wq waiter.Queue
	ep, terr := r.CreateEndpoint(&wq)
	r.Complete(false)
	if terr != nil {
		return nil, flowBufs{}, false
	}
	bufs = n.tcpMem.reserve()
	// Both of gVisor's buffers set: no growth past them (moderation,
	// send buffer auto tuning), so a flow whose far end stalls holds
	// at most these.
	ep.SocketOptions().SetReceiveBufferSize(int64(bufs.stack), true)
	ep.SocketOptions().SetSendBufferSize(int64(bufs.stack), true)
	c := gonet.NewTCPConn(&wq, ep)
	if !fl.add(c) {
		bufs.release()
		return nil, flowBufs{}, false
	}
	return c, bufs, true
}

// forwardPort tells whether a netd, this one or another machine's,
// or a bridge, forwards port on the host's loopback into its machine
// (Config.Ports).
func (n *Net) forwardPort(port uint16) bool {
	return n.cfg.Ports != nil && n.cfg.Ports.Has(port)
}

// dialTCP dials to, the host's side of the guest's dst (target). Once
// more after the dial for the host's loopback: a forward whose netd
// started meanwhile claimed its port before it listened, so it is
// claimed by now if the dial reached it.
func (n *Net) dialTCP(ctx context.Context, dst, to netip.AddrPort) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	out, err := n.cfg.Dial(ctx, "tcp", to)
	if err != nil {
		return nil, err
	}
	if to.Addr() == loopback && n.forwardPort(to.Port()) {
		out.Close()
		n.refused("tcp", dst, errForwardPort)
		return nil, errForwardPort
	}
	return out, nil
}

// pipe copies both ways, half-closing each, until both are done; idle
// (not 0) without a byte either way closes both. buf is the size of
// each way's buffer (0: maxPipeBuf); in (nil: a plain copy) copies a's
// bytes to b instead, with a buffer of that size.
func pipe(a, b net.Conn, idle time.Duration, buf int, in func(dst io.Writer, src io.Reader, buf []byte) error) {
	if buf <= 0 {
		buf = maxPipeBuf
	}
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	if idle > 0 {
		done := make(chan struct{})
		defer close(done)
		go func() {
			t := time.NewTimer(idle)
			defer t.Stop()
			for {
				select {
				case <-done:
					return
				case <-t.C:
				}
				if d := time.Since(time.Unix(0, last.Load())); d < idle {
					t.Reset(idle - d)
					continue
				}
				a.Close()
				b.Close()
				return
			}
		}()
	}
	var wg sync.WaitGroup
	cp := func(dst, src net.Conn, in func(io.Writer, io.Reader, []byte) error) {
		defer wg.Done()
		bp := getBuf(buf)
		var err error
		if in != nil {
			err = in(dst, activity{src, &last}, *bp)
		} else {
			// Hidden ReadFrom and WriteTo: theirs copy 32 KiB at a time.
			_, err = io.CopyBuffer(struct{ io.Writer }{dst}, activity{src, &last}, *bp)
		}
		putBuf(bp)
		cw, ok := dst.(interface{ CloseWrite() error })
		if err != nil || !ok {
			a.Close()
			b.Close()
			return
		}
		cw.CloseWrite()
	}
	wg.Add(2)
	go cp(b, a, in)
	go cp(a, b, nil)
	wg.Wait()
	a.Close()
	b.Close()
}

// activity is a Reader that notes the time of each read with data.
type activity struct {
	r    io.Reader
	last *atomic.Int64
}

func (a activity) Read(p []byte) (int, error) {
	k, err := a.r.Read(p)
	if k > 0 {
		a.last.Store(time.Now().UnixNano())
	}
	return k, err
}

// forwardUDP handles a new guest UDP flow; false (refused) makes the stack
// answer ICMP port unreachable.
func (n *Net) forwardUDP(r *udp.ForwarderRequest) bool {
	id := r.ID()
	dst := netip.AddrPortFrom(netipAddr(id.LocalAddress), id.LocalPort)
	a := dst.Addr()
	if a.IsMulticast() || a == broadcast || a == n.cfg.Network.Broadcast() {
		return true // dropped, unlogged: mDNS, broadcasts
	}
	u := &udpFlowState{}
	_, to, untrack, ok := n.admit(dst, "udp", u.close)
	if !ok {
		return false
	}
	var wq waiter.Queue
	ep, terr := r.CreateEndpoint(&wq)
	if terr != nil {
		untrack()
		return true
	}
	in := gonet.NewUDPConn(&wq, ep)
	if !u.add(in) {
		untrack()
		return true
	}
	n.takeUDP(dst, u)
	go func() {
		defer untrack()
		n.udpFlow(u, in, to)
	}()
	return true
}

// udpFlowState is an open guest UDP flow: when it last moved, and its
// connections, which close closes (also those added later).
type udpFlowState struct {
	last atomic.Int64 // unix nanoseconds

	mu     sync.Mutex
	conns  []net.Conn
	closed bool
}

// add makes c one of u's connections; false (c closed): u is closed.
func (u *udpFlowState) add(c net.Conn) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		c.Close()
		return false
	}
	u.conns = append(u.conns, c)
	return true
}

func (u *udpFlowState) close() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.closed = true
	for _, c := range u.conns {
		c.Close()
	}
}

// takeUDP counts u, a new flow to dst; at lim.maxUDP the flow idle the
// longest is closed for it (logged).
func (n *Net) takeUDP(dst netip.AddrPort, u *udpFlowState) {
	u.last.Store(time.Now().UnixNano())
	n.mu.Lock()
	var evicted *udpFlowState
	if int32(len(n.udp)) >= n.lim.maxUDP {
		for o := range n.udp {
			if evicted == nil || o.last.Load() < evicted.last.Load() {
				evicted = o
			}
		}
		delete(n.udp, evicted)
	}
	n.udp[u] = struct{}{}
	n.udpFlows.Store(int32(len(n.udp)))
	n.mu.Unlock()
	if evicted != nil {
		evicted.close()
		n.deny.DenyOnce("udp cap", "udp %s: %d udp flows open, the most a machine gets: closed the one idle the longest", dst, n.lim.maxUDP)
	}
}

// dropUDP is u's end: no longer counted, if eviction did not already.
func (n *Net) dropUDP(u *udpFlowState) {
	u.close()
	n.mu.Lock()
	delete(n.udp, u)
	n.udpFlows.Store(int32(len(n.udp)))
	n.mu.Unlock()
}

// udpFlow relays one guest flow until it is idle: lim.udpIdle, or
// lim.udpUnanswered while nothing came back, or evicted.
func (n *Net) udpFlow(u *udpFlowState, in *gonet.UDPConn, to netip.AddrPort) {
	defer n.dropUDP(u)
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	out, err := n.cfg.Dial(ctx, "udp", to)
	cancel()
	if err != nil || !u.add(out) {
		return
	}
	last := &u.last
	var answered atomic.Bool
	limit := func() time.Duration {
		if answered.Load() {
			return n.lim.udpIdle
		}
		return n.lim.udpUnanswered
	}
	cp := func(dst, src net.Conn) {
		buf := make([]byte, 65535)
		for {
			src.SetReadDeadline(time.Unix(0, last.Load()).Add(limit()))
			k, err := src.Read(buf)
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() && time.Since(time.Unix(0, last.Load())) < limit() {
					continue
				}
				in.Close()
				out.Close()
				return
			}
			if src == out {
				answered.Store(true)
			}
			last.Store(time.Now().UnixNano())
			dst.Write(buf[:k]) // a lost datagram is UDP's lot
		}
	}
	go cp(in, out)
	cp(out, in)
}
