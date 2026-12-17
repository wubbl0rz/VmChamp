// TEST ONLY: remove before merge to master.
//
// A test-only UDP relay for running Sunshine in a vm machine with Moonlight
// on the host: vmchamp-forward forwards TCP only, Sunshine's video,
// control, audio and mic streams are UDP. vmchamp start reads
// VMCHAMP_TEST_UDPFWD (as 47998-48000,48002,48010) and hands the ports to
// netd (--test-udpfwd); netd binds each on 127.0.0.1 only and relays:
//
//   - a datagram from a host peer to 127.0.0.1:P goes to the guest's P, from
//     the gateway's P; the peer is noted in P's peer table;
//   - a datagram from the guest's P to the gateway's P goes back to the
//     host peer that sent to P last, if it did so within testUDPPeerIdle;
//     else it is dropped. The guest chooses no destination: it only answers
//     host peers that talked to it first, and the egress policy is not
//     involved (nor bypassed for any other address or port).
//
// The guest sees each host peer as the gateway's address and port P, the
// same as the TCP forwards' source address: Sunshine pairs the two.

package netd

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
)

// TestUDPFwdEnv is the environment variable of vmchamp start with the UDP
// ports to relay. TEST ONLY: remove before merge to master.
const TestUDPFwdEnv = "VMCHAMP_TEST_UDPFWD"

const (
	testUDPFwdMax   = 64 // ports at most
	testUDPPeersMax = 8  // peers kept per port
)

// testUDPPeerIdle is how long a host peer gets the guest's replies after it
// last sent; a var for tests.
var testUDPPeerIdle = 60 * time.Second

// ParseTestUDPFwd parses a VMCHAMP_TEST_UDPFWD value: a comma-separated list
// of ports and ranges A-B (A <= B), each port 1024-65535, no port twice, at
// most 64 ports. The ports come back sorted. TEST ONLY.
func ParseTestUDPFwd(s string) ([]uint16, error) {
	bad := func(f string, a ...any) ([]uint16, error) {
		return nil, fmt.Errorf("%s=%q: %s", TestUDPFwdEnv, s, fmt.Sprintf(f, a...))
	}
	if s == "" {
		return bad("empty; want ports and ranges, as 47998-48000,48002,48010")
	}
	port := func(p string) (uint16, error) {
		if p == "" || (len(p) > 1 && p[0] == '0') || strings.TrimLeft(p, "0123456789") != "" {
			return 0, fmt.Errorf("%q is no port", p)
		}
		v, err := strconv.ParseUint(p, 10, 16)
		if err != nil || v < 1024 {
			return 0, fmt.Errorf("port %s is not in 1024-65535", p)
		}
		return uint16(v), nil
	}
	seen := map[uint16]bool{}
	var ports []uint16
	for item := range strings.SplitSeq(s, ",") {
		a, b, isRange := strings.Cut(item, "-")
		lo, err := port(a)
		if err != nil {
			return bad("%v", err)
		}
		hi := lo
		if isRange {
			if hi, err = port(b); err != nil {
				return bad("%v", err)
			}
			if hi < lo {
				return bad("range %s: the first port is the lower", item)
			}
		}
		if int(hi)-int(lo)+1+len(ports) > testUDPFwdMax {
			return bad("more than %d ports", testUDPFwdMax)
		}
		for p := int(lo); p <= int(hi); p++ {
			if seen[uint16(p)] {
				return bad("port %d is listed twice", p)
			}
			seen[uint16(p)] = true
			ports = append(ports, uint16(p))
		}
	}
	slices.Sort(ports)
	return ports, nil
}

// FormatTestUDPFwd is ports as ParseTestUDPFwd reads them, one by one.
func FormatTestUDPFwd(ports []uint16) string {
	ss := make([]string, len(ports))
	for i, p := range ports {
		ss[i] = strconv.Itoa(int(p))
	}
	return strings.Join(ss, ",")
}

