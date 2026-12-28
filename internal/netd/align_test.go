package netd

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// The first frame is found after the rest of one cut off, whatever that
// holds, and nothing of an uncut stream is lost.
func TestLinkAlign(t *testing.T) {
	gw := tcpip.LinkAddress("\x5a\x94\xef\xe4\x0c\xdd")
	l := &link{mac: gw}
	frame := func(dst tcpip.LinkAddress, proto uint16, payload []byte) []byte {
		b := binary.BigEndian.AppendUint32(nil, uint32(14+len(payload)))
		b = append(append(b, dst...), "\x02\x00\x00\x00\x00\x01"...)
		return append(binary.BigEndian.AppendUint16(b, proto), payload...)
	}
	ip := make([]byte, 1000)
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:], 1000)
	arp := append([]byte("\x00\x01\x08\x00\x06\x04\x00\x01"), make([]byte, 20)...)
	v6 := append([]byte{0x60}, make([]byte, 60)...)
	firsts := map[string][]byte{
		"ipv4": frame(gw, 0x0800, ip),
		"arp":  frame("\xff\xff\xff\xff\xff\xff", 0x0806, arp),
		"ipv6": frame("\x33\x33\x00\x00\x00\x02", 0x86dd, v6),
	}
	long := make([]byte, 65520)
	long[0] = 0x45
	binary.BigEndian.PutUint16(long[2:], 65520)
	for i := 40; i < len(long); i++ {
		long[i] = byte(i * i >> 3)
	}
	cut := frame(gw, 0x0800, long)
	rests := map[string][]byte{"none": nil, "one byte": {0}, "zeros": make([]byte, 40001), "in the header": cut[2:], "data": cut[49153:], "end": cut[len(cut)-3:]}
	for name, first := range firsts {
		for what, rest := range rests {
			r := bufio.NewReaderSize(bytes.NewReader(append(bytes.Clone(rest), append(first, first...)...)), 256<<10)
			if err := l.align(r); err != nil {
				t.Errorf("%s after %s: %v", name, what, err)
				continue
			}
			if got, _ := io.ReadAll(r); !bytes.Equal(got, append(bytes.Clone(first), first...)) {
				t.Errorf("%s after %s: %d bytes left, want %d", name, what, len(got), 2*len(first))
			}
		}
	}
}

// A guest paused while it sends does not cost it its network: netd goes on
// with the next whole frame.
func TestServeCutFrame(t *testing.T) {
	_, c, _ := vm(t, Config{Policy: egress.All()})
	ch := frames(c)
	ask := func() {
		t.Helper()
		b := append([]byte("\xff\xff\xff\xff\xff\xff"), "\x02\x00\x00\x00\x00\x01\x08\x06\x00\x01\x08\x00\x06\x04\x00\x01\x02\x00\x00\x00\x00\x01"...)
		b = append(append(b, testNet.Guest().AsSlice()...), make([]byte, 6)...)
		writeFrame(t, c, append(b, testNet.Gateway().AsSlice()...))
		for {
			select {
			case f, ok := <-ch:
				if !ok {
					t.Fatal("netd ended")
				}
				if h := header.ARP(f[header.EthernetMinimumSize:]); header.Ethernet(f).Type() == header.ARPProtocolNumber && h.Op() == header.ARPReply {
					return
				}
			case <-time.After(5 * time.Second):
				t.Fatal("no answer")
			}
		}
	}
	ask()
	for _, rest := range [][]byte{make([]byte, 1001), bytes.Repeat([]byte{0xff}, 60000)} {
		if _, err := c.Write(rest); err != nil {
			t.Fatal(err)
		}
		ask()
	}
}
