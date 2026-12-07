package netd

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

var (
	okIP  = netip.MustParseAddr("93.184.0.7")
	lanIP = netip.MustParseAddr("10.0.0.5")
)

// filterResolver resolves ok.test (an IPv4 and an IPv6 address),
// many.test (60 addresses, more than 512 bytes of answer), lan.test (a
// private address and okIP); nothing else.
type filterResolver struct{ *net.Resolver }

func (filterResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	switch host {
	case "ok.test.":
		return []net.IPAddr{{IP: net.IP(okIP.AsSlice())}, {IP: net.ParseIP("2001:4860::1")}}, nil
	case "many.test.":
		var as []net.IPAddr
		for i := range 60 {
			as = append(as, net.IPAddr{IP: net.IPv4(93, 184, 1, byte(i+1))})
		}
		return as, nil
	case "ads.test.":
		return []net.IPAddr{{IP: net.IP(okIP.AsSlice())}}, nil
	case "lan.test.":
		return []net.IPAddr{{IP: net.IP(lanIP.AsSlice())}, {IP: net.IP(okIP.AsSlice())}}, nil
	case "v6.test.":
		return []net.IPAddr{{IP: net.ParseIP("2001:4860::1")}}, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// mxOnly is the exists of filterResolver: mx.test is there, without
// addresses (Go's resolver: "not found").
func mxOnly(_ context.Context, fqdn string) bool { return fqdn == "mx.test." }

// filter is network filtered's Policy of the rules src, with the
// global groups global.
func filter(t *testing.T, src string, global ...egress.Group) *egress.Filter {
	t.Helper()
	rs, errs := egress.Parse([]byte(src), []egress.GroupSource{egress.Shipped(nil, ""), egress.StaticSource(global...)})
	if errs != nil {
		t.Fatal(errs)
	}
	return egress.NewFilter(func() *egress.Rules { return rs }, nil)
}

// helloFor is the first bytes a TLS client for name sends.
func helloFor(t *testing.T, name string) []byte {
	t.Helper()
	a, b := net.Pipe()
	go tls.Client(a, &tls.Config{ServerName: name, InsecureSkipVerify: true}).Handshake()
	buf := make([]byte, 64<<10)
	b.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := b.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	b.Close()
	return buf[:n]
}

// ask sends the guest's question for name of type qt to netd's DNS, over
// TCP or UDP (with EDNS0 of edns bytes, 0: none).
func ask(t *testing.T, s *stack.Stack, tcp bool, name string, qt uint16, edns uint16) *dns.Msg {
	t.Helper()
	gw := &tcpip.FullAddress{NIC: 1, Addr: addr(Default.Gateway()), Port: 53}
	var c net.Conn
	var err error
	if tcp {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err = gonet.DialContextTCP(ctx, s, *gw, ipv4.ProtocolNumber)
	} else {
		c, err = gonet.DialUDP(s, nil, gw, ipv4.ProtocolNumber)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	q := new(dns.Msg)
	q.SetQuestion(name, qt)
	if edns > 0 {
		q.SetEdns0(edns, false)
	}
	dc := &dns.Conn{Conn: c, UDPSize: max(edns, dns.MinMsgSize)}
	if err := dc.WriteMsg(q); err != nil {
		t.Fatal(err)
	}
	m, err := dc.ReadMsg()
	if err != nil {
		t.Fatalf("%s %s: %v", name, dns.TypeToString[qt], err)
	}
	return m
}

func TestFilteredDNS(t *testing.T) {
	t.Parallel()
	_, c, l := vm(t, Config{Policy: filter(t, "allow name/https ok.test:@https\nallow name/https many.test:@https\nallow name/https lan.test:@https\nallow name/https gone.test:@https\nallow name/https v6.test:@https\nallow name/https mx.test:@https\n"),
		upstream: filterResolver{net.DefaultResolver}, exists: mxOnly})
	s := guest(t, c)

	for _, tcp := range []bool{false, true} {
		m := ask(t, s, tcp, "OK.test.", dns.TypeA, 0)
		if m.Rcode != dns.RcodeSuccess || len(m.Answer) != 1 {
			t.Fatalf("tcp %v: %v", tcp, m)
		}
		a := m.Answer[0].(*dns.A)
		if a.Hdr.Name != "OK.test." || !a.A.Equal(net.IP(okIP.AsSlice())) || a.Hdr.Ttl != 30 {
			t.Errorf("tcp %v: answer %v", tcp, a)
		}
	}
	// Other types of an allowed name: empty, also SRV under it.
	for _, qt := range []uint16{dns.TypeAAAA, dns.TypeHTTPS, dns.TypeTXT, dns.TypeMX} {
		if m := ask(t, s, false, "ok.test.", qt, 0); m.Rcode != dns.RcodeSuccess || len(m.Answer) != 0 {
			t.Errorf("%s: %v", dns.TypeToString[qt], m)
		}
	}
	if m := ask(t, s, false, "_http._tcp.ok.test.", dns.TypeSRV, 0); m.Rcode != dns.RcodeSuccess || len(m.Answer) != 0 {
		t.Errorf("SRV: %v", m)
	}
	// Not allowed: NXDOMAIN, whatever the type; logged once.
	for _, q := range []struct {
		name string
		qt   uint16
	}{{"evil.test.", dns.TypeA}, {"evil.test.", dns.TypeAAAA}, {"evil.test.", dns.TypeA}, {"_http._tcp.evil.test.", dns.TypeSRV}} {
		if m := ask(t, s, false, q.name, q.qt, 0); m.Rcode != dns.RcodeNameError || len(m.Answer) != 0 {
			t.Errorf("%s: %v", q.name, m)
		}
	}
	// Allowed, but not there.
	if m := ask(t, s, false, "gone.test.", dns.TypeA, 0); m.Rcode != dns.RcodeNameError {
		t.Errorf("gone.test: %v", m)
	}
	// Allowed, there, but no A record (IPv6 only, only MX): NODATA.
	for _, name := range []string{"v6.test.", "mx.test."} {
		for _, qt := range []uint16{dns.TypeA, dns.TypeAAAA} {
			if m := ask(t, s, false, name, qt, 0); m.Rcode != dns.RcodeSuccess || len(m.Answer) != 0 {
				t.Errorf("%s %s: %v", name, dns.TypeToString[qt], m)
			}
		}
	}
	// A private address is left out.
	if m := ask(t, s, false, "lan.test.", dns.TypeA, 0); len(m.Answer) != 1 || !m.Answer[0].(*dns.A).A.Equal(net.IP(okIP.AsSlice())) {
		t.Errorf("lan.test: %v", m)
	}
	l.waitLog(t, "deny dns lan.test: resolves to 10.0.0.5, a private address")

	// 60 addresses: at most 32 (egress.maxPerName), cut short over UDP
	// (TC), all 32 with EDNS0 and over TCP.
	if m := ask(t, s, false, "many.test.", dns.TypeA, 0); !m.Truncated || len(m.Answer) >= 32 {
		t.Errorf("UDP: truncated %v, %d answers", m.Truncated, len(m.Answer))
	}
	if m := ask(t, s, false, "many.test.", dns.TypeA, 4096); m.Truncated || len(m.Answer) != 32 {
		t.Errorf("EDNS0: truncated %v, %d answers", m.Truncated, len(m.Answer))
	}
	if m := ask(t, s, true, "many.test.", dns.TypeA, 0); m.Truncated || len(m.Answer) != 32 {
		t.Errorf("TCP: truncated %v, %d answers", m.Truncated, len(m.Answer))
	}

	l.waitLog(t, "deny dns evil.test: no rule allows it (vmchamp filter)")
	var evil []string
	for _, line := range l.all() {
		if strings.Contains(line, "evil.test") {
			evil = append(evil, line)
		}
	}
	if len(evil) != 1 {
		t.Errorf("evil.test logged %d times: %q", len(evil), evil)
	}
	for _, line := range l.all() {
		if strings.Contains(line, "v6.test") || strings.Contains(line, "mx.test") {
			t.Errorf("NODATA logged: %q", line)
		}
	}
}

func TestFiltered(t *testing.T) {
	t.Parallel()
	ln := echoTCP(t)
	var mu sync.Mutex
	var dialed []netip.AddrPort
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, ap)
		mu.Unlock()
		return dialNet(ctx, network, ln.Addr().(*net.TCPAddr).AddrPort())
	}
	_, c, l := vm(t, Config{Policy: filter(t, "allow name/https ok.test:@https\nallow name/http ok.test:@http\nallow ip/tcp ok.test:@ssh\n"), Dial: dial,
		upstream: filterResolver{net.DefaultResolver}})
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Before the DNS handed it out, the address is refused.
	if _, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, 22)); err == nil {
		t.Fatal("reached an address not handed out")
	}
	l.waitLog(t, "deny tcp 93.184.0.7:22: no rule allows it, nor did netd's DNS give the address out for a name")
	ask(t, s, false, "ok.test.", dns.TypeA, 0)

	// :22 by its addresses.
	gc, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, 22))
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, gc)
	gc.Close()
	// :25 not.
	if _, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, 25)); err == nil {
		t.Error("reached :25")
	}
	// UDP without a rule for it: refused.
	uc, err := gonet.DialUDP(s, nil, &tcpip.FullAddress{NIC: 1, Addr: addr(okIP), Port: 443}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	uc.Write([]byte("quic"))
	uc.Close()
	l.waitLog(t, "deny udp 93.184.0.7:443: no rule allows it")

	// 443 and 80: the name the first bytes carry.
	first := func(port uint16, b []byte) []byte {
		gc, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, port))
		if err != nil {
			t.Fatal(err)
		}
		defer gc.Close()
		gc.SetDeadline(time.Now().Add(5 * time.Second))
		gc.Write(b)
		got := make([]byte, len(b))
		n, _ := io.ReadFull(gc, got)
		return got[:n]
	}
	for _, c := range []struct {
		port uint16
		b    []byte
		ok   bool
	}{
		{443, helloFor(t, "ok.test"), true},
		{443, helloFor(t, "evil.test"), false},
		{443, helloFor(t, ""), false},
		{443, []byte("GET / HTTP/1.1\r\nHost: ok.test\r\n\r\n"), false},
		{80, []byte("GET / HTTP/1.1\r\nHost: OK.test:80\r\n\r\n"), true},
		{80, []byte("GET / HTTP/1.1\r\nHost: evil.test\r\n\r\n"), false},
		{80, []byte("SSH-2.0-OpenSSH_9.6\r\n\r\n"), false},
	} {
		got := first(c.port, c.b)
		if ok := bytes.Equal(got, c.b); ok != c.ok {
			t.Errorf("port %d %q: echoed %v, want %v", c.port, c.b[:min(len(c.b), 20)], ok, c.ok)
		}
	}
	l.waitLog(t, "deny tcp 93.184.0.7:443: TLS server name evil.test: no rule allows it")
	l.waitLog(t, "deny tcp 93.184.0.7:80: HTTP Host evil.test: no rule allows it")
	mu.Lock()
	defer mu.Unlock()
	if len(dialed) != 3 {
		t.Errorf("dialed %v, want 3", dialed)
	}
}

