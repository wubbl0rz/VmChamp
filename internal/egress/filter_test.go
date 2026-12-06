package egress

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// testLAN is the host's network in the tests; testHost its address.
var (
	testLAN  = netip.MustParsePrefix("192.168.7.0/24")
	testHost = mustAddr("192.168.7.2")
)

// testSrcs are vmchamp's groups with a distro, as netd has them.
var testSrcs = []GroupSource{Shipped(map[string][]string{"debian": {"deb.debian.org"}}, "debian")}

// parseG reads src, a rules file with group blocks among its lines, as
// a rules file and a global groups file: the blocks (and stray include
// and exclude lines) go to the groups file, the rest to the rules file,
// each line in its place (blank in the other), so the errors keep their
// lines. The groups are a level after srcs.
func parseG(b []byte, srcs []GroupSource) (*Rules, []error) {
	lines := strings.Split(string(b), "\n")
	rules, groups := make([]string, len(lines)), make([]string, len(lines))
	for i, l := range lines {
		body, _, _ := strings.Cut(l, "#")
		f := strings.Fields(strings.ToLower(body))
		switch {
		case len(f) == 0:
			rules[i], groups[i] = l, l
		case f[0] == "group" || f[0] == "include" || f[0] == "exclude":
			groups[i] = l
		default:
			rules[i] = l
		}
	}
	gs, gerrs := ParseGroups([]byte(strings.Join(groups, "\n")), OriginGlobal)
	rs, errs := Parse([]byte(strings.Join(rules, "\n")), append(slices.Clone(srcs), StaticSource(gs...)))
	all := append(gerrs, errs...)
	slices.SortStableFunc(all, func(a, b error) int { return lineOf(a) - lineOf(b) })
	if len(all) == 0 {
		return rs, nil
	}
	return rs, all
}

func testFilter(t *testing.T, src string) (*Filter, *time.Time) {
	t.Helper()
	rs, errs := parseG([]byte(src), testSrcs)
	if errs != nil {
		t.Fatal(errs)
	}
	f := NewFilter(func() *Rules { return rs }, func() []netip.Prefix { return []netip.Prefix{testLAN} })
	f.host = &internet{addrs: func() ([]netip.Addr, error) { return []netip.Addr{testHost, mustAddr("198.20.0.7")}, nil }}
	now := time.Unix(1e9, 0)
	f.now = func() time.Time { return now }
	return f, &now
}

func TestFilterName(t *testing.T) {
	f, _ := testFilter(t, `allow name/https github.com:@https
allow ip/tcp gitlab.com:@ssh
deny name/https ads.example.org:@https
allow name/https *.example.org:@https
allow ip/tcp 10.1.2.3/32:@allports
allow ip/icmp ping.example
allow name/http @distro:@http
group @cdn
  include *.cdn.test
  exclude bad.cdn.test
allow name/https @cdn:@https
`)
	for _, c := range []struct {
		in, n            string
		allowed, service bool
		why              string
	}{
		{"github.com.", "github.com", true, false, ""},
		{"GitHub.COM", "github.com", true, false, ""},
		{"gitlab.com", "gitlab.com", true, false, ""}, // ip/ with a name: its addresses
		{"a.example.org", "a.example.org", true, false, ""},
		{"ads.example.org", "ads.example.org", true, false, ""}, // a deny decides flows, not DNS
		{"ping.example", "ping.example", true, false, ""},
		{"deb.debian.org", "deb.debian.org", true, false, ""}, // through @distro
		{"x.cdn.test", "x.cdn.test", true, false, ""},
		{"bad.cdn.test", "bad.cdn.test", false, false, "no rule allows it"}, // excluded
		{"example.org", "example.org", false, false, "no rule allows it"},
		{"api.github.com", "api.github.com", false, false, "no rule allows it"},
		{"_http._tcp.github.com.", "_http._tcp.github.com", true, true, ""},
		{"_http._tcp.evil.test", "evil.test", false, false, "no rule allows it"},
		{"3.2.1.10.in-addr.arpa", "3.2.1.10.in-addr.arpa", false, false, "no rule allows it"},
		{"bad!name", "bad!name", false, false, "not a name"},
	} {
		a := f.Name(c.in)
		if a.Name != c.n || a.Allowed != c.allowed || a.Service != c.service || a.Why != c.why {
			t.Errorf("Name(%s) = %+v, want %s %v %v %q", c.in, a, c.n, c.allowed, c.service, c.why)
		}
	}
}

