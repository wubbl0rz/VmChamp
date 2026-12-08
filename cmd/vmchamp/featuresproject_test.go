package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// featuresWords are the candidates of featuresComplete for words (the
// last the one completed).
func featuresWords(t *testing.T, words ...string) []string {
	t.Helper()
	var b strings.Builder
	featuresComplete(context.Background(), &b, words)
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		if w, _, _ := strings.Cut(l, "\t"); w != "" {
			out = append(out, w)
		}
	}
	return out
}

// mustSave saves s as p's settings (saveSettings).
func mustSave(t *testing.T, p *project.Project, s *settings.Settings) {
	t.Helper()
	if err := saveSettings(p, s); err != nil {
		t.Fatal(err)
	}
}

// loadFeatures are p's saved features.
func loadFeatures(t *testing.T, p *project.Project) string {
	t.Helper()
	path, _ := p.SettingsFile()
	s, err := settings.Load(path)
	if err != nil || s == nil {
		t.Fatalf("settings: %v", err)
	}
	return s.Features
}

// add and rm change the features as setup's form does: known ones
// only, that fit the machine; one there already (add) or not there
// (rm) is said, nothing changes.
func TestChangeFeatures(t *testing.T) {
	p := isolatedProject(t)
	cat, err := featureCatalog()
	if err != nil {
		t.Fatal(err)
	}
	fcs, _ := settings.FeatureChoices()
	h := settings.Host{Features: fcs}
	change := func(s *settings.Settings, add bool, names ...string) (bool, string, error) {
		var w bytes.Buffer
		ok, err := changeFeatures(&w, p, s, h, cat, add, names)
		return ok, w.String(), err
	}
	s := &settings.Settings{Backend: engine.BackendVM, Distro: "debian"}
	if ok, out, err := change(s, true, "docker", "build"); !ok || err != nil || s.Features != "build,docker" ||
		!strings.Contains(out, "added docker, build · features: build, docker") {
		t.Errorf("add docker build: %v %v %q %q", ok, err, s.Features, out)
	}
	// There already, given twice: said, nothing changes.
	if ok, out, err := change(s, true, "docker", "docker"); ok || err != nil || s.Features != "build,docker" ||
		out != p.Name+" has docker already\n" {
		t.Errorf("add docker again: %v %v %q %q", ok, err, s.Features, out)
	}
	// Unknown: an error, nothing changes (also not the known one).
	if ok, _, err := change(s, true, "podman", "nope"); ok || err == nil || err.Error() != "no feature nope: vmchamp features lists them" || s.Features != "build,docker" {
		t.Errorf("add nope: %v %v %q", ok, err, s.Features)
	}
	// Does not fit: setup's refusal. podman beside docker on alma8;
	// docker in a container machine.
	alma := &settings.Settings{Backend: engine.BackendVM, Distro: "alma8", Features: "docker"}
	if ok, _, err := change(alma, true, "podman"); ok || err == nil || !strings.Contains(err.Error(), "feature podman does not go with docker on alma8") || alma.Features != "docker" {
		t.Errorf("add podman on alma8: %v %v %q", ok, err, alma.Features)
	}
	ctr := &settings.Settings{Backend: engine.BackendContainer}
	if ok, _, err := change(ctr, true, "docker"); ok || err == nil || !strings.Contains(err.Error(), "feature docker does not fit this machine (backend container") {
		t.Errorf("add docker to a container: %v %v", ok, err)
	}
	// rm: what another needs stays (vmchamp needs docker, podman or kvm).
	if _, _, err := change(s, true, "vmchamp"); err != nil {
		t.Fatal(err)
	}
	if ok, _, err := change(s, false, "docker"); ok || err == nil || !strings.Contains(err.Error(), "feature vmchamp needs") || s.Features != "build,docker,vmchamp" {
		t.Errorf("rm docker under vmchamp: %v %v %q", ok, err, s.Features)
	}
	if ok, out, err := change(s, false, "vmchamp", "docker", "nope"); !ok || err != nil || s.Features != "build" ||
		out != p.Name+" has no feature nope\n"+p.Name+"  removed vmchamp, docker · features: build\n" {
		t.Errorf("rm vmchamp docker nope: %v %v %q %q", ok, err, s.Features, out)
	}
	if ok, out, err := change(s, false, "docker"); ok || err != nil || out != p.Name+" has no feature docker\n" {
		t.Errorf("rm docker again: %v %v %q", ok, err, out)
	}
	// One of the user's deleted since: rm takes it out.
	gone := &settings.Settings{Backend: engine.BackendVM, Features: "build,jq"}
	if ok, out, err := change(gone, false, "jq", "build"); !ok || err != nil || gone.Features != "" || !strings.HasSuffix(out, "features: none\n") {
		t.Errorf("rm jq build: %v %v %q %q", ok, err, gone.Features, out)
	}
	if _, _, err := change(nil, true, "docker"); err == nil || !strings.Contains(err.Error(), "has no settings yet: vmchamp setup") {
		t.Errorf("no settings: %v", err)
	}
}

