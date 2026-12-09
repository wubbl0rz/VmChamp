package netd

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/miekg/dns"
	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// lanResolver is a host resolver whose DNS server (a router's) knows
// LAN names; it records the names asked.
type lanResolver struct {
	*net.Resolver
	mu    *sync.Mutex
	names *[]string
}

var lanAddrs = map[string][]string{
	"lan.test.":     {"192.168.1.20"},
	"mixed.test.":   {"198.20.0.7", "10.0.0.5", "fd00::5", "2a01:4f8::7", "100.64.0.9"},
	"v6pub.test.":   {"192.168.1.9", "2a01:4f8::8"},
	"nas.lan.test.": {"192.168.1.30"},
	"pub.test.":     {"198.20.0.9"},
}

func (r lanResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	host = strings.ToLower(host)
	r.mu.Lock()
	*r.names = append(*r.names, host)
	r.mu.Unlock()
	if host == "alias.test." || host == "pubalias.test." {
		host = map[string]string{"alias.test.": "nas.lan.test.", "pubalias.test.": "pub.test."}[host]
	}
	as, ok := lanAddrs[host]
	if !ok {
		// Any other name: one public address (the host's names, .local
		// and so on in all).
		as = []string{"198.20.0.8"}
	}
	var out []net.IPAddr
	for _, a := range as {
		out = append(out, net.IPAddr{IP: net.ParseIP(a)})
	}
	return out, nil
}

func (r lanResolver) LookupCNAME(_ context.Context, host string) (string, error) {
	switch strings.ToLower(host) {
	case "alias.test.":
		return "nas.lan.test.", nil
	case "pubalias.test.":
		return "pub.test.", nil
	}
	return host, nil
}

func (r lanResolver) asked() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), *r.names...)
}

// answerAddrs are the addresses of the A and AAAA records of m.
func answerAddrs(m *dns.Msg) []string {
	var as []string
	for _, rr := range m.Answer {
		switch v := rr.(type) {
		case *dns.A:
			as = append(as, v.A.String())
		case *dns.AAAA:
			as = append(as, v.AAAA.String())
		}
	}
	slices.Sort(as)
	return as
}

// TestPlainDNSInternetNoPrivateAnswers (H2): in internet, no address
// internet refuses reaches the guest by DNS, over UDP and TCP: a name of
// only LAN addresses is NXDOMAIN, a mixed one keeps its public ones, a
// name with a public address of the other family is NODATA, a CNAME to
// a LAN name goes. In all the same answers keep their LAN addresses.
func TestPlainDNSInternetNoPrivateAnswers(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var names []string
	r := lanResolver{net.DefaultResolver, &mu, &names}
	n, c, l := vm(t, Config{Policy: egress.Internet(), Mode: "internet", upstream: r})
	s := guest(t, c)
	type want struct {
		rcode int
		addrs string
	}
	for _, tcp := range []bool{false, true} {
		for _, q := range []struct {
			name string
			qt   uint16
			want want
		}{
			{"lan.test.", dns.TypeA, want{dns.RcodeNameError, ""}},
			{"LAN.test.", dns.TypeAAAA, want{dns.RcodeNameError, ""}},
			{"mixed.test.", dns.TypeA, want{dns.RcodeSuccess, "198.20.0.7"}},
			{"mixed.test.", dns.TypeAAAA, want{dns.RcodeSuccess, "2a01:4f8::7"}},
			{"v6pub.test.", dns.TypeA, want{dns.RcodeSuccess, ""}}, // NODATA
			{"v6pub.test.", dns.TypeAAAA, want{dns.RcodeSuccess, "2a01:4f8::8"}},
			{"pub.test.", dns.TypeA, want{dns.RcodeSuccess, "198.20.0.9"}},
		} {
			m := ask(t, s, tcp, q.name, q.qt, 1232)
			if got := strings.Join(answerAddrs(m), " "); m.Rcode != q.want.rcode || got != q.want.addrs || len(m.Answer) != len(answerAddrs(m)) {
				t.Errorf("tcp %v %s %s: %v", tcp, q.name, dns.TypeToString[q.qt], m)
			}
		}
		if m := ask(t, s, tcp, "alias.test.", dns.TypeCNAME, 0); m.Rcode != dns.RcodeNameError || len(m.Answer) != 0 {
			t.Errorf("tcp %v alias.test CNAME: %v", tcp, m)
		}
		if m := ask(t, s, tcp, "pubalias.test.", dns.TypeCNAME, 0); m.Rcode != dns.RcodeSuccess || len(m.Answer) != 1 {
			t.Errorf("tcp %v pubalias.test CNAME: %v", tcp, m)
		}
	}
	l.waitLog(t, "deny dns lan.test: resolves to 192.168.1.20, a private address, answered NXDOMAIN")
	l.waitLog(t, "deny dns mixed.test: resolves to 10.0.0.5, a private address, left out")
	l.waitLog(t, "deny dns v6pub.test: resolves to 192.168.1.9, a private address, answered NODATA")
	l.waitLog(t, "deny dns alias.test: resolves to 192.168.1.30, a private address, answered NXDOMAIN")

	n.SetMode("all", egress.All(), true)
	for _, tcp := range []bool{false, true} {
		if m := ask(t, s, tcp, "lan.test.", dns.TypeA, 0); m.Rcode != dns.RcodeSuccess || strings.Join(answerAddrs(m), " ") != "192.168.1.20" {
			t.Errorf("all: tcp %v lan.test: %v", tcp, m)
		}
		if m := ask(t, s, tcp, "mixed.test.", dns.TypeAAAA, 0); strings.Join(answerAddrs(m), " ") != "2a01:4f8::7 fd00::5" {
			t.Errorf("all: tcp %v mixed.test AAAA: %v", tcp, m)
		}
		if m := ask(t, s, tcp, "alias.test.", dns.TypeCNAME, 0); m.Rcode != dns.RcodeSuccess || len(m.Answer) != 1 {
			t.Errorf("all: tcp %v alias.test CNAME: %v", tcp, m)
		}
	}
}

