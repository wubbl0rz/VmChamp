package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// rebuildTargets: one base per backend, engine and ref; named distros
// filter; a never-built base is skipped with the reason.
func TestRebuildTargets(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	mk := func(name, distro, backend, tz, engineHost string) rebuildEntry {
		p := project.At("/src/" + name)
		s := &settings.Settings{Distro: distro, Backend: backend, Timezone: tz, Locale: "C.UTF-8"}
		if engineHost != "" {
			s.Engine, s.EngineHost = engine.KindDocker, engineHost
		}
		return rebuildEntry{p: p, s: s}
	}
	es := []rebuildEntry{
		mk("a", "debian", engine.BackendVM, "UTC", ""),
		mk("b", "debian", engine.BackendVM, "UTC", ""),                               // a's base
		mk("c", "debian", engine.BackendContainer, "UTC", ""),                        // a container's base
		mk("d", "debian", engine.BackendVM, "Europe/Berlin", ""),                     // another timezone
		mk("e", "fedora", engine.BackendVM, "UTC", ""),                               // never built
		mk("f", "debian", engine.BackendContainer, "UTC", "unix:///run/podman.sock"), // c's ref, another engine
	}
	never := baseRef(es[4].p, es[4].s)
	recorded := func(ref string) bool { return ref != never }
	ts, skipped := rebuildTargets(es, nil, recorded)
	var got []string
	for _, tg := range ts {
		got = append(got, tg.title()+": "+strings.Join(tg.names, " "))
	}
	want := []string{"debian, vm: a b", "debian, container: c", "debian, vm: d", "debian, container: f"}
	if !slices.Equal(got, want) {
		t.Errorf("targets %q, want %q", got, want)
	}
	if ts[3].endpoint == nil || ts[3].endpoint.Host != "unix:///run/podman.sock" || ts[1].endpoint != nil {
		t.Errorf("engines: %+v %+v", ts[3].endpoint, ts[1].endpoint)
	}
	if !slices.Equal(skipped, []string{"e (its base was not built yet)"}) {
		t.Errorf("skipped %q", skipped)
	}
	ts, skipped = rebuildTargets(es, []string{"fedora"}, recorded)
	if len(ts) != 0 || len(skipped) != 1 {
		t.Errorf("fedora: %d targets, skipped %q", len(ts), skipped)
	}
	ts, _ = rebuildTargets(es, []string{"debian"}, func(string) bool { return true })
	if len(ts) != 4 {
		t.Errorf("debian: %d targets", len(ts))
	}
	ts, _ = rebuildTargets(es, []string{"fedora", "debian"}, func(string) bool { return true })
	if len(ts) != 5 {
		t.Errorf("fedora debian: %d targets", len(ts))
	}
}

// self rebuild takes distros (deduplicated, none means all), rejects
// unknown ones, allows --verbose anywhere and has no --distro flag.
func TestRebuildDistros(t *testing.T) {
	for _, c := range []struct {
		args []string
		want []string
		err  string
	}{
		{nil, nil, ""},
		{[]string{"debian"}, []string{"debian"}, ""},
		{[]string{"debian", "fedora", "debian"}, []string{"debian", "fedora"}, ""},
		{[]string{"fedora", "--verbose", "debian"}, []string{"fedora", "debian"}, ""},
		{[]string{"all"}, nil, `unknown distro "all": debian`},
		{[]string{"debian", "windows"}, nil, `unknown distro "windows": debian`},
	} {
		verbose = false
		got, err := rebuildDistros(parseInterspersed(selfRebuildFlags(), c.args))
		switch {
		case c.err != "" && (err == nil || !strings.HasPrefix(err.Error(), c.err)):
			t.Errorf("%q: error %v, want %q", c.args, err, c.err)
		case c.err == "" && (err != nil || !slices.Equal(got, c.want)):
			t.Errorf("%q: %q, %v; want %q", c.args, got, err, c.want)
		}
		if want := slices.Contains(c.args, "--verbose"); verbose != want {
			t.Errorf("%q: verbose %v", c.args, verbose)
		}
	}
	verbose = false
	if selfRebuildFlags().Lookup("distro") != nil {
		t.Error("self rebuild still has --distro")
	}
}

type fakeRepair struct {
	removed []string
	builder bool
	setups  []runcfg.StaleSetup
}

func (f *fakeRepair) env() repairEnv {
	return repairEnv{
		assets: func(context.Context) (engine.VMAssetsRepair, error) {
			return engine.VMAssetsRepair{Embedded: true, Dir: "/home/u/.cache/vmchamp/vmassets/abc", Replaced: true, Was: "missing"}, nil
		},
		include: func() (runcfg.IncludeState, error) { return runcfg.IncludeLate, nil },
		builder: func() (bool, int64) { return f.builder, 3 << 30 },
		unbuild: func(context.Context) error { f.removed = append(f.removed, "builder"); return nil },
		orphans: func(context.Context) ([]orphanSet, error) {
			return []orphanSet{{engine: "unix:///var/run/docker.sock",
				builds: []engine.OrphanBuild{{ID: "0123456789abcdef"}},
				rm:     func(o engine.OrphanBuild) error { f.removed = append(f.removed, "build "+o.ID); return nil }}}, nil
		},
		leftover: func(context.Context) []check.Leftover {
			return []check.Leftover{{Item: check.Item{Label: "ssh entry gone", Detail: "no machine or project of that name"}, Kind: "ssh entry", Paths: []string{"/x/gone.conf"}}}
		},
		remove:     func(_ context.Context, p string) error { f.removed = append(f.removed, p); return nil },
		usbRules:   func() ([]usb.Spec, string, error) { return nil, "", nil },
		writeRules: func(context.Context, string) error { f.removed = append(f.removed, "usb rules"); return nil },
		usbDevices: func() []usb.Device { return nil },
		setups:     func() []runcfg.StaleSetup { return f.setups },
		dropSetup:  func(s runcfg.StaleSetup) error { f.removed = append(f.removed, "setup "+s.Dir); return nil },
	}
}

// self repair lists other setups that are gone and removes their ssh
// entries and Include lines with the other removals, after the one
// question.
func TestRunRepairStaleSetups(t *testing.T) {
	ctx := context.Background()
	f := &fakeRepair{setups: []runcfg.StaleSetup{
		{Dir: "/home/u/.ssh/vmchamp/setup-0123456789ab", ConfigDir: "/var/tmp/x/config", Included: true, Entries: []string{"a", "b"}},
		{Dir: "/home/u/.ssh/vmchamp/setup-ba9876543210", Included: true},
	}}
	var o strings.Builder
	err := runRepair(ctx, f.env(), "/home/u", false, false, bufio.NewReader(strings.NewReader("")), &o)
	if err == nil || !strings.Contains(err.Error(), "the ssh entries of the removed setup /var/tmp/x/config, the Include line for ~/.ssh/vmchamp/setup-ba9876543210?") {
		t.Errorf("no terminal: %v", err)
	}
	out := ui.Plain(o.String())
	for _, w := range []string{"its setup /var/tmp/x/config is gone: 2 ssh entries, its Include line in ~/.ssh/config",
		"an Include line in ~/.ssh/config for ~/.ssh/vmchamp/setup-ba9876543210, which is gone"} {
		if !strings.Contains(out, w) {
			t.Errorf("no %q in:\n%s", w, out)
		}
	}
	if len(f.removed) != 0 {
		t.Errorf("no terminal removed %q", f.removed)
	}
	o.Reset()
	if err := runRepair(ctx, f.env(), "/home/u", false, true, bufio.NewReader(strings.NewReader("y\n")), &o); err != nil {
		t.Fatal(err)
	}
	want := []string{"build 0123456789abcdef", "/x/gone.conf", "setup /home/u/.ssh/vmchamp/setup-0123456789ab", "setup /home/u/.ssh/vmchamp/setup-ba9876543210"}
	if !slices.Equal(f.removed, want) {
		t.Errorf("y removed %q, want %q", f.removed, want)
	}
	if out := ui.Plain(o.String()); !strings.Contains(out, "removed the ssh entries of the removed setup /var/tmp/x/config") {
		t.Errorf("y:\n%s", out)
	}
}

// self repair fixes the vm tools and the Include at once; the builder,
// build containers and stale ssh entries only after a yes (or --yes);
// without a terminal it names --yes and removes nothing.
func TestRunRepair(t *testing.T) {
	ctx := context.Background()
	run := func(f *fakeRepair, yes, interactive bool, answer string) string {
		t.Helper()
		var out strings.Builder
		if err := runRepair(ctx, f.env(), "/home/u", yes, interactive, bufio.NewReader(strings.NewReader(answer)), &out); err != nil {
			t.Fatal(err)
		}
		return ui.Plain(out.String())
	}
	f := &fakeRepair{builder: true}
	out := run(f, false, true, "n\n")
	for _, w := range []string{"vm tools", "extracted again into ~/.cache/vmchamp/vmassets/abc and checked · it was missing",
		"moved to the top of ~/.ssh/config", "vmchamp-builder", "3.0 GiB", "1 left by a killed build", "0123456789ab",
		"remove the builder vm (3.0 GiB), 1 build container, ssh entry gone?", "nothing removed"} {
		if !strings.Contains(out, w) {
			t.Errorf("no %q in:\n%s", w, out)
		}
	}
	if len(f.removed) != 0 {
		t.Errorf("n removed %q", f.removed)
	}
	f = &fakeRepair{builder: true}
	out = run(f, false, true, "y\n")
	for _, w := range []string{"ssh Include", "removed 1 build container"} {
		if !strings.Contains(out, w) {
			t.Errorf("y: no %q in:\n%s", w, out)
		}
	}
	if want := []string{"builder", "build 0123456789abcdef", "/x/gone.conf"}; !slices.Equal(f.removed, want) {
		t.Errorf("y removed %q, want %q", f.removed, want)
	}
	f = &fakeRepair{}
	var o strings.Builder
	err := runRepair(ctx, f.env(), "/home/u", false, false, bufio.NewReader(strings.NewReader("")), &o)
	if err == nil || !strings.Contains(err.Error(), "no terminal to answer: remove 1 build container, ssh entry gone?") || !strings.Contains(err.Error(), "pass --yes") {
		t.Errorf("no terminal: %v", err)
	}
	if out = ui.Plain(o.String()); len(f.removed) != 0 || !strings.Contains(out, "none · the next vm build sets it up") {
		t.Errorf("no terminal: removed %q\n%s", f.removed, out)
	}
	f = &fakeRepair{}
	run(f, true, false, "")
	if len(f.removed) != 2 {
		t.Errorf("--yes removed %q", f.removed)
	}
	// A failing part does not stop the rest; the error names it.
	f = &fakeRepair{}
	env := f.env()
	env.include = func() (runcfg.IncludeState, error) { return 0, errors.New("read-only") }
	o.Reset()
	err = runRepair(ctx, env, "/home/u", true, false, bufio.NewReader(strings.NewReader("")), &o)
	if err == nil || !strings.Contains(err.Error(), "ssh Include") || len(f.removed) != 2 {
		t.Errorf("failing part: %v, removed %q", err, f.removed)
	}
}

// self rebuild with no machines says so and succeeds.
func TestSelfRebuildNothing(t *testing.T) {
	home := t.TempDir()
	cmd := exec.Command(os.Args[0], "self", "rebuild")
	cmd.Env = append(os.Environ(), "VMCHAMP_TEST_MAIN=1", "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"XDG_CACHE_HOME="+filepath.Join(home, ".cache"), "XDG_DATA_HOME="+filepath.Join(home, ".local", "share"),
		"XDG_STATE_HOME="+filepath.Join(home, ".local", "state"), "VMCHAMP_DIR="+filepath.Join(home, "vmchamp"),
		"DOCKER_HOST=unix://"+filepath.Join(home, "no-docker.sock"))
	cmd.Dir = home
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "nothing rebuilt · no project has a machine\n") {
		t.Errorf("self rebuild: %v\n%s", err, out)
	}
}

func TestIncludeText(t *testing.T) {
	for state, want := range map[runcfg.IncludeState]string{
		runcfg.IncludeTop:     "at the top of ~/.ssh/config",
		runcfg.IncludeMissing: "added at the top of ~/.ssh/config · it was missing",
		runcfg.IncludeLate:    "moved to the top of ~/.ssh/config · it was below a Host line",
	} {
		if got := ui.Plain(includeText(state)); got != want {
			t.Errorf("%v: %q, want %q", state, got, want)
		}
	}
}

// check.RepairKinds never includes a gone project's files: they are the user's.
func TestRepairLeftoverKinds(t *testing.T) {
	if slices.Contains(check.RepairKinds, "gone project") || slices.Contains(check.RepairKinds, "idle project") {
		t.Errorf("repair takes projects' files: %q", check.RepairKinds)
	}
}

// ownDirs: vmchamp's three dirs (VMCHAMP_DIR if set); --keep-homes keeps
// the homes; a dir not named vmchamp is refused.
func TestOwnDirs(t *testing.T) {
	root := t.TempDir()
	t.Setenv("VMCHAMP_DIR", root)
	rm, keep, err := ownDirs(false)
	if err != nil || !slices.Equal(rm, []string{root + "/config", root + "/cache", root + "/data"}) || keep != nil {
		t.Fatalf("VMCHAMP_DIR: %q %q %v", rm, keep, err)
	}
	for _, d := range []string{"data/home/p-1234abcd", "data/keys"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	rm, keep, err = ownDirs(true)
	if err != nil || !slices.Equal(rm, []string{root + "/config", root + "/cache", root + "/data/keys"}) || !slices.Equal(keep, []string{root + "/data/home"}) {
		t.Fatalf("--keep-homes: %q %q %v", rm, keep, err)
	}

	t.Setenv("VMCHAMP_DIR", "")
	x := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(x, "c"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(x, "k"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(x, "d"))
	rm, _, err = ownDirs(false)
	if err != nil || !slices.Equal(rm, []string{x + "/c/vmchamp", x + "/k/vmchamp", x + "/d/vmchamp"}) {
		t.Fatalf("XDG: %q %v", rm, err)
	}
}

// planSSH removes this setup's entries; the dir (and the Include) only if
// no other setup's entries remain.
func TestPlanSSH(t *testing.T) {
	home := t.TempDir()
	settingsDir := t.TempDir()
	ssh := runcfg.SSHDir(home)
	os.MkdirAll(ssh, 0o700)
	for _, f := range []string{"id_ed25519", "id_ed25519.pub", "mine.conf", "mine.known_hosts", "scr.conf"} {
		os.WriteFile(filepath.Join(ssh, f), nil, 0o600)
	}
	os.WriteFile(filepath.Join(settingsDir, "mine-1234abcd.toml"), []byte("backend = \"vm\"\n"), 0o600)
	os.WriteFile(filepath.Join(settingsDir, "x-89abcdef.toml"), []byte("name = \"scr\"\nbackend = \"vm\"\n"), 0o600)
	pl := &uninstallPlan{home: home, ssh: runcfg.SetupOf(home, "")}
	pl.planSSH(settingsDir)
	if !pl.sshDir || len(pl.sshFiles) != 3 {
		t.Errorf("only own: dir %v, files %q", pl.sshDir, pl.sshFiles)
	}
	os.WriteFile(filepath.Join(ssh, "other.conf"), nil, 0o600)
	pl = &uninstallPlan{home: home, ssh: runcfg.SetupOf(home, "")}
	pl.planSSH(settingsDir)
	if pl.sshDir || len(pl.sshFiles) != 3 || !slices.Equal(pl.sshOthers, []string{"other"}) {
		t.Errorf("another setup's: dir %v, files %q, others %q", pl.sshDir, pl.sshFiles, pl.sshOthers)
	}

	// Another setup (VMCHAMP_DIR) has its entries in a subdir: its
	// uninstall takes only that, never the default setup's of the same
	// name; the default's keeps ~/.ssh/vmchamp while the subdir is there.
	os.Remove(filepath.Join(ssh, "other.conf"))
	cfg := filepath.Join(t.TempDir(), "config")
	own := runcfg.SetupOf(home, cfg)
	if err := own.MkDir(cfg); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(own.Dir, "mine.conf"), nil, 0o600)
	pl = &uninstallPlan{home: home, ssh: own}
	pl.planSSH(settingsDir)
	if !pl.sshDir || len(pl.sshFiles) != 1 || filepath.Dir(pl.sshFiles[0]) != own.Dir || pl.sshSetup().Dir != own.Dir {
		t.Errorf("own setup: dir %v, files %q", pl.sshDir, pl.sshFiles)
	}
	pl = &uninstallPlan{home: home, ssh: runcfg.SetupOf(home, "")}
	pl.planSSH(settingsDir)
	if pl.sshDir || !slices.Equal(pl.sshOthers, []string{cfg}) || slices.ContainsFunc(pl.sshFiles, func(f string) bool { return strings.HasPrefix(f, own.Dir) }) {
		t.Errorf("default with another setup's subdir: dir %v, files %q, others %q", pl.sshDir, pl.sshFiles, pl.sshOthers)
	}
}

// Another setup's uninstall planned to take ~/.ssh/vmchamp with the key
// (nothing else used it); while it waited, the default setup's first
// start made an entry there: the removal looks again and keeps the
// entry and the key (audit2 SSH-4).
func TestUninstallSSHRechecks(t *testing.T) {
	t.Setenv("VMCHAMP_DIR", t.TempDir())
	home := t.TempDir()
	ssh := runcfg.SSHDir(home)
	cfg := filepath.Join(t.TempDir(), "config")
	own := runcfg.SetupOf(home, cfg)
	if err := own.MkDir(cfg); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{filepath.Join(ssh, "id_ed25519"), filepath.Join(ssh, "id_ed25519.pub"), filepath.Join(own.Dir, "mine.conf")} {
		os.WriteFile(f, nil, 0o600)
	}
	pl := &uninstallPlan{home: home, ssh: own, machines: []engine.Machine{{Name: project.At("/x/mine").VM()}}}
	pl.planSSH(t.TempDir())
	if !pl.sshDir || !pl.sshKey {
		t.Fatalf("plan: dir %v, key %v", pl.sshDir, pl.sshKey)
	}
	os.WriteFile(filepath.Join(ssh, "foo.conf"), nil, 0o600) // the default setup's start
	if err := pl.remove(context.Background(), io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"foo.conf", "id_ed25519"} {
		if _, err := os.Stat(filepath.Join(ssh, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(own.Dir, "mine.conf")); err == nil {
		t.Error("this setup's own entry kept")
	}
}

// uninstall's list: what goes with sizes, the total, what stays; names a
// cloned repo in a home.
func TestUninstallList(t *testing.T) {
	pl := &uninstallPlan{
		home: "/home/u",
		machines: []engine.Machine{
			{Name: "vmchamp-app", Backend: engine.BackendVM, State: "running"},
			{Name: "vmchamp-web", Backend: engine.BackendContainer, State: "exited"},
		},
		images: []imageSet{{engine: "unix:///var/run/docker.sock",
			imgs: []engine.OwnImage{{ID: "sha256:aaaaaaaaaaaaaaaa", What: "base debian", Size: 500 << 20}, {ID: "sha256:bbbbbbbbbbbbbbbb", What: "features layer", Size: 100 << 20}},
			vols: []string{"vmchamp-boot-1"}}},
		builder:   true,
		builderSz: 2 << 30,
		dirs:      []pathItem{{path: "/home/u/.cache/vmchamp", size: 3 << 30}, {path: "/home/u/.config/vmchamp", size: 4096}},
		clones:    []string{"web-12345678"},
		sshDir:    true,
		sshExists: true,
		include:   true,
		notes:     []string{"this vmchamp itself: rm /usr/local/bin/vmchamp"},
	}
	var plain []string
	for _, l := range pl.lines() {
		plain = append(plain, ui.Plain(l))
	}
	got := strings.Join(plain, "\n")
	want := `this removes:
    2 machines: app (vm, running), web (container)
    image aaaaaaaaaaaa base debian, 500 MiB on unix:///var/run/docker.sock
    image bbbbbbbbbbbb features layer, 100 MiB on unix:///var/run/docker.sock
    1 boot volume on unix:///var/run/docker.sock
    the builder vm vmchamp-builder, 2.0 GiB
    ~/.cache/vmchamp, 3.0 GiB
    ~/.config/vmchamp, 4.0 KiB
    cloned repos in the homes: web-12345678 · push them first, or use --keep-homes
    ~/.ssh/vmchamp (the vmchamp ssh key and entries)
    the Include line in ~/.ssh/config (the file too if nothing else is in it)
    in all about 3.6 GiB
this keeps:
    this vmchamp itself: rm /usr/local/bin/vmchamp`
	if got != want {
		t.Errorf("list:\n%s\nwant:\n%s", got, want)
	}
}

// runUninstall needs --stop for running machines and --yes without a
// terminal; a wrong word removes nothing; the right one removes only the
// dirs, the ssh dir and the Include.
func TestRunUninstall(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	t.Setenv("VMCHAMP_DIR", root)
	home := t.TempDir()
	run := func(pl *uninstallPlan, stop, yes, interactive bool, answer string) (string, error) {
		var out strings.Builder
		err := runUninstall(ctx, pl, stop, yes, interactive, bufio.NewReader(strings.NewReader(answer)), &out)
		return ui.Plain(out.String()), err
	}
	if _, err := run(&uninstallPlan{home: home, running: []string{"app"}}, false, true, true, ""); err == nil || !strings.Contains(err.Error(), "app still runs: vmchamp self uninstall --stop") {
		t.Errorf("running: %v", err)
	}
	if _, err := run(&uninstallPlan{home: home}, false, false, false, ""); err == nil || !strings.Contains(err.Error(), "no terminal to ask: vmchamp self uninstall --yes") {
		t.Errorf("no terminal: %v", err)
	}

	cache := filepath.Join(root, "cache")
	os.MkdirAll(filepath.Join(cache, "vm"), 0o755)
	os.MkdirAll(runcfg.SSHDir(home), 0o700)
	os.WriteFile(filepath.Join(home, "keep.txt"), []byte("mine"), 0o600)
	if _, err := runcfg.EnsureInclude(home, runcfg.IncludeLine); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, ".ssh", "config")
	b, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, append(b, "Host mine\n  User me\n"...), 0o600)
	pl := &uninstallPlan{home: home, dirs: []pathItem{{path: cache}}, sshDir: true, include: true}
	out, err := run(pl, false, false, true, "yes\n")
	if err != nil || !strings.Contains(out, "nothing removed") || !strings.Contains(out, "type uninstall to go on") {
		t.Fatalf("wrong word: %v\n%s", err, out)
	}
	if _, err := os.Stat(cache); err != nil {
		t.Fatal("wrong word removed the cache")
	}
	out, err = run(pl, false, false, true, "uninstall\n")
	if err != nil || !strings.Contains(out, "removed the vmchamp files") {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	for _, p := range []string{cache, runcfg.SSHDir(home), root} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s still there", p)
		}
	}
	if b, _ := os.ReadFile(cfg); string(b) != "Host mine\n  User me\n" {
		t.Errorf("ssh config: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "keep.txt")); string(b) != "mine" {
		t.Error("a file of the home went")
	}
}

// settingsName: the settings' name=, else derived from the key.
func TestSettingsName(t *testing.T) {
	d := t.TempDir()
	a := filepath.Join(d, "proj-1234abcd.conf")
	os.WriteFile(a, []byte("backend = \"vm\"\n"), 0o600)
	b := filepath.Join(d, "x-89abcdef.toml")
	os.WriteFile(b, []byte("# c\nname = \"web\"\n"), 0o600)
	if settingsName(a) != "proj" || settingsName(b) != "web" || settingsName(filepath.Join(d, "my-app-0000aaaa.conf")) != "my-app" {
		t.Errorf("%q %q", settingsName(a), settingsName(b))
	}
}

// self repair lists the guest binaries earlier vmchamp builds unpacked (a
// Mac's) and removes them with the other removals; none: no line.
func TestRunRepairOldGuest(t *testing.T) {
	ctx := context.Background()
	f := &fakeRepair{}
	env := f.env()
	env.oldGuest = func() ([]string, int64, error) { return []string{"/c/guest/a", "/c/guest/b"}, 60 << 20, nil }
	env.rmGuest = func(dirs []string) error { f.removed = append(f.removed, dirs...); return nil }
	var o strings.Builder
	if err := runRepair(ctx, env, "/home/u", false, true, bufio.NewReader(strings.NewReader("y\n")), &o); err != nil {
		t.Fatal(err)
	}
	out := strings.Join(strings.Fields(ui.Plain(o.String())), " ")
	for _, w := range []string{"guest binaries 2 (60.0 MiB) of earlier vmchamp builds", "2 old guest binaries (60.0 MiB)", "removed 2 old guest binaries (60.0 MiB)"} {
		if !strings.Contains(out, w) {
			t.Errorf("no %q in:\n%s", w, out)
		}
	}
	if !slices.Contains(f.removed, "/c/guest/a") || !slices.Contains(f.removed, "/c/guest/b") {
		t.Errorf("removed %q", f.removed)
	}
	env.oldGuest = func() ([]string, int64, error) { return nil, 0, nil }
	o.Reset()
	if err := runRepair(ctx, env, "/home/u", false, true, bufio.NewReader(strings.NewReader("n\n")), &o); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ui.Plain(o.String()), "guest binaries") {
		t.Errorf("a line without any:\n%s", o.String())
	}
}

