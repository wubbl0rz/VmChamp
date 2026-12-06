package egress

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// desc is r in short: verdict, kind/proto, target, ports.
func desc(r Rule) string {
	v := "deny"
	if r.Allow {
		v = "allow"
	}
	var t string
	switch {
	case r.tgt.group != nil:
		t = r.tgt.group.Name
	case r.tgt.net.IsValid():
		t = r.tgt.net.String()
	default:
		t = r.tgt.pat.String()
	}
	var ps []string
	for _, pr := range r.ports {
		if pr.lo == pr.hi {
			ps = append(ps, fmt.Sprint(pr.lo))
		} else {
			ps = append(ps, fmt.Sprintf("%d-%d", pr.lo, pr.hi))
		}
	}
	return fmt.Sprintf("%s %s/%s %s %s", v, r.Kind, r.Proto, t, strings.Join(ps, ","))
}

func TestParse(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"allow name/https github.com:@https", "allow name/https github.com 443"},
		{"allow name/https GitHub.COM.:443", "allow name/https github.com 443"},
		{"allow name/http github.com:@http", "allow name/http github.com 80"},
		{"deny name/https ads.example.com:@web", "deny name/https ads.example.com 80,443"},
		{"allow name/https *.example.org:@https", "allow name/https *.example.org 443"},
		{"allow name/https *:8443", "allow name/https * 8443"},
		{"allow ip/tcp github.com:@ssh", "allow ip/tcp github.com 22"},
		{"allow ip/tcp *.example.org:5432", "allow ip/tcp *.example.org 5432"},
		{"allow ip/udp example.com:51820", "allow ip/udp example.com 51820"},
		{"allow ip/icmp github.com", "allow ip/icmp github.com "},
		{"allow ip/tcp 10.1.2.3/32:5000", "allow ip/tcp 10.1.2.3/32 5000"},
		{"allow ip/udp 8.8.8.8/32:@dns", "allow ip/udp 8.8.8.8/32 53"},
		{"deny ip/tcp 10.0.0.0/8:@allports", "deny ip/tcp 10.0.0.0/8 1-65535"},
		{"allow ip/tcp @internet:@allports", "allow ip/tcp @internet 1-65535"},
		{"allow ip/icmp @internet", "allow ip/icmp @internet "},
		{"allow ip/tcp @lan:8000-8100", "allow ip/tcp @lan 8000-8100"},
		{"allow ip/tcp @host:5432", "allow ip/tcp @host 5432"},
		{"allow name/http @debian:@http", "allow name/http @debian 80"},
		{"allow name/https @claude-code:@https", "allow name/https @claude-code 443"},
		{"allow ip/tcp @claude-code:@https", "allow ip/tcp @claude-code 443"},
		{"  ALLOW   IP/TCP   @host:5432  ", "allow ip/tcp @host 5432"},
		{"allow\tname/https\tgithub.com:@https", "allow name/https github.com 443"},
	} {
		rs, errs := parseG([]byte(c.in), testSrcs)
		if errs != nil || rs.Len() != 1 {
			t.Errorf("%q: %d rules, %v", c.in, rs.Len(), errs)
			continue
		}
		if got := desc(rs.rules[0]); got != c.want {
			t.Errorf("%q = %s, want %s", c.in, got, c.want)
		}
	}
	rs, _ := parseG([]byte("allow name/https GitHub.COM:@https"), testSrcs)
	if r := rs.rules[0]; r.Text != "allow name/https github.com:@https" || r.Target != "github.com" || r.Ports != "@https" || r.Kind != KindName || r.Proto != HTTPS {
		t.Errorf("rule %+v", r)
	}
}