// A rule open to the whole internet answers every name; nothing else
// but rules that mention a name does.
func TestFilterNameWide(t *testing.T) {
	for _, c := range []struct {
		rules, name string
		allowed     bool
	}{
		{"allow ip/tcp @internet:@allports", "github.com", true},
		{"allow ip/udp 0.0.0.0/0:53", "github.com", true},
		{"allow ip/icmp 0.0.0.0/0", "github.com", true},
		{"deny ip/tcp @internet:@allports", "github.com", false},
		{"allow ip/tcp 0.0.0.0/1:@allports", "github.com", false}, // half the internet
		{"group @most\n include 0.0.0.0/0\n exclude 10.0.0.0/8\nallow ip/tcp @most:443", "github.com", true},
		{"group @less\n include 0.0.0.0/0\n exclude 8.0.0.0/8\nallow ip/tcp @less:443", "github.com", false},
		{"allow ip/tcp @lan:@allports", "nas.example", false},
		{"allow ip/tcp 1.2.3.4/32:@allports", "github.com", false},
		{"allow ip/tcp @host:5432", "github.com", false},
		{"allow name/https *:@https", "github.com", true},
		{"", "github.com", false},
	} {
		f, _ := testFilter(t, c.rules)
		if a := f.Name(c.name); a.Allowed != c.allowed {
			t.Errorf("%q: Name(%s) = %+v", c.rules, c.name, a)
		}
	}
}

func TestFilterAnswer(t *testing.T) {
	f, _ := testFilter(t, "allow name/https *.example:@https\nallow ip/tcp 10.1.0.0/16:@allports\nallow ip/udp @lan:53\ndeny ip/tcp 10.2.0.0/16:@allports\nallow ip/tcp @host:@allports\n")
	pub, priv, lan, other, host, other2 := mustAddr("93.184.0.9"), mustAddr("10.1.2.3"), mustAddr("192.168.7.40"), mustAddr("10.2.0.1"), testHost, mustAddr("172.16.0.1")
	got, why := f.Answer("a.example", []netip.Addr{pub, priv, lan, other, host, mustAddr("127.0.0.1"), other2, pub, mustAddr("2001:4860::1")})
	if want := []netip.Addr{pub, priv, lan}; !equalAddrs(got, want) {
		t.Errorf("kept %v, want %v", got, want)
	}
	if why != "10.2.0.1, a private address" {
		t.Errorf("dropped %q", why)
	}
	if _, why := f.Answer("b.example", []netip.Addr{host}); why != "192.168.7.2, an address of this host" {
		t.Errorf("host dropped %q", why)
	}
	// @internet opens no private address in an answer.
	f, _ = testFilter(t, "allow ip/tcp @internet:@allports\n")
	if got, _ := f.Answer("x.test", []netip.Addr{pub, priv}); !equalAddrs(got, []netip.Addr{pub}) {
		t.Errorf("@internet kept %v", got)
	}
}

func TestFilterHeld(t *testing.T) {
	f, now := testFilter(t, "allow name/https *.example:@https\n")
	a1, a2, a3 := mustAddr("93.184.0.1"), mustAddr("93.184.0.2"), mustAddr("93.184.0.3")
	t0 := *now
	f.Answer("b.example", []netip.Addr{a2, a1})
	*now = t0.Add(time.Minute)
	f.Answer("a.example", []netip.Addr{a3})
	f.Answer("b.example", []netip.Addr{a1})
	got := f.Held()
	want := []HeldAddr{
		{Name: "a.example", Addr: a3, Answered: t0.Add(time.Minute), Until: t0.Add(time.Minute + HoldFor)},
		{Name: "b.example", Addr: a1, Answered: t0.Add(time.Minute), Until: t0.Add(time.Minute + HoldFor)},
		{Name: "b.example", Addr: a2, Answered: t0, Until: t0.Add(HoldFor)},
	}
	if len(got) != len(want) {
		t.Fatalf("Held = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Held[%d] = %v, want %v", i, got[i], want[i])
		}
	}
	// Expired: gone, even before a prune.
	*now = t0.Add(HoldFor + time.Second)
	if got := f.Held(); len(got) != 2 || got[1].Addr != a1 {
		t.Errorf("after the hold of a2: %v", got)
	}
}