// A flow that ends before it shows a name (one that sends nothing waits
// up to peekWait) is refused without a dial.
func TestFilteredSilent(t *testing.T) {
	t.Parallel()
	dialed := 0
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		dialed++
		return nil, io.EOF
	}
	_, c, l := vm(t, Config{Policy: filter(t, "allow name/https ok.test:@https\n"), Dial: dial,
		upstream: filterResolver{net.DefaultResolver}})
	s := guest(t, c)
	ask(t, s, false, "ok.test.", dns.TypeA, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gc, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, 443))
	if err != nil {
		t.Fatal(err)
	}
	gc.CloseWrite()
	l.waitLog(t, "deny tcp 93.184.0.7:443")
	gc.Close()
	if dialed != 0 {
		t.Errorf("dialed %d", dialed)
	}
}

// name/ rules on other ports: a TLS server name or an HTTP Host is
// checked as on 443 and 80; other bytes (a TLS hello without a name
// too), or a server that speaks first while the client waits, go to the
// ip/ rules below.
func TestFilteredOtherPorts(t *testing.T) {
	t.Parallel()
	echo := echoTCP(t)
	banner, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { banner.Close() })
	go func() {
		for {
			c, err := banner.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.Write([]byte("220 hello\r\n"))
				io.Copy(c, c)
			}()
		}
	}()
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		if ap.Port() == 3306 {
			// Slow, as over the internet: the client's first bytes are
			// in before the server's.
			time.Sleep(50 * time.Millisecond)
			return dialNet(ctx, network, banner.Addr().(*net.TCPAddr).AddrPort())
		}
		return dialNet(ctx, network, echo.Addr().(*net.TCPAddr).AddrPort())
	}
	_, c, l := vm(t, Config{Policy: filter(t, `allow name/https ok.test:8443
deny name/https *:8443
allow name/http ok.test:8080
deny name/http *:8080
allow ip/tcp ok.test:8443
allow ip/tcp ok.test:8080
allow name/https ok.test:3306
deny name/https *:3306
allow ip/tcp ok.test:3306
`), Dial: dial,
		upstream: filterResolver{net.DefaultResolver}})
	s := guest(t, c)
	ask(t, s, false, "ok.test.", dns.TypeA, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first := func(port uint16, b []byte) []byte {
		gc, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, port))
		if err != nil {
			t.Fatal(err)
		}
		defer gc.Close()
		gc.SetDeadline(time.Now().Add(5 * time.Second))
		gc.Write(b)
		got := make([]byte, len(b))
		n, _ := io.ReadFull(gc, got)
		return got[:n]
	}
	for _, c := range []struct {
		port uint16
		b    []byte
		ok   bool
	}{
		{8443, helloFor(t, "ok.test"), true},
		{8443, helloFor(t, "evil.test"), false},
		{8443, helloFor(t, ""), true}, // no name: ip/tcp ok.test:8443
		{8080, []byte("GET / HTTP/1.1\r\nHost: ok.test:8080\r\n\r\n"), true},
		{8080, []byte("GET / HTTP/1.1\r\nHost: evil.test\r\n\r\n"), false},
		{8443, []byte("SSH-2.0-OpenSSH_9.6\r\n"), true},      // neither: by address
		{8080, []byte{0, 0, 0, 8, 4, 210, 22, 47}, true},     // a binary hello (postgres SSLRequest)
		{8443, []byte("GET-ish but not HTTP\r\n\r\n"), true}, // not a method and a space
	} {
		if ok := bytes.Equal(first(c.port, c.b), c.b); ok != c.ok {
			t.Errorf("port %d %q: echoed %v, want %v", c.port, c.b[:min(len(c.b), 20)], ok, c.ok)
		}
	}
	l.waitLog(t, "deny tcp 93.184.0.7:8443: TLS server name evil.test: rule 2: deny name/https *:8443")
	l.waitLog(t, "deny tcp 93.184.0.7:8080: HTTP Host evil.test: rule 4: deny name/http *:8080")

	// The server speaks first, the client waits: no wait for a peek.
	start := time.Now()
	gc, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, 3306))
	if err != nil {
		t.Fatal(err)
	}
	defer gc.Close()
	gc.SetDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, len("220 hello\r\n"))
	if _, err := io.ReadFull(gc, got); err != nil || string(got) != "220 hello\r\n" {
		t.Fatalf("banner %q: %v", got, err)
	}
	if d := time.Since(start); d > peekWait/2 {
		t.Errorf("banner after %v", d)
	}
	roundTrip(t, gc)

	// A server that speaks first does not let a client's forged name by.
	for range 5 {
		gc, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, 3306))
		if err != nil {
			t.Fatal(err)
		}
		gc.SetDeadline(time.Now().Add(5 * time.Second))
		gc.Write(helloFor(t, "evil.test"))
		if b, _ := io.ReadAll(gc); len(b) != 0 {
			t.Errorf("a forged name on a server-first port: got %q", b)
		}
		gc.Close()
	}
	l.waitLog(t, "deny tcp 93.184.0.7:3306: TLS server name evil.test: rule 8: deny name/https *:3306")
}