// Every error of a rule line, with its text.
func TestParseErrors(t *testing.T) {
	for _, c := range []struct{ in, err string }{
		{"github.com", "line 2: github.com: want allow or deny (allow|deny <kind>/<proto> <target>:<ports>, as allow name/https example.com:@https)"},
		{"allow github.com", "want allow|deny <kind>/<proto> <target>:<ports>"},
		{"allow tcp github.com:22", "tcp: want ip/tcp, ip/udp, ip/icmp, name/https or name/http"},
		{"allow any", "want allow|deny"},
		{"permit name/https x.com:443", "permit: want allow or deny"},
		{"allow", "want allow|deny"},
		{"allow name/tcp git.example.com:22", "tcp carries no name netd can check: ip/tcp git.example.com:22 allows the addresses of git.example.com"},
		{"allow name/udp vpn.example.com:51820", "udp carries no name netd can check: ip/udp vpn.example.com:51820 allows the addresses of vpn.example.com"},
		{"allow name/icmp x.com", "icmp carries no name netd can check: ip/icmp x.com allows the addresses of x.com"},
		{"allow ip/https x.com:443", "ip/https: by the name the connection carries it is name/https, by address ip/tcp"},
		{"allow ip/sctp x.com:1", "ip/sctp: want ip/tcp"},
		{"allow name/https 1.2.3.4/32:443", "1.2.3.4/32 is an address, which carries no name to check (clients send no TLS server name for one): ip/tcp 1.2.3.4/32:<ports>"},
		{"allow name/https 1.2.3.4:443", "1.2.3.4: an address needs its prefix"},
		{"allow ip/tcp 8.8.8.8:53", "8.8.8.8: an address needs its prefix: 8.8.8.8/32 for the address, or a network as 10.0.0.0/8"},
		{"allow ip/tcp example.com", "no port: write example.com:<port>, a range as 8000-8100 or a port group (@https, @allports)"},
		{"allow name/https example.com:", "no port"},
		{"allow ip/icmp 8.8.8.8/32:22", "ip/icmp has no ports"},
		{"allow ip/tcp x.com:@ssh@https", "one target and one port spec per rule: write a line for each"},
		{"allow ip/tcp x.com:22,80", "one target and one port spec per rule"},
		{"allow ip/tcp x.com,y.com:22", "one target and one port spec per rule"},
		{"allow ip/tcp x.com:22 y.com:22", "one target and one port spec per rule"},
		{"allow ip/tcp @nope:22", "@nope: no such group (vmchamp filter groups lists them)"},
		{"allow ip/tcp x.com:@nope", "@nope: no such group"},
		{"allow ip/tcp @https:22", "@https is a group of ports: they go after the : (<target>:@https)"},
		{"allow name/https @private:443", "@private is a group of addresses, which carry no name to check: ip/tcp @private:<ports>"},
		{"allow ip/tcp x.com:@claude-code", "@claude-code is a group of names: after the : go ports (443, 8000-8100, @https)"},
		{"allow ssh github.com", "ssh is reserved for a later version"},
		{"allow git github.com/x/y", "git is reserved for a later version"},
		{"allow pull x", "pull is reserved for a later version"},
		{"push", "push is reserved for a later version"},
		{"allow https github.com/org/repo", "https host/path is reserved for a later version"},
		{"allow name/https github.com/org:443", "https host/path is reserved for a later version"},
		{"allow ip/tcp @ipv6:22", "@ipv6 is reserved for a later version"},
		{"allow ip/tcp x.com:@ipv4", "@ipv4 is reserved for a later version"},
		{"allow ip/tcp *:22", "*: ip/ rules take an address, 0.0.0.0/0 for every one; * (any name) is for name/ rules"},
		{"allow ip/tcp any:22", "any: write 0.0.0.0/0 (every address) or @internet (the internet only)"},
		{"allow name/https any:443", "any: write * (any name)"},
		{"allow ip/tcp lan:22", "lan: a single-label name; the group is @lan"},
		{"allow ip/tcp host:22", "host: a single-label name; the group is @host"},
		{"allow name/https github.com:0", "port 0: 1 to 65535, a range as 8000-8100 or a port group (@https)"},
		{"allow name/https github.com:65536", "port 65536"},
		{"allow name/https github.com:22-", "port 22-"},
		{"allow name/https github.com:x", "port x"},
		{"allow name/https github.com:9000-8000", "port range 9000-8000: the lower port first"},
		{"allow name/https intranet:443", "intranet: a single-label name: write the full name"},
		{"allow ip/tcp ::1:22", "IPv4 only"},
		{"allow ip/tcp [::1]:443", "IPv4 only"},
		{"allow ip/tcp fd00::/8:22", "IPv4 only"},
		{"allow ip/tcp 10.0.0.1/8:22", "10.0.0.1/8: not a network address, did you mean 10.0.0.0/8?"},
		{"allow ip/tcp 10.0.0.0/33:22", "10.0.0.0/33: not a network (a prefix from 0 to 32: 10.0.0.0/8)"},
		{"allow name/https bad_host!:443", "bad_host!: not a name, a network (with its prefix) or a group"},
		{"allow name/https 1.2.3:443", "not a name"},
		{"allow name/https bücher.de:443", "not ASCII, write a name as punycode (xn--...)"},
		{"allow name/https :443", "no target"},
		{"allow name/https **.example.com:443", "not a name"},
		{"allow name/https *.*.example.com:443", "*.*.example.com: a wildcard is *. once, at the start"},
		{"group @Upper", "@Upper: a group's name is lower case (@upper)"},
		{"allow ip/tcp @Office:22", "@Office: a group's name is lower case (@office)"},
		{"[network]", "line 2: [network]: want allow or deny"},
		{"include 10.0.0.0/8", "include outside a group: write it right below a group @name line or its entries (a blank line ends a group)"},
		{"group office", "office: a group's name is @ and letters, digits, - or _ (@office)"},
		{"group @ipv4", "@ipv4 is reserved for a later version"},
		{"group @a @b", "want group @name, then its include lines"},
	} {
		rs, errs := parseG([]byte("\n"+c.in), testSrcs)
		if rs.Len() != 0 || len(errs) != 1 || !strings.Contains(errs[0].Error(), c.err) || !strings.HasPrefix(errs[0].Error(), "line 2: ") {
			t.Errorf("%q: %d rules, %v; want %q", c.in, rs.Len(), errs, c.err)
		}
		var le *LineError
		if len(errs) == 1 && (!errors.As(errs[0], &le) || le.Line != 2) {
			t.Errorf("%q: not a LineError of line 2: %#v", c.in, errs[0])
		}
	}
}

