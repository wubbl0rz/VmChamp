package netd

import (
	"net/netip"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// hostRoutes asks rtnetlink, not /proc/net/route: the caged netd reads no
// /proc (engine.NetdConfine).
func hostRoutes() []Route {
	b, err := syscall.NetlinkRIB(unix.RTM_GETROUTE, unix.AF_INET)
	if err != nil {
		return nil
	}
	return parseNetlinkRoutes(b)
}

// parseNetlinkRoutes is the main table's routes of an RTM_GETROUTE dump,
// as /proc/net/route shows them: no broadcast and multicast ones.
func parseNetlinkRoutes(b []byte) []Route {
	msgs, err := syscall.ParseNetlinkMessage(b)
	if err != nil {
		return nil
	}
	var rs []Route
	for _, m := range msgs {
		if m.Header.Type != unix.RTM_NEWROUTE || len(m.Data) < unix.SizeofRtMsg {
			continue
		}
		rm := (*unix.RtMsg)(unsafe.Pointer(&m.Data[0]))
		if rm.Family != unix.AF_INET || rm.Dst_len > 32 || rm.Flags&unix.RTM_F_CLONED != 0 ||
			rm.Type == unix.RTN_BROADCAST || rm.Type == unix.RTN_MULTICAST {
			continue
		}
		attrs, err := syscall.ParseNetlinkRouteAttr(&m)
		if err != nil {
			continue
		}
		table := uint32(rm.Table)
		dst, gw := netip.IPv4Unspecified(), netip.Addr{}
		for _, a := range attrs {
			if len(a.Value) < 4 {
				continue
			}
			v := [4]byte(a.Value[:4])
			switch a.Attr.Type {
			case unix.RTA_TABLE:
				table = *(*uint32)(unsafe.Pointer(&a.Value[0]))
			case unix.RTA_DST:
				dst = netip.AddrFrom4(v)
			case unix.RTA_GATEWAY:
				gw = netip.AddrFrom4(v)
			case unix.RTA_MULTIPATH:
				// struct rtnexthop, then its attributes: the first hop's gateway.
				if hop, err := syscall.ParseNetlinkRouteAttr(&syscall.NetlinkMessage{
					Header: syscall.NlMsghdr{Type: unix.RTM_NEWROUTE},
					Data:   append(make([]byte, unix.SizeofRtMsg), nextHopAttrs(a.Value)...),
				}); err == nil {
					for _, h := range hop {
						if h.Attr.Type == unix.RTA_GATEWAY && len(h.Value) >= 4 {
							gw = netip.AddrFrom4([4]byte(h.Value[:4]))
						}
					}
				}
			}
		}
		if table != unix.RT_TABLE_MAIN {
			continue
		}
		rs = append(rs, Route{Dst: netip.PrefixFrom(dst, int(rm.Dst_len)).Masked(), Gateway: gw})
	}
	return rs
}

// nextHopAttrs are the attributes of the first struct rtnexthop in b.
func nextHopAttrs(b []byte) []byte {
	if len(b) < unix.SizeofRtNexthop {
		return nil
	}
	n := int((*unix.RtNexthop)(unsafe.Pointer(&b[0])).Len)
	if n < unix.SizeofRtNexthop || n > len(b) {
		return nil
	}
	return b[unix.SizeofRtNexthop:n]
}