// TestPlainDNSAllHostNames (LV-3): in all, which reaches the LAN, the
// host's and the LAN's names go to the host's resolver, over UDP and
// TCP; netd answers none of them itself.
func TestPlainDNSAllHostNames(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var names []string
	r := lanResolver{net.DefaultResolver, &mu, &names}
	_, c, l := vm(t, Config{Policy: egress.All(), Mode: "all", upstream: r})
	s := guest(t, c)
	host, _ := os.Hostname()
	var want []string
	for _, tcp := range []bool{false, true} {
		for _, name := range []string{"smolbake.local.", "nas.", "_gateway.", "x.localhost.", "nas.home.arpa.", strings.ToLower(host) + "."} {
			m := ask(t, s, tcp, name, dns.TypeA, 0)
			if m.Rcode != dns.RcodeSuccess || strings.Join(answerAddrs(m), " ") != "198.20.0.8" {
				t.Errorf("tcp %v %s: %v", tcp, name, m)
			}
			want = append(want, name)
		}
	}
	if got := r.asked(); !slices.Equal(got, want) {
		t.Errorf("the host's resolver was asked %q, want %q", got, want)
	}
	for _, line := range l.all() {
		if strings.Contains(line, "deny dns") {
			t.Errorf("logged %q", line)
		}
	}
	// PTR of LAN addresses too (they go to the host's DNS servers, not
	// asked here).
	h := &hostNames{lan: func() egress.LANRefuser { return nil }}
	for _, name := range []string{"15.2.0.10.in-addr.arpa.", "1.1.168.192.in-addr.arpa.", "1.0.0.127.in-addr.arpa."} {
		q := new(dns.Msg)
		q.SetQuestion(name, dns.TypePTR)
		b, _ := q.Pack()
		if h.reply(b) != nil {
			t.Errorf("%s answered by netd in all", name)
		}
	}
}