func TestGroupMatch(t *testing.T) {
	rs, errs := parseG([]byte("group @x\n  include a.example\n  include *.b.example\n  exclude no.b.example\n\nallow name/https @x:@https\n"), testSrcs)
	if errs != nil {
		t.Fatal(errs)
	}
	for _, c := range []struct {
		n, entry, excl string
		ok             bool
	}{
		{"a.example", "a.example", "", true},
		{"deep.c.b.example", "*.b.example", "", true},
		{"no.b.example", "*.b.example", "no.b.example", false},
		{"b.example", "", "", false},
	} {
		ok, entry, excl := rs.GroupMatch("@x", c.n)
		if ok != c.ok || entry != c.entry || excl != c.excl {
			t.Errorf("GroupMatch(%s) = %v %q %q", c.n, ok, entry, excl)
		}
	}
	if ok, _, _ := rs.GroupMatch("@https", "a.example"); ok {
		t.Error("a port group matched a name")
	}
}

func equalAddrs(a, b []netip.Addr) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// flowCase is a flow and what Flow says of it.
type flowCase struct {
	ap    netip.AddrPort
	proto string
	need  Need
	deny  string // in the Denied; "" allowed
}

func checkFlows(t *testing.T, f *Filter, cases []flowCase) {
	t.Helper()
	for _, c := range cases {
		need, err := f.Flow(c.ap, c.proto)
		switch {
		case c.deny == "" && (err != nil || need != c.need):
			t.Errorf("Flow(%s %s) = %v, %v; want %v", c.proto, c.ap, need, err, c.need)
		case c.deny != "" && (!isDenied(err) || !strings.Contains(err.Error(), c.deny)):
			t.Errorf("Flow(%s %s) = %v, want denied %q", c.proto, c.ap, err, c.deny)
		case err != nil && !strings.Contains(err.Error(), "rule ") && !strings.Contains(err.Error(), "/32") && strings.Contains(err.Error(), c.ap.Addr().String()):
			t.Errorf("Flow(%s %s): %q repeats the address", c.proto, c.ap, err)
		}
		if (f.VetAddr(c.ap, c.proto) == nil) != (c.deny == "") {
			t.Errorf("VetAddr(%s %s) differs from Flow", c.proto, c.ap)
		}
	}
}

func ap(a netip.Addr, p uint16) netip.AddrPort { return netip.AddrPortFrom(a, p) }

