package netd

// The host resolver's answers in network mode internet (security audit
// H2): no address internet refuses (egress.Special's, the host's own)
// reaches the machine by DNS. A router that gives a local domain LAN
// addresses (gitea.example.org → 192.168.1.20) does not tell the
// machine of them, nor can a public name rebind to the LAN.

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// answerWait bounds the lookups answer makes itself.
const answerWait = 5 * time.Second

// answer is what netd hands the guest for the plain DNS server's packed
// answer r. In internet it is r without the addresses internet refuses:
//
//   - every A and AAAA record of such an address goes, in any section,
//     and every SVCB and HTTPS record with such an address hint;
//   - a CNAME goes if the name it leads to had addresses and all went;
//     asked for a CNAME, netd asks the host's resolver for the
//     addresses of the name it leads to;
//   - if no record of the question's type is left, the answer is
//     NXDOMAIN if the name has no address internet lets through (as if
//     it did not exist), else NODATA (NOERROR, no answer: it has one,
//     but of the other family);
//   - an A or AAAA answer that has no address (NODATA) is NXDOMAIN if
//     all the name's addresses are refused: the LAN's names do not
//     exist, of either family.
//
// nil: hand r on as it is (all; nothing refused); empty: hand on
// nothing (r is no answer netd can read).
func (h *hostNames) answer(r []byte) []byte {
	if h.lan == nil {
		return nil
	}
	lan := h.lan()
	if lan == nil {
		return nil
	}
	var m dns.Msg
	if m.Unpack(r) != nil || !m.Response {
		return []byte{}
	}
	if len(m.Question) == 0 {
		return nil
	}
	var lookup func(string) []netip.Addr
	if h.lookup != nil {
		lookup = func(name string) []netip.Addr {
			ctx, cancel := context.WithTimeout(context.Background(), answerWait)
			defer cancel()
			ips, err := h.lookup(ctx, name)
			if err != nil {
				return nil
			}
			var as []netip.Addr
			for _, ip := range ips {
				if a, ok := netip.AddrFromSlice(ip.IP); ok {
					as = append(as, a.Unmap())
				}
			}
			return as
		}
	}
	dropped := stripRefused(&m, lan.Refused, lookup)
	if dropped == "" {
		return nil
	}
	name := strings.TrimSuffix(strings.ToLower(m.Question[0].Name), ".")
	what := "left out"
	if m.Rcode == dns.RcodeNameError {
		what = "answered NXDOMAIN"
	} else if len(m.Answer) == 0 {
		what = "answered NODATA"
	}
	if h.deny != nil {
		h.deny("dns answer "+name, "deny dns %s: resolves to %s, %s", name, dropped, what)
	}
	m.Compress = true
	b, err := m.Pack()
	if err != nil {
		return []byte{}
	}
	return b
}

// stripRefused takes out of the answer m what answer says, refused
// telling why an address is refused ("": it is not) and lookup giving a
// name's addresses (nil: none asked). It says what went, the first
// refused address and why ("10.0.0.5, a private address"); "": nothing.
func stripRefused(m *dns.Msg, refused func(netip.Addr) string, lookup func(string) []netip.Addr) string {
	q := m.Question[0]
	var first string
	why := func(a netip.Addr) bool {
		r := refused(a)
		if r != "" && first == "" {
			first = a.String() + ", " + r
		}
		return r != ""
	}
	gone := map[string]bool{} // names whose addresses went
	keep := func(rrs []dns.RR) []dns.RR {
		var out []dns.RR
		for _, rr := range rrs {
			drop := false
			switch v := rr.(type) {
			case *dns.A:
				a, _ := netip.AddrFromSlice(v.A.To4())
				drop = why(a)
			case *dns.AAAA:
				a, _ := netip.AddrFromSlice(v.AAAA.To16())
				drop = why(a.Unmap())
			case *dns.SVCB:
				drop = hintRefused(v.Value, why)
			case *dns.HTTPS:
				drop = hintRefused(v.Value, why)
			}
			if drop {
				gone[strings.ToLower(rr.Header().Name)] = true
				continue
			}
			out = append(out, rr)
		}
		return out
	}
	before := ofType(m.Answer, q.Qtype)
	m.Answer, m.Ns, m.Extra = keep(m.Answer), keep(m.Ns), keep(m.Extra)

	// CNAME chains, in the answer, to names whose addresses all went (or,
	// asked for a CNAME, whose addresses all are refused).
	has := map[string]bool{} // names with addresses left
	next := map[string]string{}
	for _, rr := range m.Answer {
		n := strings.ToLower(rr.Header().Name)
		switch v := rr.(type) {
		case *dns.A, *dns.AAAA:
			has[n] = true
		case *dns.CNAME:
			next[n] = strings.ToLower(v.Target)
		}
	}
	end := func(n string) string {
		for range 16 {
			t, ok := next[n]
			if !ok {
				break
			}
			n = t
		}
		return n
	}
	looked := map[string]bool{}
	var out []dns.RR
	for _, rr := range m.Answer {
		if _, ok := rr.(*dns.CNAME); ok {
			e := end(strings.ToLower(rr.Header().Name))
			if !has[e] && !gone[e] && q.Qtype == dns.TypeCNAME && lookup != nil {
				if _, ok := looked[e]; !ok {
					as := lookup(e)
					all := len(as) > 0
					for _, a := range as {
						if refused(a) == "" {
							all = false
						}
					}
					if all {
						why(as[0])
					}
					looked[e] = all
				}
				if looked[e] {
					gone[e] = true
				}
			}
			if gone[e] && !has[e] {
				continue
			}
		}
		out = append(out, rr)
	}
	m.Answer = out
	if first == "" && before == 0 && m.Rcode == dns.RcodeSuccess && (q.Qtype == dns.TypeA || q.Qtype == dns.TypeAAAA) && lookup != nil {
		// NODATA: of the other family. If that is refused, the name is
		// NXDOMAIN of both, not one the LAN knows.
		as := lookup(q.Name)
		all := len(as) > 0
		for _, a := range as {
			if refused(a) != "" {
				continue
			}
			all = false
		}
		if all {
			why(as[0])
			m.Answer = nil
			m.Rcode = dns.RcodeNameError
		}
		return first
	}
	if first == "" {
		return ""
	}
	if before > 0 && ofType(m.Answer, q.Qtype) == 0 {
		m.Answer = nil
		m.Rcode = dns.RcodeNameError
		if lookup != nil {
			for _, a := range lookup(q.Name) {
				if refused(a) == "" {
					m.Rcode = dns.RcodeSuccess // NODATA
					break
				}
			}
		}
	}
	return first
}

// hintRefused tells whether an SVCB or HTTPS record's address hints
// hold a refused address.
func hintRefused(kv []dns.SVCBKeyValue, refused func(netip.Addr) bool) bool {
	for _, v := range kv {
		var ips []net.IP
		switch h := v.(type) {
		case *dns.SVCBIPv4Hint:
			ips = h.Hint
		case *dns.SVCBIPv6Hint:
			ips = h.Hint
		}
		for _, ip := range ips {
			if a, ok := netip.AddrFromSlice(ip); ok && refused(a.Unmap()) {
				return true
			}
		}
	}
	return false
}

// ofType counts the records of type qtype in rrs (any type: all).
func ofType(rrs []dns.RR, qtype uint16) int {
	if qtype == dns.TypeANY {
		return len(rrs)
	}
	k := 0
	for _, rr := range rrs {
		if rr.Header().Rrtype == qtype {
			k++
		}
	}
	return k
}