// TestStripRefused: answers as the host's DNS servers give them (CNAME
// chains, SVCB hints, records in every section).
func TestStripRefused(t *testing.T) {
	t.Parallel()
	refused := func(a netip.Addr) string { return egress.Special(a) }
	rr := func(s string) dns.RR {
		r, err := dns.NewRR(s)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, c := range []struct {
		qt      uint16
		answer  []string
		extra   []string
		lookup  []string // the question's name's addresses
		rcode   int
		left    int
		dropped string
	}{
		{dns.TypeA, []string{"www.x. 60 IN CNAME gitea.x.", "gitea.x. 60 IN A 192.168.1.20"}, nil, nil, dns.RcodeNameError, 0, "192.168.1.20, a private address"},
		{dns.TypeA, []string{"www.x. 60 IN CNAME a.x.", "a.x. 60 IN CNAME b.x.", "b.x. 60 IN A 10.1.2.3"}, nil, nil, dns.RcodeNameError, 0, "10.1.2.3, a private address"},
		{dns.TypeA, []string{"www.x. 60 IN CNAME cdn.x.", "cdn.x. 60 IN A 10.1.2.3", "cdn.x. 60 IN A 198.20.0.1"}, nil, nil, dns.RcodeSuccess, 2, "10.1.2.3, a private address"},
		{dns.TypeAAAA, []string{"www.x. 60 IN AAAA ::1"}, nil, []string{"198.20.0.2"}, dns.RcodeSuccess, 0, "::1, a loopback address"},
		{dns.TypeHTTPS, []string{"www.x. 60 IN HTTPS 1 . alpn=h2 ipv4hint=192.168.0.7"}, nil, nil, dns.RcodeNameError, 0, "192.168.0.7, a private address"},
		{dns.TypeHTTPS, []string{"www.x. 60 IN HTTPS 1 . alpn=h2 ipv4hint=198.20.0.3"}, nil, nil, dns.RcodeSuccess, 1, ""},
		{dns.TypeMX, []string{"x. 60 IN MX 10 mail.x."}, []string{"mail.x. 60 IN A 172.16.0.4"}, nil, dns.RcodeSuccess, 1, "172.16.0.4, a private address"},
		{dns.TypeA, []string{"www.x. 60 IN A 198.20.0.4"}, nil, nil, dns.RcodeSuccess, 1, ""},
		{dns.TypeAAAA, nil, nil, []string{"192.168.1.20"}, dns.RcodeNameError, 0, "192.168.1.20, a private address"},
		{dns.TypeAAAA, nil, nil, []string{"198.20.0.4"}, dns.RcodeSuccess, 0, ""},
	} {
		m := new(dns.Msg)
		m.SetQuestion("www.x.", c.qt)
		m.Response = true
		for _, s := range c.answer {
			m.Answer = append(m.Answer, rr(s))
		}
		for _, s := range c.extra {
			m.Extra = append(m.Extra, rr(s))
		}
		lookup := func(string) []netip.Addr {
			var as []netip.Addr
			for _, s := range c.lookup {
				as = append(as, netip.MustParseAddr(s))
			}
			return as
		}
		dropped := stripRefused(m, refused, lookup)
		if dropped != c.dropped || m.Rcode != c.rcode || len(m.Answer) != c.left || len(m.Extra) != 0 {
			t.Errorf("%v: dropped %q, %v", c.answer, dropped, m)
		}
	}
}

// pipeConn is a net.Conn whose writes are recorded.
type pipeConn struct {
	net.Conn
	out bytes.Buffer
}

func (c *pipeConn) Write(p []byte) (int, error) { return c.out.Write(p) }

// recPacketConn is a net.PacketConn whose writes are recorded.
type recPacketConn struct {
	net.PacketConn
	out [][]byte
}

func (c *recPacketConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	c.out = append(c.out, slices.Clone(p))
	return len(p), nil
}

// An answer netd cannot read (no response) goes on to the guest as
// nothing, over TCP as over UDP: no empty message.
func TestAnswerNothingTCPAndUDP(t *testing.T) {
	t.Parallel()
	h := &hostNames{lan: func() egress.LANRefuser { return egress.Internet().(egress.LANRefuser) }}
	q := new(dns.Msg)
	q.SetQuestion("lan.test.", dns.TypeA)
	b, _ := q.Pack()
	if a := h.answer(b); a == nil || len(a) != 0 {
		t.Fatalf("answer of a query: %v", a)
	}

	pc := &pipeConn{}
	c := &hostNamesConn{Conn: pc, h: h}
	if k, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...)); k != 2+len(b) || err != nil {
		t.Fatal(k, err)
	}
	if pc.out.Len() != 0 {
		t.Errorf("tcp wrote %x", pc.out.Bytes())
	}

	rc := &recPacketConn{}
	u := newChanPacketConn(rc)
	u.out = h.answer
	if k, err := u.WriteTo(b, nil); k != len(b) || err != nil {
		t.Fatal(k, err)
	}
	if len(rc.out) != 0 {
		t.Errorf("udp wrote %x", rc.out)
	}
}

// TestHostNamesConnWrite: answers written in pieces, several at once,
// each goes to the guest whole and stripped.
func TestHostNamesConnWrite(t *testing.T) {
	t.Parallel()
	pc := &pipeConn{}
	c := &hostNamesConn{Conn: pc, h: &hostNames{lan: func() egress.LANRefuser { return egress.Internet().(egress.LANRefuser) }}}
	frame := func(s string) []byte {
		m := new(dns.Msg)
		m.SetQuestion("lan.test.", dns.TypeA)
		m.Response = true
		r, _ := dns.NewRR(s)
		m.Answer = []dns.RR{r}
		b, _ := m.Pack()
		return append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...)
	}
	all := append(frame("lan.test. 60 IN A 192.168.1.20"), frame("lan.test. 60 IN A 198.20.0.1")...)
	for _, p := range [][]byte{all[:1], all[1:9], all[9:]} {
		if k, err := c.Write(p); k != len(p) || err != nil {
			t.Fatal(k, err)
		}
	}
	b := pc.out.Bytes()
	var got []string
	for len(b) >= 2 {
		l := int(binary.BigEndian.Uint16(b))
		var m dns.Msg
		if err := m.Unpack(b[2 : 2+l]); err != nil {
			t.Fatal(err)
		}
		got = append(got, dns.RcodeToString[m.Rcode]+" "+strings.Join(answerAddrs(&m), " "))
		b = b[2+l:]
	}
	if want := []string{"NXDOMAIN ", "NOERROR 198.20.0.1"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
