package main

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The builder vm is vmchamp's own: -m vmchamp-builder is refused with
// one line naming self repair and self status, scratch, name= and fork
// never make a machine of that name.
func TestBuilderNameRefused(t *testing.T) {
	e := fakeProject(t)
	B := project.BuilderName
	cmds := map[string]func() error{
		"start":   func() error { return start(e.ctx, []string{"-m", B, "--detach"}) },
		"scratch": func() error { return scratch(e.ctx, []string{"-m", B, "--detach"}) },
		"stop":    func() error { return stop(e.ctx, []string{"-m", B}) },
		"setup":   func() error { return setup(e.ctx, []string{"-m", B, "network=internet"}) },
		"rm":      func() error { return rm(e.ctx, []string{"-m", B, "--yes"}) },
		"logs":    func() error { return logs(e.ctx, []string{"-m", B}) },
	}
	for name, cmd := range cmds {
		err := cmd()
		if !errors.Is(err, errBuilderManaged) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		what, fix := ui.SplitFix(err.Error())
		if what != B+" is the builder vm, vmchamp manages it" || fix != "vmchamp self repair · removes it, vmchamp self status shows it" {
			t.Errorf("%s: %q / %q", name, what, fix)
		}
	}
	var s settings.Settings
	if err := s.Set(settings.Host{}, "name", B); err == nil {
		t.Error("name=vmchamp-builder set")
	}
	if _, err := forkPlace(&fork.Manifest{Name: B, Scratch: true}, t.TempDir(), func() ([]engine.Machine, error) { return nil, nil }); err == nil {
		t.Error("fork made a scratch machine vmchamp-builder")
	}
}

// defaultSetup makes this test's setup the default one (no VMCHAMP_DIR,
// ~/.config/vmchamp): its machines are vmchamp-NAME.
func defaultSetup(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	for _, x := range []string{project.DirEnv, "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(x, "")
	}
	if project.SetupID() != "" {
		t.Fatalf("not the default setup: %q", project.SetupID())
	}
}

// In the default setup a project or scratch machine named builder would
// get the machine name vmchamp-builder, whose runtime dir is the builder
// vm's (and builder-bootstrap the bootstrap VM's): refused, with the fix.
// rm still reaches one made before; setup name= takes a directory off it.
func TestBuilderMachineNameReserved(t *testing.T) {
	e := fakeProject(t)
	defaultSetup(t)
	for _, n := range []string{"builder", "builder-bootstrap"} {
		// A scratch machine of that name made before (its settings).
		conf, err := project.Scratch(n).SettingsFile()
		if err != nil {
			t.Fatal(err)
		}
		os.MkdirAll(filepath.Dir(conf), 0o700)
		if err := os.WriteFile(conf, []byte("backend = \"vm\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := targetOf(e.ctx, n, targetOpts{}); err == nil || !strings.HasSuffix(ui.Plain(err.Error()), ": vmchamp scratch -m NAME · another name") ||
			!strings.Contains(err.Error(), "the name "+n+" gives the machine vmchamp-"+n) {
			t.Errorf("scratch %s: %v", n, err)
		}
		if err := scratch(e.ctx, []string{"-m", n, "--detach"}); err == nil || !strings.Contains(err.Error(), "vmchamp-"+n) {
			t.Errorf("vmchamp scratch -m %s: %v", n, err)
		}
		if p, err := targetOf(e.ctx, n, targetOpts{reserved: true}); err != nil || p.Name != n {
			t.Errorf("rm -m %s: %+v %v", n, p, err)
		}
		var s settings.Settings
		if err := s.Set(settings.Host{}, "name", n); err == nil {
			t.Errorf("name=%s set", n)
		}
	}
	dir := filepath.Join(t.TempDir(), "builder")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := target(e.ctx, dir); err == nil || !strings.Contains(ui.Plain(err.Error()), "the name builder gives the machine vmchamp-builder, the name of the builder vm: vmchamp setup -m "+dir+" name=NAME") {
		t.Errorf("a directory builder: %v", err)
	}
	if p, err := targetOf(e.ctx, dir, targetOpts{rename: "other"}); err != nil || p.Name != "builder" {
		t.Errorf("setup name=other: %+v %v", p, err)
	}
	// Other names, and the old builder's: the user's.
	for _, n := range []string{"builder-vm", "auth", "mybuilder"} {
		if project.Reserved(n) {
			t.Errorf("%s reserved", n)
		}
	}
}

// self repair lists the builder vm of an earlier vmchamp with its size
// and asks about it alone (after the question for the rest): a no keeps it.
func TestRepairOldBuilder(t *testing.T) {
	ctx := context.Background()
	for _, answer := range []string{"n\nn\n", "n\ny\n"} {
		f := &fakeRepair{}
		env := f.env()
		removed := false
		env.oldBuilder = func() (engine.OldQBuilder, bool) {
			return engine.OldQBuilder{Name: "vmchamp-builder-vm", Running: true, Size: 2 << 30}, !removed
		}
		env.unbuildOld = func(context.Context) error { removed = true; return nil }
		var o strings.Builder
		if err := runRepair(ctx, env, "/home/u", false, true, bufio.NewReader(strings.NewReader(answer)), &o); err != nil {
			t.Fatal(err)
		}
		out := ui.Plain(o.String())
		for _, w := range []string{"old builder vm    vmchamp-builder-vm (2.0 GiB), running · of an earlier vmchamp", "remove the old builder vm vmchamp-builder-vm (2.0 GiB)? [Y/n]"} {
			if !strings.Contains(out, w) {
				t.Errorf("%q: no %q in:\n%s", answer, w, out)
			}
		}
		if removed != (answer == "n\ny\n") {
			t.Errorf("%q: removed %v\n%s", answer, removed, out)
		}
	}
}
