package netd

import (
	"context"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
)

func TestHostOnly(t *testing.T) {
	t.Parallel()
	own := func() []netip.Addr {
		return []netip.Addr{netip.MustParseAddr("203.0.114.9"), netip.MustParseAddr("2a01:4f8::9")}
	}
	refused := []struct {
		name string
		qt   uint16
	}{
		{"_gateway.", dns.TypeA}, {"_outbound", dns.TypeAAAA}, {"smolbake.", dns.TypeA}, {"localhost.", dns.TypeA},
		{"smolbake.local.", dns.TypeA}, {"Printer.LOCAL.", dns.TypeAAAA}, {"local.", dns.TypeSOA},
		{"_ipp._tcp.local.", dns.TypePTR}, {"x.localhost.", dns.TypeA}, {"nas.home.arpa.", dns.TypeA},
		{"box.example.org.", dns.TypeA}, // the host's name
		{"15.2.0.10.in-addr.arpa.", dns.TypePTR}, {"1.0.0.127.in-addr.arpa.", dns.TypePTR},
		{"1.1.168.192.in-addr.arpa.", dns.TypePTR}, {"5.0.16.172.in-addr.arpa.", dns.TypePTR},
		{"1.0.64.100.in-addr.arpa.", dns.TypePTR}, {"254.169.in-addr.arpa.", dns.TypePTR},
		{"10.in-addr.arpa.", dns.TypeSOA}, {"168.192.in-addr.arpa.", dns.TypeNS},
		{"9.114.0.203.in-addr.arpa.", dns.TypePTR}, // the host's public address
		{"x.10.in-addr.arpa.", dns.TypePTR}, {"010.1.1.1.in-addr.arpa.", dns.TypePTR}, {"1.1.1.1.1.in-addr.arpa.", dns.TypePTR},
		{"_dns-sd._udp.0.0.10.in-addr.arpa.", dns.TypePTR},
		{"1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.ip6.arpa.", dns.TypePTR}, // ::1
		{"d.f.ip6.arpa.", dns.TypePTR}, {"8.e.f.ip6.arpa.", dns.TypeSOA},
		{"9.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.f.4.0.1.0.a.2.ip6.arpa.", dns.TypePTR}, // own
		{"ab.e.f.ip6.arpa.", dns.TypePTR},
		// VV-1: a single label of any type (an NS or SOA made the host
		// ask LLMNR), and .local and private reverse names of odd types.
		{"workpc7.", dns.TypeNS}, {"_gateway.", dns.TypeSOA}, {"workpc9.", dns.TypeDS},
		{"workpc9.", dns.TypeDNSKEY}, {"workpc.", dns.TypeTXT}, {"workpc.", dns.TypeANY},
		{"workpc.", dns.TypeSRV}, {"workpc.", dns.TypeMX}, {"workpc.", dns.TypeCAA}, {"workpc.", 65280},
		{"com.", dns.TypeDS}, {"arpa.", dns.TypeNS},
		{"nas.local.", dns.TypeNS}, {"nas.local.", dns.TypeTXT}, {"nas.local.", dns.TypeANY},
		{"1.1.168.192.in-addr.arpa.", dns.TypeTXT}, {"1.1.168.192.in-addr.arpa.", dns.TypeANY},
		{"1.1.168.192.in-addr.arpa.", dns.TypeNS}, {"nas.home.arpa.", dns.TypeNS},
	}
	for _, c := range refused {
		if hostOnly(c.name, own, "box.example.org") == "" {
			t.Errorf("%s %s passes", c.name, dns.TypeToString[c.qt])
		}
	}
	passed := []struct {
		name string
		qt   uint16
	}{
		{"example.com.", dns.TypeA}, {"EXAMPLE.com", dns.TypeAAAA}, {".", dns.TypeNS}, {".", dns.TypeDNSKEY},
		{"example.com.", dns.TypeNS}, {"in-addr.arpa.", dns.TypeSOA},
		{"8.8.8.8.in-addr.arpa.", dns.TypePTR}, {"172.in-addr.arpa.", dns.TypeSOA}, {"100.in-addr.arpa.", dns.TypeNS},
		{"8.8.8.8.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.6.8.4.0.6.8.4.1.0.0.2.ip6.arpa.", dns.TypePTR},
		{"localdomain.example.", dns.TypeA}, {"local.example.com.", dns.TypeA},
	}
	for _, c := range passed {
		if why := hostOnly(c.name, own, "box.example.org"); why != "" {
			t.Errorf("%s %s refused: %s", c.name, dns.TypeToString[c.qt], why)
		}
	}
}