// The rules in order: a deny of a name above name/https * holds on the
// name a flow carries, also on an address handed out for another name
// (DNS goes by the allows: the name resolves); ip/tcp @internet lets
// hard addresses through.
func TestFilteredRules(t *testing.T) {
	t.Parallel()
	ln := echoTCP(t)
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		return dialNet(ctx, network, ln.Addr().(*net.TCPAddr).AddrPort())
	}
	_, c, l := vm(t, Config{Policy: filter(t, "deny name/https ads.test:@https # no ads\nallow name/https *:@https # names\nallow ip/tcp @internet:7000-7010\n"), Dial: dial,
		upstream: filterResolver{net.DefaultResolver}})
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if m := ask(t, s, false, "ok.test.", dns.TypeA, 0); len(m.Answer) != 1 {
		t.Errorf("ok.test: %v", m)
	}
	echoes := func(port uint16, b []byte) bool {
		gc, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, port))
		if err != nil {
			return false
		}
		defer gc.Close()
		gc.SetDeadline(time.Now().Add(5 * time.Second))
		gc.Write(b)
		got := make([]byte, len(b))
		n, _ := io.ReadFull(gc, got)
		return bytes.Equal(got[:n], b)
	}
	if !echoes(443, helloFor(t, "ok.test")) || !echoes(443, helloFor(t, "other.test")) {
		t.Error("allow * on an address handed out")
	}
	if echoes(443, helloFor(t, "ads.test")) {
		t.Error("ads.test on ok.test's address")
	}
	l.waitLog(t, "deny tcp 93.184.0.7:443: TLS server name ads.test: rule 1: deny name/https ads.test:@https")
	if echoes(22, []byte("x")) {
		t.Error("allow * reached port 22")
	}
	hard := netip.MustParseAddr("198.20.0.9")
	gc, err := dialGuest(ctx, s, netip.AddrPortFrom(hard, 7005))
	if err != nil {
		t.Fatalf("allow ip/tcp @internet:7000-7010: %v", err)
	}
	roundTrip(t, gc)
	gc.Close()
	if _, err := dialGuest(ctx, s, netip.AddrPortFrom(hard, 443)); err == nil {
		t.Error("a hard address on 443 under allow *")
	}
}

