package main

import (
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// fakeNetdSwitch makes e's running machines switch network live, as netd
// would.
func fakeNetdSwitch(t *testing.T, e *fakeEnv) {
	t.Helper()
	old := netdSwitch
	t.Cleanup(func() { netdSwitch = old })
	netdSwitch = func(_ context.Context, m *engine.Machine, to string) error {
		m.Labels = maps.Clone(m.Labels)
		m.Labels[engine.SettingLabel("network")] = to
		e.vm.set(m.Name, func(vm *engine.Machine) { vm.Labels = maps.Clone(m.Labels) })
		return nil
	}
}

// setup network=MODE saves and switches the running machine live.
func TestSetupNetworkPair(t *testing.T) {
	e := fakeProject(t)
	fakeNetdSwitch(t, e)
	out := e.run(t, setup, "network="+engine.NetInternet, "-m", e.p.Dir)
	wantSaid(t, "setup network=internet", out, e.p.Name+"  network all → internet, applied now")
	if s, err := settings.Load(e.conf); err != nil || s.Network != engine.NetInternet {
		t.Errorf("saved: %+v, %v", s, err)
	}
}

// setup KEY=VALUE… without a terminal saves like the form, switches the
// network live and keeps the file's other keys.
func TestSetupPairs(t *testing.T) {
	e := fakeProject(t)
	fakeNetdSwitch(t, e)
	before, err := settings.Load(e.conf)
	if err != nil {
		t.Fatal(err)
	}
	out := e.run(t, setup, "-m", e.p.Dir, "auth=ssh", "network="+engine.NetFiltered, "clipboard=no")
	wantSaid(t, "setup pairs", out, "network all → filtered, applied now", e.p.Name+"  settings saved")
	s, err := settings.Load(e.conf)
	if err != nil || !s.AuthSSH() || s.Network != engine.NetFiltered || s.Clipboard != settings.ClipboardNo || s.Backend != before.Backend {
		t.Errorf("saved: %+v, %v", s, err)
	}
	b, _ := os.ReadFile(e.conf)
	if !strings.HasPrefix(string(b), "# vmchamp setup for "+e.p.Dir+"; change it with: vmchamp setup\n") || !strings.Contains(string(b), "\nauth = [\"ssh\"]\n") {
		t.Errorf("file:\n%s", b)
	}

	// A bad value saves nothing.
	_, err = plainOut(t, func() error { return setup(e.ctx, []string{"-m", e.p.Dir, "auth=none", "network=wifi"}) })
	if err == nil || !strings.Contains(err.Error(), `network: "wifi" is not a network: all, internet, filtered`) {
		t.Errorf("network=wifi: %v", err)
	}
	if again, _ := os.ReadFile(e.conf); string(again) != string(b) {
		t.Errorf("changed by a refused setup:\n%s", again)
	}
}

// Unknown or repeated keys are usage errors; KEY=VALUE never overwrites a
// broken settings file.
func TestSetupPairsRefused(t *testing.T) {
	isolatedProject(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"setup", "cores=4"}, "unknown key \"cores\"; the keys are:\n    name distro backend arch cpus memory disk nested balloon\n    network features"},
		{[]string{"setup", "clone_id=0123abcd"}, `unknown key "clone_id"`},
		{[]string{"setup", "cpus=2", "cpus=4"}, "cpus is given twice"},
	} {
		_, errOut, code := runMain(t, c.args...)
		if code != 2 || !strings.Contains(errOut, c.want) {
			t.Errorf("%q: %d %q, want %q", c.args, code, errOut, c.want)
		}
	}
	e := fakeProject(t)
	os.WriteFile(e.conf, []byte("backend = vm\n"), 0o600)
	_, err := plainOut(t, func() error { return setup(e.ctx, []string{"-m", e.p.Dir, "cpus=2"}) })
	if err == nil || !strings.Contains(err.Error(), "a string goes in quotes") || !strings.Contains(err.Error(), "without KEY=VALUE asks them anew") {
		t.Errorf("broken file: %v", err)
	}
	if b, _ := os.ReadFile(e.conf); string(b) != "backend = vm\n" {
		t.Errorf("broken file overwritten: %q", b)
	}
}

func TestSplitPairs(t *testing.T) {
	rest, pairs := splitPairs([]string{"app", "cpus=4", "--help", "./a=b", "features=docker,mise"})
	if !slices.Equal(rest, []string{"app", "--help", "./a=b"}) || !slices.Equal(pairs, []string{"cpus=4", "features=docker,mise"}) {
		t.Errorf("%q %q", rest, pairs)
	}
	if _, pairs := splitPairs([]string{"app"}); pairs != nil {
		t.Errorf("no pairs: %q", pairs)
	}
}

