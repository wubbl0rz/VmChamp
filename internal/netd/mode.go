package netd

// A running machine's network mode changes in place (SetMode, the
// control socket's "mode NAME"): its policy, whether the host alias
// reaches the host, and which DNS answers (filtered's by the rules, the
// others' by the host's resolver). Flows the new mode refuses end at
// once; into filtered every open flow ends (none was vetted by the
// rules nor showed its name).

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// mode is the policy in force.
type mode struct {
	name      string // the network mode's name ("" if Config gave none)
	policy    Policy
	hostAlias bool // Network.HostAlias reaches the host's 127.0.0.1
}

// policy is the Policy in force.
func (n *Net) policy() Policy { return n.mode.Load().policy }

// hostAlias tells whether the host alias reaches the host now.
func (n *Net) hostAlias() bool { return n.mode.Load().hostAlias }

// Mode is the name of the network mode in force.
func (n *Net) Mode() string { return n.mode.Load().name }

// SetMode puts the network mode name in force, with its policy p and
// whether the host alias reaches the host. The guest's open TCP and UDP
// flows that it refuses end (all of them into filtered from another
// mode), and the DNS over TCP connections of the other kind of DNS.
// Pings are vetted per packet anyway.
func (n *Net) SetMode(name string, p Policy, hostAlias bool) {
	if p == nil {
		return
	}
	m := &mode{name: name, policy: p, hostAlias: hostAlias}
	old := n.mode.Swap(m)
	_, wasFiltered := old.policy.(*egress.Filter)
	_, filtered := p.(*egress.Filter)
	n.mu.Lock()
	var cut []*openFlow
	for f := range n.open {
		if filtered && !wasFiltered {
			cut = append(cut, f)
			continue
		}
		if _, err := n.route(m, f.dst, f.proto, false); err != nil {
			cut = append(cut, f)
		}
	}
	n.mu.Unlock()
	for _, f := range cut {
		f.close()
	}
	if filtered != wasFiltered && n.dns != nil {
		n.dns.closeTCP()
	}
	n.cfg.Log(fmt.Sprintf("network mode %s → %s: %d open flows ended", old.name, name, len(cut)))
}

// switchMode is the control socket's "mode NAME": Config.Modes's policy
// of NAME put in force. It ends a timed switch (SwitchModeUntil).
func (n *Net) switchMode(name string) error {
	if n.cfg.Modes == nil {
		return errors.New("this netd does not switch modes")
	}
	p, hostAlias, err := n.cfg.Modes(name)
	if err != nil {
		return err
	}
	n.tmu.Lock()
	defer n.tmu.Unlock()
	n.stopTimed()
	n.SetMode(name, p, hostAlias)
	return nil
}

// ModeState is the network mode in force, and of a timed switch
// (SwitchModeUntil) when it ends and the mode after it: what the control
// socket's "mode" answers, its String.
type ModeState struct {
	Mode  string
	Until time.Time // zero: not timed
	After string    // the mode at Until
}

// Timed tells whether s is a timed switch.
func (s ModeState) Timed() bool { return !s.Until.IsZero() }

// String is s as the control socket says it: "internet", or "internet
// until 1764855120 then filtered" (Until in Unix seconds).
func (s ModeState) String() string {
	if !s.Timed() {
		return s.Mode
	}
	return fmt.Sprintf("%s until %d then %s", s.Mode, s.Until.Unix(), s.After)
}

// ParseModeState parses ModeState's String.
func ParseModeState(line string) (ModeState, error) {
	f := strings.Fields(line)
	switch {
	case len(f) == 1:
		return ModeState{Mode: f[0]}, nil
	case len(f) == 5 && f[1] == "until" && f[3] == "then":
		u, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil || u <= 0 {
			return ModeState{}, fmt.Errorf("mode %q: until wants Unix seconds", line)
		}
		return ModeState{Mode: f[0], Until: time.Unix(u, 0), After: f[4]}, nil
	}
	return ModeState{}, fmt.Errorf("mode %q: want NAME or NAME until UNIXTIME then NAME", line)
}

// State is the network mode in force, with the timed switch if one is.
func (n *Net) State() ModeState {
	n.tmu.Lock()
	defer n.tmu.Unlock()
	s := ModeState{Mode: n.Mode()}
	if t := n.timed; t != nil {
		s.Until, s.After = t.until, t.after
	}
	return s
}

