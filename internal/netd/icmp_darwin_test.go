package netd

import (
	"bytes"
	"net/netip"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// macOS gives each ICMP socket every reply: of two pinging at once, each
// takes its own only.
func TestSockPingOwnReplies(t *testing.T) {
	lo := netip.MustParseAddr("127.0.0.1")
	var ps []*sockPing
	for i := range 2 {
		c, err := openPing()
		if err != nil {
			t.Skipf("no ICMP sockets: %v", err)
		}
		defer c.Close()
		p := c.(*sockPing)
		p.id = uint16(0x4000 + i)
		ps = append(ps, p)
	}
	for i, p := range ps {
		m := append(make([]byte, header.ICMPv4MinimumSize), "ping"+string(rune('a'+i))+"."...)
		header.ICMPv4(m).SetType(header.ICMPv4Echo)
		header.ICMPv4(m).SetSequence(uint16(i + 1))
		if err := p.Send(m, lo); err != nil {
			t.Fatal(err)
		}
	}
	for i, p := range ps {
		buf := make([]byte, 1500)
		n, err := p.Recv(buf, time.Now().Add(2*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		m := header.ICMPv4(buf[:n])
		if m.Type() != header.ICMPv4EchoReply || m.Sequence() != uint16(i+1) || !bytes.HasSuffix(m, []byte("ping"+string(rune('a'+i))+".")) {
			t.Errorf("ping %d got %q", i, m)
		}
		if n, err := p.Recv(buf, time.Now().Add(100*time.Millisecond)); err == nil {
			t.Errorf("ping %d got one more: %q", i, buf[:n])
		}
	}
}