// setup completes KEY= for keys not yet given, values after KEY= and
// after a list's commas, and directories.
func TestSetupCompletion(t *testing.T) {
	isolatedProject(t)
	if c := findComp(t, compCommands(), "setup"); c.dynamic != "internal complete setup" {
		t.Errorf("setup completes by %q", c.dynamic)
	}
	words := func(ws ...string) []string {
		var b strings.Builder
		setupComplete(t.Context(), &b, ws)
		var out []string
		for _, l := range strings.Split(strings.TrimSpace(b.String()), "\n") {
			if w, _, _ := strings.Cut(l, "\t"); w != "" {
				out = append(out, w)
			}
		}
		return out
	}
	if got := words("cp"); !slices.Equal(got, []string{"cpus="}) {
		t.Errorf("cp: %q", got)
	}
	if got := words("cpus=4", "c"); !slices.Equal(got, []string{"clone=", "clipboard="}) {
		t.Errorf("after cpus=4: %q", got)
	}
	if got := words("network="); !slices.Equal(got, []string{"network=all", "network=internet", "network=filtered", "network=closed", "network=internet-until-stop", "network=all-until-stop"}) {
		t.Errorf("network=: %q", got)
	}
	if got := words("clipboard=q"); !slices.Equal(got, []string{"clipboard=quiet"}) {
		t.Errorf("clipboard=q: %q", got)
	}
	if got := words("sudo="); !slices.Equal(got, []string{"sudo=true", "sudo=false"}) {
		t.Errorf("sudo=: %q", got)
	}
	got := words("features=")
	if !slices.Contains(got, "features=docker") || !slices.Contains(got, "features=none") {
		t.Errorf("features=: %q", got)
	}
	got = words("features=docker,")
	if slices.Contains(got, "features=docker,docker") || !slices.Contains(got, "features=docker,mise") || slices.Contains(got, "features=docker,none") {
		t.Errorf("features=docker,: %q", got)
	}
	if got := words("--"); !slices.Equal(got, []string{"--from", "--save", "--yes", "--machine", "--help"}) {
		t.Errorf("--: %q", got)
	}
	// -m with a path-like word: the shell completes directories (pathCands).
	for _, cur := range []string{"/tmp/", "./", "~/sr"} {
		var b strings.Builder
		setupComplete(t.Context(), &b, []string{"-m", cur})
		if got := b.String(); got != "\tdirs\n" {
			t.Errorf("%s: %q", cur, got)
		}
	}
	h := settings.DetectHost()
	if got := words("memory="); len(got) == 0 || got[len(got)-1] != "memory="+settings.KeyValues(h, "memory")[len(got)-1] {
		t.Errorf("memory=: %q", got)
	}
	if got := words("disk=1"); !slices.Equal(got, []string{"disk=100G", "disk=150G"}) {
		t.Errorf("disk=1: %q", got)
	}
}

// Sizes offer the saved value first, marked current, and not twice.
func TestSetupCompletionCurrent(t *testing.T) {
	keys := []kvKey{{name: "memory", values: func() []string { return []string{"2G", "4G", "8G"} }, current: func() string { return "4G" }}}
	if got := kvCands("memory=", nil, keys); !slices.Equal(got, []cand{{"memory=4G", "current"}, {"memory=2G", ""}, {"memory=8G", ""}}) {
		t.Errorf("kvCands: %q", got)
	}
	p := isolatedProject(t)
	lines := func(ws ...string) []string {
		var b strings.Builder
		setupComplete(t.Context(), &b, ws)
		return strings.Split(strings.TrimSpace(b.String()), "\n")
	}
	if got := lines(p.Dir, "memory="); strings.HasSuffix(got[0], "current") {
		t.Errorf("no settings: %q", got)
	}
	path, err := p.SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	s := settings.Defaults(settings.Host{CPUs: 4, MemMiB: 16384, VMs: true})
	s.Backend, s.CPUs, s.MemMiB, s.DiskGiB = "vm", 3, 4096, 120
	if !engine.CanQEMU() {
		// A container has no sizes, so none are offered.
		s.Backend = engine.BackendContainer
	}
	if err := s.Save(path, p.Dir); err != nil {
		t.Fatal(err)
	}
	if got := savedSettings(t.Context(), p.Dir); got == nil || got.Backend != s.Backend {
		t.Fatalf("savedSettings: %+v", got)
	}
	if s.Backend == engine.BackendContainer {
		if got := lines(p.Dir, "cpus="); strings.HasSuffix(got[0], "current") {
			t.Errorf("container cpus=: %q", got)
		}
		t.Skip("no VMs on this host: the current sizes of a vm untested")
	}
	for key, want := range map[string]string{"cpus": "3", "memory": "4G", "disk": "120G"} {
		got := lines(p.Dir, key+"=")
		if len(got) < 2 || got[0] != key+"="+want+"\tcurrent" {
			t.Errorf("%s=: %q", key, got)
		}
		if n := slices.IndexFunc(got[1:], func(l string) bool { return strings.HasPrefix(l, key+"="+want+"\t") }); n >= 0 {
			t.Errorf("%s=: %s twice: %q", key, want, got)
		}
	}
	if got := lines(p.Dir, "memory=1"); slices.ContainsFunc(got, func(l string) bool { return strings.HasSuffix(l, "current") }) {
		t.Errorf("memory=1 offers the current 4G: %q", got)
	}
}