// timedSwitch is a mode in force until a time, then after.
type timedSwitch struct {
	until time.Time // wall clock: no monotonic reading
	after string
	stop  chan struct{}
}

// wallCheck is how often a timed switch looks at the wall clock while
// it waits: a suspended host's monotonic clock stands still.
var wallCheck = 10 * time.Second

// SwitchModeUntil puts the network mode name in force until until, then
// after by itself (both by Config.Modes), as SetMode does: the control
// socket's "mode NAME until UNIXTIME then AFTER". Another switch before
// then ends it, as Close does (a new netd starts in its mode of start).
func (n *Net) SwitchModeUntil(name string, until time.Time, after string) error {
	if n.cfg.Modes == nil {
		return errors.New("this netd does not switch modes")
	}
	until = until.Round(0)
	if !until.After(time.Now()) {
		return fmt.Errorf("the end of the switch to %s, %s, is past", name, until.Format(time.RFC3339))
	}
	if name == after {
		return fmt.Errorf("a timed switch to %s goes back to %s: the same", name, after)
	}
	if _, _, err := n.cfg.Modes(after); err != nil {
		return err
	}
	p, hostAlias, err := n.cfg.Modes(name)
	if err != nil {
		return err
	}
	n.tmu.Lock()
	defer n.tmu.Unlock()
	n.stopTimed()
	n.SetMode(name, p, hostAlias)
	t := &timedSwitch{until: until, after: after, stop: make(chan struct{})}
	n.timed = t
	n.cfg.Log(fmt.Sprintf("network mode %s until %s, then %s", name, until.Format(time.RFC3339), after))
	go n.expire(t)
	return nil
}

// denyAll refuses every destination.
type denyAll struct{}

func (denyAll) VetAddr(netip.AddrPort, string) error { return egress.Denied("no network") }

// QueryMode asks the netd of the control socket ctl for its ModeState.
func QueryMode(ctx context.Context, ctl string) (ModeState, error) {
	lines, err := Control(ctx, ctl, "mode")
	if err != nil {
		return ModeState{}, err
	}
	if len(lines) != 1 {
		return ModeState{}, fmt.Errorf("netd: mode answered %q", lines)
	}
	return ParseModeState(lines[0])
}

// FileLine is the line of the control command files for the file what
// ("rules", "groups"): good, the time of the version in force (zero:
// none read without errors).
func FileLine(what string, good time.Time) string {
	if good.IsZero() {
		return what + " none"
	}
	return fmt.Sprintf("%s good %d", what, good.UnixNano())
}

// QueryFiles asks the netd of the control socket ctl how it goes by its
// files (the control command files): by what ("rules", "groups"), the
// time of the version in force, zero if none read without errors.
func QueryFiles(ctx context.Context, ctl string) (map[string]time.Time, error) {
	lines, err := Control(ctx, ctl, "files")
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	for _, l := range lines {
		f := strings.Fields(l)
		switch {
		case len(f) == 2 && f[1] == "none":
			out[f[0]] = time.Time{}
		case len(f) == 3 && f[1] == "good":
			n, err := strconv.ParseInt(f[2], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("netd: files answered %q", l)
			}
			out[f[0]] = time.Unix(0, n)
		default:
			return nil, fmt.Errorf("netd: files answered %q", l)
		}
	}
	return out, nil
}

// stopTimed ends the timed switch, if any, without a switch; n.tmu held.
func (n *Net) stopTimed() {
	if n.timed != nil {
		close(n.timed.stop)
		n.timed = nil
	}
}

// expire puts t's mode after in force at t's end, unless it was stopped.
func (n *Net) expire(t *timedSwitch) {
	for {
		// Wall clock against wall clock (until has no monotonic reading).
		wait := time.Until(t.until)
		if wait <= 0 {
			break
		}
		tm := time.NewTimer(min(wait, wallCheck))
		select {
		case <-t.stop:
			tm.Stop()
			return
		case <-tm.C:
		}
	}
	n.tmu.Lock()
	defer n.tmu.Unlock()
	if n.timed != t {
		return
	}
	n.timed = nil
	p, hostAlias, err := n.cfg.Modes(t.after)
	if err != nil {
		// Checked at the switch: should not happen. Not open for longer
		// than asked: the strictest there is.
		n.cfg.Log(fmt.Sprintf("the timed network %s ended, but %s: %v; nothing gets out now", n.Mode(), t.after, err))
		p, hostAlias = denyAll{}, false
	}
	n.cfg.Log(fmt.Sprintf("the timed network %s ended", n.Mode()))
	n.SetMode(t.after, p, hostAlias)
}

