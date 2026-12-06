package egress

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

var errTest = errors.New("test failure")

// fakeSource is a GroupSource of a test: a global file or a feature.
type fakeSource struct {
	groups []Group
	rev    uint64
	err    error
}

func (s fakeSource) Groups() ([]Group, uint64, error) { return s.groups, s.rev, s.err }

// liveSource is a fakeSource that changes.
type liveSource struct {
	mu     sync.Mutex
	groups []Group
	rev    uint64
}

func (s *liveSource) Groups() ([]Group, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.groups), s.rev, nil
}

func (s *liveSource) set(gs ...Group) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.groups, s.rev = gs, s.rev+1
}

func global(name string, include ...string) Group {
	return Group{Name: name, Include: include, Origin: OriginGlobal}
}

// Groups of every level are usable; a name on two levels is an error,
// and broken in rules.
func TestSources(t *testing.T) {
	glob := fakeSource{groups: []Group{global("@office", "10.10.0.0/16"), global("@shared", "a.example")}}
	feat := fakeSource{groups: []Group{{Name: "@registry", Include: []string{"registry-1.docker.io", "*.docker.io"}, Origin: FeatureOrigin("docker"), BuiltIn: true},
		{Name: "@shared", Include: []string{"b.example"}, Origin: FeatureOrigin("x")}}}
	srcs := []GroupSource{Shipped(nil, ""), glob, feat}
	rs, errs := Parse([]byte(`allow ip/tcp @office:@ssh
allow name/https @registry:@https
allow name/https @shared:@https
group @ssh
  include 2222
group @office
  include 10.0.0.0/8
`), srcs)
	var msgs []string
	for _, e := range errs {
		msgs = append(msgs, e.Error())
	}
	want := []string{
		"@shared is defined twice, in the global groups and feature x: a name means the same everywhere, name one differently",
		"line 6: group @office: @office is defined twice, in the global groups and line 6: a name means the same everywhere, name one differently",
	}
	if !slices.Equal(msgs, want) {
		t.Errorf("errors\n%s\nwant\n%s", strings.Join(msgs, "\n"), strings.Join(want, "\n"))
	}
	if rs.Len() != 3 {
		t.Fatalf("%d rules", rs.Len())
	}
	if rs.rules[0].Broken() == "" || rs.rules[1].Broken() != "" || rs.rules[2].Broken() == "" {
		t.Errorf("broken: %q %q %q", rs.rules[0].Broken(), rs.rules[1].Broken(), rs.rules[2].Broken())
	}
	if g, _, _ := rs.Group("@registry"); g.Origin != "feature docker" || g.Kind != GroupName {
		t.Errorf("@registry %+v", g)
	}
	// The project's @ssh hides vmchamp's.
	if hs := rs.Hidden(); len(hs) != 1 || hs[0].String() != "@ssh: yours (line 4) hides vmchamp's @ssh; rename yours to use vmchamp's" {
		t.Errorf("hidden %v", hs)
	}
	// A level's group with an error says which level.
	bad := fakeSource{groups: []Group{global("@mixed", "10.0.0.0/8", "a.example")}}
	_, errs = Parse(nil, []GroupSource{bad})
	if len(errs) != 1 || errs[0].Error() != "@mixed (the global groups): a.example is a name, 10.0.0.0/8 an address: a group holds one kind (addresses, names or ports)" {
		t.Errorf("errs %v", errs)
	}
	// A level that does not read: its error, and an unknown group is
	// broken, not skipped.
	rs, errs = Parse([]byte("allow ip/tcp @office:@ssh\nallow ip/tcp @nope:@ssh\n"), []GroupSource{Shipped(nil, ""), fakeSource{err: errTest}})
	if len(errs) != 1 || errs[0] != errTest && errs[0].Error() != errTest.Error() || rs.Len() != 2 || rs.rules[0].Broken() == "" {
		t.Errorf("%d rules, %v", rs.Len(), errs)
	}
}