func TestFilterFlow(t *testing.T) {
	f, now := testFilter(t, `allow name/https github.com:@https
allow name/http github.com:@http
allow ip/tcp github.com:@ssh
allow name/https pypi.org:@https
allow name/https *.example.org:@https
allow ip/tcp 203.0.113.9/32:5000
allow ip/udp 203.0.113.9/32:5000
allow name/https secure.example:8443
allow ip/icmp github.com
`)
	gh, shared, priv := mustAddr("140.82.121.4"), mustAddr("151.101.0.223"), mustAddr("10.1.2.3")
	if got, why := f.Answer("github.com", []netip.Addr{gh, priv, testHost, gh}); len(got) != 1 || got[0] != gh || why != "10.1.2.3, a private address" {
		t.Errorf("Answer kept %v (%s)", got, why)
	}
	f.Answer("pypi.org", []netip.Addr{shared})
	sec := mustAddr("93.184.0.9")
	f.Answer("secure.example", []netip.Addr{sec})

	checkFlows(t, f, []flowCase{
		{ap(gh, 443), "tcp", PeekTLS, ""},
		{ap(gh, 80), "tcp", PeekHTTP, ""},
		{ap(gh, 22), "tcp", Pass, ""}, // ip/tcp github.com:@ssh: by its addresses
		{ap(gh, 25), "tcp", 0, "no rule allows it (github.com: allow ip/tcp github.com:25 would)"},
		{ap(shared, 22), "tcp", 0, "pypi.org: allow ip/tcp pypi.org:@ssh would"},
		{ap(shared, 443), "tcp", PeekTLS, ""},
		{ap(sec, 8443), "tcp", PeekAny, ""},                                                      // name/https off 443: TLS or not, peeked
		{ap(sec, 443), "tcp", 0, "secure.example: allow name/https secure.example:@https would"}, // other names' rules do not take its address
		{ap(gh, 53), "udp", 0, "no rule allows it"},
		{ap(gh, 0), "icmp", Pass, ""},
		{ap(shared, 0), "icmp", 0, "allow ip/icmp pypi.org would"},
		{ap(mustAddr("1.1.1.1"), 443), "tcp", 0, "nor did netd's DNS give the address out"},
		{ap(mustAddr("1.1.1.1"), 0), "icmp", 0, "nor did netd's DNS give the address out"},
		{ap(mustAddr("203.0.113.9"), 5000), "tcp", Pass, ""},
		{ap(mustAddr("203.0.113.9"), 5000), "udp", Pass, ""},
		{ap(mustAddr("203.0.113.9"), 0), "icmp", 0, "no rule allows it"},
		{ap(priv, 443), "tcp", 0, "a private address"},
		{ap(testHost, 443), "tcp", 0, "an address of this host"},
		{ap(mustAddr("127.0.0.1"), 443), "tcp", 0, "the host: allow ip/tcp @host:@https would"},
	})
	name := func(a netip.Addr, port uint16, n string) error { return f.FlowName(ap(a, port), WhatTLS, n) }
	// An address handed out only for pypi.org is not github.com's, even
	// with github.com's server name (NETD-2).
	if err := name(shared, 443, "github.com"); !isDenied(err) {
		t.Errorf("another allowed name's address: %v", err)
	}
	// Handed out for both (a CDN's address): either name goes.
	f.Answer("github.com", []netip.Addr{gh, shared})
	if err := name(shared, 443, "github.com"); err != nil {
		t.Errorf("an allowed name on a shared address: %v", err)
	}
	if err := name(gh, 443, "example.com"); !isDenied(err) || err.Error() != "TLS server name example.com: no rule allows it (allow name/https example.com:@https would)" {
		t.Errorf("a forged name: %v", err)
	}
	if err := name(gh, 443, ""); !isDenied(err) || err.Error() != "no rule allows it, and it carries no TLS server name (allow ip/tcp github.com:@https would)" {
		t.Errorf("no name: %v", err)
	}
	// name/http needs an HTTP Host, a TLS name does not do.
	if err := name(gh, 80, "github.com"); !isDenied(err) {
		t.Errorf("TLS on :80 for name/http: %v", err)
	}
	if err := f.FlowName(ap(gh, 80), WhatHTTP, "github.com"); err != nil {
		t.Errorf("HTTP Host on :80: %v", err)
	}
	// name/https on its own port.
	if err := name(sec, 8443, "secure.example"); err != nil {
		t.Errorf("secure.example:8443 with its TLS name: %v", err)
	}
	if err := f.FlowName(ap(sec, 8443), WhatHTTP, "secure.example"); !isDenied(err) {
		t.Errorf("secure.example:8443 with an HTTP Host: %v", err)
	}
	if err := f.FlowName(ap(sec, 8443), "", ""); !isDenied(err) || !strings.Contains(err.Error(), "no rule allows it") {
		t.Errorf("secure.example:8443, not TLS: %v", err)
	}
	if err := name(sec, 9443, "pypi.org"); !isDenied(err) {
		t.Errorf("a name at a port of no rule: %v", err)
	}

	// Each answer keeps the address open for holdFor from then.
	*now = now.Add(holdFor - time.Minute)
	f.Answer("github.com", []netip.Addr{gh})
	*now = now.Add(2 * time.Minute)
	if _, err := f.Flow(ap(gh, 443), "tcp"); err != nil {
		t.Errorf("answered again: %v", err)
	}
	if _, err := f.Flow(ap(shared, 443), "tcp"); !isDenied(err) {
		t.Errorf("after holdFor: %v", err)
	}
}

