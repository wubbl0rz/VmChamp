package netd

// Names and addresses of the host and its LAN in network mode internet
// (security audit LV-3, H2): its DNS is the host's resolver, which also
// knows the host's own names (nss-myhostname, systemd-resolved's
// _gateway and _outbound), asks the LAN by mDNS and LLMNR (.local,
// single labels) and the LAN's DNS server for reverse names of private
// addresses, and whose DNS server may give a name a LAN address (a
// router's local domain). netd answers those names itself with
// NXDOMAIN, before the host's resolver sees them, and takes every
// address internet refuses out of the resolver's answers (answer.go).
// In network mode all, which reaches the LAN, netd does neither: the
// LAN's names resolve there.

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/miekg/dns"
	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// hostOnly says why name (a question's, any case, with or without the
// final dot) is the host's or its LAN's and not asked upstream, for any
// type: "" if it may be. own gives the host's addresses, host its
// hostname.
func hostOnly(name string, own func() []netip.Addr, host string) string {
	n := strings.TrimSuffix(strings.ToLower(name), ".")
	switch {
	case n == "":
		return "" // the root: public
	case !strings.Contains(n, "."):
		// Of any type (audit VV-1): the host's resolver asks LLMNR for
		// an NS or SOA too (gvisor-tap-vsock looks up the name's
		// addresses to tell NXDOMAIN from NODATA), and its answer tells
		// whether the LAN has the name. A top-level domain's own records
		// are no stub resolver's business.
		return "a single-label name (the host's own names, LLMNR on its LAN)"
	case n == "local" || strings.HasSuffix(n, ".local"):
		return "an mDNS name (.local, the host's LAN)"
	case strings.HasSuffix(n, ".localhost"):
		return "a localhost name"
	case n == "home.arpa" || strings.HasSuffix(n, ".home.arpa"):
		return "a home network name (home.arpa)"
	case host != "" && n == strings.TrimSuffix(strings.ToLower(host), "."):
		return "the host's name"
	}
	if r, ok := strings.CutSuffix(n, ".in-addr.arpa"); ok {
		return reverseOnly(r, 4, 8, own)
	}
	if r, ok := strings.CutSuffix(n, ".ip6.arpa"); ok {
		return reverseOnly(r, 16, 4, own)
	}
	return ""
}

// reverseOnly is hostOnly of a reverse name below in-addr.arpa (size 4,
// labels of 8 bits) or ip6.arpa (16, 4 bits): labels r, the address's
// last part first. A name of a special address or network, or of one
// of the host's addresses, is refused, and one that names no address.
func reverseOnly(r string, size, bits int, own func() []netip.Addr) string {
	labels := strings.Split(r, ".")
	if len(labels)*bits > size*8 {
		return "a reverse name of no address"
	}
	var b [16]byte
	for i, l := range labels {
		pos := len(labels) - 1 - i // from the address's start
		if bits == 8 {
			v, err := strconv.Atoi(l)
			if err != nil || v < 0 || v > 255 || strconv.Itoa(v) != l {
				return "a reverse name of no address"
			}
			b[pos] = byte(v)
			continue
		}
		v, err := strconv.ParseUint(l, 16, 4)
		if err != nil || len(l) != 1 {
			return "a reverse name of no address"
		}
		if pos%2 == 0 {
			b[pos/2] |= byte(v) << 4
		} else {
			b[pos/2] |= byte(v)
		}
	}
	var a netip.Addr
	if size == 4 {
		a = netip.AddrFrom4([4]byte(b[:4]))
	} else {
		a = netip.AddrFrom16(b)
	}
	if len(labels)*bits == size*8 {
		for _, o := range own() {
			if o == a.Unmap() {
				return "a reverse name of the host's address"
			}
		}
	}
	if s := egress.Special(a); s != "" {
		return "a reverse name of " + s
	}
	return ""
}