// vmchamp features add and rm: the project of the current directory,
// or the one the first argument names; the settings saved; a no-op
// exits 0; errors exit 1, usage errors 2.
func TestFeaturesAddRmCommand(t *testing.T) {
	p := isolatedProject(t)
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "none.sock"))
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Features: "build"})
	t.Chdir(p.Dir)
	out, errOut, code := runMain(t, "features", "add", "podman", "mise")
	if code != 0 || !strings.Contains(out, "added podman, mise · features: build, mise, podman\n") ||
		!strings.Contains(out, "the next start applies them · vmchamp start\n") {
		t.Errorf("add: %d %q %q", code, out, errOut)
	}
	if got := loadFeatures(t, p); got != "build,mise,podman" {
		t.Errorf("saved %q", got)
	}
	if out, _, code := runMain(t, "features", "add", "podman"); code != 0 || out != p.Name+" has podman already\n" {
		t.Errorf("add again: %d %q", code, out)
	}
	if _, errOut, code := runMain(t, "features", "add", "docker"); code != 1 || !strings.Contains(errOut, "feature docker does not fit this machine") {
		t.Errorf("add docker: %d %q", code, errOut)
	}
	if _, errOut, code := runMain(t, "features", "add"); code != 2 || !strings.Contains(errOut, "which feature?") {
		t.Errorf("add alone: %d %q", code, errOut)
	}
	if _, errOut, code := runMain(t, "features", "rm", "--vm", "build"); code != 2 || !strings.Contains(errOut, "options are test's") {
		t.Errorf("rm --vm: %d %q", code, errOut)
	}
	// From elsewhere: the project's directory first.
	t.Chdir(t.TempDir())
	if out, errOut, code := runMain(t, "features", "rm", p.Dir, "mise", "podman"); code != 0 || !strings.Contains(out, "removed mise, podman · features: build") {
		t.Errorf("rm DIR: %d %q %q", code, out, errOut)
	}
	if out, _, code := runMain(t, "features", "rm", p.Dir, "mise"); code != 0 || out != p.Name+" has no feature mise\n" {
		t.Errorf("rm DIR again: %d %q", code, out)
	}
	if got := loadFeatures(t, p); got != "build" {
		t.Errorf("saved %q", got)
	}
	// No settings here: setup first.
	if _, errOut, code := runMain(t, "features", "add", "build"); code != 1 || !strings.Contains(errOut, "has no settings yet") {
		t.Errorf("no settings: %d %q", code, errOut)
	}
}

// The list marks the project's features and says how to change them;
// one of the user's deleted since is warned of.
func TestListFeaturesProject(t *testing.T) {
	p := isolatedProject(t)
	t.Chdir(p.Dir)
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer})
	var w bytes.Buffer
	if err := listFeatures(&w, false); err != nil {
		t.Fatal(err)
	}
	if got := w.String(); !strings.Contains(got, "\n"+p.Name+" has no features · vmchamp features add NAME\n") {
		t.Errorf("none: %q", got)
	}
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Features: "build,jq"})
	w.Reset()
	if err := listFeatures(&w, false); err != nil {
		t.Fatal(err)
	}
	got := w.String()
	for _, want := range []string{"* build ", "\n* " + p.Name + "'s · vmchamp features add|rm NAME\n", p.Name + " has jq, which is not there any more · vmchamp features rm jq"} {
		if !strings.Contains(got, want) {
			t.Errorf("list %q, want %q", got, want)
		}
	}
}

// Completion of features: the subcommands; add the features the
// project has not that fit it, rm its own, edit and delete the user's,
// test all; options by subcommand, their values.
func TestFeaturesComplete(t *testing.T) {
	p := isolatedProject(t)
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "none.sock"))
	t.Chdir(p.Dir)
	fdir, _ := project.FeaturesDir()
	os.MkdirAll(fdir, 0o700)
	os.WriteFile(filepath.Join(fdir, "rg.toml"), []byte("summary = \"ripgrep\"\npackages = { default = [\"ripgrep\"] }\n"), 0o600)
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Features: "build,jq"})
	for _, c := range []struct {
		words []string
		want  []string
	}{
		{[]string{""}, featuresCommands},
		{[]string{"d"}, []string{"delete"}},
		// Not build (has it), not docker and vmchamp (vm only).
		{[]string{"add", ""}, []string{"chrome", "mise", "podman", "rg"}},
		{[]string{"add", "rg", ""}, []string{"chrome", "mise", "podman"}},
		// The project named first.
		{[]string{"add", p.Dir, "m"}, []string{"mise"}},
		// Its features, jq too (deleted since).
		{[]string{"rm", ""}, []string{"build", "jq"}},
		{[]string{"rm", "build", ""}, []string{"jq"}},
		{[]string{"edit", ""}, []string{"rg"}},
		{[]string{"delete", ""}, []string{"rg"}},
		{[]string{"delete", "rg", ""}, nil},
		{[]string{"test", "b"}, []string{"build"}},
		{[]string{"new", "x", "--from", "r"}, []string{"rg"}},
		{[]string{"test", "rg", "--distro", "alma"}, []string{"alma10", "alma9", "alma8"}},
		{[]string{"test", "--"}, []string{"--container", "--vm", "--all", "--distro", "--help"}},
		{[]string{"add", "--"}, []string{"--help"}},
		{[]string{"--"}, []string{"--names", "--help"}},
	} {
		if got := featuresWords(t, c.words...); !slices.Equal(got, c.want) {
			t.Errorf("%q: %q, want %q", c.words, got, c.want)
		}
	}
	// On alma8 a container machine cannot have podman (EL 8's runc):
	// add does not offer it.
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Distro: "alma8"})
	if got := featuresWords(t, "add", ""); !slices.Equal(got, []string{"build", "chrome", "mise", "rg"}) {
		t.Errorf("add on alma8: %q", got)
	}
}
