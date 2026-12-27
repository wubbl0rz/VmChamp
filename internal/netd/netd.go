// Package netd is a user-mode network for one VM: a gVisor netstack
// speaking QEMU's stream netdev protocol, with DHCP, DNS, port forwards and
// TCP, UDP and ICMP forwarders that vet every destination with a Policy.
package netd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/containers/gvisor-tap-vsock/pkg/services/dns"
	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"golang.org/x/time/rate"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/arp"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

// MTU is the guest's MTU: as large as QEMU's stream netdev takes, so
// that a bulk transfer is few frames (no offloads on a stream).
const MTU = 65520

const (
	gatewayMAC = "5a:94:ef:e4:0c:dd"
	nic        = tcpip.NICID(1)
)

// Config configures a Net.
type Config struct {
	Policy    Policy  // required: the mode's at start (SetMode changes it)
	Mode      string  // the name of the mode of Policy, for the control socket's mode
	Network   Network // the zero Network: Default
	Dial      Dialer  // nil: net.Dialer
	HostAlias bool    // Network.HostAlias reaches the host's 127.0.0.1
	// Modes gives the policy of a network mode by name, and whether the
	// host alias reaches the host in it: what the control socket's
	// "mode NAME" switches to (SetMode). nil: no switch.
	Modes func(mode string) (Policy, bool, error)
	Log   func(string) // events; nil: discarded
	Deny  func(string) // refusals, rate limited; nil: Log
	MTU   int          // 0: 1500
	// Ports is the user's registry of forward ports (ports.go): each TCP
	// forward claims its port there, and the host alias reaches no
	// claimed port, of any machine's. nil: none (tests, the builder).
	Ports *Ports
	// Blocks records what network mode filtered refuses (blocked.go);
	// nil: nothing is recorded.
	Blocks *blocks.Recorder
	// Files gives the control command files' lines (FileLine) for the
	// rules file and the global groups; nil, or nil from it: not filtered.
	Files func() []string

	ping     func(to netip.Addr, id uint16) (pingConn, error) // nil: unprivileged ICMP sockets
	upstream resolver                                         // nil: the host's resolver

	// Filtered's DNS: does a name upstream did not find exist (nil: ask
	// the host's DNS servers; never if upstream is set), and its lookup
	// rate limit (0: lookupRate, lookupBurst).
	exists      func(ctx context.Context, fqdn string) bool
	lookupRate  rate.Limit
	lookupBurst int
}

