package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// Each distro family is a group of its mirrors; @distro is the
// project's; a new rules file suggests its lines.
func TestDistroGroups(t *testing.T) {
	gs := distroGroups()
	if got := slices.Sorted(maps.Keys(gs)); !slices.Equal(got, []string{"alma", "arch", "cachyos", "debian", "fedora", "ubuntu"}) {
		t.Errorf("groups %q", got)
	}
	for name, hosts := range gs {
		if len(hosts) == 0 {
			t.Errorf("@%s has no hosts", name)
		}
	}
	if g := distroGroup(plan.Alma10); g != "alma" {
		t.Errorf("alma10: %s", g)
	}
	rs, errs := egress.Parse([]byte("allow name/http @distro:@http\nallow name/https @ubuntu:@https\n"), groupSources(plan.FedoraRawhide, filepath.Join(t.TempDir(), "groups"), t.TempDir()))
	if errs != nil || rs.Len() != 2 {
		t.Fatalf("%d rules, %v", rs.Len(), errs)
	}
	if g, _, _ := rs.Group("@distro"); !slices.Equal(g.Include, gs["fedora"]) {
		t.Errorf("@distro %+v", g)
	}
	if got := project.SettingsOfRules("/c/projects/x-1.rules"); got != "/c/projects/x-1.toml" {
		t.Errorf("SettingsOfRules %s", got)
	}
}

// Every built-in feature's suggestions read with every level of groups
// for every distro family.
func TestFeatureSuggestionsRead(t *testing.T) {
	b, err := guest.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	names := slices.Sorted(maps.Keys(b))
	for _, d := range plan.Distros {
		srcs := groupSources(d, filepath.Join(t.TempDir(), "groups"), t.TempDir())
		if errs := guest.CheckFilters(b, names, srcs); errs != nil {
			t.Errorf("%s: %v", d.Name, errs)
		}
	}
}

// A new rules file suggests the project's features' rules; a rules file
// made before gets an info line at setup; the projects using a group
// are found; netd's sources are the user's files beside the rules.
func TestFeatureRules(t *testing.T) {
	p := isolatedProject(t)
	sp, _ := p.SettingsFile()
	os.MkdirAll(filepath.Dir(sp), 0o755)
	os.WriteFile(sp, []byte("backend = \"container\"\nfeatures = [\"podman\", \"docker\"]\n"), 0o644)
	if s, err := settings.Load(sp); err != nil || s == nil {
		t.Fatalf("settings %v %v", s, err)
	}
	tpl := rulesTemplate(p)
	for _, want := range []string{
		"# allow name/https @docker-hub:@https  # feature podman: podman pull from Docker Hub\n",
		"# allow name/https @docker-ce:@https   # feature docker: Docker's package updates\n",
	} {
		if !strings.Contains(tpl, want) {
			t.Errorf("template has not %q:\n%s", want, tpl)
		}
	}
	if info := featureRulesInfo(p, []string{"docker"}); info != nil {
		t.Errorf("no rules file: %q", info)
	}
	rp, _ := p.RulesFile()
	os.WriteFile(rp, []byte("allow name/https @docker-ce:@https\n"), 0o600)
	info := strings.Join(featureRulesInfo(p, []string{"build", "docker"}), "\n")
	if !strings.HasPrefix(info, "feature docker suggests rules for network filtered:\n  ") ||
		!strings.Contains(info, `vmchamp filter add --note "feature docker: docker pull from Docker Hub" allow name/https @docker-hub:@https`) || strings.Contains(info, "@docker-ce") ||
		!strings.Contains(info, "vmchamp filter groups show @docker-hub") {
		t.Errorf("info:\n%s", info)
	}
	// vmchamp filter: a hint for each suggested rule the file has not.
	rs, _ := parseRules(p, []byte("allow name/https @docker-ce:@https\n"))
	var hints []string
	for _, h := range featureSuggestionsMissing(p, rs) {
		hints = append(hints, h[0]+": "+h[1])
	}
	if got := strings.Join(hints, "\n"); !strings.Contains(got, `feature docker suggests a rule: vmchamp filter add --note "feature docker: docker pull from Docker Hub" allow name/https @docker-hub:@https`) ||
		strings.Contains(got, "@docker-ce") {
		t.Errorf("filter's hints:\n%s", got)
	}
	before, _ := settings.ParseFeatures("podman")
	if got := addedFeatures(&settings.Settings{Features: strings.Join(before, ",")}, &settings.Settings{Features: "podman,docker"}); !slices.Equal(got, []string{"docker"}) {
		t.Errorf("added %q", got)
	}

	// The saved settings name the project, its rules file beside them.
	os.WriteFile(sp, []byte("backend = \"container\"\nname = \"app\"\nfeatures = [\"docker\"]\n"), 0o644)
	uses := projectGroupUses([]string{"@docker-ce", "@none"})
	if !slices.Equal(uses["@docker-ce"], []string{"app"}) || len(uses["@none"]) != 0 {
		t.Errorf("uses %+v", uses)
	}
	if got := groupChangeInfo([]string{"@docker-ce", "@none"}, "changed"); !slices.Equal(got, []string{"@docker-ce changed: used by app (running machines apply it at once)"}) {
		t.Errorf("change info %q", got)
	}

	// netd: the global groups beside the rules, live.
	gf, _ := project.GroupsFile()
	if gf != project.GroupsFileOfRules(rp) {
		t.Errorf("groups file %s, of the rules %s", gf, project.GroupsFileOfRules(rp))
	}
	os.WriteFile(gf, []byte("group @office\n  include 10.10.0.0/16\n"), 0o600)
	rs, errs := egress.Parse([]byte("allow ip/tcp @office:22\nallow name/https @mise:@https\n"), rulesSourcesOf(rp))
	if errs != nil || rs.Len() != 2 {
		t.Errorf("%d rules, %v", rs.Len(), errs)
	}
}