// The errors of group blocks, at the line that is wrong.
func TestParseGroupErrors(t *testing.T) {
	for _, c := range []struct {
		in   string
		line int
		err  string
	}{
		{"group @o\n include 10.0.0.0/8\n exclude 10.1.0.0/16\n include 11.0.0.0/8", 4, "a group lists all its includes first, then what it excludes from them"},
		{"group @o\n include 10.0.0.0/8\n exclude 11.0.0.0/8", 3, "exclude 11.0.0.0/8 removes nothing from @o (a typo?)"},
		{"group @o\n include 10.0.0.0/8\n exclude 10.0.0.0/9\n exclude 10.128.0.0/9", 3, "the excludes of @o remove everything it includes"},
		{"group @o\n include *.example.com\n exclude ads.example.org", 3, "exclude ads.example.org removes nothing from @o (a typo?)"},
		{"group @o\n include a.example.com\n exclude *.example.com", 3, "the excludes of @o remove everything it includes"},
		{"group @o\n include 1000-2000\n exclude 3000", 3, "exclude 3000 removes nothing from @o (a typo?)"},
		{"group @o\n include 1000-2000\n exclude 900-2100", 3, "the excludes of @o remove everything it includes"},
		{"group @o\n include 10.0.0.0/8\n include example.com", 3, "example.com is a name, 10.0.0.0/8 an address: a group holds one kind (addresses, names or ports)"},
		{"group @o\n include 10.0.0.0/8\n include 443", 3, "443 is a port, 10.0.0.0/8 an address: a group holds one kind"},
		{"group @o\n include @private", 2, "@private: a group holds only literals (networks, names or ports), no groups: write the entries out"},
		{"group @o\n include *", 2, "* in a group: write a rule with * instead"},
		{"group @o\n include 10.0.0.1", 2, "10.0.0.1: an address needs its prefix"},
		{"group @o\n include a b", 2, "want include and one entry: a line for each"},
		{"allow ip/tcp @lan:22\n include a.com", 2, "include outside a group"},
		{"group @o", 1, "@o includes nothing: a group needs include lines right below it"},
		{"group @o\n include a.com\ngroup @o\n include b.com", 3, "@o is defined twice, lines 1 and 3: a name means the same everywhere"},
		{"group @n\n include *.x.com\n exclude a.x.com\nallow ip/tcp @n:22", 4, "@n excludes names, which ip/ rules cannot do (addresses are shared, a CDN's serve many names): use it in name/ rules, or a group without excludes"},
		{"group @o\n include a.com\nallow ip/tcp x.com:@o", 3, "@o is a group of names: after the : go ports"},
	} {
		_, errs := parseG([]byte(c.in), testSrcs)
		if len(errs) != 1 {
			t.Errorf("%q: %v, want %q", c.in, errs, c.err)
			continue
		}
		var le *LineError
		if !errors.As(errs[0], &le) || le.Line != c.line || !strings.Contains(le.Msg, c.err) {
			t.Errorf("%q: %v, want line %d: %q", c.in, errs[0], c.line, c.err)
		}
	}
}

