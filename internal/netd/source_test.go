package netd

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// synFrom is a raw TCP SYN to dst from src (any address).
func synFrom(src netip.Addr, dst netip.AddrPort, srcPort uint16) []byte {
	tcp := make([]byte, header.TCPMinimumSize)
	header.TCP(tcp).Encode(&header.TCPFields{
		SrcPort: srcPort, DstPort: dst.Port(), SeqNum: 1000, DataOffset: header.TCPMinimumSize,
		Flags: header.TCPFlagSyn, WindowSize: 65535,
	})
	xsum := header.PseudoHeaderChecksum(header.TCPProtocolNumber, addr(src), addr(dst.Addr()), uint16(len(tcp)))
	header.TCP(tcp).SetChecksum(^checksum.Checksum(tcp, xsum))
	return ipFrame(src, dst.Addr(), header.TCPProtocolNumber, tcp, gwMAC())
}

// arpRequest is an ARP request from sender (at guestMAC) for target.
func arpRequest(sender, target netip.Addr) []byte {
	f := make([]byte, header.EthernetMinimumSize+header.ARPSize)
	header.Ethernet(f).Encode(&header.EthernetFields{
		SrcAddr: tcpip.LinkAddress(guestMAC),
		DstAddr: header.EthernetBroadcastAddress,
		Type:    header.ARPProtocolNumber,
	})
	a := header.ARP(f[header.EthernetMinimumSize:])
	a.SetIPv4OverEthernet()
	a.SetOp(header.ARPRequest)
	copy(a.HardwareAddressSender(), guestMAC)
	s, t := sender.As4(), target.As4()
	copy(a.ProtocolAddressSender(), s[:])
	copy(a.ProtocolAddressTarget(), t[:])
	return f
}

// TestForgedSource (audit VV-4): netd takes the machine's IPv4 packets
// and ARP messages only from its own address: a SYN, a UDP datagram and
// a ping from another one (in the subnet, netd's own, the broadcast,
// outside) are dropped, not dialed, and logged once; an ARP request from
// another sender (but 0.0.0.0, a probe) gets no reply. From the
// machine's address all of it works (DHCP from 0.0.0.0: TestDHCP).
func TestForgedSource(t *testing.T) {
	t.Parallel()
	srv := echoTCP(t)
	port := uint16(srv.Addr().(*net.TCPAddr).Port)
	var mu sync.Mutex
	var dialed []string
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, network+" "+ap.String())
		mu.Unlock()
		return dialNet(ctx, network, ap)
	}
	fp := &fakePing{sent: make(chan netip.Addr, 8), replies: make(chan []byte, 8)}
	_, c, l := vm(t, Config{Policy: egress.All(), HostAlias: true, Dial: dial, ping: func(netip.Addr, uint16) (pingConn, error) { return fp, nil }})
	ch := frames(c)
	forged := []netip.Addr{
		testNet.host(99), testNet.Gateway(), testNet.Broadcast(), testNet.HostAlias(),
		netip.MustParseAddr("192.168.7.7"), netip.MustParseAddr("0.0.0.0"),
	}
	dst := netip.AddrPortFrom(HostAlias, port)
	for i, src := range forged {
		writeFrame(t, c, synFrom(src, dst, uint16(41000+i)))
		writeFrame(t, c, ipFrame(src, HostAlias, header.UDPProtocolNumber, udpPayload(src, HostAlias, uint16(42000+i), port), gwMAC()))
		writeFrame(t, c, ipFrame(src, netip.MustParseAddr("192.0.2.9"), header.ICMPv4ProtocolNumber, echo(78, uint16(i)), gwMAC()))
		if src.IsUnspecified() {
			continue // an ARP probe's: answered, as it should be
		}
		writeFrame(t, c, arpRequest(src, testNet.Gateway()))
	}
	timeout := time.After(time.Second)
wait:
	for {
		select {
		case f := <-ch:
			switch header.Ethernet(f).Type() {
			case header.ARPProtocolNumber:
				a := header.ARP(f[header.EthernetMinimumSize:])
				if a.Op() == header.ARPReply {
					t.Errorf("ARP reply to %v", tcpip.AddrFromSlice(a.ProtocolAddressTarget()))
				}
			case header.IPv4ProtocolNumber:
				ip := header.IPv4(f[header.EthernetMinimumSize:])
				t.Errorf("an answer to a forged source: %v → %v proto %d", ip.SourceAddress(), ip.DestinationAddress(), ip.Protocol())
			}
		case got := <-fp.sent:
			t.Errorf("pinged %s for a forged source", got)
		case <-timeout:
			break wait
		}
	}
	mu.Lock()
	if len(dialed) > 0 {
		t.Errorf("dialed for forged sources: %v", dialed)
	}
	mu.Unlock()
	for _, want := range []string{
		"deny ipv4 from 192.168.7.7: not the machine address " + GuestIP.String() + ", dropped",
		"deny ipv4 from " + testNet.Gateway().String() + ": not the machine address",
		"deny arp from " + testNet.host(99).String() + ": not the machine address",
	} {
		if !slices.ContainsFunc(l.all(), func(s string) bool { return strings.Contains(s, want) }) {
			t.Errorf("no log %q in %q", want, l.all())
		}
	}
	n := 0
	for _, s := range l.all() {
		if strings.Contains(s, "deny ipv4 from 192.168.7.7") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("logged %d times for 192.168.7.7, want once", n)
	}

	// From the machine's own address: ARP answered, the SYN dialed.
	writeFrame(t, c, arpRequest(GuestIP, testNet.Gateway()))
	writeFrame(t, c, synFrom(GuestIP, dst, 43000))
	reply := false
	timeout = time.After(5 * time.Second)
	for !reply {
		select {
		case f := <-ch:
			if header.Ethernet(f).Type() == header.ARPProtocolNumber {
				a := header.ARP(f[header.EthernetMinimumSize:])
				reply = reply || a.Op() == header.ARPReply
				answerARP(t, c, a)
			}
		case <-timeout:
			t.Fatal("no ARP reply to the machine's address")
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		ok := slices.Contains(dialed, "tcp 127.0.0.1:"+itoa(port))
		got := slices.Clone(dialed)
		mu.Unlock()
		if ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the machine's own SYN not dialed: %v", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// udpPayload is a UDP header (and 4 bytes) from src:sp to dst:dp.
func udpPayload(src, dst netip.Addr, sp, dp uint16) []byte {
	b := make([]byte, header.UDPMinimumSize+4)
	copy(b[header.UDPMinimumSize:], "spof")
	u := header.UDP(b)
	u.Encode(&header.UDPFields{SrcPort: sp, DstPort: dp, Length: uint16(len(b))})
	xsum := header.PseudoHeaderChecksum(header.UDPProtocolNumber, addr(src), addr(dst), uint16(len(b)))
	u.SetChecksum(^checksum.Checksum(b, xsum))
	return b
}

func itoa(p uint16) string {
	return netip.AddrPortFrom(netip.IPv4Unspecified(), p).String()[len("0.0.0.0:"):]
}
