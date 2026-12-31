package egress

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"strings"
	"testing"
)

// hostIs makes as the host's addresses for Explain.
func hostIs(t *testing.T, as ...string) *internet {
	t.Helper()
	var addrs []netip.Addr
	for _, a := range as {
		addrs = append(addrs, netip.MustParseAddr(a))
	}
	old := explainHost
	t.Cleanup(func() { explainHost = old })
	explainHost = &internet{addrs: func() ([]netip.Addr, error) { return addrs, nil }}
	return explainHost
}

// outcomes is e in short: "allow 2", "deny 0", or several.
func outcomes(e Explanation) string {
	var ss []string
	for _, o := range e.Outcomes() {
		s := "deny"
		if o.Allowed {
			s = "allow"
		}
		ss = append(ss, fmt.Sprintf("%s %d", s, o.ref()))
	}
	return strings.Join(ss, ", ")
}

// A name without a name/ rule for it goes by the addresses it may resolve to:
// allowed or denied if that holds for all, else it depends.
func TestExplainNameByAddress(t *testing.T) {
	hostIs(t, "192.168.7.2", "198.51.7.1")
	lan := []netip.Prefix{netip.MustParsePrefix("198.51.7.0/24")} // in public space
	https := Query{Proto: "tcp", Name: "example.org", Port: 443, Carries: WhatTLS}
	const web = "allow name/http example.org:@http\n" // example.org resolves
	for _, c := range []struct {
		what, rules string
		q           Query
		want        string
	}{
		{"a wide rule", "allow ip/tcp @internet:@allports\n", https, "allow 1"},
		{"a wide rule, ssh", "allow ip/tcp @internet:@allports\n", Query{Proto: "tcp", Name: "example.org", Port: 22}, "allow 1"},
		{"a wide rule for another port", "allow ip/tcp @internet:@http\n", https, "deny 0"},
		{"a wide rule for udp", "allow ip/udp @internet:@allports\n", https, "deny 0"},
		{"a narrow rule: the name does not resolve", "allow ip/tcp 9.9.9.0/24:@https\n", https, "deny 0"},
		{"a narrow rule, the name resolves", web + "allow ip/tcp 9.9.9.0/24:@https\n", https, "allow 2, deny 0"},
		{"a narrow rule for a private network", web + "allow ip/tcp 10.0.0.0/8:@https\n", https, "allow 2, deny 0"},
		{"a wide rule and a private one", "allow ip/tcp @internet:@allports\nallow ip/tcp 10.0.0.0/8:@ssh\n", https, "allow 1"},
		{"two rules that take all", "allow ip/tcp 9.9.9.0/24:@https\nallow ip/tcp @internet:@https\n", https, "allow 2"},
		{"a deny above a wide rule", "deny ip/tcp 9.9.9.0/24:@https\nallow ip/tcp @internet:@https\n", https, "deny 1, allow 2"},
		{"a deny of a private network", "deny ip/tcp @private:@allports\nallow ip/tcp @internet:@https\n", https, "allow 2"},
		{"a deny of a LAN in public space", "deny ip/tcp @lan:@allports\nallow ip/tcp @internet:@https\n", https, "deny 1, allow 2"},
		{"a deny of everything", "deny ip/tcp 0.0.0.0/0:@allports\nallow name/https example.org:@https\n", https, "deny 1"},
		{"a name rule above", "allow name/https example.org:@https\ndeny ip/tcp 0.0.0.0/0:@allports\n", https, "allow 1"},
		{"only the host's address", web + "allow ip/tcp 198.51.7.1/32:@https\n", https, "deny 0"},
		{"udp", "allow ip/udp 9.9.9.0/24:@dns\n" + web, Query{Proto: "udp", Name: "example.org", Port: 53}, "allow 1, deny 0"},
	} {
		rs, errs := parseG([]byte(c.rules), testSrcs)
		if errs != nil {
			t.Fatalf("%s: %v", c.what, errs)
		}
		e := rs.Explain(c.q, lan)
		if got := outcomes(e); got != c.want {
			t.Errorf("%s: %s, want %s", c.what, got, c.want)
		}
		if e.Depends() && (e.Allowed || e.Rule != nil) {
			t.Errorf("%s: depends, but allowed %t by %v", c.what, e.Allowed, e.Rule)
		}
	}
}