// The shell scripts take KEY=VALUE candidates whole; bash, which splits
// words at =, gets the part after the last = (or comma).
func TestKVCompletionShells(t *testing.T) {
	needBash4(t)
	dir := t.TempDir()
	old := compExe
	t.Cleanup(func() { compExe = old })
	compExe = filepath.Join(dir, "vmchamp")
	os.WriteFile(compExe, []byte(`#!/bin/sh
[ "$1 $2 $3" = 'internal complete setup' ] || exit 1
shift 3
echo "$*" >>`+dir+`/words
for w; do last=$w; done
case "$last" in
cpus=*) printf 'cpus=2\ncpus=4\n' ;;
features=*) printf 'features=docker,mise\n' ;;
memory=*) printf 'memory=4G\tcurrent\nmemory=2G\nmemory=12G\n' ;;
disk=1*) printf 'disk=100G\ndisk=150G\n' ;;
*) printf 'cpus=\tthe CPUs\n' ;;
esac
`), 0o755)
	cmds := []compCommand{{name: "setup", summary: "settings", dynamic: "internal complete setup"}}
	var b strings.Builder
	if err := bashCompletion(&b, cmds); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ line, words, want string }{
		{"vmchamp setup cp", "(vmchamp setup cp)", "[cpus=]"},
		{"vmchamp setup cpus=", "(vmchamp setup cpus =)", "[2][4]"},
		{"vmchamp setup app cpus=4 features=docker,m", "(vmchamp setup app cpus = 4 features = docker,m)", "[docker,mise]"},
		{"vmchamp setup memory=", "(vmchamp setup memory =)", "[4G   (current)][2G][12G]"},
		{"vmchamp setup disk=1", "(vmchamp setup disk = 1)", "[100G][150G]"},
	} {
		out, err := exec.Command("bash", "--norc", "--noprofile", "-c", b.String()+`
COMP_LINE='`+c.line+`'; COMP_POINT=${#COMP_LINE}
COMP_WORDS=`+c.words+`; COMP_CWORD=$((${#COMP_WORDS[@]} - 1))
_vmchamp; printf '[%s]' "${COMPREPLY[@]}"`).CombinedOutput()
		if err != nil || string(out) != c.want {
			t.Errorf("bash %q: %v %q, want %q", c.line, err, out, c.want)
		}
	}
	words, _ := os.ReadFile(filepath.Join(dir, "words"))
	if string(words) != "cp\ncpus=\napp cpus=4 features=docker,m\nmemory=\ndisk=1\n" {
		t.Errorf("bash gave %q", words)
	}
	if fish, err := exec.LookPath("fish"); err == nil {
		b.Reset()
		fishCompletion(&b, cmds)
		script := filepath.Join(dir, "v.fish")
		os.WriteFile(script, []byte(b.String()), 0o644)
		out, err := exec.Command(fish, "--no-config", "-c", "source $argv[1]; complete -C $argv[2]", script, "vmchamp setup cpus=").CombinedOutput()
		if err != nil || !strings.Contains(string(out), "cpus=4") {
			t.Errorf("fish: %v %q", err, out)
		}
		// fish keeps vmchamp's order.
		out, err = exec.Command(fish, "--no-config", "-c", "source $argv[1]; complete -C $argv[2]", script, "vmchamp setup memory=").CombinedOutput()
		if err != nil || string(out) != "memory=4G\tcurrent\nmemory=2G\nmemory=12G\n" {
			t.Errorf("fish memory=: %v %q", err, out)
		}
	}
	// zsh: candidates whole, no space after one ending in =.
	b.Reset()
	zshCompletion(&b, cmds)
	for _, want := range []string{"_vmchamp_dynamic " + dynamicCommand("internal complete setup") + " && ret=0", "== *[:/=] ]]; then nos+="} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("zsh: no %q in:\n%s", want, b.String())
		}
	}
	// A real zsh: memory= offers the current value first; disk=1 filters.
	got := zshComplete(t, cmds, "source", "", "vmchamp setup memory=", "vmchamp setup disk=1")
	checkHits(t, "zsh memory=", got[0], "memory=4G   -- current", "")
	checkHits(t, "zsh memory=", got[0], "memory=12G", "memory=8G")
	checkHits(t, "zsh disk=1", got[1], "disk=150G", "memory")
}