// StartTestUDPFwd binds each of ports on 127.0.0.1 (UDP) and relays it to
// the same port of the guest (see the file's comment). Any port that cannot
// be bound fails it all, nothing left bound. stop ends the relays.
// TEST ONLY: remove before merge to master.
func (n *Net) StartTestUDPFwd(ports []uint16) (stop func(), err error) {
	var relays []*testUDPRelay
	stop = func() {
		for _, r := range relays {
			r.close()
		}
	}
	w := n.cfg.Network
	for _, p := range ports {
		hc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(p)})
		if err != nil {
			stop()
			if errors.Is(err, syscall.EADDRINUSE) {
				return nil, fmt.Errorf("%s: UDP port %d on 127.0.0.1 is in use", TestUDPFwdEnv, p)
			}
			return nil, fmt.Errorf("%s: UDP port %d on 127.0.0.1: %w", TestUDPFwdEnv, p, err)
		}
		// Bound to the gateway's P and connected to the guest's P: the
		// stack hands it only the guest's datagrams from P to there.
		gc, err := gonet.DialUDP(n.stack,
			&tcpip.FullAddress{NIC: nic, Addr: addr(w.Gateway()), Port: p},
			&tcpip.FullAddress{NIC: nic, Addr: addr(w.Guest()), Port: p},
			ipv4.ProtocolNumber)
		if err != nil {
			hc.Close()
			stop()
			return nil, fmt.Errorf("%s: the guest side of UDP port %d: %w", TestUDPFwdEnv, p, err)
		}
		relays = append(relays, &testUDPRelay{n: n, port: p, guest: netip.AddrPortFrom(w.Guest(), p), host: hc, gc: gc, peers: map[netip.AddrPort]time.Time{}})
	}
	for _, r := range relays {
		go r.toGuest()
		go r.toHost()
	}
	n.cfg.Log(fmt.Sprintf("TEST ONLY: UDP forward 127.0.0.1:{%s} <-> %s same ports", FormatTestUDPFwd(ports), w.Guest()))
	return stop, nil
}

// testUDPRelay relays one port. TEST ONLY.
type testUDPRelay struct {
	n     *Net
	port  uint16
	guest netip.AddrPort
	host  *net.UDPConn   // 127.0.0.1:port
	gc    *gonet.UDPConn // gateway:port <-> guest:port

	mu    sync.Mutex
	peers map[netip.AddrPort]time.Time // host peers, when they last sent
}

func (r *testUDPRelay) close() {
	r.host.Close()
	r.gc.Close()
}

// toGuest relays the host peers' datagrams to the guest.
func (r *testUDPRelay) toGuest() {
	buf := make([]byte, 65535)
	for {
		k, from, err := r.host.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		if !from.Addr().IsLoopback() {
			continue // cannot be on 127.0.0.1; to be sure
		}
		r.note(from)
		if _, err := r.gc.Write(buf[:k]); err != nil {
			r.n.fwdLog.Deny("TEST ONLY: UDP forward %d to the guest: %v", r.port, err)
		}
	}
}

// note makes from the port's latest peer.
func (r *testUDPRelay) note(from netip.AddrPort) {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.peers[from] = now
	for p, t := range r.peers {
		if now.Sub(t) > testUDPPeerIdle {
			delete(r.peers, p)
		}
	}
	for len(r.peers) > testUDPPeersMax {
		var oldest netip.AddrPort
		var ot time.Time
		for p, t := range r.peers {
			if ot.IsZero() || t.Before(ot) {
				oldest, ot = p, t
			}
		}
		delete(r.peers, oldest)
	}
}

// latest is the peer that sent last, if within testUDPPeerIdle.
func (r *testUDPRelay) latest() (netip.AddrPort, bool) {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	var best netip.AddrPort
	var bt time.Time
	for p, t := range r.peers {
		if now.Sub(t) > testUDPPeerIdle {
			delete(r.peers, p)
			continue
		}
		if bt.IsZero() || t.After(bt) {
			best, bt = p, t
		}
	}
	return best, !bt.IsZero()
}

// toHost relays the guest's datagrams to the latest host peer.
func (r *testUDPRelay) toHost() {
	buf := make([]byte, 65535)
	for {
		k, from, err := r.gc.ReadFrom(buf)
		if err != nil {
			return // closed, or the stack is
		}
		ua, ok := from.(*net.UDPAddr)
		if !ok || netip.AddrPortFrom(ua.AddrPort().Addr().Unmap(), ua.AddrPort().Port()) != r.guest {
			continue // not the guest's port: never relayed
		}
		to, ok := r.latest()
		if !ok {
			r.n.fwdLog.Deny("TEST ONLY: UDP forward %d: no host peer sent to it within %s, the guest's datagram dropped", r.port, testUDPPeerIdle)
			continue
		}
		r.host.WriteToUDPAddrPort(buf[:k], to)
	}
}
