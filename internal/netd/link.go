// Derived from github.com/containers/gvisor-tap-vsock pkg/tap (switch.go,
// link.go, protocols.go), Copyright The gvisor-tap-vsock Authors,
// licensed under the Apache License, Version 2.0
// (http://www.apache.org/licenses/LICENSE-2.0). Changed for netd: one
// VM per link, no switch, no debug dumps (and so no gopacket), frames
// written with writev and read into pooled views.

package netd

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"syscall"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

// maxFrame is the largest frame taken from the VM.
const maxFrame = 128 << 10

// link is the stack's NIC: its frames go to the VM on one stream in
// QEMU's -netdev stream framing (a 4-byte big-endian length, then the
// Ethernet frame), the VM's come from it. The stack answers as the
// gateway's MAC for every address (spoofing); ARP replies only for the
// gateway and the virtual addresses leave. The VM's IPv4 packets and
// ARP messages come only from its own address (audit VV-4).
type link struct {
	mtu     uint32
	mac     tcpip.LinkAddress
	arpOK   func(tcpip.Address) bool // ARP replies sent for these
	divert  func(*stack.PacketBuffer) bool
	src     tcpip.Address                        // the VM's address: its frames' only source
	forged  func(src tcpip.Address, what string) // told of a frame dropped for its source
	guest   atomic.Pointer[tcpip.LinkAddress]    // the VM's MAC, from its frames
	dispMu  sync.RWMutex
	disp    stack.NetworkDispatcher
	onClose func()

	wmu    sync.Mutex
	conn   net.Conn // nil: no VM, frames are dropped
	writev bool     // conn takes net.Buffers in one writev
	vecs   net.Buffers
	hdrs   []byte
	wbuf   []byte // without writev: the frames copied into one write
}

// newLink makes the link of the gateway mac, answering ARP for the
// addresses ours accepts (asked at each reply: the host alias comes and
// goes with the network mode). It takes only the VM's frames from its
// address src, and DHCP's from 0.0.0.0; forged, if set, is told of the
// others it drops. divert, if set, takes IPv4 packets from the VM first
// (true: taken).
func newLink(mtu uint32, mac tcpip.LinkAddress, src tcpip.Address, ours func(tcpip.Address) bool, divert func(*stack.PacketBuffer) bool, forged func(tcpip.Address, string)) *link {
	return &link{mtu: mtu, mac: mac, src: src, arpOK: ours, divert: divert, forged: forged}
}

// stack.LinkEndpoint

func (l *link) MTU() uint32                                    { return l.mtu }
func (l *link) SetMTU(mtu uint32)                              { l.mtu = mtu }
func (l *link) MaxHeaderLength() uint16                        { return header.EthernetMinimumSize }
func (l *link) LinkAddress() tcpip.LinkAddress                 { return l.mac }
func (l *link) SetLinkAddress(a tcpip.LinkAddress)             { l.mac = a }
func (l *link) ARPHardwareType() header.ARPHardwareType        { return header.ARPHardwareEther }
func (l *link) AddHeader(*stack.PacketBuffer)                  {}
func (l *link) ParseHeader(*stack.PacketBuffer) bool           { return true }
func (l *link) Wait()                                          {}
func (l *link) SetOnCloseAction(f func())                      { l.onClose = f }
func (l *link) WriteRawPacket(*stack.PacketBuffer) tcpip.Error { return &tcpip.ErrNotSupported{} }

func (l *link) Capabilities() stack.LinkEndpointCapabilities {
	return stack.CapabilityResolutionRequired | stack.CapabilityRXChecksumOffload
}

func (l *link) Attach(d stack.NetworkDispatcher) {
	l.dispMu.Lock()
	l.disp = d
	l.dispMu.Unlock()
}

func (l *link) IsAttached() bool {
	l.dispMu.RLock()
	defer l.dispMu.RUnlock()
	return l.disp != nil
}

func (l *link) Close() {
	if l.onClose != nil {
		l.onClose()
	}
}