// countResolver answers every name with one public address and counts
// the lookups.
type countResolver struct {
	*net.Resolver
	mu    *sync.Mutex
	names *[]string
}

func (r countResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	r.mu.Lock()
	*r.names = append(*r.names, host)
	r.mu.Unlock()
	return []net.IPAddr{{IP: net.IPv4(198, 20, 0, 7)}}, nil
}

// TestPlainDNSHostNames: in internet, netd answers the host's
// and the LAN's names itself, NXDOMAIN, over UDP and TCP, without asking
// the host's resolver; other names go to it (LV-3).
func TestPlainDNSHostNames(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var names []string
	_, c, l := vm(t, Config{Policy: egress.Internet(), Mode: "internet", upstream: countResolver{net.DefaultResolver, &mu, &names}})
	s := guest(t, c)
	host, _ := os.Hostname()
	for _, tcp := range []bool{false, true} {
		for _, q := range []struct {
			name string
			qt   uint16
		}{
			{"smolbake.local.", dns.TypeA}, {"_gateway.", dns.TypeA}, {"_outbound.", dns.TypeA},
			{strings.ToLower(host) + ".", dns.TypeA}, {"1.0.0.127.in-addr.arpa.", dns.TypePTR},
			{"15.2.0.10.in-addr.arpa.", dns.TypePTR}, {"1.0.17.172.in-addr.arpa.", dns.TypePTR},
			{"workpc7.", dns.TypeNS}, {"_gateway.", dns.TypeSOA}, {"nas.local.", dns.TypeTXT}, // VV-1
		} {
			m := ask(t, s, tcp, q.name, q.qt, 1232)
			if m.Rcode != dns.RcodeNameError || len(m.Answer) != 0 || m.IsEdns0() == nil {
				t.Errorf("tcp %v %s %s: %v", tcp, q.name, dns.TypeToString[q.qt], m)
			}
		}
		m := ask(t, s, tcp, "example.test.", dns.TypeA, 0)
		if m.Rcode != dns.RcodeSuccess || len(m.Answer) != 1 {
			t.Errorf("tcp %v example.test: %v", tcp, m)
		}
	}
	mu.Lock()
	if want := []string{"example.test.", "example.test."}; strings.Join(names, " ") != strings.Join(want, " ") {
		t.Errorf("the host's resolver was asked %q, want %q", names, want)
	}
	mu.Unlock()
	l.waitLog(t, "deny dns smolbake.local: an mDNS name (.local, the host's LAN), answered NXDOMAIN")
	l.waitLog(t, "deny dns workpc7: a single-label name (the host's own names, LLMNR on its LAN), answered NXDOMAIN")

	// Several queries on one TCP connection: refused and passed mixed,
	// each answered in turn.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tc, err := gonet.DialContextTCP(ctx, s, tcpip.FullAddress{NIC: 1, Addr: addr(Default.Gateway()), Port: 53}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer tc.Close()
	tc.SetDeadline(time.Now().Add(5 * time.Second))
	dc := &dns.Conn{Conn: tc}
	for i, name := range []string{"a.local.", "example.test.", "_gateway.", "example.test."} {
		q := new(dns.Msg)
		q.SetQuestion(name, dns.TypeA)
		if err := dc.WriteMsg(q); err != nil {
			t.Fatal(err)
		}
		m, err := dc.ReadMsg()
		if err != nil {
			t.Fatalf("%d %s: %v", i, name, err)
		}
		if want := i%2 == 1; m.Id != q.Id || (m.Rcode == dns.RcodeSuccess) != want {
			t.Errorf("%d %s: %v", i, name, m)
		}
	}
}