// The host's own address is refused whatever the rules say, as netd does.
func TestExplainHostAddress(t *testing.T) {
	hostIs(t, "192.168.7.2")
	rs, _ := parseG([]byte("allow ip/tcp 0.0.0.0/0:@allports\n"), testSrcs)
	for a, allowed := range map[string]bool{"192.168.7.2": false, "192.168.7.3": true} {
		e := rs.Explain(Query{Proto: "tcp", Addr: mustAddr(a), Port: 22}, nil)
		if e.Allowed != allowed || (e.Refused == "") != allowed {
			t.Errorf("%s: %+v", a, e)
		}
	}
}

// Explain says what Filter, which netd asks, does: for random rules, a name
// is allowed only if it gets through at every address on the internet its
// answer may have, denied only if at none, and depends only if both are there.
func TestExplainIsFilter(t *testing.T) {
	host := hostIs(t, "192.168.7.2", "9.9.9.1")
	lan := []netip.Prefix{netip.MustParsePrefix("192.168.7.0/24")}
	r := rand.New(rand.NewPCG(6, 6))
	pick := func(ss ...string) string { return ss[r.IntN(len(ss))] }
	addrs := []string{"1.1.1.1", "9.9.9.1", "9.9.9.9", "9.9.9.200", "9.9.10.1", "10.1.2.3", "10.200.0.1", "192.168.7.2", "192.168.7.9", "192.168.9.9", "127.0.0.1", "169.254.169.254", "203.0.113.5", "100.64.1.1"}
	seen := map[string]int{}
	for range 4000 {
		var b strings.Builder
		for range 1 + r.IntN(5) {
			if r.IntN(3) == 0 {
				fmt.Fprintf(&b, "%s name/%s:%s\n", pick("allow", "allow", "deny"), pick("https example.org", "https *", "http example.org", "https *.org", "https other.net"), pick("443", "80", "22", "@allports"))
				continue
			}
			fmt.Fprintf(&b, "%s ip/%s %s:%s\n", pick("allow", "allow", "deny"), pick("tcp", "tcp", "tcp", "udp"),
				pick("@internet", "@lan", "@private", "0.0.0.0/0", "9.9.9.0/24", "9.9.9.128/25", "10.0.0.0/8", "10.1.0.0/16", "example.org", "@host", "@metadata"),
				pick("443", "22", "@allports", "80"))
		}
		rs, errs := parseG([]byte(b.String()), testSrcs)
		if errs != nil {
			t.Fatalf("%v:\n%s", errs, b.String())
		}
		q := Query{Proto: "tcp", Name: "example.org", Port: 443, Carries: WhatTLS}
		switch r.IntN(4) {
		case 0:
			q.Port, q.Carries = 22, ""
		case 1:
			q.Port, q.Carries = 80, WhatHTTP
		case 2:
			q.Proto, q.Carries = "udp", ""
		}
		e := rs.Explain(q, lan)
		var in, out []string // on the internet: let through, refused
		private := false     // elsewhere: let through
		for _, s := range addrs {
			f := NewFilter(func() *Rules { return rs }, func() []netip.Prefix { return lan })
			f.host = host
			a := mustAddr(s)
			ok := false
			if keep, _ := f.Answer(q.Name, []netip.Addr{a}); f.Name(q.Name).Allowed && len(keep) == 1 {
				ap := netip.AddrPortFrom(a, uint16(q.Port))
				need, err := f.Flow(ap, q.Proto)
				if err == nil && need != Pass {
					err = f.FlowName(ap, q.Carries, q.Name)
				}
				ok = err == nil
			}
			switch {
			case ok && Special(a) != "":
				private = true
			case ok:
				in = append(in, s)
			case Special(a) == "" && host.hostAddr(a) == "":
				out = append(out, s)
			}
		}
		want := "depends"
		switch {
		case len(out) == 0:
			want = "allowed"
		case len(in) == 0 && !private:
			want = "denied"
		}
		got := map[bool]string{true: "allowed", false: "denied"}[e.Allowed]
		if e.Depends() {
			got = "depends"
		}
		seen[got]++
		if got != want {
			t.Fatalf("%+v: %s (%s), but netd lets through %v (private %t) and refuses %v by\n%s", q, got, outcomes(e), in, private, out, b.String())
		}
	}
	if len(seen) != 3 {
		t.Errorf("only %v", seen)
	}
}

func BenchmarkExplainWide(b *testing.B) {
	rs, _ := parseG([]byte("deny ip/tcp @lan:@allports\nallow name/https @debian:@https\nallow ip/tcp @internet:@allports\n"), testSrcs)
	for b.Loop() {
		rs.Explain(Query{Proto: "tcp", Name: "example.org", Port: 443, Carries: WhatTLS}, nil)
	}
}