// openFlow is a guest flow to dst by proto ("tcp", "udp") that close
// ends.
type openFlow struct {
	dst   netip.AddrPort
	proto string
	close func()
}

// track counts a guest flow to dst in n.open until the func it returns
// is called; SetMode ends it with close if the new mode refuses it.
func (n *Net) track(dst netip.AddrPort, proto string, close func()) func() {
	f := &openFlow{dst: dst, proto: proto, close: sync.OnceFunc(close)}
	n.mu.Lock()
	n.open[f] = struct{}{}
	n.mu.Unlock()
	return n.untrack(f)
}

func (n *Net) untrack(f *openFlow) func() {
	return func() {
		n.mu.Lock()
		delete(n.open, f)
		n.mu.Unlock()
	}
}

// admit vets a new guest flow to dst by the mode in force (route; a
// refusal is logged: ok false) and counts it in n.open at once, before
// it dials: a switch from then on ends it (close) if the new mode
// refuses it. m is the mode that vetted it, to where it goes on the
// host. A switch between the vetting and the count is seen under n.mu
// (SetMode swaps the mode, then walks n.open under it): vetted again.
func (n *Net) admit(dst netip.AddrPort, proto string, close func()) (m *mode, to netip.AddrPort, untrack func(), ok bool) {
	f := &openFlow{dst: dst, proto: proto, close: sync.OnceFunc(close)}
	for {
		m = n.mode.Load()
		to, err := n.route(m, dst, proto, true)
		if err != nil {
			n.refused(proto, dst, err)
			return nil, dst, nil, false
		}
		n.mu.Lock()
		if n.mode.Load() != m {
			n.mu.Unlock()
			continue
		}
		n.open[f] = struct{}{}
		n.mu.Unlock()
		return m, to, n.untrack(f), true
	}
}

// dnsDemux hands what comes to the gateway's port 53 to one of two DNS
// servers by the mode in force (filtered: the rules', else the host
// resolver's): each serves its own PacketConn and Listener, fed from the
// real ones.
type dnsDemux struct {
	uc       net.PacketConn
	tl       net.Listener
	filtered dnsEnd
	plain    dnsEnd
	isFilt   func() bool
	// host answers the plain server's queries for the host's and the
	// LAN's names itself, and goes over its answers (LV-3, H2); nil:
	// none.
	host *hostNames

	// maxTCP: DNS over TCP connections open at once (flowLimits'
	// maxDNSTCP); past it the oldest is closed for a new one. maxTCP
	// counts forwarded flows only, and each of these holds a goroutine
	// and buffers in netd (~12 KB) while a query every few seconds keeps
	// it open.
	maxTCP int

	mu    sync.Mutex
	conns map[net.Conn]dnsConn // open DNS over TCP connections
	seq   uint64
}

// dnsConn is an open DNS over TCP connection: filtered's?, and its
// place in the order they came.
type dnsConn struct {
	filtered bool
	seq      uint64
}

// dnsEnd is one DNS server's side.
type dnsEnd struct {
	udp *chanPacketConn
	tcp *chanListener
}

func newDNSDemux(uc net.PacketConn, tl net.Listener, filtered func() bool, maxTCP int) *dnsDemux {
	end := func() dnsEnd {
		return dnsEnd{udp: newChanPacketConn(uc), tcp: newChanListener(tl.Addr())}
	}
	d := &dnsDemux{uc: uc, tl: tl, filtered: end(), plain: end(), isFilt: filtered, maxTCP: maxTCP, conns: map[net.Conn]dnsConn{}}
	d.plain.udp.out = func(b []byte) []byte {
		if d.host == nil {
			return nil
		}
		return d.host.answer(b)
	}
	return d
}