// WritePackets sends pkts to the VM, all in one write. A failed write
// drops them and disconnects the VM.
func (l *link) WritePackets(pkts stack.PacketBufferList) (int, tcpip.Error) {
	l.wmu.Lock()
	defer l.wmu.Unlock()
	n := 0
	for _, pkt := range pkts.AsSlice() {
		eth := header.Ethernet(pkt.LinkHeader().Push(header.EthernetMinimumSize))
		src := l.mac
		if pkt.EgressRoute.LocalLinkAddress != "" {
			src = pkt.EgressRoute.LocalLinkAddress
		}
		eth.Encode(&header.EthernetFields{Type: pkt.NetworkProtocolNumber, SrcAddr: src, DstAddr: pkt.EgressRoute.RemoteLinkAddress})
		n++
		if pkt.NetworkProtocolNumber == header.ARPProtocolNumber {
			// No ARP reply about addresses that are not ours: spoofing
			// answers for every address.
			h := header.ARP(pkt.NetworkHeader().Slice())
			if h.IsValid() && h.Op() == header.ARPReply && !l.arpOK(tcpip.AddrFromSlice(h.ProtocolAddressSender())) {
				continue
			}
		}
		l.queue(pkt)
	}
	l.flush()
	return n, nil
}

// queue adds pkt to the next write; wmu held.
func (l *link) queue(pkt *stack.PacketBuffer) {
	if l.conn == nil {
		return
	}
	l.header(pkt.Size())
	vl, skip := pkt.AsViewList()
	for v := vl.Front(); v != nil; v = v.Next() {
		b := v.AsSlice()
		if skip >= len(b) {
			skip -= len(b)
			continue
		}
		b, skip = b[skip:], 0
		l.add(b)
	}
}

// header starts the next frame, of size bytes; wmu held.
func (l *link) header(size int) {
	l.hdrs = binary.BigEndian.AppendUint32(l.hdrs, uint32(size))
	if l.writev {
		l.vecs = append(l.vecs, nil) // its header's slot, filled in flush
	} else {
		l.wbuf = binary.BigEndian.AppendUint32(l.wbuf, uint32(size))
	}
}

// add adds b to the frame header started; wmu held.
func (l *link) add(b []byte) {
	if l.writev {
		l.vecs = append(l.vecs, b)
	} else {
		l.wbuf = append(l.wbuf, b...)
	}
}

// writeFrame sends one whole Ethernet frame to the VM.
func (l *link) writeFrame(frame []byte) {
	l.wmu.Lock()
	defer l.wmu.Unlock()
	if l.conn == nil {
		return
	}
	l.header(len(frame))
	l.add(frame)
	l.flush()
}

// flush writes what queue queued; wmu held.
func (l *link) flush() {
	defer func() {
		clear(l.vecs)
		l.vecs, l.hdrs, l.wbuf = l.vecs[:0], l.hdrs[:0], l.wbuf[:0]
	}()
	if l.conn == nil || len(l.hdrs) == 0 {
		return
	}
	var err error
	if l.writev {
		err = l.writeVecs()
	} else {
		err = writeAll(l.conn, l.wbuf)
	}
	if err != nil {
		// Serve's read fails next and ends it.
		l.conn.Close()
		l.conn = nil
	}
}

// writeVecs writes vecs in one writev (several, past IOV_MAX), the
// nil slots filled with the headers in turn.
func (l *link) writeVecs() error {
	h := 0
	for i, v := range l.vecs {
		if v == nil {
			l.vecs[i] = l.hdrs[h : h+4 : h+4]
			h += 4
		}
	}
	out := l.vecs // WriteTo consumes its receiver
	for {
		_, err := out.WriteTo(l.conn)
		if errors.Is(err, syscall.ENOBUFS) {
			// The socket buffer is full: again with what is left
			// (gvisor-tap-vsock#367).
			continue
		}
		return err
	}
}

func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		b = b[n:]
		if err != nil && !errors.Is(err, syscall.ENOBUFS) {
			return err
		}
	}
	return nil
}

// guestMAC is the VM's MAC, broadcast while it sent nothing.
func (l *link) guestMAC() tcpip.LinkAddress {
	if p := l.guest.Load(); p != nil {
		return *p
	}
	return header.EthernetBroadcastAddress
}

// serve runs the link on conn until either side closes it.
func (l *link) serve(conn net.Conn) error {
	l.wmu.Lock()
	if l.conn != nil {
		l.wmu.Unlock()
		return errors.New("netd: a VM is connected already")
	}
	l.conn = conn
	_, l.writev = conn.(interface {
		net.Conn
		SyscallConn() (syscall.RawConn, error)
	})
	l.wmu.Unlock()
	defer func() {
		l.wmu.Lock()
		if l.conn == conn {
			l.conn = nil
		}
		l.wmu.Unlock()
		conn.Close()
	}()
	r := bufio.NewReaderSize(conn, 256<<10)
	if err := l.align(r); err != nil {
		return err
	}
	for {
		hdr, err := r.Peek(4)
		if err != nil {
			return err
		}
		size := int(binary.BigEndian.Uint32(hdr))
		if size < header.EthernetMinimumSize || size > maxFrame {
			// QEMU was paused while it sent a frame.
			if err := l.align(r); err != nil {
				return err
			}
			continue
		}
		r.Discard(4)
		v := buffer.NewViewSize(size)
		if _, err := io.ReadFull(r, v.AsSlice()); err != nil {
			v.Release()
			return err
		}
		l.receive(v)
	}
}

