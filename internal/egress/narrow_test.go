package egress

import "testing"

// Every way a machine could ask for more than a few names on one port is
// refused (askrule): a deny, an ip/ rule, *, a public-suffix wildcard, a
// wildcard-DNS service, a network, an address or port group, a range or
// a group of ports, a wide group of vmchamp's by name, a name group
// holding any of these.
func TestRuleWide(t *testing.T) {
	srcs := []GroupSource{
		Shipped(nil, ""),
		StaticSource(
			Group{Name: "@mine", Kind: GroupName, Include: []string{"pypi.org", "*.pythonhosted.org"}, Origin: OriginGlobal},
			Group{Name: "@star", Kind: GroupName, Include: []string{"example.com", "*"}, Origin: OriginGlobal},
			Group{Name: "@tld", Kind: GroupName, Include: []string{"*.dev"}, Origin: OriginGlobal},
			Group{Name: "@psl", Kind: GroupName, Include: []string{"pypi.org", "*.github.io"}, Origin: OriginGlobal},
			Group{Name: "@nip", Kind: GroupName, Include: []string{"pypi.org", "1-2-3-4.nip.io"}, Origin: OriginGlobal},
			Group{Name: "@aws", Kind: GroupName, Include: []string{"pypi.org", "*.amazonaws.com"}, Origin: OriginGlobal},
			Group{Name: "@office", Kind: GroupAddr, Include: []string{"10.1.0.0/16"}, Origin: OriginGlobal},
			Group{Name: "@two", Kind: GroupPort, Include: []string{"443", "8443"}, Origin: OriginGlobal},
		),
	}
	for _, c := range []struct {
		rule string
		ok   bool
	}{
		{"allow name/https pypi.org:443", true},
		{"allow name/https pypi.org:@https", true},
		{"allow name/http pypi.org:@http", true},
		{"allow name/http pypi.org:80", true},
		{"allow name/https pypi.org:8443", true},
		{"allow name/https pypi.org:443-443", true},
		{"allow name/https *.pythonhosted.org:@https", true},
		{"allow name/https foo.github.io:@https", true},
		{"allow name/https bucket.s3.amazonaws.com:@https", true},
		{"allow name/https @mine:@https", true},
		{"allow name/https @pypi:@https", true},
		{"allow name/https @github:@https", true},
		{"deny name/https pypi.org:443", false},
		{"allow name/https *:@https", false},
		{"allow name/https *.com:@https", false},
		{"allow ip/tcp github.com:22", false},
		{"allow ip/tcp 10.0.0.0/8:443", false},
		{"allow ip/tcp 1.2.3.4/32:443", false},
		{"allow ip/tcp @internet:@allports", false},
		{"allow ip/tcp @private:443", false},
		{"allow ip/tcp @lan:443", false},
		{"allow ip/tcp @host:8080", false},
		{"allow ip/tcp @metadata:80", false},
		{"allow ip/tcp @cgnat:443", false},
		{"allow ip/tcp @office:443", false},
		{"allow name/https @star:@https", false},
		{"allow name/https @tld:@https", false},
		// ASK-1: kind, protocol and ports count too
		{"allow ip/tcp *.nip.io:1-65535", false},
		{"allow ip/udp *.sslip.io:@allports", false},
		{"allow ip/icmp *.nip.io", false},
		{"allow ip/udp evil.example.com:53", false},
		{"allow ip/tcp @github:@allports", false},
		{"allow name/https pypi.org:@allports", false},
		{"allow name/https pypi.org:1-65535", false},
		{"allow name/https pypi.org:443-444", false},
		{"allow name/https pypi.org:@web", false},
		{"allow name/https pypi.org:@two", false},
		// ASK-1: wildcard-DNS services, also as one name
		{"allow name/https *.nip.io:@allports", false},
		{"allow name/https *.nip.io:@https", false},
		{"allow name/https 1.2.3.4.nip.io:443", false},
		{"allow name/https nip.io:443", false},
		{"allow name/https x.sslip.io:443", false},
		{"allow name/https *.xip.io:443", false},
		{"allow name/https a.traefik.me:443", false},
		{"allow name/https localtest.me:443", false},
		{"allow name/https *.lvh.me:443", false},
		// ASK-1: public suffixes and shared parents
		{"allow name/http *.co.uk:1-65535", false},
		{"allow name/https *.co.uk:@https", false},
		{"allow name/https *.github.io:@https", false},
		{"allow name/https *.workers.dev:@https", false},
		{"allow name/https *.amazonaws.com:@https", false},
		{"allow name/https *.s3.amazonaws.com:@https", false},
		{"allow name/https *.com.:443", false},
		// ASK-1: every name of a group
		{"allow name/https @psl:@https", false},
		{"allow name/https @nip:@https", false},
		{"allow name/https @aws:@https", false},
	} {
		r, err := ParseRule(c.rule, srcs)
		if err != nil {
			t.Fatalf("%s: %v", c.rule, err)
		}
		if w := r.Wide(); (w == "") != c.ok {
			t.Errorf("%s: Wide %q, want narrow %v", c.rule, w, c.ok)
		}
	}
}
