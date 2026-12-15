package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// otherSetups is this run as the setup with VMCHAMP_DIR <tmp>/b, on fake
// backends that hold machines of other setups of the same user: the
// default setup's login machine auth (no label) and setup a's (both
// running containers), a's vm web, and a "twin": a container with the
// very name this setup's auth has, labelled as a's (no engine has two of
// one name; the label alone must keep it out). It returns the home, the
// backends and the twin's name.
func otherSetups(t *testing.T) (home string, vm, ctr *cmdBackend, twin string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "none.sock"))
	vm, ctr = fakeBackends(t, 0)

	t.Setenv("VMCHAMP_DIR", filepath.Join(home, "a"))
	a := engine.SetupValue()
	aAuth, aWeb := project.Scratch("auth").VM(), project.At("/src/web").VM()
	t.Setenv("VMCHAMP_DIR", filepath.Join(home, "b"))
	twin = project.Scratch("auth").VM()
	if a == "" || a == engine.SetupValue() || aAuth == twin || aAuth == "vmchamp-auth" {
		t.Fatalf("setups a and b: %q, %q; their auth: %s, %s", a, engine.SetupValue(), aAuth, twin)
	}
	scratch := func(setup string) map[string]string {
		l := map[string]string{engine.ScratchLabel: "true"}
		if setup != "" {
			l[engine.SetupLabel] = setup
		}
		return l
	}
	for name, l := range map[string]map[string]string{"vmchamp-auth": scratch(""), aAuth: scratch(a), twin: scratch(a)} {
		ctr.ms[name] = &engine.Machine{Name: name, State: "running", Labels: l, Backend: engine.BackendContainer}
	}
	vm.ms[aWeb] = &engine.Machine{Name: aWeb, State: "running", Backend: engine.BackendVM,
		Labels: map[string]string{engine.ProjectLabel: "/src/web", engine.SetupLabel: a}}
	return home, vm, ctr, twin
}

// A setup sees none of the machines other setups have on the same engine
// (or in the same cache dir): not in the list ls, status, auth, mounts,
// askrule and the completions use, not by name, and neither self
// uninstall nor rm takes one. Security: a second setup used to start, log
// in to and remove the first one's login machine.
func TestOtherSetupsMachinesUntouched(t *testing.T) {
	home, vm, ctr, twin := otherSetups(t)
	ctx := context.Background()
	before := len(ctr.ms) + len(vm.ms)

	ms, err, cerr := installedMachines(ctx)
	if err != nil || cerr != nil || len(ms) != 0 {
		t.Fatalf("installedMachines: %v (%v, %v), want none: all are other setups'", ms, err, cerr)
	}
	if got := lsMachines(ms, false); len(got) != 0 {
		t.Errorf("unattended ls: %+v", got)
	}

	// By name: the twin is refused as taken, never returned.
	p := project.Scratch("auth")
	m, err := ownVM(ctx, p, io.Discard)
	var taken *takenError
	if m != nil || !errors.As(err, &taken) || !strings.Contains(err.Error(), "another vmchamp setup") {
		t.Errorf("ownVM of this setup's auth with a twin of another setup: %+v, %v", m, err)
	}

	// self uninstall: no machine to stop or remove.
	pl, err := planUninstall(ctx, home, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.machines) != 0 || len(pl.running) != 0 {
		t.Errorf("self uninstall takes %v (running %v)", pl.machines, pl.running)
	}

	// rm -m auth --yes: this setup has no such machine; the others' stay.
	if err := rmOne(ctx, p, home, true, true); err != nil {
		t.Errorf("rm: %v", err)
	}
	if n := len(ctr.ms) + len(vm.ms); n != before {
		t.Errorf("rm removed a machine of another setup: %d of %d left", n, before)
	}
	if _, ok := ctr.ms[twin]; !ok {
		t.Error("rm removed the twin")
	}
}

// Leftovers go by this setup's machines only: its stale ssh entry of auth
// is one although other setups have a machine auth, and every path lies in
// this setup's own dirs.
func TestLeftoversIgnoreOtherSetups(t *testing.T) {
	home, _, _, _ := otherSetups(t)
	ctx := context.Background()
	cfg, err := project.ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	s := runcfg.SetupOf(home, cfg)
	if err := s.MkDir(cfg); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(s.Dir, "auth.conf")
	if err := os.WriteFile(entry, []byte("Host "+s.Alias("auth")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The default setup's entry of its auth: never this setup's leftover.
	if err := os.WriteFile(filepath.Join(runcfg.SSHDir(home), "auth.conf"), []byte("Host auth.vmchamp\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ms, merr, _ := installedMachines(ctx)
	ls := check.FindLeftovers(&check.Env{Ctx: ctx, Home: home, Machines: ms, MachinesErr: merr}, true)
	found := false
	for _, l := range ls {
		for _, path := range l.Paths {
			if path == entry {
				found = true
			}
			if !strings.HasPrefix(path, filepath.Join(home, "b")+"/") && !strings.HasPrefix(path, s.Dir+"/") {
				t.Errorf("leftover %s (%s) has %s, outside this setup", l.Label, l.Kind, path)
			}
		}
	}
	if !found {
		t.Errorf("this setup's stale ssh entry is no leftover (another setup's machine auth hides it): %+v", ls)
	}
}