// self repair lists this setup's older base images no machine uses and
// removes them, layers first, with the other removals after the one
// question; none: a line that says so.
func TestRunRepairOldBases(t *testing.T) {
	ctx := context.Background()
	f := &fakeRepair{}
	env := f.env()
	env.oldBases = func(context.Context) ([]oldBaseSet, error) {
		return []oldBaseSet{{engine: "unix:///var/run/docker.sock", imgs: []engine.OwnImage{
			{ID: "l", Tags: []string{"vmchamp-layer:l"}, Size: 1 << 30, What: "features layer"},
			{ID: "b", Tags: []string{"vmchamp-base:b"}, Size: 2 << 30, What: "base debian"},
		}, rm: func(img engine.OwnImage) error { f.removed = append(f.removed, img.Tags...); return nil }}}, nil
	}
	var o strings.Builder
	if err := runRepair(ctx, env, "/home/u", false, true, bufio.NewReader(strings.NewReader("y\n")), &o); err != nil {
		t.Fatal(err)
	}
	out := strings.Join(strings.Fields(ui.Plain(o.String())), " ")
	for _, w := range []string{"older bases 1 (3.0 GiB) no machine uses · unix:///var/run/docker.sock, of earlier builds of this setup",
		"1 older base image (3.0 GiB)", "removed 1 older base image (3.0 GiB)"} {
		if !strings.Contains(out, w) {
			t.Errorf("no %q in:\n%s", w, out)
		}
	}
	if want := []string{"build 0123456789abcdef", "vmchamp-layer:l", "vmchamp-base:b", "/x/gone.conf"}; !slices.Equal(f.removed, want) {
		t.Errorf("removed %q, want %q", f.removed, want)
	}
	env.oldBases = func(context.Context) ([]oldBaseSet, error) { return nil, nil }
	o.Reset()
	if err := runRepair(ctx, env, "/home/u", false, true, bufio.NewReader(strings.NewReader("n\n")), &o); err != nil {
		t.Fatal(err)
	}
	if out := strings.Join(strings.Fields(ui.Plain(o.String())), " "); !strings.Contains(out, "older bases none no machine uses") {
		t.Errorf("none:\n%s", out)
	}
}