// A group of the user's (global, project, the user's features) with the
// name of one of vmchamp's (shipped, a built-in feature's) hides it:
// rules use the user's, Hidden says so. Two of the user's, or two of
// vmchamp's, of one name stay an error.
func TestHidden(t *testing.T) {
	builtin := func(feature, name string, in ...string) Group {
		return Group{Name: name, Include: in, Origin: FeatureOrigin(feature), BuiltIn: true}
	}
	userFeat := func(feature, name string, in ...string) Group {
		return Group{Name: name, Include: in, Origin: FeatureOrigin(feature)}
	}
	ship := Shipped(map[string][]string{"debian": {"deb.debian.org"}}, "debian")
	for _, c := range []struct {
		what   string
		levels []Group // besides the shipped ones
		rules  string
		hidden []string
		errs   []string
		// takes, leaves: names the rules resolve, do not.
		takes, leaves string
	}{
		{what: "global vs shipped", levels: []Group{global("@debian", "mirror.example")},
			rules:  "allow name/https @debian:@https\n",
			hidden: []string{"@debian: yours (the global groups) hides vmchamp's @debian; rename yours to use vmchamp's"},
			takes:  "mirror.example", leaves: "deb.debian.org"},
		{what: "project vs shipped", rules: "allow name/https @quay:@https\n\ngroup @quay\n  include q.example\n",
			hidden: []string{"@quay: yours (line 3) hides vmchamp's @quay; rename yours to use vmchamp's"},
			takes:  "q.example", leaves: "quay.io"},
		{what: "project port group vs shipped", rules: "allow ip/tcp 10.0.0.0/8:@ssh\n\ngroup @ssh\n  include 2222\n",
			hidden: []string{"@ssh: yours (line 3) hides vmchamp's @ssh; rename yours to use vmchamp's"}},
		{what: "user feature vs shipped", levels: []Group{userFeat("mine", "@ghcr", "g.example")},
			rules:  "allow name/https @ghcr:@https\n",
			hidden: []string{"@ghcr: yours (feature mine) hides vmchamp's @ghcr; rename yours to use vmchamp's"},
			takes:  "g.example", leaves: "ghcr.io"},
		{what: "global vs built-in feature", levels: []Group{builtin("docker", "@docker-ce", "download.docker.com"), global("@docker-ce", "d.example")},
			rules:  "allow name/https @docker-ce:@https\n",
			hidden: []string{"@docker-ce: yours (the global groups) hides feature docker's @docker-ce; rename yours to use feature docker's"},
			takes:  "d.example", leaves: "download.docker.com"},
		{what: "project vs built-in feature", levels: []Group{builtin("docker", "@docker-ce", "download.docker.com")},
			rules:  "allow name/https @docker-ce:@https\ngroup @docker-ce\n  include d.example\n",
			hidden: []string{"@docker-ce: yours (line 2) hides feature docker's @docker-ce; rename yours to use feature docker's"},
			takes:  "d.example", leaves: "download.docker.com"},
		{what: "user feature vs built-in feature", levels: []Group{builtin("docker", "@docker-ce", "download.docker.com"), userFeat("mine", "@docker-ce", "d.example")},
			rules:  "allow name/https @docker-ce:@https\n",
			hidden: []string{"@docker-ce: yours (feature mine) hides feature docker's @docker-ce; rename yours to use feature docker's"},
			takes:  "d.example", leaves: "download.docker.com"},
		{what: "global vs project", levels: []Group{global("@office", "a.example")},
			rules: "allow name/https @office:@https\ngroup @office\n  include b.example\n",
			errs:  []string{"line 2: group @office: @office is defined twice, in the global groups and line 2: a name means the same everywhere, name one differently"}},
		{what: "user feature vs global", levels: []Group{global("@office", "a.example"), userFeat("mine", "@office", "b.example")},
			rules: "allow name/https @office:@https\n",
			errs:  []string{"@office is defined twice, in the global groups and feature mine: a name means the same everywhere, name one differently"}},
		{what: "user feature vs user feature", levels: []Group{userFeat("a", "@t", "a.example"), userFeat("b", "@t", "b.example")},
			rules: "allow name/https @t:@https\n",
			errs:  []string{"@t is defined twice, in feature a and feature b: a name means the same everywhere, name one differently"}},
		{what: "shipped vs built-in feature", levels: []Group{builtin("x", "@quay", "x.example")},
			rules: "allow name/https @quay:@https\n",
			errs:  []string{"@quay is defined twice, in vmchamp's groups and feature x: a name means the same everywhere, name one differently"},
			takes: "quay.io", leaves: "x.example"},
		{what: "built-in vs built-in", levels: []Group{builtin("a", "@t", "a.example"), builtin("b", "@t", "b.example")},
			rules: "allow name/https @t:@https\n",
			errs:  []string{"@t is defined twice, in feature a and feature b: a name means the same everywhere, name one differently"}},
	} {
		rs, errs := Parse([]byte(c.rules), []GroupSource{ship, StaticSource(c.levels...)})
		var msgs, hides []string
		for _, e := range errs {
			msgs = append(msgs, e.Error())
		}
		for _, h := range rs.Hidden() {
			hides = append(hides, h.String())
		}
		if !slices.Equal(msgs, c.errs) {
			t.Errorf("%s: errors\n%s\nwant\n%s", c.what, strings.Join(msgs, "\n"), strings.Join(c.errs, "\n"))
		}
		if !slices.Equal(hides, c.hidden) {
			t.Errorf("%s: hidden\n%s\nwant\n%s", c.what, strings.Join(hides, "\n"), strings.Join(c.hidden, "\n"))
		}
		if c.takes != "" && (!rs.Resolves(c.takes) || rs.Resolves(c.leaves)) {
			t.Errorf("%s: takes %s %v, leaves %s %v", c.what, c.takes, rs.Resolves(c.takes), c.leaves, rs.Resolves(c.leaves))
		}
		for _, h := range rs.Hidden() {
			if g, ok := rs.HiddenOf(h.Group.Name); !ok || g.String() != h.String() {
				t.Errorf("%s: HiddenOf %s", c.what, h.Group.Name)
			}
		}
	}
	// Global and project both have one of vmchamp's names: the hide, and
	// their own collision (the project's is broken).
	rs, errs := Parse([]byte("allow name/https @debian:@https\ngroup @debian\n  include b.example\n"), []GroupSource{ship, StaticSource(global("@debian", "a.example"))})
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "@debian is defined twice, in the global groups and line 2") || len(rs.Hidden()) != 1 || rs.Resolves("deb.debian.org") {
		t.Errorf("both levels: %v, hidden %v", errs, rs.Hidden())
	}
}

