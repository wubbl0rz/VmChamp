package netd

import (
	"errors"
	"net/netip"
	"syscall"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// Both shapes of what an ICMP datagram socket reads: Linux's (ICMP only,
// replies to the kernel's id only) and macOS's (IP header first, every
// ICMP to the host, the id as sent).
func TestPingShape(t *testing.T) {
	t.Parallel()
	from := netip.MustParseAddr("1.1.1.1")
	icmp := func(id uint16) []byte {
		b := echo(id, 3)
		header.ICMPv4(b).SetType(header.ICMPv4EchoReply)
		return b
	}
	// A wrong total length: macOS hands ip_len changed; only the header
	// length counts.
	withIP := func(src netip.Addr, hl int, msg []byte) []byte {
		b := make([]byte, hl+len(msg))
		header.IPv4(b).Encode(&header.IPv4Fields{TotalLength: 7, TTL: 64, Protocol: 1, SrcAddr: addr(src), DstAddr: addr(GuestIP)})
		b[0] = 0x40 | byte(hl/4)
		copy(b[hl:], msg)
		return b
	}
	linux := pingShape{ownID: true}
	mac := pingShape{ipHeader: true}
	for _, c := range []struct {
		name string
		sh   pingShape
		in   []byte
		want []byte // nil: not taken
	}{
		{"linux", linux, icmp(999), icmp(999)},
		{"linux short", linux, icmp(999)[:7], nil},
		{"mac", mac, withIP(from, 20, icmp(42)), icmp(42)},
		{"mac options", mac, withIP(from, 24, icmp(42)), icmp(42)},
		{"mac other id", mac, withIP(from, 20, icmp(43)), nil},
		{"mac other host", mac, withIP(netip.MustParseAddr("8.8.8.8"), 20, icmp(42)), nil},
		{"mac no header", mac, icmp(42), nil},
		{"mac short", mac, withIP(from, 20, nil), nil},
	} {
		got := c.sh.reply(c.in, from, 42)
		if string(got) != string(c.want) || (got == nil) != (c.want == nil) {
			t.Errorf("%s: %x, want %x", c.name, got, c.want)
		}
	}
}

// The host's own ICMP socket, pinging the loopback: the reply comes back
// as the guest sent it (id, sequence, payload), ICMP header first.
func TestPingSocket(t *testing.T) {
	t.Parallel()
	lo := netip.MustParseAddr("127.0.0.1")
	c, err := openPing(lo, 4242)
	if errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		t.Skipf("no unprivileged ICMP sockets here: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	req := echo(4242, 9)
	if err := c.Send(req, lo); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1500)
	deadline := time.Now().Add(5 * time.Second)
	for {
		n, err := c.Recv(buf, deadline)
		if err != nil {
			t.Fatal(err)
		}
		m := header.ICMPv4(buf[:n])
		if m.Type() != header.ICMPv4EchoReply {
			continue // macOS hands the request to the loopback too
		}
		if m.Sequence() != 9 || string(m.Payload()) != "ping" {
			t.Fatalf("reply %x", buf[:n])
		}
		return
	}
}