// serve feeds both servers until the real conns close.
func (d *dnsDemux) serve() {
	go func() {
		for {
			c, err := d.tl.Accept()
			if err != nil {
				return
			}
			f := d.isFilt()
			d.mu.Lock()
			var oldest net.Conn
			if d.maxTCP > 0 && len(d.conns) >= d.maxTCP {
				var at uint64
				for o, dc := range d.conns {
					if oldest == nil || dc.seq < at {
						oldest, at = o, dc.seq
					}
				}
				delete(d.conns, oldest)
			}
			d.seq++
			d.conns[c] = dnsConn{filtered: f, seq: d.seq}
			d.mu.Unlock()
			if oldest != nil {
				oldest.Close()
			}
			tc := &trackedConn{Conn: c, done: func() {
				d.mu.Lock()
				delete(d.conns, c)
				d.mu.Unlock()
			}}
			var pc net.Conn = tc
			if !f && d.host != nil {
				pc = &hostNamesConn{Conn: tc, h: d.host}
			}
			if !d.end(f).tcp.put(pc) {
				tc.Close()
			}
		}
	}()
	buf := make([]byte, 65535)
	for {
		k, from, err := d.uc.ReadFrom(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return
		}
		f := d.isFilt()
		if !f && d.host != nil {
			if r := d.host.reply(buf[:k]); r != nil {
				d.uc.WriteTo(r, from)
				continue
			}
		}
		d.end(f).udp.put(append([]byte(nil), buf[:k]...), from)
	}
}

func (d *dnsDemux) end(filtered bool) dnsEnd {
	if filtered {
		return d.filtered
	}
	return d.plain
}

// closeTCP closes the open DNS over TCP connections: a mode switch.
func (d *dnsDemux) closeTCP() {
	d.mu.Lock()
	var cs []net.Conn
	for c := range d.conns {
		cs = append(cs, c)
	}
	d.mu.Unlock()
	for _, c := range cs {
		c.Close()
	}
}

func (d *dnsDemux) close() {
	d.uc.Close()
	d.tl.Close()
	for _, e := range []dnsEnd{d.filtered, d.plain} {
		e.udp.Close()
		e.tcp.Close()
	}
	d.closeTCP()
}

// trackedConn calls done once when closed.
type trackedConn struct {
	net.Conn
	once sync.Once
	done func()
}

func (c *trackedConn) Close() error {
	c.once.Do(c.done)
	return c.Conn.Close()
}

// datagram is one query and its sender.
type datagram struct {
	b    []byte
	from net.Addr
}

// chanPacketConn is a PacketConn whose reads come from put and whose
// writes go to the real one. Its deadlines do nothing: a read waits for
// a datagram or Close.
type chanPacketConn struct {
	net.PacketConn
	in     chan datagram
	done   chan struct{}
	closer sync.Once
	// out, if set, gives what to write instead of a datagram: nil, the
	// datagram; empty, nothing.
	out func([]byte) []byte
}

func (c *chanPacketConn) WriteTo(p []byte, to net.Addr) (int, error) {
	if c.out != nil {
		if b := c.out(p); b != nil {
			if len(b) > 0 {
				if _, err := c.PacketConn.WriteTo(b, to); err != nil {
					return 0, err
				}
			}
			return len(p), nil
		}
	}
	return c.PacketConn.WriteTo(p, to)
}

func newChanPacketConn(real net.PacketConn) *chanPacketConn {
	return &chanPacketConn{PacketConn: real, in: make(chan datagram, 64), done: make(chan struct{})}
}

// put queues a datagram; a full queue drops it (UDP's lot).
func (c *chanPacketConn) put(b []byte, from net.Addr) {
	select {
	case c.in <- datagram{b, from}:
	default:
	}
}

func (c *chanPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	select {
	case d := <-c.in:
		return copy(p, d.b), d.from, nil
	case <-c.done:
		return 0, nil, net.ErrClosed
	}
}

func (c *chanPacketConn) Close() error {
	c.closer.Do(func() { close(c.done) })
	return nil
}

func (c *chanPacketConn) SetDeadline(time.Time) error      { return nil }
func (c *chanPacketConn) SetReadDeadline(time.Time) error  { return nil }
func (c *chanPacketConn) SetWriteDeadline(time.Time) error { return nil }

// chanListener is a Listener whose connections come from put.
type chanListener struct {
	addr   net.Addr
	in     chan net.Conn
	done   chan struct{}
	closer sync.Once
}

func newChanListener(addr net.Addr) *chanListener {
	return &chanListener{addr: addr, in: make(chan net.Conn), done: make(chan struct{})}
}

// put hands c to Accept; false: closed.
func (l *chanListener) put(c net.Conn) bool {
	select {
	case l.in <- c:
		return true
	case <-l.done:
		return false
	}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.in:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	l.closer.Do(func() { close(l.done) })
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }
