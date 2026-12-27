package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// loginMachineMade is fakeProject with the login machine made as vmchamp
// makes it (internal login-start) and running.
func loginMachineMade(t *testing.T) *fakeEnv {
	t.Helper()
	e := fakeProject(t)
	oldLogin, oldDetach, oldPairs, oldYes := startLogin, detach, startPairs, startYes
	t.Cleanup(func() { startLogin, detach, startPairs, startYes = oldLogin, oldDetach, oldPairs, oldYes })
	p := authProject()
	conf, err := p.SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(conf), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, []byte("name = \"vmchamp-auth\"\nbackend = \"vm\"\ndistro = \"debian\"\ncpus = 1\nmemory = 1024\nnetwork = \"all\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := settings.Load(conf)
	if err != nil || s == nil {
		t.Fatalf("settings: %v", err)
	}
	s.TakeHost(settings.DetectHost())
	b := engine.Base{ID: "sha256:" + strings.Repeat("ab", 32), Built: time.Now().UTC().Format(time.RFC3339), Disk: "d0"}
	if err := engine.SetBase("docker:fake", baseRef(p, s), b, false); err != nil {
		t.Fatal(err)
	}
	if out, err := plainOut(t, func() error { return loginStart(e.ctx, nil) }); err != nil {
		t.Fatalf("login-start: %v\n%s", err, out)
	}
	if m, _ := e.vm.VM(e.ctx, io.Discard, p.VM()); m == nil || !m.Running() {
		t.Fatalf("no login machine: %+v", m)
	}
	return e
}

// Every command of the user refuses the login machine with one line that
// names vmchamp auth and self repair; nothing is done to it. Without the
// refusal start, stop, setup, rm and the others would work on it.
func TestLoginMachineRefused(t *testing.T) {
	e := loginMachineMade(t)
	L := project.LoginName
	cmds := map[string]func() error{
		"start":        func() error { return start(e.ctx, []string{"-m", L, "--detach"}) },
		"scratch":      func() error { return scratch(e.ctx, []string{"-m", L, "--detach"}) },
		"stop":         func() error { return stop(e.ctx, []string{"-m", L}) },
		"setup":        func() error { return setup(e.ctx, []string{"-m", L, "network=internet"}) },
		"rm":           func() error { return rm(e.ctx, []string{"-m", L, "--yes"}) },
		"filter":       func() error { return filter(e.ctx, []string{"-m", L}) },
		"filter add":   func() error { return filter(e.ctx, []string{"add", "-m", L, "allow", "name/https", "example.com"}) },
		"mounts add":   func() error { return mountsCmd(e.ctx, []string{"add", "-m", L, "/tmp"}) },
		"features add": func() error { return features(e.ctx, []string{"add", "-m", L, "jq"}) },
		"auth add":     func() error { return authCmd(e.ctx, []string{"add", "-m", L, "claude"}) },
		"auth rm":      func() error { return authCmd(e.ctx, []string{"rm", "-m", L, "claude"}) },
		"fork":         func() error { return forkCmd(e.ctx, []string{"-m", L, "otherhost:"}) },
		"fork --save":  func() error { return forkCmd(e.ctx, []string{"-m", L, "--save", "/nowhere/x"}) },
		"move":         func() error { return moveCmd(e.ctx, []string{"-m", L, filepath.Join(t.TempDir(), "x")}) },
		"status":       func() error { return status(e.ctx, []string{"-m", L}) },
		"logs":         func() error { return logs(e.ctx, []string{"-m", L}) },
		"pull":         func() error { return pull(e.ctx, []string{"-m", L}) },
	}
	for name, cmd := range cmds {
		err := cmd()
		if !errors.Is(err, errLoginManaged) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		what, fix := ui.SplitFix(err.Error())
		if what != L+" is the login machine of vmchamp auth, vmchamp manages it" || fix != "vmchamp self repair · removes it, vmchamp auth shows it" {
			t.Errorf("%s: %q / %q", name, what, fix)
		}
	}
	m, _ := e.vm.VM(e.ctx, io.Discard, authProject().VM())
	if m == nil || !m.Running() || e.vm.stops != 0 {
		t.Errorf("the login machine: %+v, %d stops", m, e.vm.stops)
	}
	// vmchamp itself reaches it.
	if p, err := targetOf(e.ctx, L, targetOpts{login: true}); err != nil || !p.IsLogin() {
		t.Errorf("internal: %+v %v", p, err)
	}
	if err := loginStop(e.ctx, nil); err != nil {
		t.Errorf("internal login-stop: %v", err)
	}
	if m, _ := e.vm.VM(e.ctx, io.Discard, authProject().VM()); m == nil || m.Running() {
		t.Errorf("after internal login-stop: %+v", m)
	}
}

// The login machine has no ssh entry where ssh reads them, is in no list
// of the user's machines, and its files are not among the projects': no
// leftover of a gone scratch machine.
func TestLoginMachineHidden(t *testing.T) {
	e := loginMachineMade(t)
	p := authProject()
	home, _ := os.UserHomeDir()
	if conf := sshConfigPath(home, p.Name); project.Within(conf, sshSetup(home).Dir) || !project.IsFile(conf) {
		t.Errorf("ssh entry %s (the Include reads %s)", conf, sshSetup(home).Dir)
	}
	if kh := knownHostsPath(home, p.Name); project.Within(kh, sshSetup(home).Dir) {
		t.Errorf("known hosts %s", kh)
	}
	settingsDir, _ := project.SettingsDir()
	homes, _ := project.HomesDir()
	cache, _ := project.ProjectsCacheDir()
	for name, f := range map[string]func() (string, error){
		"settings": p.SettingsFile, "rules": p.RulesFile, "home": p.HomeDir, "custom": p.CustomFile,
		"blocked": p.BlockedFile, "ask": p.AskFile, "mounts": p.MountsFile, "build log": p.BuildLogFile,
		"bridge log": p.BridgeLogFile, "machine lock": p.MachineLockFile,
	} {
		path, err := f()
		if err != nil || project.Within(path, settingsDir) || project.Within(path, homes) || project.Within(path, cache) {
			t.Errorf("%s: %s %v", name, path, err)
		}
	}

	if got := ui.Plain(logsCommand(p, "build")); got != "vmchamp logs --build --auth" {
		t.Errorf("logs hint: %q", got)
	}
	out, err := plainOut(t, func() error { return ls(e.ctx, nil) })
	if err != nil || strings.Contains(out, project.LoginName) {
		t.Errorf("ls: %v\n%s", err, out)
	}
	if cs := machineCands(e.ctx, false); slices.ContainsFunc(cs, func(c cand) bool { return c.word == project.LoginName }) {
		t.Errorf("completion: %+v", cs)
	}
	names, err := logsAll(e.ctx, installedMachines)
	if err != nil || slices.Contains(names, project.LoginName) {
		t.Errorf("logs --all: %q %v", names, err)
	}
	ms, _, _ := installedMachines(e.ctx)
	if n := len(userMachines(ms)); n != len(ms)-1 {
		t.Errorf("userMachines: %d of %d", n, len(ms))
	}
	// Its home with no machine: no leftover, also not for rm --all.
	e.vm.ms = map[string]*engine.Machine{}
	for _, all := range []bool{false, true} {
		for _, l := range check.FindLeftovers(&check.Env{Ctx: e.ctx, Home: home}, all) {
			if strings.Contains(l.Label, project.LoginName) || slices.ContainsFunc(l.Paths, func(s string) bool { return strings.Contains(s, project.LoginName) }) {
				t.Errorf("leftover (all %v): %+v", all, l)
			}
		}
	}
	// self status shows it as vmchamp's own, not as a machine of the user.
	m := engine.Machine{Name: p.VM(), State: "exited", Backend: engine.BackendVM, Labels: map[string]string{engine.ScratchLabel: "true"}}
	s := check.Machines(&check.Env{Machines: []engine.Machine{m}})
	if len(s.Items) != 1 || s.Items[0].Brief != "no machines" {
		t.Errorf("self status, stopped: %+v", s.Items)
	}
	m.State, m.NetdDown = "running", true
	s = check.Machines(&check.Env{Machines: []engine.Machine{m}})
	if len(s.Items) != 2 || s.Items[1].Label != "login machine" || s.Items[1].Status != check.Warn || ui.Plain(s.Items[1].Hint) != "vmchamp self repair · removes it and its logins" {
		t.Errorf("self status, a helper down: %+v", s.Items)
	}
}

// vmchamp-auth is no project's name: a directory of that name is refused
// until setup gives it another (rm still removes its files), scratch and
// name= refuse it, fork never makes it. A directory auth is an ordinary
// project beside the login machine.
func TestLoginNameReserved(t *testing.T) {
	e := loginMachineMade(t)
	dir := filepath.Join(t.TempDir(), project.LoginName)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := target(e.ctx, dir); err == nil || !strings.Contains(ui.Plain(err.Error()), "vmchamp-auth is the login machine of vmchamp auth: vmchamp setup -m "+dir+" name=NAME") {
		t.Errorf("a directory vmchamp-auth: %v", err)
	}
	if _, err := targetOf(e.ctx, dir, targetOpts{rename: project.LoginName}); err == nil {
		t.Error("setup name=vmchamp-auth taken")
	}
	for _, o := range []targetOpts{{rename: "other"}, {reserved: true}} {
		if p, err := targetOf(e.ctx, dir, o); err != nil || p.IsLogin() {
			t.Errorf("%+v: %+v %v", o, p, err)
		}
	}
	var s settings.Settings
	if err := s.Set(settings.Host{}, "name", project.LoginName); err == nil {
		t.Error("name=vmchamp-auth set")
	}
	if _, err := forkPlace(&fork.Manifest{Name: project.LoginName, Scratch: true}, t.TempDir(), func() ([]engine.Machine, error) { return nil, nil }); err == nil {
		t.Error("fork made a scratch machine vmchamp-auth")
	}

	auth := filepath.Join(t.TempDir(), "auth")
	os.Mkdir(auth, 0o755)
	p, err := target(e.ctx, auth)
	if err != nil || p.IsLogin() || p.Name != "auth" || p.VM() == authProject().VM() {
		t.Errorf("a directory auth: %+v %v", p, err)
	}
	if project.Scratch("auth").IsLogin() || project.Scratch("auth").VM() == authProject().VM() {
		t.Error("the scratch machine auth is the login machine")
	}
	if m, err := authMachine(e.ctx, authProject()); err != nil || m == nil {
		t.Errorf("the login machine beside it: %+v %v", m, err)
	}
}

// rm --all removes projects only: the login machine (with its home, also
// when its machine is gone), the builder and the base disks stay.
func TestRmAllKeepsOwn(t *testing.T) {
	e := loginMachineMade(t)
	p := authProject()
	e.vm.ms = map[string]*engine.Machine{} // gone: its home must stay all the same
	old := rmAllMachines
	t.Cleanup(func() { rmAllMachines = old })
	rmAllMachines = func(context.Context, *ui.Task) ([]engine.Machine, bool, error) { return nil, false, nil }
	home, _ := p.HomeDir()
	conf, _ := p.SettingsFile()
	bases, _ := engine.VMBasesDir()
	hostHome, _ := os.UserHomeDir()
	out, err := plainOut(t, func() error { return rmAll(e.ctx, hostHome, false, true) })
	if err != nil {
		t.Fatalf("rm --all: %v\n%s", err, out)
	}
	for _, f := range []string{home, conf, filepath.Join(bases, "d0")} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("rm --all removed %s:\n%s", f, out)
		}
	}
	if strings.Contains(out, "base") || strings.Contains(out, engine.QBuilderName) || strings.Contains(out, project.LoginName) {
		t.Errorf("rm --all said:\n%s", out)
	}
}

// self repair offers the login machine with a question of its own, no by
// default, that names the logins; without a terminal it names it in the
// error. Only yes removes it.
func TestRepairLoginMachine(t *testing.T) {
	f := &fakeRepair{}
	env := f.env()
	removed := 0
	env.login = func(context.Context) (bool, string, []string) {
		return true, "vmchamp-auth · exited · logged in: claude, codex", []string{"claude", "codex"}
	}
	env.unlogin = func(context.Context) error { removed++; return nil }
	run := func(yes, interactive bool, answer string) (string, error) {
		var out strings.Builder
		err := runRepair(context.Background(), env, "/home/u", yes, interactive, bufio.NewReader(strings.NewReader(answer)), &out)
		return ui.Plain(out.String()), err
	}
	q := "remove the login machine vmchamp-auth and the logins in it (claude, codex)? [y/N]"
	out, err := run(false, true, "y\n\n")
	if err != nil || !strings.Contains(out, "login machine") || !strings.Contains(out, q) || removed != 0 {
		t.Errorf("default answer: %v, %d removed\n%s", err, removed, out)
	}
	if _, err := run(false, true, "y\ny\n"); err != nil || removed != 1 {
		t.Errorf("yes: %v, %d removed", err, removed)
	}
	if _, err := run(false, false, ""); err == nil || !strings.Contains(err.Error(), "the login machine vmchamp-auth and the logins in it") || removed != 1 {
		t.Errorf("no terminal: %v, %d removed", err, removed)
	}
	env.login = func(context.Context) (bool, string, []string) { return false, "", nil }
	if out, _ := run(true, false, ""); !strings.Contains(out, "none · vmchamp auth makes it at the first login") || removed != 1 {
		t.Errorf("none:\n%s", out)
	}
}

// The login machine of self repair: its state and logins from the host;
// its removal takes machine, home and settings.
func TestLoginRepairState(t *testing.T) {
	e := loginMachineMade(t)
	ok, detail, logins := loginRepairState(e.ctx)
	if !ok || ui.Plain(detail) != "vmchamp-auth · running · no login" || logins != nil {
		t.Errorf("%v %q %q", ok, detail, logins)
	}
	hostHome, _ := os.UserHomeDir()
	env := hostRepairEnv(hostHome)
	if _, err := plainOut(t, func() error { return env.unlogin(e.ctx) }); err != nil {
		t.Fatal(err)
	}
	p := authProject()
	home, _ := p.HomeDir()
	conf, _ := p.SettingsFile()
	m, _ := e.vm.VM(e.ctx, io.Discard, p.VM())
	if _, err := os.Stat(home); m != nil || !errors.Is(err, os.ErrNotExist) || project.IsFile(conf) {
		t.Errorf("after the removal: %+v, home %v, settings %v", m, err, project.IsFile(conf))
	}
	if ok, _, _ := loginRepairState(e.ctx); ok {
		t.Error("still there after the removal")
	}
}

// A file reached through the home of the login machine is refused as one
// in a home of a machine, and a mount there is one where a machine writes.
func TestLoginHomeWritten(t *testing.T) {
	isolatedProject(t)
	home, err := authProject().HomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if w := machineWrites(context.Background())(filepath.Join(home, "x")); !strings.Contains(w, "the home of the login machine") {
		t.Errorf("machineWrites: %q", w)
	}
}