// Groups: blocks end at a blank line or a rule line; a rule may use a
// group defined below it; one with an error is broken but its rules
// stay, denying.
func TestParseGroups(t *testing.T) {
	rs, errs := parseG([]byte(`allow name/https @mine:@https   # used above its block
group @mine
  include github.com
  include *.github.com   # a comment
  exclude gist.github.com
allow ip/tcp @office:@ssh
group @office
    include 10.10.0.0/16
include 10.20.0.0/16
  exclude 10.10.5.0/24

group @ports
  include 8000-8100
  include 9000
allow ip/tcp @office:@ports
`), testSrcs)
	if errs != nil {
		t.Fatal(errs)
	}
	if rs.Len() != 3 {
		t.Fatalf("%d rules", rs.Len())
	}
	g, broken, ok := rs.Group("@office")
	if !ok || broken != "" || g.Kind != GroupAddr || g.Origin != OriginGlobal || strings.Join(g.Include, " ") != "10.10.0.0/16 10.20.0.0/16" || strings.Join(g.Exclude, " ") != "10.10.5.0/24" {
		t.Errorf("@office %+v %q", g, broken)
	}
	if got := desc(rs.rules[2]); got != "allow ip/tcp @office 8000-8100,9000" {
		t.Errorf("rule 3 %s", got)
	}
	if g, _, _ := rs.Group("@https"); g.Origin != OriginShipped {
		t.Errorf("@https %+v", g)
	}
	// An exclude that removes nothing breaks its group: its allow
	// matches nothing, its deny all.
	rs, errs = parseG([]byte("group @o\n include 10.0.0.0/8\n exclude 11.0.0.0/8\ndeny ip/tcp @o:22\nallow ip/tcp @o:443\n"), testSrcs)
	if len(errs) != 1 || rs.Len() != 2 || rs.rules[0].Broken() == "" {
		t.Errorf("%d rules, %v, broken %q", rs.Len(), errs, rs.rules[0].Broken())
	}
}

// A rules file has rules only: a group block is one error at its group
// line (its include and exclude lines go with it), a stray include or
// exclude one each; the rules around stay, and a group of the block is
// not defined.
func TestParseGroupInRules(t *testing.T) {
	rs, errs := Parse([]byte("allow ip/tcp @office:22\ngroup @office\n  include 10.10.0.0/16\n  exclude 10.10.5.0/24\nallow name/https github.com:@https\n\n  include 10.0.0.0/8\n"), testSrcs)
	var msgs []string
	for _, e := range errs {
		msgs = append(msgs, e.Error())
		if !errors.Is(e, ErrGroupInRules) && lineOf(e) != 1 {
			t.Errorf("%v: not ErrGroupInRules", e)
		}
	}
	want := []string{
		"line 1: allow ip/tcp @office:22: @office: no such group (vmchamp filter groups lists them)",
		"line 2: groups go in the global groups file",
		"line 7: groups go in the global groups file",
	}
	if !slices.Equal(msgs, want) {
		t.Errorf("errors\n%s\nwant\n%s", strings.Join(msgs, "\n"), strings.Join(want, "\n"))
	}
	if rs.Len() != 1 || rs.rules[0].Line != 5 {
		t.Errorf("%d rules", rs.Len())
	}
	if _, _, ok := rs.Group("@office"); ok {
		t.Error("@office defined")
	}
}

func TestParseComments(t *testing.T) {
	rs, errs := parseG([]byte("# a comment\n\n   # indented\nallow name/https github.com:@https # trailing\ndeny ip/tcp @internet:25#tight\n#allow ip/tcp @internet:@allports\n"), testSrcs)
	if errs != nil || rs.Len() != 2 {
		t.Fatalf("%d rules, %v", rs.Len(), errs)
	}
	if r := rs.rules[0]; r.Line != 4 || r.Text != "allow name/https github.com:@https" {
		t.Errorf("first: line %d %q", r.Line, r.Text)
	}
	if r := rs.rules[1]; r.Line != 5 || r.Text != "deny ip/tcp @internet:25" {
		t.Errorf("second: line %d %q", r.Line, r.Text)
	}
}

// A bad line is skipped; the others keep their order and line numbers.
// The old syntax is only errors.
func TestParseSkipsBadLines(t *testing.T) {
	rs, errs := parseG([]byte("deny name/https ads.example.com:@https\ngithub.com\nallow name/https *.example.com:@https\n"), testSrcs)
	if rs.Len() != 2 || len(errs) != 1 || rs.rules[1].Line != 3 || rs.rules[1].Num != 2 {
		t.Errorf("%d rules, %v", rs.Len(), errs)
	}
	rs, errs = parseG([]byte("allow github.com\nallow tcp host:5432\nallow any\nallow github.com:22\n"), testSrcs)
	if rs.Len() != 0 || len(errs) != 4 {
		t.Errorf("old syntax: %d rules, %v", rs.Len(), errs)
	}
}

// ParseLine reads a rule with the file's groups; ParseRule without.
func TestParseLine(t *testing.T) {
	rs, _ := parseG([]byte("group @mine\n include a.example\n"), testSrcs)
	if r, err := rs.ParseLine("allow name/https @mine:@https # c"); err == nil {
		t.Errorf("a comment is not the caller's: %+v", r)
	}
	if r, err := rs.ParseLine("Allow name/https @mine:@https"); err != nil || r.Text != "allow name/https @mine:@https" {
		t.Errorf("%+v %v", r, err)
	}
	if _, err := ParseRule("allow name/https @mine:@https", testSrcs); err == nil || !strings.Contains(err.Error(), "no such group") {
		t.Errorf("ParseRule: %v", err)
	}
	if _, err := ParseRule("group @x", testSrcs); err == nil {
		t.Error("a group line as a rule")
	}
	if _, err := ParseRule("", testSrcs); err == nil {
		t.Error("an empty rule")
	}
}

func TestTemplate(t *testing.T) {
	info := TemplateInfo{
		Groups: ShippedGroups(map[string][]string{"debian": {"deb.debian.org"}}, "debian"),
		Distro: "debian",
		Suggest: []Suggestion{
			{Rule: "allow name/https @distro:@https", Why: "package updates", From: "feature docker"},
		},
	}
	tmpl := Template(info)
	rs, errs := parseG([]byte(tmpl), testSrcs)
	if rs.Len() != 0 || len(errs) != 0 {
		t.Fatalf("Template: %d rules, errors %v", rs.Len(), errs)
	}
	// Each example and suggestion works once its first # is gone.
	var lines []string
	for _, line := range strings.Split(tmpl, "\n") {
		ex, ok := strings.CutPrefix(line, "# ")
		ex = strings.TrimSpace(ex)
		if ok && (strings.HasPrefix(ex, "allow ") || strings.HasPrefix(ex, "deny ")) {
			one, errs := parseG([]byte(ex), testSrcs)
			if one.Len() != 1 || errs != nil {
				t.Errorf("example %q: %v", ex, errs)
				continue
			}
			lines = append(lines, one.rules[0].Text)
		}
	}
	got := strings.Join(lines, "\n")
	for _, want := range []string{"allow name/https github.com:@https", "allow ip/tcp github.com:@ssh", "allow ip/tcp @host:5432",
		"allow ip/tcp @internet:@allports", "allow name/http @debian:@http", "allow name/https @debian:@https", "allow name/https @distro:@https"} {
		if !strings.Contains("\n"+got+"\n", "\n"+want+"\n") {
			t.Errorf("Template lacks %s", want)
		}
	}
	for _, want := range []string{"#   @allports", "#   @internet", "#   @lan", "#   @claude-code", "#   @debian", "#   @distro", "# feature docker: package updates"} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("Template lacks %q", want)
		}
	}
	for _, line := range strings.Split(tmpl, "\n") {
		if len(line) > 80 {
			t.Errorf("long line %q", line)
		}
	}
	// Without a distro: no suggestions, the fixed groups.
	if tmpl := Template(TemplateInfo{}); strings.Contains(tmpl, "Suggested") || !strings.Contains(tmpl, "@claude-code") {
		t.Errorf("bare template:\n%s", tmpl)
	}
}