// File parses again when a level's revision changes, also with the
// rules file as it was.
func TestFileSourceChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules")
	os.WriteFile(path, []byte("allow name/https @office:@https\n"), 0o600)
	src := &liveSource{}
	src.set(global("@office", "a.example"))
	var logs []string
	get := File(path, []GroupSource{Shipped(nil, ""), src}, func(f string, a ...any) { logs = append(logs, f) })
	if !get().Resolves("a.example") || get().Resolves("b.example") {
		t.Fatal("first rules")
	}
	src.set(global("@office", "b.example"))
	if !get().Resolves("b.example") || get().Resolves("a.example") {
		t.Error("the change of the group was not seen")
	}
	// The group gone: the rule's group is unknown, an error of the
	// file, so the last good version stays as it was.
	src.set()
	if rs := get(); !rs.Resolves("b.example") || rs.Len() != 1 {
		t.Errorf("the group gone: %d rules", rs.Len())
	}
	// No file: still the levels' groups.
	os.Remove(path)
	if rs := get(); rs.Len() != 0 {
		t.Error("no file")
	}
	if _, _, ok := get().Group("@https"); !ok {
		t.Error("no file: no groups")
	}
}

func TestShippedGroups(t *testing.T) {
	gs := ShippedGroups(map[string][]string{"debian": {"deb.debian.org"}, "fedora": {"dl.fedoraproject.org"}}, "fedora")
	names := map[string]Group{}
	for _, g := range gs {
		names[g.Name] = g
		if g.Origin != OriginShipped {
			t.Errorf("%s origin %q", g.Name, g.Origin)
		}
	}
	for _, n := range []string{"@allports", "@http", "@https", "@web", "@dns", "@ssh", "@internet", "@private", "@loopback", "@link-local",
		"@cgnat", "@multicast", "@metadata", "@lan", "@host", "@claude-code", "@debian", "@fedora", "@distro"} {
		if _, ok := names[n]; !ok {
			t.Errorf("no %s", n)
		}
	}
	if d := names["@distro"]; !slices.Equal(d.Include, []string{"dl.fedoraproject.org"}) || !strings.Contains(d.Note, "@fedora") {
		t.Errorf("@distro %+v", d)
	}
	if c := names["@claude-code"]; !slices.Contains(c.Include, "api.anthropic.com") || slices.ContainsFunc(c.Include, func(h string) bool { return strings.Contains(h, "datadog") }) {
		t.Errorf("@claude-code %+v", c)
	}
	// Every shipped group reads without an error, and the levels give
	// them all.
	rs, errs := Parse(nil, []GroupSource{Shipped(map[string][]string{"debian": {"deb.debian.org"}}, "debian")})
	if errs != nil {
		t.Fatal(errs)
	}
	if len(rs.Groups()) != len(ShippedGroups(map[string][]string{"debian": {"deb.debian.org"}}, "debian")) {
		t.Errorf("%d groups", len(rs.Groups()))
	}
	// @internet: the special networks left out, nothing else.
	in, _, _ := rs.Group("@internet")
	if len(in.Exclude) != 9 {
		t.Errorf("@internet %+v", in)
	}
	g := rs.groups.byName["@internet"]
	for a, want := range map[string]bool{"8.8.8.8": true, "10.1.1.1": false, "100.64.0.1": false, "127.0.0.1": false, "169.254.169.254": false,
		"172.16.0.1": false, "192.168.1.1": false, "224.0.0.1": false, "255.255.255.255": false, "0.1.2.3": false, "203.0.113.1": true} {
		if ok, _, _ := g.matchAddr(netip.MustParseAddr(a), nil); ok != want {
			t.Errorf("@internet %s: %v", a, ok)
		}
	}
}