// First match wins: a deny of a name above a wider allow holds on the
// name the flow carries, also on a shared address.
func TestFilterOrder(t *testing.T) {
	f, _ := testFilter(t, "deny name/https ads.example.com:@https\nallow name/https *.example.com:@https\nallow name/https *:@https\n")
	cdn := mustAddr("151.101.0.1")
	f.Answer("www.example.com", []netip.Addr{cdn})
	if need, err := f.Flow(ap(cdn, 443), "tcp"); err != nil || need != PeekTLS {
		t.Fatalf("Flow %v %v", need, err)
	}
	for _, c := range []struct {
		name, deny string
	}{
		{"www.example.com", ""},
		{"ads.example.com", "TLS server name ads.example.com: rule 1: deny name/https ads.example.com:@https"},
		{"ADS.example.com.", "rule 1"},
		{"github.com", ""}, // *
	} {
		err := f.FlowName(ap(cdn, 443), WhatTLS, c.name)
		if c.deny == "" && err != nil || c.deny != "" && (!isDenied(err) || !strings.Contains(err.Error(), c.deny)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.deny)
		}
	}
	// * is names only: an address not handed out stays shut.
	checkFlows(t, f, []flowCase{
		{ap(mustAddr("8.8.8.8"), 443), "tcp", 0, "no rule allows it"}, // no allow could take it: no peek
		{ap(mustAddr("8.8.8.8"), 22), "tcp", 0, "no rule allows it"},
	})
	if err := f.FlowName(ap(mustAddr("8.8.8.8"), 443), WhatTLS, "www.example.com"); !isDenied(err) {
		t.Errorf("a name on an address not handed out: %v", err)
	}
}

// The internet with exceptions: denies on top, @internet at the bottom.
func TestFilterInternet(t *testing.T) {
	f, _ := testFilter(t, "deny name/https ads.example.com:@https\ndeny ip/tcp @internet:25\nallow ip/tcp @internet:@allports\nallow ip/udp @internet:@allports\nallow ip/icmp @internet\n")
	hard := mustAddr("1.2.3.4")
	checkFlows(t, f, []flowCase{
		{ap(hard, 22), "tcp", Pass, ""},
		{ap(hard, 443), "tcp", PeekTLS, ""}, // the deny of ads.example.com looks at the name
		{ap(hard, 25), "tcp", 0, "rule 2: deny ip/tcp @internet:25"},
		{ap(hard, 25), "udp", Pass, ""},
		{ap(hard, 53), "udp", Pass, ""},
		{ap(hard, 0), "icmp", Pass, ""},
		{ap(mustAddr("10.1.2.3"), 22), "tcp", 0, "a private address"}, // not the LAN
		{ap(mustAddr("192.168.7.40"), 22), "tcp", 0, "a private address"},
		{ap(testHost, 22), "tcp", 0, "an address of this host"},
		{ap(mustAddr("127.0.0.1"), 22), "tcp", 0, "the host"},
		{ap(mustAddr("100.64.0.1"), 22), "tcp", 0, "a reserved address"},
	})
	if err := f.FlowName(ap(hard, 443), WhatTLS, "ads.example.com"); !isDenied(err) {
		t.Errorf("a denied name on a hard address: %v", err)
	}
	if err := f.FlowName(ap(hard, 443), WhatTLS, "www.example.com"); err != nil {
		t.Errorf("another name: %v", err)
	}
	if err := f.FlowName(ap(hard, 443), WhatTLS, ""); err != nil {
		t.Errorf("no name: @internet takes it: %v", err)
	}
}