// resolver is the method set dns.NewWithUpstreamResolver wants.
type resolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
	LookupCNAME(ctx context.Context, host string) (string, error)
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
	LookupNS(ctx context.Context, name string) ([]*net.NS, error)
	LookupSRV(ctx context.Context, service, proto, name string) (string, []*net.SRV, error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

// Net is the network of one VM.
type Net struct {
	cfg    Config
	stack  *stack.Stack
	link   *link
	deny   *egress.Limiter
	fwdLog *egress.Limiter // failed dials to the guest, as while it boots
	icmp   *pinger

	lim                flowLimits   // limits as New found it
	tcpMem             *tcpBudget   // of lim.tcpMem
	udpFlows, tcpFlows atomic.Int32 // open guest flows (udpFlows: len(udp))

	mode atomic.Pointer[mode] // the policy in force (SetMode)
	dns  *dnsDemux            // the gateway's port 53, by mode

	// smu orders the control socket's switches.
	smu sync.Mutex

	mu       sync.Mutex
	forwards map[string]*forward // by Local
	udp      map[*udpFlowState]struct{}
	open     map[*openFlow]struct{} // the guest's TCP and UDP flows (mode.go)
}

// New sets up the network; Serve connects the VM.
func New(cfg Config) (*Net, error) {
	if cfg.Policy == nil {
		return nil, errors.New("netd: no policy")
	}
	if cfg.Dial == nil {
		cfg.Dial = dialNet
	}
	cfg.Network = cfg.Network.Or()
	if cfg.Log == nil {
		cfg.Log = func(string) {}
	}
	if cfg.MTU == 0 {
		cfg.MTU = 1500
	}
	if cfg.ping == nil {
		cfg.ping = openPing
	}
	deny := cfg.Deny
	if deny == nil {
		deny = cfg.Log
	}
	logf := func(f string, a ...any) { cfg.Log(fmt.Sprintf(f, a...)) }
	n := &Net{cfg: cfg, lim: limits, tcpMem: &tcpBudget{total: limits.tcpMem}, fwdLog: egress.NewLogLimiter(logf, "refused"), forwards: map[string]*forward{}, udp: map[*udpFlowState]struct{}{}, open: map[*openFlow]struct{}{},
		deny: egress.NewLimiter(func(f string, a ...any) { deny(fmt.Sprintf(f, a...)) })}

	n.mode.Store(&mode{name: cfg.Mode, policy: cfg.Policy, hostAlias: cfg.HostAlias})
	w := cfg.Network
	gw, alias := addr(w.Gateway()), addr(w.HostAlias())
	ours := func(a tcpip.Address) bool { return a == gw || a == alias && n.hostAlias() }
	mac, err := net.ParseMAC(gatewayMAC)
	if err != nil {
		return nil, err
	}
	n.icmp = newPinger(n)
	n.link = newLink(uint32(cfg.MTU), tcpip.LinkAddress(mac), addr(w.Guest()), ours, n.icmp.handle, func(src tcpip.Address, what string) {
		n.deny.DenyOnce("source "+what+" "+src.String(), "deny %s from %s: not the machine address %s, dropped", what, src, w.Guest())
	})

	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, arp.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol, icmp.NewProtocol4},
	})
	n.stack = s
	if err := tcpipErr(s.CreateNIC(nic, n.link)); err != nil {
		return nil, err
	}
	if err := tcpipErr(s.AddProtocolAddress(nic, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: addr(w.Gateway()).WithPrefix(),
	}, stack.AddressProperties{})); err != nil {
		return nil, err
	}
	if err := tcpipErr(s.SetNUDConfigurations(nic, ipv4.ProtocolNumber, nudConfig())); err != nil {
		return nil, err
	}
	// Every destination is ours: the forwarders take what no endpoint does.
	s.SetSpoofing(nic, true)
	s.SetPromiscuousMode(nic, true)
	sub, _ := tcpip.NewSubnet(addr(w.Subnet.Addr()), tcpip.MaskFromBytes(net.CIDRMask(w.Subnet.Bits(), 32)))
	s.SetRouteTable([]tcpip.Route{{Destination: sub, NIC: nic}})
	sack := tcpip.TCPSACKEnabled(true)
	s.SetTransportProtocolOption(tcp.ProtocolNumber, &sack)
	moderate := tcpip.TCPModerateReceiveBufferOption(true)
	s.SetTransportProtocolOption(tcp.ProtocolNumber, &moderate)
	s.SetTransportProtocolOption(tcp.ProtocolNumber, &tcpip.TCPReceiveBufferSizeRangeOption{Min: 4 << 10, Default: 1 << 20, Max: 8 << 20})
	s.SetTransportProtocolOption(tcp.ProtocolNumber, &tcpip.TCPSendBufferSizeRangeOption{Min: 4 << 10, Default: 1 << 20, Max: 8 << 20})

	s.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(s, 0, 512, n.forwardTCP).HandlePacket)
	s.SetTransportProtocolHandler(udp.ProtocolNumber, udp.NewForwarder(s, n.forwardUDP).HandlePacket)

	if err := n.services(); err != nil {
		s.Close()
		return nil, err
	}
	return n, nil
}