func TestShadowed(t *testing.T) {
	for _, c := range []struct {
		rules string
		want  string // "line by", ";"-separated
	}{
		{"allow name/https *.google.com:@https\ndeny name/https ads.google.com:@https", "2 1"},
		{"deny name/https ads.google.com:@https\nallow name/https *.google.com:@https", ""},
		{"allow name/https *.google.com:@https\ndeny name/https *.ads.google.com:@https", "2 1"},
		{"allow name/https *.google.com:@https\ndeny name/https *.google.com:@https", "2 1"},
		{"allow name/https *.google.com:@https\ndeny name/https google.com:@https", ""},
		{"allow name/https github.com:@https\nallow name/https github.com:443", "2 1"},
		{"allow name/https *:@https\ndeny name/https ads.example.com:@https", "2 1"},
		{"allow name/https *:@https\ndeny name/http ads.example.com:@http", ""}, // another proto
		{"allow name/https github.com:@https\ndeny name/https github.com:@web", ""},
		{"allow ip/tcp github.com:1-1000\ndeny ip/tcp github.com:@ssh", "2 1"},
		{"allow ip/tcp github.com:@ssh\ndeny name/https github.com:@https", ""},
		{"allow ip/tcp @internet:@allports\ndeny name/https ads.example.com:@https", "2 1"},
		{"allow ip/tcp @internet:@allports\ndeny ip/tcp ads.example.com:22", "2 1"},
		{"allow ip/tcp @internet:@allports\ndeny ip/tcp 1.2.3.4/32:22", "2 1"},
		{"allow ip/tcp @internet:@allports\ndeny ip/tcp 10.0.0.0/8:22", ""}, // private: not in @internet
		{"allow ip/tcp @internet:@allports\ndeny ip/tcp 8.0.0.0/7:22", "2 1"},
		{"allow ip/tcp @internet:@allports\ndeny ip/tcp 0.0.0.0/0:22", ""},
		{"allow ip/tcp 0.0.0.0/0:@allports\ndeny ip/tcp @internet:22", "2 1"},
		{"allow ip/icmp @internet\ndeny name/https ads.example.com:@https", ""},
		{"allow ip/tcp 10.0.0.0/8:@allports\ndeny ip/tcp 10.1.0.0/16:@ssh", "2 1"},
		{"allow ip/tcp 10.1.0.0/16:@allports\ndeny ip/tcp 10.0.0.0/8:22", ""},
		{"allow ip/tcp @lan:@allports\ndeny ip/tcp @lan:22", "2 1"},
		{"allow ip/tcp @lan:@allports\ndeny ip/tcp 192.168.1.0/24:22", ""}, // the host's, not known here
		{"allow ip/tcp @host:5432\nallow ip/tcp @host:5432", "2 1"},
		{"allow ip/tcp @internet:@allports\ndeny ip/tcp @host:22", ""},
		{"group @g\n include 10.0.0.0/8\n exclude 10.1.0.0/16\nallow ip/tcp @g:22\ndeny ip/tcp 10.1.0.0/24:22", ""},
		{"group @g\n include 10.0.0.0/8\n exclude 10.1.0.0/16\nallow ip/tcp @g:22\ndeny ip/tcp 10.2.0.0/16:22", "5 4"},
		{"group @g\n include *.x.com\n exclude a.x.com\nallow name/https @g:443\ndeny name/https a.x.com:443", ""},
		{"group @g\n include *.x.com\n exclude a.x.com\nallow name/https @g:443\ndeny name/https b.x.com:443", "5 4"},
		{"allow name/https a.example.com:443\nallow name/https *.example.com:443\ndeny name/https b.example.com:443", "3 2"},
	} {
		rs, errs := parseG([]byte(c.rules), testSrcs)
		if errs != nil {
			t.Fatal(c.rules, errs)
		}
		var got []string
		for _, s := range rs.Shadowed() {
			got = append(got, fmt.Sprintf("%d %d", s.Rule.Line, s.By.Line))
		}
		if g := strings.Join(got, ";"); g != c.want {
			t.Errorf("%q: shadowed %q, want %q", c.rules, g, c.want)
		}
	}
	rs, _ := parseG([]byte("allow name/https *.google.com:@https\ndeny name/https ads.google.com:@https"), testSrcs)
	if s := rs.Shadowed()[0].String(); s != "rule 2 (deny name/https ads.google.com:@https) never matches: rule 1 (allow name/https *.google.com:@https) above takes all it would" {
		t.Errorf("String %q", s)
	}
}

func TestResolvers(t *testing.T) {
	rs, errs := parseG([]byte(`allow name/https github.com:@https
allow ip/udp 8.8.8.8/32:@dns
allow ip/tcp 9.9.9.9/32:53
allow ip/tcp 9.9.9.9/32:443
deny ip/udp 8.8.4.4/32:53
allow ip/udp @internet:@allports
allow ip/udp dns.google:53
allow ip/icmp 8.8.8.8/32
`), testSrcs)
	if errs != nil {
		t.Fatal(errs)
	}
	if got := strings.Join(rs.Resolvers(), "; "); got != "allow ip/udp 8.8.8.8/32:@dns; allow ip/tcp 9.9.9.9/32:53; allow ip/udp @internet:@allports; allow ip/udp dns.google:53" {
		t.Errorf("Resolvers %q", got)
	}
	var nilRules *Rules
	if nilRules.Resolvers() != nil || nilRules.Shadowed() != nil || nilRules.Len() != 0 || nilRules.SharedHosts() != nil {
		t.Error("nil rules")
	}
}

func TestSharedHosts(t *testing.T) {
	rs, errs := parseG([]byte(`allow name/https storage.googleapis.com:@https
allow name/https *.googleapis.com:@https
allow name/https my-bucket.s3.amazonaws.com:@https
allow name/https *.amazonaws.com:@https
allow ip/tcp github.com:@ssh
allow name/https *:@https
deny name/https raw.githubusercontent.com:@https
group @gh
  include *.githubusercontent.com
  exclude raw.githubusercontent.com
allow name/https @gh:@https
`), testSrcs)
	if errs != nil {
		t.Fatal(errs)
	}
	var got []string
	for _, s := range rs.SharedHosts() {
		for _, h := range s.Hosts {
			got = append(got, fmt.Sprintf("%d %s %s", s.Rule.Num, h.Host, h.Entry))
		}
	}
	want := "1 storage.googleapis.com ;2 storage.googleapis.com ;2 *.storage.googleapis.com ;2 firebasestorage.googleapis.com ;4 *.amazonaws.com ;5 github.com ;" +
		"8 release-assets.githubusercontent.com *.githubusercontent.com;8 objects.githubusercontent.com *.githubusercontent.com;8 media.githubusercontent.com *.githubusercontent.com;8 gist.githubusercontent.com *.githubusercontent.com"
	if g := strings.Join(got, ";"); g != want {
		t.Errorf("SharedHosts\n%s\nwant\n%s", g, want)
	}
	if s := rs.SharedHosts()[0].String(); s != "rule 1 (allow name/https storage.googleapis.com:@https) takes storage.googleapis.com, a shared host: it opens anyone's Google Cloud Storage buckets, uploads too; fine if you mean it" {
		t.Errorf("String %q", s)
	}
	if s := rs.SharedHosts()[1].String(); s != "rule 2 (allow name/https *.googleapis.com:@https) opens 3 shared hosts: anyone's Google Cloud Storage and Firebase buckets, uploads too; fine if you mean it" {
		t.Errorf("String %q", s)
	}
	if s := rs.SharedHosts()[4].String(); s != "rule 8 (allow name/https @gh:@https) opens 4 shared hosts: anyone's GitHub files; fine if you mean it" {
		t.Errorf("String %q", s)
	}
}

