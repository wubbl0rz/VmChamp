package netd

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"sync"
	"syscall"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

const (
	pingIdle     = 10 * time.Second
	maxPings     = 256
	codeFiltered = 13 // communication administratively prohibited
)

// pingConn is an unprivileged ICMP socket for the pings with one id to
// one address: it sends echo requests (Linux's kernel sets its own id)
// and reads what came back, ICMP header first.
type pingConn interface {
	Send(msg []byte, dst netip.Addr) error
	Recv(buf []byte, deadline time.Time) (int, error)
	Close() error
}

type sockPing struct {
	c     net.PacketConn
	shape pingShape
	from  netip.Addr
	id    uint16
}

// pingShape is how the OS's ICMP datagram sockets hand what they read.
type pingShape struct {
	ipHeader bool // the IP header comes first (macOS; Linux strips it)
	ownID    bool // the kernel's own id, replies to it only (Linux); macOS keeps ours and hands every socket all ICMP
}

// reply is the ICMP message in b, a read of a socket of shape sh that
// pinged from with id; nil for what is not for it.
func (sh pingShape) reply(b []byte, from netip.Addr, id uint16) []byte {
	if sh.ipHeader {
		// Only the header length is used: BSDs hand ip_len changed.
		if len(b) < header.IPv4MinimumSize || b[0]>>4 != 4 {
			return nil
		}
		hl := int(b[0]&0x0f) * 4
		if hl < header.IPv4MinimumSize || len(b) < hl {
			return nil
		}
		if netipAddr(header.IPv4(b).SourceAddress()) != from {
			return nil
		}
		b = b[hl:]
	}
	if len(b) < header.ICMPv4MinimumSize {
		return nil
	}
	if !sh.ownID && header.ICMPv4(b).Ident() != id {
		return nil
	}
	return b
}

func openPing(from netip.Addr, id uint16) (pingConn, error) {
	fd, err := pingSocket()
	if err != nil {
		return nil, os.NewSyscallError("socket", err)
	}
	f := os.NewFile(uintptr(fd), "icmp")
	c, err := net.FilePacketConn(f)
	f.Close()
	if err != nil {
		return nil, err
	}
	return sockPing{c: c, shape: sockShape, from: from, id: id}, nil
}

func (s sockPing) Send(msg []byte, dst netip.Addr) error {
	_, err := s.c.WriteTo(msg, &net.UDPAddr{IP: dst.AsSlice()})
	return err
}

func (s sockPing) Recv(buf []byte, deadline time.Time) (int, error) {
	s.c.SetReadDeadline(deadline)
	for {
		n, _, err := s.c.ReadFrom(buf)
		if err != nil {
			return n, err
		}
		if m := s.shape.reply(buf[:n], s.from, s.id); m != nil {
			return copy(buf, m), nil
		}
	}
}

func (s sockPing) Close() error { return s.c.Close() }

type pingKey struct {
	id  uint16
	dst netip.Addr // as the guest sent it
}

type pingSession struct {
	conn pingConn
	to   netip.Addr // after NAT

	mu    sync.Mutex
	guest netip.Addr
	last  time.Time
}

type pinger struct {
	n *Net

	mu       sync.Mutex
	sessions map[pingKey]*pingSession
	denied   bool // EACCES logged
	closed   bool
}

func newPinger(n *Net) *pinger {
	return &pinger{n: n, sessions: map[pingKey]*pingSession{}}
}

// handle reports whether pkt (an IPv4 packet) was taken.
func (p *pinger) handle(pkt *stack.PacketBuffer) bool {
	h, ok := pkt.Data().PullUp(header.IPv4MinimumSize)
	if !ok || header.IPv4(h).Protocol() != uint8(header.ICMPv4ProtocolNumber) {
		return false
	}
	dst := netipAddr(header.IPv4(h).DestinationAddress())
	if dst == p.n.cfg.Network.Gateway() {
		return false // the stack answers
	}
	b := pkt.Data().AsRange().ToSlice()
	ip := header.IPv4(b)
	if !ip.IsValid(len(b)) || ip.More() || ip.FragmentOffset() != 0 {
		return true
	}
	icmp := header.ICMPv4(ip.Payload())
	if len(icmp) < header.ICMPv4MinimumSize || icmp.Type() != header.ICMPv4Echo || icmp.Code() != 0 {
		return true // other ICMP to the outside is dropped
	}
	src := netipAddr(ip.SourceAddress())
	if w := p.n.cfg.Network; w.Contains(dst) && !(dst == w.HostAlias() && p.n.hostAlias()) {
		return true
	}
	to, ok := p.n.target(netip.AddrPortFrom(dst, 0), "icmp")
	if !ok {
		p.unreachable(b, codeFiltered)
		return true
	}
	s, err := p.session(pingKey{icmp.Ident(), dst}, to.Addr())
	if err != nil {
		if errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
			p.mu.Lock()
			first := !p.denied
			p.denied = true
			p.mu.Unlock()
			if first {
				p.n.cfg.Log("icmp: no unprivileged ICMP sockets (net.ipv4.ping_group_range); pings are refused")
			}
			p.unreachable(b, codeFiltered)
		}
		return true
	}
	s.mu.Lock()
	s.guest, s.last = src, time.Now()
	s.mu.Unlock()
	msg := append([]byte(nil), icmp...)
	header.ICMPv4(msg).SetChecksum(0)
	// Linux's kernel sums it again (its own id), macOS's sends it as is.
	header.ICMPv4(msg).SetChecksum(^checksum.Checksum(msg, 0))
	s.conn.Send(msg, s.to)
	return true
}

