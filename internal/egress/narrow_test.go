package egress

import "testing"

// Every way a machine could ask for more than a few names is refused
// (askrule): a deny, *, a top-level wildcard, a network, an address or
// port group, a wide group of vmchamp's by name, a name group holding *.
func TestRuleWide(t *testing.T) {
	srcs := []GroupSource{
		Shipped(nil, ""),
		StaticSource(
			Group{Name: "@mine", Kind: GroupName, Include: []string{"pypi.org", "*.pythonhosted.org"}, Origin: OriginGlobal},
			Group{Name: "@star", Kind: GroupName, Include: []string{"example.com", "*"}, Origin: OriginGlobal},
			Group{Name: "@tld", Kind: GroupName, Include: []string{"*.dev"}, Origin: OriginGlobal},
			Group{Name: "@office", Kind: GroupAddr, Include: []string{"10.1.0.0/16"}, Origin: OriginGlobal},
		),
	}
	for _, c := range []struct {
		rule string
		ok   bool
	}{
		{"allow name/https pypi.org:443", true},
		{"allow name/https *.pythonhosted.org:@https", true},
		{"allow ip/tcp github.com:22", true},
		{"allow name/https @mine:@https", true},
		{"deny name/https pypi.org:443", false},
		{"allow name/https *:@https", false},
		{"allow name/https *.com:@https", false},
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