// A bad edit of the rules file (a typo in a deny) is not gone by: the
// last good rules stay live, the control command files says so; fixed,
// the file counts at once.
func TestFilteredBadEdit(t *testing.T) {
	t.Parallel()
	ln := echoTCP(t)
	dial := func(ctx context.Context, network string, ap netip.AddrPort) (net.Conn, error) {
		return dialNet(ctx, network, ln.Addr().(*net.TCPAddr).AddrPort())
	}
	path := filepath.Join(t.TempDir(), "rules")
	if err := os.WriteFile(path, []byte("deny name/https ads.test:@https\nallow name/https *:@https\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rf := egress.WatchRules(path, []egress.GroupSource{egress.Shipped(nil, "")}, nil)
	f := egress.NewFilter(rf.Rules, nil)
	files := func() []string { return []string{FileLine("rules", rf.State().Good)} }
	n, c, _ := vm(t, Config{Policy: f, Mode: "filtered", Files: files, Dial: dial, upstream: filterResolver{net.DefaultResolver}})
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ctl := filepath.Join(t.TempDir(), "ctl")
	if err := n.ServeControl(ctx, ctl); err != nil {
		t.Fatal(err)
	}
	ask(t, s, false, "ok.test.", dns.TypeA, 0)
	echoes := func(name string) bool {
		gc, err := dialGuest(ctx, s, netip.AddrPortFrom(okIP, 443))
		if err != nil {
			return false
		}
		defer gc.Close()
		gc.SetDeadline(time.Now().Add(5 * time.Second))
		b := helloFor(t, name)
		gc.Write(b)
		got := make([]byte, len(b))
		k, _ := io.ReadFull(gc, got)
		return bytes.Equal(got[:k], b)
	}
	if echoes("ads.test") || !echoes("other.test") {
		t.Fatal("the good rules")
	}
	good, err := QueryFiles(ctx, ctl)
	if err != nil || good["rules"].IsZero() {
		t.Fatalf("files: %v %v", good, err)
	}
	// The deny broken: alone it would be skipped, the allow below open it.
	os.WriteFile(path, []byte("deny name/https ads.test:@htps\nallow name/https *:@https\n"), 0o600)
	if echoes("ads.test") {
		t.Error("a broken deny opened ads.test")
	}
	if !echoes("other.test") {
		t.Error("the last good rules are not live")
	}
	if got, err := QueryFiles(ctx, ctl); err != nil || !got["rules"].Equal(good["rules"]) {
		t.Errorf("files after the bad edit: %v %v, want %v", got, err, good)
	}
	// Fixed: at once.
	os.WriteFile(path, []byte("allow name/https *:@https\n"), 0o600)
	if !echoes("ads.test") {
		t.Error("the fixed file does not count")
	}
}

// @host is the host's 127.0.0.1 at the host alias, for rules for @host
// only; the guest's own loopback never leaves it.
func TestFilteredHost(t *testing.T) {
	t.Parallel()
	ln := echoTCP(t)
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	_, c, l := vm(t, Config{Policy: filter(t, fmt.Sprintf("allow ip/tcp @host:%d\nallow ip/tcp @internet:@allports\n", port)), HostAlias: true})
	s := guest(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gc, err := dialGuest(ctx, s, netip.AddrPortFrom(Default.HostAlias(), port))
	if err != nil {
		t.Fatalf("allow ip/tcp @host:%d: %v", port, err)
	}
	roundTrip(t, gc)
	gc.Close()
	if _, err := dialGuest(ctx, s, netip.AddrPortFrom(Default.HostAlias(), port+1)); err == nil {
		t.Error("reached another port of the host")
	}
	l.waitLog(t, fmt.Sprintf("deny tcp %s:%d: no rule allows it (the host: allow ip/tcp @host:%d would)", Default.HostAlias(), port+1, port+1))
}

// TestFilteredDNSRate: past the burst, lookups get SERVFAIL (logged
// once); what is answered from the rules alone does not count.
func TestFilteredDNSRate(t *testing.T) {
	t.Parallel()
	_, c, l := vm(t, Config{Policy: filter(t, "allow name/https @t:@https\n",
		egress.Group{Name: "@t", Include: []string{"*.test"}, Exclude: []string{"evil.test"}, Origin: egress.OriginGlobal}),
		upstream: filterResolver{net.DefaultResolver}, lookupRate: 0.001, lookupBurst: 4})
	s := guest(t, c)

	// gone.test: the lookup and the check that it is there, 2 of 4.
	if m := ask(t, s, false, "gone.test.", dns.TypeA, 0); m.Rcode != dns.RcodeNameError {
		t.Fatalf("gone.test: %v", m)
	}
	for range 2 {
		if m := ask(t, s, false, "ok.test.", dns.TypeA, 0); m.Rcode != dns.RcodeSuccess || len(m.Answer) != 1 {
			t.Fatalf("ok.test: %v", m)
		}
	}
	for range 3 {
		if m := ask(t, s, true, "ok.test.", dns.TypeA, 0); m.Rcode != dns.RcodeServerFailure || len(m.Answer) != 0 {
			t.Errorf("over the limit: %v", m)
		}
	}
	// No lookup: still answered.
	if m := ask(t, s, false, "ok.test.", dns.TypeAAAA, 0); m.Rcode != dns.RcodeSuccess {
		t.Errorf("AAAA: %v", m)
	}
	if m := ask(t, s, false, "evil.test.", dns.TypeA, 0); m.Rcode != dns.RcodeNameError {
		t.Errorf("evil.test: %v", m)
	}
	l.waitLog(t, "deny dns ok.test: rate limited, more than 0.001 lookups a second (burst 4)")
	n := 0
	for _, line := range l.all() {
		if strings.Contains(line, "rate limited") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("rate limited logged %d times", n)
	}
}