func (p *pinger) session(k pingKey, to netip.Addr) (*pingSession, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.sessions[k]; s != nil {
		return s, nil
	}
	if p.closed || len(p.sessions) >= maxPings {
		return nil, errors.New("too many pings")
	}
	c, err := p.n.cfg.ping(to, k.id)
	if err != nil {
		return nil, err
	}
	s := &pingSession{conn: c, to: to, last: time.Now()}
	p.sessions[k] = s
	go p.replies(k, s)
	return s, nil
}

// replies hands echo replies on s to the guest until s is idle.
func (p *pinger) replies(k pingKey, s *pingSession) {
	defer func() {
		p.mu.Lock()
		delete(p.sessions, k)
		p.mu.Unlock()
		s.conn.Close()
	}()
	buf := make([]byte, 65535)
	for {
		s.mu.Lock()
		deadline := s.last.Add(pingIdle)
		s.mu.Unlock()
		n, err := s.conn.Recv(buf, deadline)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				s.mu.Lock()
				idle := time.Since(s.last) >= pingIdle
				s.mu.Unlock()
				if !idle {
					continue
				}
			}
			return
		}
		msg := header.ICMPv4(buf[:n])
		if n < header.ICMPv4MinimumSize || msg.Type() != header.ICMPv4EchoReply {
			continue
		}
		s.mu.Lock()
		guest := s.guest
		s.mu.Unlock()
		// The kernel chose the id; the guest wants its own back (the
		// sequence number is the guest's already).
		msg.SetIdent(k.id)
		msg.SetChecksum(0)
		msg.SetChecksum(^checksum.Checksum(msg, 0))
		p.send(k.dst, guest, msg)
	}
}

// unreachable answers the IPv4 packet orig with destination unreachable.
func (p *pinger) unreachable(orig []byte, code byte) {
	ip := header.IPv4(orig)
	quote := orig[:min(len(orig), int(ip.HeaderLength())+8)]
	msg := make([]byte, header.ICMPv4MinimumSize+len(quote))
	m := header.ICMPv4(msg)
	m.SetType(header.ICMPv4DstUnreachable)
	m.SetCode(header.ICMPv4Code(code))
	copy(msg[header.ICMPv4MinimumSize:], quote)
	m.SetChecksum(^checksum.Checksum(msg, 0))
	p.send(p.n.cfg.Network.Gateway(), netipAddr(ip.SourceAddress()), msg)
}

// send frames an ICMP message from src to the guest at dst and writes it
// to the VM, past the stack.
func (p *pinger) send(src, dst netip.Addr, msg []byte) {
	frame := make([]byte, header.EthernetMinimumSize+header.IPv4MinimumSize+len(msg))
	header.Ethernet(frame).Encode(&header.EthernetFields{
		SrcAddr: p.n.link.LinkAddress(),
		DstAddr: p.n.link.guestMAC(),
		Type:    header.IPv4ProtocolNumber,
	})
	ip := header.IPv4(frame[header.EthernetMinimumSize:])
	ip.Encode(&header.IPv4Fields{
		TotalLength: uint16(header.IPv4MinimumSize + len(msg)),
		TTL:         64,
		Protocol:    uint8(header.ICMPv4ProtocolNumber),
		SrcAddr:     addr(src),
		DstAddr:     addr(dst),
	})
	ip.SetChecksum(^ip.CalculateChecksum())
	copy(ip[header.IPv4MinimumSize:], msg)
	p.n.link.writeFrame(frame)
}

func (p *pinger) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for _, s := range p.sessions {
		s.conn.Close()
	}
}
