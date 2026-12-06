// Derived from github.com/containers/gvisor-tap-vsock pkg/services/dhcp,
// Copyright The gvisor-tap-vsock Authors, licensed under the Apache
// License, Version 2.0 (http://www.apache.org/licenses/LICENSE-2.0).
// Changed for netd: one guest, always Network.Guest; no lease pool (whose
// package, pkg/tap, links gopacket), no search domains, no HTTP API.

package netd

import (
	"errors"
	"net"
	"time"

	"github.com/insomniacslk/dhcp/dhcpv4"
	"github.com/insomniacslk/dhcp/dhcpv4/server4"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// newDHCP serves DHCP on the gateway: the guest, whatever its MAC, gets
// w's guest address, its gateway as router and DNS, and the MTU.
func newDHCP(s *stack.Stack, w Network, mtu int) (*server4.Server, error) {
	var wq waiter.Queue
	ep, terr := s.NewEndpoint(udp.ProtocolNumber, ipv4.ProtocolNumber, &wq)
	if terr != nil {
		return nil, errors.New(terr.String())
	}
	ep.SocketOptions().SetBroadcast(true)
	if terr := ep.Bind(tcpip.FullAddress{NIC: nic, Port: dhcpv4.ServerPort}); terr != nil {
		ep.Close()
		return nil, errors.New(terr.String())
	}
	return server4.NewServer("", nil, dhcpHandler(w, mtu), server4.WithConn(gonet.NewUDPConn(&wq, ep)))
}

func dhcpHandler(w Network, mtu int) server4.Handler {
	gw := net.IP(w.Gateway().AsSlice())
	mask := net.CIDRMask(w.Subnet.Bits(), 32)
	return func(conn net.PacketConn, peer net.Addr, m *dhcpv4.DHCPv4) {
		reply, err := dhcpv4.NewReplyFromRequest(m)
		if err != nil {
			return
		}
		switch m.MessageType() {
		case dhcpv4.MessageTypeDiscover:
			reply.UpdateOption(dhcpv4.OptMessageType(dhcpv4.MessageTypeOffer))
		case dhcpv4.MessageTypeRequest:
			reply.UpdateOption(dhcpv4.OptMessageType(dhcpv4.MessageTypeAck))
		default:
			return
		}
		reply.YourIPAddr = net.IP(w.Guest().AsSlice())
		reply.UpdateOption(dhcpv4.OptServerIdentifier(gw))
		reply.UpdateOption(dhcpv4.OptIPAddressLeaseTime(time.Hour))
		reply.UpdateOption(dhcpv4.OptSubnetMask(mask))
		reply.UpdateOption(dhcpv4.OptRouter(gw))
		reply.UpdateOption(dhcpv4.OptDNS(gw))
		reply.UpdateOption(dhcpv4.Option{Code: dhcpv4.OptionInterfaceMTU, Value: dhcpv4.Uint16(mtu)})
		conn.WriteTo(reply.ToBytes(), peer)
	}
}