// align skips what comes before the next frame on r. QEMU drops the frame it
// is sending when the guest is paused or its netd dies, but not the count of
// bytes it sent of it: it leaves out as many of the next one.
func (l *link) align(r *bufio.Reader) error {
	for {
		b, err := r.Peek(4 + header.EthernetMinimumSize + 4)
		if err != nil {
			return err
		}
		if l.starts(b) {
			return nil
		}
		r.Discard(1)
	}
}

// starts tells whether b, a length and the first 18 bytes after it, is the
// start of a frame a guest sends first: IPv4, ARP or IPv6 to the gateway or
// a group.
func (l *link) starts(b []byte) bool {
	size, eth, p := binary.BigEndian.Uint32(b), header.Ethernet(b[4:]), b[4+header.EthernetMinimumSize:]
	if size < header.EthernetMinimumSize || size > maxFrame || (eth[0]&1 == 0 && eth.DestinationAddress() != l.mac) {
		return false
	}
	size -= header.EthernetMinimumSize
	switch eth.Type() {
	case header.IPv4ProtocolNumber:
		return p[0]>>4 == 4 && uint32(binary.BigEndian.Uint16(p[2:])) <= size
	case header.ARPProtocolNumber:
		return size >= header.ARPSize && string(p[:4]) == "\x00\x01\x08\x00"
	case header.IPv6ProtocolNumber:
		return p[0]>>4 == 6
	}
	return false
}

// receive hands the frame v to the stack (taking v).
func (l *link) receive(v *buffer.View) {
	b := v.AsSlice()
	if len(b) < header.EthernetMinimumSize {
		v.Release()
		return
	}
	eth := header.Ethernet(b)
	if g := l.guest.Load(); g == nil || string(*g) != string(b[6:12]) {
		src := eth.SourceAddress()
		l.guest.Store(&src)
	}
	dst := b[0:6]
	if string(dst) != string(l.mac) && string(dst) != string(header.EthernetBroadcastAddress) {
		v.Release() // to nobody else: one VM
		return
	}
	proto := eth.Type()
	if src, what, ok := l.source(proto, b[header.EthernetMinimumSize:]); !ok {
		if l.forged != nil {
			l.forged(src, what)
		}
		v.Release()
		return
	}
	v.TrimFront(header.EthernetMinimumSize)
	pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithView(v)})
	defer pkt.DecRef()
	if proto == header.IPv4ProtocolNumber && l.divert != nil && l.divert(pkt) {
		return
	}
	l.dispMu.RLock()
	d := l.disp
	l.dispMu.RUnlock()
	if d != nil {
		d.DeliverNetworkPacket(proto, pkt)
	}
}

// source checks the source address of the VM's packet b of protocol
// proto: an IPv4 packet must come from l.src (a DHCP client's from
// 0.0.0.0 to the server's port), an ARP message's sender be l.src (or
// 0.0.0.0, a probe). Other protocols the stack does not take anyway.
// Not ok: drop it; src and what say what it was.
func (l *link) source(proto tcpip.NetworkProtocolNumber, b []byte) (src tcpip.Address, what string, ok bool) {
	switch proto {
	case header.IPv4ProtocolNumber:
		h := header.IPv4(b)
		if len(b) < header.IPv4MinimumSize || int(h.HeaderLength()) < header.IPv4MinimumSize || len(b) < int(h.HeaderLength()) {
			return tcpip.Address{}, "", true // the stack drops it
		}
		src = h.SourceAddress()
		if src == l.src {
			return src, "", true
		}
		if src == header.IPv4Any && h.TransportProtocol() == header.UDPProtocolNumber && h.FragmentOffset() == 0 {
			u := header.UDP(b[h.HeaderLength():])
			if len(u) >= header.UDPMinimumSize && u.SourcePort() == 68 && u.DestinationPort() == 67 {
				return src, "", true // DHCP before it has its address
			}
		}
		return src, "ipv4", false
	case header.ARPProtocolNumber:
		h := header.ARP(b)
		if !h.IsValid() {
			return tcpip.Address{}, "", true // the stack drops it
		}
		src = tcpip.AddrFromSlice(h.ProtocolAddressSender())
		if src == l.src || src == header.IPv4Any {
			return src, "", true
		}
		return src, "arp", false
	}
	return tcpip.Address{}, "", true
}