func TestFilterHostAndLAN(t *testing.T) {
	f, _ := testFilter(t, "allow ip/tcp @host:5432\ndeny ip/tcp 192.168.7.99/32:@allports\nallow ip/tcp @lan:@allports\nallow ip/icmp @lan\nallow ip/tcp @internet:@allports\n")
	lo := mustAddr("127.0.0.1")
	checkFlows(t, f, []flowCase{
		{ap(lo, 5432), "tcp", Pass, ""},
		{ap(lo, 5433), "tcp", 0, "the host: allow ip/tcp @host:5433 would"},
		{ap(lo, 5432), "udp", 0, "no rule allows it"},
		{ap(lo, 0), "icmp", 0, "no rule allows it"},
		{ap(mustAddr("192.168.7.40"), 22), "tcp", Pass, ""},
		{ap(mustAddr("192.168.7.40"), 0), "icmp", Pass, ""},
		{ap(mustAddr("192.168.7.99"), 22), "tcp", 0, "rule 2"},
		{ap(testHost, 22), "tcp", 0, "an address of this host"}, // @lan is not the host
		{ap(mustAddr("10.9.9.9"), 22), "tcp", 0, "a private address"},
	})
	// No rule for @lan: blocked, whatever else is allowed.
	f, _ = testFilter(t, "allow ip/tcp @internet:@allports\nallow name/https *:@https\n")
	checkFlows(t, f, []flowCase{
		{ap(mustAddr("192.168.7.40"), 22), "tcp", 0, "a private address"},
		{ap(mustAddr("192.168.7.40"), 443), "tcp", 0, "a private address"},
		{ap(lo, 22), "tcp", 0, "the host"},
	})
	// An address rule never reaches the host's own addresses.
	f, _ = testFilter(t, "allow ip/tcp 192.168.7.0/24:@allports\nallow ip/tcp 127.0.0.0/8:@allports\nallow ip/tcp 0.0.0.0/0:@allports\n")
	checkFlows(t, f, []flowCase{
		{ap(testHost, 22), "tcp", 0, "an address of this host"},
		{ap(lo, 22), "tcp", 0, "the host"},
		{ap(mustAddr("192.168.7.40"), 22), "tcp", Pass, ""},
		{ap(mustAddr("10.0.0.1"), 22), "tcp", Pass, ""},
	})
}

// A deny with ports takes only those; port groups and ranges.
func TestFilterPorts(t *testing.T) {
	f, _ := testFilter(t, `deny ip/tcp github.com:@ssh
allow ip/tcp github.com:1-1000
allow ip/udp 8.8.8.8/32:@dns
allow ip/tcp 9.9.9.9/32:8000-8100
allow ip/tcp 9.9.9.9/32:9000
group @hi
  include 10000-10100
  exclude 10050
allow ip/tcp 9.9.9.9/32:@hi
`)
	gh := mustAddr("140.82.121.4")
	f.Answer("github.com", []netip.Addr{gh})
	checkFlows(t, f, []flowCase{
		{ap(gh, 22), "tcp", 0, "rule 1"},
		{ap(gh, 443), "tcp", Pass, ""},
		{ap(gh, 999), "tcp", Pass, ""},
		{ap(gh, 1001), "tcp", 0, "no rule"},
		{ap(mustAddr("8.8.8.8"), 53), "udp", Pass, ""},
		{ap(mustAddr("8.8.8.8"), 53), "tcp", 0, "no rule"},
		{ap(mustAddr("9.9.9.9"), 8050), "tcp", Pass, ""},
		{ap(mustAddr("9.9.9.9"), 9000), "tcp", Pass, ""},
		{ap(mustAddr("9.9.9.9"), 8101), "tcp", 0, "no rule"},
		{ap(mustAddr("9.9.9.9"), 10049), "tcp", Pass, ""},
		{ap(mustAddr("9.9.9.9"), 10050), "tcp", 0, "no rule"},
	})
	if a := f.Name("github.com"); !a.Allowed {
		t.Errorf("a deny of port 22 hides the name: %+v", a)
	}
}

// A name group with an exclude: the excluded name is neither answered
// nor allowed by its TLS name; in a deny the same.
func TestFilterGroups(t *testing.T) {
	f, _ := testFilter(t, `group @ex
  include *.example.com
  include example.com
  exclude ads.example.com
allow name/https @ex:@https
group @nets
  include 93.184.0.0/16
  exclude 93.184.5.0/24
allow ip/tcp @nets:@ssh
`)
	cdn := mustAddr("151.101.0.1")
	f.Answer("www.example.com", []netip.Addr{cdn})
	for _, c := range []struct {
		name string
		ok   bool
	}{{"www.example.com", true}, {"example.com", true}, {"ads.example.com", false}, {"x.ads.example.com", true}} {
		if err := f.FlowName(ap(cdn, 443), WhatTLS, c.name); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	checkFlows(t, f, []flowCase{
		{ap(mustAddr("93.184.1.1"), 22), "tcp", Pass, ""},
		{ap(mustAddr("93.184.5.1"), 22), "tcp", 0, "no rule"},
	})
}

// A broken group never opens: an allow with it matches nothing, a deny
// everything of its protocol and ports.
func TestFilterBroken(t *testing.T) {
	failing := fakeSource{err: errTest}
	rs, errs := parseG([]byte("deny ip/tcp @office:@ssh\nallow ip/tcp @internet:@allports\nallow ip/tcp @office:@https\n"), []GroupSource{Shipped(nil, ""), failing})
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "test failure") {
		t.Fatalf("errs %v", errs)
	}
	f := NewFilter(func() *Rules { return rs }, nil)
	f.host = &internet{addrs: func() ([]netip.Addr, error) { return nil, nil }}
	checkFlows(t, f, []flowCase{
		{ap(mustAddr("1.2.3.4"), 22), "tcp", 0, "rule 1"},
		{ap(mustAddr("1.2.3.4"), 443), "tcp", Pass, ""},
	})
}

