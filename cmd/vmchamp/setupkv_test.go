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

// fakeNetdSwitch makes the running machines of e switch their network
// at once (netdSwitch), as their netd would.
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

// setup network=MODE is vmchamp network MODE: saved, and the running
// machine switches at once.
func TestSetupNetworkPair(t *testing.T) {
	e := fakeProject(t)
	fakeNetdSwitch(t, e)
	out := e.run(t, setup, "network="+engine.NetInternet, e.p.Dir)
	wantSaid(t, "setup network=internet", out, e.p.Name+"  network all → internet, applied now")
	if s, err := settings.Load(e.conf); err != nil || s.Network != engine.NetInternet {
		t.Errorf("saved: %+v, %v", s, err)
	}
}

// setup KEY=VALUE… without a terminal: the keys saved as the form's
// save does, a new network mode applied to the running machine at
// once, then what applies the rest; the file's other keys stay.
func TestSetupPairs(t *testing.T) {
	e := fakeProject(t)
	fakeNetdSwitch(t, e)
	before, err := settings.Load(e.conf)
	if err != nil {
		t.Fatal(err)
	}
	out := e.run(t, setup, e.p.Dir, "ssh_agent=true", "network="+engine.NetFiltered, "clipboard=no")
	wantSaid(t, "setup pairs", out, "network all → filtered, applied now", e.p.Name+"  settings saved")
	s, err := settings.Load(e.conf)
	if err != nil || !s.SSHAgent || s.Network != engine.NetFiltered || s.Clipboard != settings.ClipboardNo || s.Backend != before.Backend {
		t.Errorf("saved: %+v, %v", s, err)
	}
	b, _ := os.ReadFile(e.conf)
	if !strings.HasPrefix(string(b), "# vmchamp setup for "+e.p.Dir+"; change it with: vmchamp setup\n") || !strings.Contains(string(b), "\nssh_agent = true\n") {
		t.Errorf("file:\n%s", b)
	}

	// A bad value: nothing saved, the error says what is wrong.
	_, err = plainOut(t, func() error { return setup(e.ctx, []string{e.p.Dir, "ssh_agent=false", "network=wifi"}) })
	if err == nil || !strings.Contains(err.Error(), `network: "wifi" is not a network: all, internet, filtered`) {
		t.Errorf("network=wifi: %v", err)
	}
	if again, _ := os.ReadFile(e.conf); string(again) != string(b) {
		t.Errorf("changed by a refused setup:\n%s", again)
	}
}

// Unknown keys and keys given twice are usage errors, before anything
// else; a broken settings file is not overwritten by KEY=VALUE.
func TestSetupPairsRefused(t *testing.T) {
	isolatedProject(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"setup", "cores=4"}, `unknown key "cores": the keys are name, distro, backend, cpus, memory, disk, nested, balloon, network, features, ssh_agent, clone, sudo, clipboard, git_name, git_email`},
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
	_, err := plainOut(t, func() error { return setup(e.ctx, []string{e.p.Dir, "cpus=2"}) })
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

// The completion of setup: KEY= for the keys not given yet, a key's
// values after KEY=, a list's after its commas; directories for a path.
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
	if got := words("network="); !slices.Equal(got, []string{"network=all", "network=internet", "network=filtered", "network=closed"}) {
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
	if got := words("--"); !slices.Equal(got, []string{"--help"}) {
		t.Errorf("--: %q", got)
	}
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	os.Mkdir(filepath.Join(dir, ".hidden"), 0o755)
	os.WriteFile(filepath.Join(dir, "file"), nil, 0o644)
	if got := words(dir + "/"); !slices.Equal(got, []string{dir + "/sub/"}) {
		t.Errorf("dir: %q", got)
	}
}

// The scripts hand setup's words to vmchamp internal complete setup and
// take KEY=VALUE candidates whole: bash, which splits a word at =, gets
// what follows the last = of the word; a list after a comma too.
func TestKVCompletionShells(t *testing.T) {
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
	if string(words) != "cp\ncpus=\napp cpus=4 features=docker,m\n" {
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
	}
	// zsh: the candidates whole, one ending in = without a space after it.
	b.Reset()
	zshCompletion(&b, cmds)
	for _, want := range []string{"_vmchamp_dynamic " + dynamicCommand("internal complete setup") + " && ret=0", "== *[:/=] ]]; then nos+="} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("zsh: no %q in:\n%s", want, b.String())
		}
	}
}
