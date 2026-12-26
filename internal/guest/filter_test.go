package guest

import (
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

const filterBase = `summary = "x"

[packages]
default = ["x"]

[filter]
groups = { x-hub = ["a.example", "*.b.example"] }
suggest = ["allow name/https @x-hub:@https  # pulls"]
`

// The hash covers the manifest but its filter and summary: a change of
// those keeps it, a change of anything else changes it.
func TestHashWithoutFilter(t *testing.T) {
	hash := func(s string) string {
		f, err := ParseFeature("x", []byte(s))
		if err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
		return f.Hash
	}
	h := hash(filterBase)
	for _, s := range []string{
		strings.Replace(filterBase, `"a.example", `, ``, 1),
		strings.Replace(filterBase, `# pulls`, `# docker pull`, 1),
		strings.Replace(filterBase, `suggest = ["allow name/https @x-hub:@https  # pulls"]`, `suggest = []`, 1),
		strings.Replace(filterBase, `[filter]
groups = { x-hub = ["a.example", "*.b.example"] }
suggest = ["allow name/https @x-hub:@https  # pulls"]
`, ``, 1),
		// The summary is only shown: a new text builds no new layer.
		strings.Replace(filterBase, `summary = "x"`, `summary = "y"`, 1),
	} {
		if got := hash(s); got != h {
			t.Errorf("filter or summary changed, hash too:\n%s", s)
		}
	}
	for _, s := range []string{
		strings.Replace(filterBase, `["x"]`, `["y"]`, 1),
		strings.Replace(filterBase, `default = ["x"]`, `default = ["x"]`+"\n"+`debian = ["z"]`, 1),
	} {
		if got := hash(s); got == h {
			t.Errorf("hash kept for\n%s", s)
		}
	}
	// Comments and layout are not in it.
	if got := hash("# a comment\n" + strings.ReplaceAll(filterBase, " = ", "=")); got != h {
		t.Errorf("comments and layout changed the hash")
	}
}

func mustBuiltin(t *testing.T) map[string]*Feature {
	t.Helper()
	b, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFilterCheck(t *testing.T) {
	for _, c := range []struct{ old, new, want string }{
		{`x-hub =`, `"X Hub" =`, `@x hub: a group's name`},
		{`x-hub =`, `ipv4 =`, `@ipv4 is reserved`},
		{`"a.example", "*.b.example"`, `"10.0.0.0/8"`, `@x-hub holds addresses: a feature's groups hold names`},
		{`"a.example", "*.b.example"`, `"a.example", "443"`, `a group holds one kind`},
		{`"a.example", "*.b.example"`, `"@other"`, `no groups: write the entries out`},
		{`"a.example", "*.b.example"`, ``, `@x-hub includes nothing`},
		{`@x-hub:@https  # pulls`, `@x-hub  # pulls`, `no port`},
		{`allow name/https @x-hub:@https  # pulls`, `# pulls`, `no rule`},
		{`allow name/https`, `allow name/tcp`, `name/tcp: only https and http carry a name`},
		{`suggest =`, `suggests =`, `line 8: unknown key filter.suggests`},
	} {
		s := strings.Replace(filterBase, c.old, c.new, 1)
		_, err := ParseFeature("x", []byte(s))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s → %s: %v, want %q", c.old, c.new, err, c.want)
		}
	}
	// A group of another level: CheckFilters' business.
	s := strings.Replace(filterBase, `@x-hub:@https`, `@docker-ce:@https`, 1)
	if _, err := ParseFeature("x", []byte(s)); err != nil {
		t.Errorf("another feature's group: %v", err)
	}
	// One of vmchamp's names: the user's hides it (egress.Hidden).
	s = strings.Replace(filterBase, `x-hub =`, `claude-code =`, 1)
	if _, err := ParseFeature("x", []byte(strings.Replace(s, `@x-hub:@https`, `@claude-code:@https`, 1))); err != nil {
		t.Errorf("a shipped name: %v", err)
	}
}

// The built-in features' groups and suggestions, and CheckFilters with
// every level: a suggestion that does not read, a collision.
func TestFilterGroups(t *testing.T) {
	b := mustBuiltin(t)
	var names []string
	for _, g := range FilterGroups(b) {
		names = append(names, g.Name+" "+g.Origin)
	}
	want := []string{"@chrome feature chrome", "@docker-ce feature docker", "@mise feature mise", "@nix feature nix"}
	if !slices.Equal(names, want) {
		t.Errorf("groups %q", names)
	}
	// mise checks aqua tools' cosign signatures against Sigstore's trust
	// root: without it an install (codex) fails at DNS in filtered.
	for _, g := range FilterGroups(b) {
		if g.Name == "@mise" && !slices.Contains(g.Include, "tuf-repo-cdn.sigstore.dev") {
			t.Errorf("@mise lacks Sigstore's trust root: %q", g.Include)
		}
	}
	for _, g := range FilterGroups(b) {
		if !g.BuiltIn {
			t.Errorf("%s of %s: not BuiltIn", g.Name, g.Origin)
		}
	}
	// The built-in features' groups and vmchamp's shipped ones never
	// share a name (both vmchamp's: it would be an error).
	if _, errs := egress.Parse(nil, []egress.GroupSource{egress.Shipped(nil, ""), egress.StaticSource(FilterGroups(b)...)}); errs != nil {
		t.Errorf("built-in vs shipped: %v", errs)
	}
	sug := Suggestions(b, []string{"podman", "nope", "docker"})
	if len(sug) != 3 || sug[0].From != "feature podman" || sug[0].Rule != "allow name/https @docker-hub:@https" || sug[0].Why != "podman pull from Docker Hub" {
		t.Errorf("suggestions %+v", sug)
	}
	all := slices.Sorted(func(yield func(string) bool) {
		for n := range b {
			if !yield(n) {
				return
			}
		}
	})
	srcs := []egress.GroupSource{egress.Shipped(nil, ""), egress.StaticSource(FilterGroups(b)...)}
	if errs := CheckFilters(b, all, srcs); errs != nil {
		t.Errorf("built-in: %v", errs)
	}
	// The user's features x and y: both have @tools (an error), x has
	// @docker-hub and @docker-ce, which hide vmchamp's (no error).
	user := func(name, groups, rule string) *Feature {
		f, err := ParseFeature(name, []byte(strings.Replace(strings.Replace(filterBase, `x-hub = ["a.example", "*.b.example"]`, groups, 1), `@x-hub:@https`, rule, 1)))
		if err != nil {
			t.Fatal(err)
		}
		f.User = true
		return f
	}
	x := user("x", `docker-hub = ["a.example"], docker-ce = ["c.example"], tools = ["t.example"]`, `@nope:@https`)
	y := user("y", `tools = ["u.example"]`, `@tools:@https`)
	cat := CatalogWith(b, map[string]*Feature{"x": x, "y": y})
	srcs = []egress.GroupSource{egress.Shipped(nil, ""), egress.StaticSource(FilterGroups(cat)...)}
	var msgs []string
	for _, e := range CheckFilters(cat, []string{"x"}, srcs) {
		msgs = append(msgs, e.Error())
	}
	wantErrs := []string{
		"feature x: filter: @tools is defined twice, in feature x and feature y: a name means the same everywhere, name one differently",
		`feature x: filter: suggest "allow name/https @nope:@https": @nope: no such group (vmchamp filter groups lists them)`,
	}
	rs, _ := egress.Parse(nil, srcs)
	var hides []string
	for _, h := range rs.Hidden() {
		hides = append(hides, h.String())
	}
	wantHides := []string{
		"@docker-ce: yours (feature x) hides feature docker's @docker-ce; rename yours to use feature docker's",
		"@docker-hub: yours (feature x) hides the vmchamp @docker-hub; rename yours to use the vmchamp one",
	}
	if !slices.Equal(hides, wantHides) {
		t.Errorf("hidden\n%s\nwant\n%s", strings.Join(hides, "\n"), strings.Join(wantHides, "\n"))
	}
	if !slices.Equal(msgs, wantErrs) {
		t.Errorf("errors\n%s\nwant\n%s", strings.Join(msgs, "\n"), strings.Join(wantErrs, "\n"))
	}
	if !mentions("in feature docker and feature x", "feature x") || mentions("feature docker-x", "feature docker") {
		t.Error("mentions")
	}
}