// features edit checks a feature's groups against every level, and
// says which projects use a changed group.
func TestCheckFeatureFilter(t *testing.T) {
	p := isolatedProject(t)
	b, _ := guest.Builtin()
	dir, _ := project.FeaturesDir()
	gf, _ := project.GroupsFile()
	os.MkdirAll(dir, 0o755)
	os.WriteFile(gf, []byte("group @office\n  include office.example\n"), 0o600)
	sp, _ := p.SettingsFile()
	os.MkdirAll(filepath.Dir(sp), 0o755)
	os.WriteFile(sp, []byte("backend = \"container\"\nname = \"app\"\n"), 0o644)
	rp, _ := p.RulesFile()
	os.WriteFile(rp, []byte("allow name/https @tools:@https\n"), 0o600)
	feature := func(groups, suggest string) []byte {
		return []byte("summary = \"t\"\npackages = { default = [\"t\"] }\n\n[filter]\ngroups = { " + groups + " }\nsuggest = [" + suggest + "]\n")
	}
	ok := feature(`tools = ["t.example"]`, `"allow name/https @tools:@https # t", "allow name/https @docker-hub:@https"`)
	if _, err := checkFeatureFilter("t", ok, b, dir, gf); err != nil {
		t.Errorf("ok: %v", err)
	}
	for _, c := range []struct {
		in   []byte
		want string
	}{
		{feature(`office = ["x.example"]`, ``), "@office is defined twice, in the global groups and feature t"},
		{feature(``, `"allow name/https @nope:@https"`), "@nope: no such group"},
	} {
		if _, err := checkFeatureFilter("t", c.in, b, dir, gf); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.in, err, c.want)
		}
	}
	// One of vmchamp's names (shipped, a built-in feature's) is no
	// error: the user's feature hides it, said.
	for in, want := range map[string]string{
		`docker-ce = ["x.example"]`: "@docker-ce: yours (feature t) hides feature docker's @docker-ce; rename yours to use feature docker's",
		`debian = ["x.example"]`:    "@debian: yours (feature t) hides vmchamp's @debian; rename yours to use vmchamp's",
	} {
		if hides, err := checkFeatureFilter("t", feature(in, ``), b, dir, gf); err != nil || !slices.Equal(hides, []string{want}) {
			t.Errorf("%s: %v %q, want %q", in, err, hides, want)
		}
	}
	if got := changedGroups("t", nil, ok); !slices.Equal(got, []string{"@tools"}) {
		t.Errorf("changed %q", got)
	}
	if got := changedGroups("t", ok, feature(`tools = ["t.example"], more = ["m.example"]`, ``)); !slices.Equal(got, []string{"@more"}) {
		t.Errorf("changed %q", got)
	}
	if got := groupChangeInfo(changedGroups("t", ok, nil), "is gone"); !slices.Equal(got, []string{"@tools is gone: used by app (running machines apply it at once)"}) {
		t.Errorf("rm info %q", got)
	}
}