func TestNetsCover(t *testing.T) {
	p := func(ss ...string) []netip.Prefix {
		var ps []netip.Prefix
		for _, s := range ss {
			ps = append(ps, netip.MustParsePrefix(s))
		}
		return ps
	}
	for _, c := range []struct {
		ain, aex, bin, bex []netip.Prefix
		want               bool
	}{
		{p("10.0.0.0/8"), nil, p("10.1.0.0/16"), nil, true},
		{p("10.1.0.0/16"), nil, p("10.0.0.0/8"), nil, false},
		{p("10.0.0.0/9", "10.128.0.0/9"), nil, p("10.0.0.0/8"), nil, true},
		{p("10.0.0.0/8"), p("10.1.0.0/16"), p("10.0.0.0/8"), nil, false},
		{p("10.0.0.0/8"), p("10.1.0.0/16"), p("10.0.0.0/8"), p("10.1.0.0/16"), true},
		{p("0.0.0.0/0"), nil, p("1.2.3.4/32"), nil, true},
		{nil, nil, p("1.2.3.4/32"), nil, false},
		{p("1.2.3.4/32"), nil, nil, nil, true},
	} {
		if got := netsCover(c.ain, c.aex, c.bin, c.bex); got != c.want {
			t.Errorf("%v-%v ⊇ %v-%v: %v", c.ain, c.aex, c.bin, c.bex, got)
		}
	}
}

func TestPortsSub(t *testing.T) {
	got := portsSub([]portRange{{1, 100}, {200, 300}}, []portRange{{50, 60}, {250, 400}, {1, 1}})
	if want := []portRange{{2, 49}, {61, 100}, {200, 249}}; !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

// Content computes a group's includes without its excludes; GroupsOf
// names the name groups that take a name.
func TestContentGroupsOf(t *testing.T) {
	rs, errs := Parse([]byte("group @a\n include 10.0.0.0/8\n include 10.1.0.0/16\n exclude 10.0.0.0/9\n\ngroup @p\n include 8000-8100\n exclude 8050\n\ngroup @n\n include *.x.org\n include y.org\n exclude a.x.org\n"),
		[]GroupSource{Shipped(map[string][]string{"debian": {"deb.debian.org"}}, "debian")})
	if errs != nil {
		t.Fatal(errs)
	}
	for _, c := range []struct {
		name string
		want []string
	}{
		{"@a", []string{"10.128.0.0/9"}},
		{"@p", []string{"8000-8049", "8051-8100"}},
		{"@n", []string{"*.x.org", "y.org"}},
		{"@https", []string{"443"}},
		{"@lan", []string{"192.168.1.0/24"}},
	} {
		got, ok := rs.Content(c.name, []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")})
		if !ok || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if _, ok := rs.Content("@none", nil); ok {
		t.Error("@none")
	}
	names := func(gs []Group) (ns []string) {
		for _, g := range gs {
			ns = append(ns, g.Name)
		}
		return ns
	}
	if got := names(rs.GroupsOf("deb.debian.org")); !slices.Equal(got, []string{"@debian", "@distro"}) {
		t.Errorf("deb.debian.org: %q", got)
	}
	if got := names(rs.GroupsOf("a.x.org")); got != nil {
		t.Errorf("a.x.org (excluded): %q", got)
	}
	if got := names(rs.GroupsOf("b.x.org")); !slices.Equal(got, []string{"@n"}) {
		t.Errorf("b.x.org: %q", got)
	}
}

// The registry groups are vmchamp's: the template lists them, and a
// blocked registry host is named by its group.
func TestRegistryGroups(t *testing.T) {
	rs, errs := Parse(nil, []GroupSource{Shipped(nil, "")})
	if errs != nil {
		t.Fatal(errs)
	}
	for host, want := range map[string]string{
		"registry-1.docker.io":                 "@docker-hub",
		"production.cloudfront.docker.com":     "@docker-hub",
		"ghcr.io":                              "@ghcr",
		"pkg-containers.githubusercontent.com": "@ghcr",
		"quay.io":                              "@quay",
		"cdn03.quay.io":                        "@quay",
	} {
		gs := rs.GroupsOf(host)
		if len(gs) != 1 || gs[0].Name != want || gs[0].Origin != OriginShipped || !strings.Contains(gs[0].Note, "podman") {
			t.Errorf("%s: %+v, want %s", host, gs, want)
		}
	}
	tpl := Template(TemplateInfo{})
	for _, g := range []string{"@docker-hub", "@ghcr", "@quay"} {
		if !strings.Contains(tpl, "#   "+g+" ") {
			t.Errorf("template lacks %s", g)
		}
	}
}