func (n *Net) services() error {
	gw := tcpip.FullAddress{NIC: nic, Addr: addr(n.cfg.Network.Gateway()), Port: 53}
	uc, err := gonet.DialUDP(n.stack, &gw, nil, ipv4.ProtocolNumber)
	if err != nil {
		return err
	}
	tl, err := gonet.ListenTCP(n.stack, gw, ipv4.ProtocolNumber)
	if err != nil {
		return err
	}
	// Two DNS servers, each mode's query to its own (dnsDemux): filtered's
	// (the rules') and the others' (the host's resolver).
	n.dns = newDNSDemux(uc, tl, func() bool { return n.filtering() != nil }, n.lim.maxDNSTCP)
	var up resolver = &net.Resolver{} // the plain server's, dns.New
	if n.cfg.upstream != nil {
		up = n.cfg.upstream
	}
	n.dns.host = &hostNames{
		deny: n.deny.DenyOnce,
		lan: func() egress.LANRefuser {
			r, _ := n.policy().(egress.LANRefuser)
			return r
		},
		lookup: up.LookupIPAddr,
	}
	n.serveFilteredDNS(n.dns.filtered.udp, n.dns.filtered.tcp)
	var ds *dns.Server
	if n.cfg.upstream != nil {
		ds, err = dns.NewWithUpstreamResolver(n.dns.plain.udp, n.dns.plain.tcp, nil, n.cfg.upstream)
	} else {
		ds, err = dns.New(n.dns.plain.udp, n.dns.plain.tcp, nil)
	}
	if err != nil {
		return err
	}
	go ds.Serve()
	go ds.ServeTCP()
	go n.dns.serve()
	return n.serveDHCP()
}

func (n *Net) serveDHCP() error {
	dc, err := newDHCP(n.stack, n.cfg.Network, n.cfg.MTU)
	if err != nil {
		return err
	}
	go dc.Serve()
	return nil
}

// Serve runs the network for the VM on conn (QEMU's stream protocol) until
// either side closes it or ctx ends.
func (n *Net) Serve(ctx context.Context, conn net.Conn) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	err := n.link.serve(conn)
	if ctx.Err() != nil || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// ListenAndServe listens on the unix socket path for one VM and serves it
// until it disconnects.
func (n *Net) ListenAndServe(ctx context.Context, path string) error {
	removeSocket(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	return n.ServeListener(ctx, ln, false)
}

// ServeListener serves the VM that connects to ln until it disconnects;
// with again the next one after it, one at a time, until ctx ends.
func (n *Net) ServeListener(ctx context.Context, ln net.Listener, again bool) error {
	defer ln.Close()
	defer context.AfterFunc(ctx, func() { ln.Close() })()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if !again {
			ln.Close()
		}
		if err := n.Serve(ctx, conn); !again || ctx.Err() != nil {
			return err
		}
	}
}

// Close stops the forwards and the stack.
func (n *Net) Close() {
	n.closeForwards()
	if n.dns != nil {
		n.dns.close()
	}
	n.icmp.close()
	n.stack.Close()
}

// removeSocket removes a stale unix socket at path, nothing else.
func removeSocket(path string) {
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSocket != 0 {
		os.Remove(path)
	}
}

func addr(a netip.Addr) tcpip.Address { return tcpip.AddrFrom4(a.As4()) }

func netipAddr(a tcpip.Address) netip.Addr {
	if a.Len() != 4 {
		return netip.Addr{}
	}
	return netip.AddrFrom4(a.As4())
}

func tcpipErr(e tcpip.Error) error {
	if e == nil {
		return nil
	}
	return fmt.Errorf("netd: %s", e)
}

// nudConfig asks for the VM's MAC (ARP) every 100 ms instead of every
// second, as long as before (3 s): a forward dialed while the VM boots
// (vmchamp start's ssh, waiting for its login) reaches it within 100 ms of
// it taking its address, not up to a second later or after a failed dial.
func nudConfig() stack.NUDConfigurations {
	c := stack.DefaultNUDConfigurations()
	c.RetransmitTimer = 100 * time.Millisecond
	c.MaxMulticastProbes = 30
	c.MaxUnicastProbes = 30
	return c
}