func TestExplain(t *testing.T) {
	rs, errs := parseG([]byte(`deny ip/tcp @lan:@allports
group @cdn
  include *.example.com
  exclude ads.example.com
allow name/https @cdn:@https
deny name/https *:@https
allow ip/tcp github.com:@ssh
allow ip/tcp @host:5432
allow ip/udp @internet:@dns
`), testSrcs)
	if errs != nil {
		t.Fatal(errs)
	}
	lan := []netip.Prefix{netip.MustParsePrefix("192.168.7.0/24")}
	for _, c := range []struct {
		q               Query
		allowed         bool
		line            int // 0: none
		entry, excluded string
		resolves        bool
	}{
		{Query{Proto: "tcp", Name: "www.example.com", Port: 443, Carries: WhatTLS}, true, 5, "*.example.com", "", true},
		{Query{Proto: "tcp", Name: "ads.example.com", Port: 443, Carries: WhatTLS}, false, 6, "", "ads.example.com", true}, // resolves by @internet:@dns
		{Query{Proto: "tcp", Name: "www.example.com", Port: 443}, false, 0, "", "", true},                                  // no name carried
		{Query{Proto: "tcp", Name: "github.com", Port: 22}, true, 7, "", "", true},
		{Query{Proto: "tcp", Addr: mustAddr("192.168.7.5"), Port: 22}, false, 1, "192.168.7.0/24", "", false},
		{Query{Proto: "tcp", Addr: mustAddr("127.0.0.1"), Port: 5432}, true, 8, "", "", false},
		{Query{Proto: "udp", Addr: mustAddr("8.8.8.8"), Port: 53}, true, 9, "0.0.0.0/0", "", false},
		{Query{Proto: "udp", Addr: mustAddr("10.0.0.1"), Port: 53}, false, 0, "", "10.0.0.0/8", false},
	} {
		e := rs.Explain(c.q, lan)
		line := 0
		if e.Rule != nil {
			line = e.Rule.Line
		}
		excl := ""
		if len(e.Excluded) > 0 {
			excl = e.Excluded[0].Exclude
		}
		if e.Allowed != c.allowed || line != c.line || e.Entry != c.entry || excl != c.excluded || e.Resolves != c.resolves {
			t.Errorf("%+v: %+v (line %d), want %v %d %q %q %v", c.q, e, line, c.allowed, c.line, c.entry, c.excluded, c.resolves)
		}
	}
}

func TestOpens(t *testing.T) {
	lan := []netip.Prefix{netip.MustParsePrefix("192.168.7.0/24")}
	for _, c := range []struct {
		rules, addr string
		want        bool
	}{
		{"allow ip/tcp @lan:@allports", "192.168.7.1", true},
		{"allow ip/tcp @lan:@allports", "192.168.8.1", false},
		{"allow ip/tcp 192.168.8.0/24:5432", "192.168.8.1", true},
		{"allow ip/tcp @private:5432", "192.168.8.1", true},
		{"deny ip/tcp @lan:@allports", "192.168.7.1", false},
		{"allow ip/tcp @internet:@allports\nallow name/https *:@https", "192.168.7.1", false},
		{"", "192.168.7.1", false},
	} {
		rs, _ := parseG([]byte(c.rules), testSrcs)
		if got := rs.Opens(netip.MustParseAddr(c.addr), lan); got != c.want {
			t.Errorf("%q %s: %v", c.rules, c.addr, got)
		}
	}
}

func TestSuggest(t *testing.T) {
	for _, c := range []struct {
		kind, name, addr string
		port             int
		want             string
	}{
		{"dns", "github.com", "", 0, "allow name/https github.com:@https"},
		{"tcp", "github.com", "140.82.121.4", 443, "allow name/https github.com:@https"},
		{"tcp", "github.com", "140.82.121.4", 80, "allow name/http github.com:@http"},
		{"tcp", "github.com", "140.82.121.4", 22, "allow ip/tcp github.com:@ssh"},
		{"tcp", "", "1.2.3.4", 5432, "allow ip/tcp 1.2.3.4/32:5432"},
		{"tcp", "", "host", 5432, "allow ip/tcp @host:5432"},
		{"udp", "", "8.8.8.8", 53, "allow ip/udp 8.8.8.8/32:@dns"},
		{"udp", "vpn.example.com", "1.2.3.4", 51820, "allow ip/udp vpn.example.com:51820"},
		{"icmp", "", "1.1.1.1", 0, "allow ip/icmp 1.1.1.1/32"},
		{"icmp", "example.com", "1.1.1.1", 0, "allow ip/icmp example.com"},
		{"dns", "localhost", "", 0, ""}, // a single label: no rule takes it
	} {
		if got := Suggest(c.kind, c.name, c.addr, c.port); got != c.want {
			t.Errorf("Suggest(%s %s %s %d) = %q, want %q", c.kind, c.name, c.addr, c.port, got, c.want)
		}
	}
}

func TestParsePort(t *testing.T) {
	for s, want := range map[string]int{"22": 22, "65535": 65535, "0": 0, "65536": 0, "": 0, "-1": 0, "+1": 0, "1e3": 0, "000080": 0, "00080": 80} {
		if got := ParsePort(s); got != want {
			t.Errorf("ParsePort(%q) = %d, want %d", s, got, want)
		}
	}
}
