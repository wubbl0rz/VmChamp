package netd

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// openTap opens the tap name (IFF_TAP, IFF_NO_PI), not persistent: it
// goes when the file does.
func openTap(name string) (*os.File, error) {
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("/dev/net/tun: %w", err)
	}
	ifr, err := unix.NewIfreq(name)
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	ifr.SetUint16(unix.IFF_TAP | unix.IFF_NO_PI)
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, ifr); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("making %s: %w", name, err)
	}
	return os.NewFile(uintptr(fd), "/dev/net/tun"), nil
}

// configureTap sets the tap's MAC, MTU and state up, w's guest address
// on it and the default route via w's gateway, over rtnetlink.
func configureTap(name string, w Network, mtu int) error {
	ifi, err := net.InterfaceByName(name)
	if err != nil {
		return err
	}
	mac, err := net.ParseMAC(TapMAC)
	if err != nil {
		return err
	}
	nl, err := newNetlink()
	if err != nil {
		return err
	}
	defer nl.close()
	// The link: MAC, MTU, up.
	m := nlMsg{typ: unix.RTM_NEWLINK, flags: unix.NLM_F_REQUEST | unix.NLM_F_ACK}
	m.put(unsafe.Slice((*byte)(unsafe.Pointer(&unix.IfInfomsg{Family: unix.AF_UNSPEC, Index: int32(ifi.Index),
		Flags: unix.IFF_UP, Change: unix.IFF_UP})), unix.SizeofIfInfomsg))
	m.attr(unix.IFLA_ADDRESS, mac)
	m.attr(unix.IFLA_MTU, ne32(uint32(mtu)))
	if err := nl.do(m); err != nil {
		return fmt.Errorf("setting %s up: %w", name, err)
	}
	// The address.
	m = nlMsg{typ: unix.RTM_NEWADDR, flags: unix.NLM_F_REQUEST | unix.NLM_F_ACK | unix.NLM_F_CREATE | unix.NLM_F_REPLACE}
	m.put(unsafe.Slice((*byte)(unsafe.Pointer(&unix.IfAddrmsg{Family: unix.AF_INET, Prefixlen: uint8(w.Subnet.Bits()),
		Index: uint32(ifi.Index)})), unix.SizeofIfAddrmsg))
	ip := w.Guest().As4()
	m.attr(unix.IFA_LOCAL, ip[:])
	m.attr(unix.IFA_ADDRESS, ip[:])
	if err := nl.do(m); err != nil {
		return fmt.Errorf("the address of %s: %w", name, err)
	}
	// The default route.
	m = nlMsg{typ: unix.RTM_NEWROUTE, flags: unix.NLM_F_REQUEST | unix.NLM_F_ACK | unix.NLM_F_CREATE | unix.NLM_F_REPLACE}
	m.put(unsafe.Slice((*byte)(unsafe.Pointer(&unix.RtMsg{Family: unix.AF_INET, Table: unix.RT_TABLE_MAIN,
		Protocol: unix.RTPROT_STATIC, Scope: unix.RT_SCOPE_UNIVERSE, Type: unix.RTN_UNICAST})), unix.SizeofRtMsg))
	gw := w.Gateway().As4()
	m.attr(unix.RTA_GATEWAY, gw[:])
	m.attr(unix.RTA_OIF, ne32(uint32(ifi.Index)))
	if err := nl.do(m); err != nil {
		return fmt.Errorf("the default route via %s: %w", name, err)
	}
	return nil
}

// ne32 is v in the host's byte order, as netlink takes it.
func ne32(v uint32) []byte {
	return binary.NativeEndian.AppendUint32(nil, v)
}

type netlinkSock struct {
	fd  int
	seq uint32
}

func newNetlink() (*netlinkSock, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return nil, err
	}
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return &netlinkSock{fd: fd}, nil
}

func (s *netlinkSock) close() { unix.Close(s.fd) }

// nlMsg is a netlink request: its type, flags and body (the header
// struct, then the attributes).
type nlMsg struct {
	typ, flags uint16
	body       []byte
}

func (m *nlMsg) put(b []byte) { m.body = append(m.body, b...) }

// attr appends the attribute typ, padded to 4 bytes.
func (m *nlMsg) attr(typ uint16, data []byte) {
	m.body = binary.NativeEndian.AppendUint16(m.body, uint16(unix.SizeofRtAttr+len(data)))
	m.body = binary.NativeEndian.AppendUint16(m.body, typ)
	m.body = append(m.body, data...)
	for len(m.body)%4 != 0 {
		m.body = append(m.body, 0)
	}
}

// do sends m and waits for its ack.
func (s *netlinkSock) do(m nlMsg) error {
	s.seq++
	b := make([]byte, unix.SizeofNlMsghdr, unix.SizeofNlMsghdr+len(m.body))
	binary.NativeEndian.PutUint32(b[0:], uint32(unix.SizeofNlMsghdr+len(m.body)))
	binary.NativeEndian.PutUint16(b[4:], m.typ)
	binary.NativeEndian.PutUint16(b[6:], m.flags)
	binary.NativeEndian.PutUint32(b[8:], s.seq)
	b = append(b, m.body...)
	if err := unix.Sendto(s.fd, b, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	buf := make([]byte, 8192)
	for {
		n, _, err := unix.Recvfrom(s.fd, buf, 0)
		if err != nil {
			return err
		}
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return err
		}
		for _, r := range msgs {
			if r.Header.Seq != s.seq || r.Header.Type != unix.NLMSG_ERROR {
				continue
			}
			if len(r.Data) < 4 {
				return errors.New("a short netlink error")
			}
			if e := int32(binary.NativeEndian.Uint32(r.Data)); e != 0 {
				return unix.Errno(-e)
			}
			return nil
		}
	}
}