// The addresses remembered stay at maxHeld; those that expire first go.
func TestFilterHeldCap(t *testing.T) {
	old := maxHeld
	maxHeld = 3
	defer func() { maxHeld = old }()
	f, now := testFilter(t, "allow ip/icmp *.example.org\n")
	a := func(i byte) netip.Addr { return netip.AddrFrom4([4]byte{93, 184, 0, i}) }
	for i := byte(1); i <= 5; i++ {
		f.Answer("x.example.org", []netip.Addr{a(i)})
		*now = now.Add(time.Second)
	}
	if len(f.held) != 3 {
		t.Errorf("%d held", len(f.held))
	}
	for i := byte(1); i <= 5; i++ {
		_, err := f.Flow(netip.AddrPortFrom(a(i), 0), "icmp")
		if (err == nil) != (i >= 3) {
			t.Errorf("address %d: %v", i, err)
		}
	}
}

// One name answers with at most maxPerName addresses and keeps at most
// that many held: a name rotating new addresses on every lookup pushes
// out its own oldest, never another name's.
func TestFilterPerNameCap(t *testing.T) {
	old := maxPerName
	maxPerName = 2
	defer func() { maxPerName = old }()
	f, now := testFilter(t, "allow ip/icmp *.example.org\n")
	a := func(i byte) netip.Addr { return netip.AddrFrom4([4]byte{93, 184, 0, i}) }
	other := netip.AddrFrom4([4]byte{93, 184, 1, 1})
	f.Answer("y.example.org", []netip.Addr{other})
	keep, _ := f.Answer("x.example.org", []netip.Addr{a(1), a(2), a(3)})
	if len(keep) != 2 || keep[0] != a(1) || keep[1] != a(2) {
		t.Errorf("answer kept %v, want the first 2", keep)
	}
	for i := byte(4); i <= 6; i++ {
		*now = now.Add(time.Second)
		f.Answer("x.example.org", []netip.Addr{a(i)})
	}
	for i := byte(1); i <= 6; i++ {
		_, err := f.Flow(netip.AddrPortFrom(a(i), 0), "icmp")
		if (err == nil) != (i >= 5) {
			t.Errorf("address %d: %v", i, err)
		}
	}
	if _, err := f.Flow(netip.AddrPortFrom(other, 0), "icmp"); err != nil {
		t.Errorf("another name's address pushed out: %v", err)
	}
}

// An edit of the rules file counts at the next question and flow, no
// reload: as vmchamp filter applies it.
func TestFilterLive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules")
	os.WriteFile(path, []byte("allow name/https github.com:@https\n"), 0o600)
	f := NewFilter(File(path, testSrcs, nil), nil)
	if f.Name("gitlab.com").Allowed {
		t.Fatal("gitlab.com allowed")
	}
	os.WriteFile(path, []byte("allow name/https github.com:@https\nallow ip/tcp gitlab.com:@ssh\n"), 0o600)
	if !f.Name("gitlab.com").Allowed {
		t.Error("the edit was not seen")
	}
	gl := mustAddr("172.65.251.78")
	f.Answer("gitlab.com", []netip.Addr{gl})
	if need, err := f.Flow(netip.AddrPortFrom(gl, 22), "tcp"); err != nil || need != Pass {
		t.Errorf("gitlab.com:22: %v %v", need, err)
	}
	os.WriteFile(path, []byte("deny ip/tcp gitlab.com:22\nallow name/https github.com:@https\nallow ip/tcp gitlab.com:@ssh\n"), 0o600)
	if _, err := f.Flow(netip.AddrPortFrom(gl, 22), "tcp"); !isDenied(err) {
		t.Errorf("gitlab.com:22 denied above: %v", err)
	}
}