// hostNames is netd's part in the plain DNS (internet, all): in
// internet it answers the queries hostOnly refuses itself, and takes
// the refused addresses out of the host resolver's answers (answer).
type hostNames struct {
	deny func(key, format string, a ...any) // DenyOnce
	// lan is the policy in force if it keeps the machine from the host
	// and its LAN (internet); nil from it: it does not (all).
	lan func() egress.LANRefuser
	// lookup asks the host's resolver for a name's addresses.
	lookup func(ctx context.Context, host string) ([]net.IPAddr, error)

	once sync.Once
	host string
}

// reply is netd's packed answer to the DNS message q: in internet
// NXDOMAIN for a name of the host or its LAN; nil: hand q to the host's
// resolver.
func (h *hostNames) reply(q []byte) []byte {
	if h.lan == nil || h.lan() == nil {
		return nil
	}
	var m dns.Msg
	if m.Unpack(q) != nil || m.Response || len(m.Question) == 0 {
		return nil // the resolver's server says what is wrong with it
	}
	h.once.Do(func() { h.host, _ = os.Hostname() })
	var why string
	for _, qq := range m.Question {
		if why = hostOnly(qq.Name, egress.HostAddrs, h.host); why != "" {
			break
		}
	}
	if why == "" {
		return nil
	}
	r := new(dns.Msg)
	r.SetRcode(&m, dns.RcodeNameError)
	r.RecursionAvailable = true
	if m.IsEdns0() != nil {
		r.SetEdns0(dns.DefaultMsgSize, false)
	}
	if h.deny != nil {
		name := strings.ToLower(m.Question[0].Name)
		h.deny("dns host "+name, "deny dns %s: %s, answered NXDOMAIN", strings.TrimSuffix(name, "."), why)
	}
	b, err := r.Pack()
	if err != nil {
		return nil
	}
	return b
}

// hostNamesConn is a DNS over TCP connection to the plain DNS server
// whose queries for hostOnly names netd answers itself: Read hands the
// server only the others. Write hands the guest the server's answers
// through hostNames.answer.
type hostNamesConn struct {
	net.Conn
	h    *hostNames
	wmu  sync.Mutex // the server's writes and ours
	pend []byte     // read from the guest, for the server
	wbuf []byte     // written by the server, not yet a whole message
}

func (c *hostNamesConn) Read(p []byte) (int, error) {
	for len(c.pend) == 0 {
		var l [2]byte
		if _, err := io.ReadFull(c.Conn, l[:]); err != nil {
			return 0, err
		}
		q := make([]byte, binary.BigEndian.Uint16(l[:]))
		if _, err := io.ReadFull(c.Conn, q); err != nil {
			return 0, err
		}
		r := c.h.reply(q)
		if r == nil {
			c.pend = append(l[:], q...)
			break
		}
		out := binary.BigEndian.AppendUint16(nil, uint16(len(r)))
		c.wmu.Lock()
		_, err := c.Conn.Write(append(out, r...))
		c.wmu.Unlock()
		if err != nil {
			return 0, err
		}
	}
	k := copy(p, c.pend)
	c.pend = c.pend[k:]
	return k, nil
}

// Write takes the server's answers, each after its 2-byte length, and
// writes each whole one to the guest through hostNames.answer.
func (c *hostNamesConn) Write(p []byte) (int, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.wbuf = append(c.wbuf, p...)
	var out []byte
	for len(c.wbuf) >= 2 {
		l := int(binary.BigEndian.Uint16(c.wbuf))
		if len(c.wbuf) < 2+l {
			break
		}
		r := c.wbuf[2 : 2+l]
		if a := c.h.answer(r); a != nil {
			r = a
		}
		out = binary.BigEndian.AppendUint16(out, uint16(len(r)))
		out = append(out, r...)
		c.wbuf = c.wbuf[2+l:]
	}
	if len(c.wbuf) == 0 {
		c.wbuf = nil
	}
	if len(out) > 0 {
		if _, err := c.Conn.Write(out); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}