// The host's networks are read at most once per lanEvery.
func TestFilterLANCached(t *testing.T) {
	calls := 0
	rs, _ := parseG([]byte("allow ip/tcp @lan:@allports"), testSrcs)
	f := NewFilter(func() *Rules { return rs }, func() []netip.Prefix { calls++; return []netip.Prefix{testLAN} })
	f.host = &internet{addrs: func() ([]netip.Addr, error) { return nil, nil }}
	for range 10 {
		if err := f.VetAddr(ap(mustAddr("192.168.7.40"), 22), "tcp"); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Errorf("read %d times", calls)
	}
}

// TestNameAllowOnlyItsOwnAddresses: a name/ allow takes a flow only to
// an address handed out for a name it takes (NETD-1). An ip/ allow open
// to the whole internet on another protocol makes netd's DNS answer
// every name, but that does not make a name/https rule take the
// attacker's address with the allowed server name.
func TestNameAllowOnlyItsOwnAddresses(t *testing.T) {
	for _, rules := range []string{
		"allow name/https github.com:@https\nallow ip/icmp @internet\n",
		"allow name/https github.com:@https\nallow ip/udp 0.0.0.0/0:123\n",
	} {
		f, _ := testFilter(t, rules)
		evil := mustAddr("203.0.114.66")
		na := f.Name("exfil.attacker.example.")
		if !na.Allowed {
			t.Fatalf("%q: the wide rule no longer answers every name", rules)
		}
		if keep, _ := f.Answer(na.Name, []netip.Addr{evil}); len(keep) != 1 {
			t.Fatalf("%q: kept %v", rules, keep)
		}
		if _, err := f.Flow(ap(evil, 443), "tcp"); !isDenied(err) {
			t.Errorf("%q: Flow to the attacker's address on 443: %v", rules, err)
		}
		if err := f.FlowName(ap(evil, 443), WhatTLS, "github.com"); !isDenied(err) {
			t.Errorf("%q: tcp to the attacker's address allowed with server name github.com", rules)
		}
		// github.com's own addresses still go.
		gh := mustAddr("140.82.121.4")
		f.Answer("github.com", []netip.Addr{gh})
		if err := f.FlowName(ap(gh, 443), WhatTLS, "github.com"); err != nil {
			t.Errorf("%q: github.com: %v", rules, err)
		}
		// The wide rule's own protocol still reaches the attacker's address.
		if strings.Contains(rules, "icmp") {
			if _, err := f.Flow(ap(evil, 0), "icmp"); err != nil {
				t.Errorf("%q: icmp: %v", rules, err)
			}
		}
	}
}

// TestNameAllowNotAnotherNamesAddress: an address handed out for a name
// that only an ip/ rule on one port takes is not reachable by a name/
// allow of another name with that name's server name (NETD-2).
func TestNameAllowNotAnotherNamesAddress(t *testing.T) {
	f, _ := testFilter(t, "allow ip/tcp db.example.com:5432\nallow name/https pypi.org:@https\nallow name/https *.cdn.example:@https\n")
	a := mustAddr("93.184.9.9")
	f.Answer("db.example.com", []netip.Addr{a})
	if _, err := f.Flow(ap(a, 5432), "tcp"); err != nil {
		t.Errorf("db.example.com:5432: %v", err)
	}
	if _, err := f.Flow(ap(a, 443), "tcp"); !isDenied(err) {
		t.Errorf("Flow to db.example.com's address on 443: %v", err)
	}
	if err := f.FlowName(ap(a, 443), WhatTLS, "pypi.org"); !isDenied(err) {
		t.Errorf("db.example.com's address reached on 443 with server name pypi.org")
	}
	// A CDN: one wildcard rule, the address handed out for one of its
	// names, the flow carries another of them.
	c := mustAddr("93.184.7.7")
	f.Answer("a.cdn.example", []netip.Addr{c})
	if err := f.FlowName(ap(c, 443), WhatTLS, "b.cdn.example"); err != nil {
		t.Errorf("another name of the same rule on a CDN address: %v", err)
	}
}
