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
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// askedBackend is the container backend with answers of its own: at for the
// engine asked by itself (engine.WithEndpoint), all for the listing of all.
type askedBackend struct {
	engine.Backend
	all, at error
}

func (b askedBackend) Machines(ctx context.Context) ([]engine.Machine, error) {
	if engine.HasEndpoint(ctx) {
		return nil, b.at
	}
	return nil, b.all
}

// goneContainer is a container project whose directory is gone; its home stays.
func goneContainer(t *testing.T, more string, all, at error) (home string, conf string, hostHome string) {
	t.Helper()
	e, p := localFork(t, more)
	for _, b := range engine.Registered() {
		if b.Caps().HostEngine {
			t.Cleanup(engine.SwapBackend(askedBackend{b, all, at}))
		}
	}
	t.Chdir(e.home)
	if err := os.RemoveAll(p.Dir); err != nil {
		t.Fatal(err)
	}
	home, _ = p.HomeDir()
	conf, _ = p.SettingsFile()
	return home, conf, e.home
}

func isThere(path string) bool { _, err := os.Lstat(path); return err == nil }

const onPodman = "engine = \"podman\"\nengine_host = \"unix:///run/user/1/podman.sock\"\n"

// While an engine that may have the machine does not answer, nothing of a
// project goes, not even with --yes, and self status names no command for it.
func TestRmLeftoversSilentEngine(t *testing.T) {
	down := errors.New("engine timed out")
	for _, c := range []struct {
		name, more string
		all, at    error
		engine     string
	}{
		{"the host's", "", down, nil, "of this host (engine timed out)"},
		{"the settings'", onPodman, nil, down, "/run/user/1/podman.sock"},
	} {
		t.Run(c.name, func(t *testing.T) {
			home, conf, hostHome := goneContainer(t, c.more, c.all, c.at)
			for what, rm := range map[string]func() error{
				"--leftovers": func() error { return rmLeftovers(t.Context(), nil, hostHome, true, true) },
				"--all": func() error {
					old := rmAllMachines
					defer func() { rmAllMachines = old }()
					rmAllMachines = func(context.Context, *ui.Task) ([]engine.Machine, bool, error) { return nil, c.all != nil, nil }
					return rmAll(t.Context(), hostHome, true, true)
				},
			} {
				out, err := plainOut(t, rm)
				if err != nil || !isThere(home) || !isThere(conf) {
					t.Fatalf("%s: %v, home there %v, settings there %v\n%s", what, err, isThere(home), isThere(conf), out)
				}
				if !strings.Contains(out, "app") || !strings.Contains(out, "not answer") {
					t.Errorf("%s does not say what it kept and why: %s", what, out)
				}
			}
			e := leftoverEnv(t.Context(), hostHome, nil)
			items := check.Leftovers(e).Items
			if len(items) != 1 || items[0].Hint != "" || !strings.Contains(items[0].Detail, "kept app: the engine "+c.engine) {
				t.Errorf("self status: %+v", items)
			}
			var out strings.Builder
			check.Render(&out, []check.Section{{Items: items}}, false)
			if got := ui.Plain(out.String()); strings.Count(out.String(), "\n") != 2 || !strings.Contains(got, "warning: leftovers: kept app: ") || strings.Contains(got, "vmchamp ") {
				t.Errorf("self status prints %q", got)
			}
		})
	}
}

// With every engine answering, a home still goes only after a question.
func TestRmLeftoversAsksForHome(t *testing.T) {
	home, conf, hostHome := goneContainer(t, onPodman, nil, nil)
	find := func() []check.Leftover { return check.FindLeftovers(leftoverEnv(t.Context(), hostHome, nil), false) }
	if err := removeLeftovers(t.Context(), find(), false, false, nil, io.Discard, find); err == nil || !strings.Contains(err.Error(), "--yes") || !isThere(home) {
		t.Fatalf("no terminal: %v, home there %v", err, isThere(home))
	}
	if err := removeLeftovers(t.Context(), find(), false, true, bufio.NewReader(strings.NewReader("n\n")), io.Discard, find); err != nil || !isThere(home) {
		t.Fatalf("no: %v, home there %v", err, isThere(home))
	}
	if err := removeLeftovers(t.Context(), find(), true, false, nil, io.Discard, find); err != nil || isThere(home) || isThere(conf) {
		t.Fatalf("--yes: %v, home there %v, settings there %v", err, isThere(home), isThere(conf))
	}
}

// answerAfter does something while a question waits, then says yes.
type answerAfter struct{ do func() }

func (a *answerAfter) Read(b []byte) (int, error) {
	a.do()
	return copy(b, "y\n"), nil
}

// A project that comes back while the question waits stays, whether the
// leftovers are looked for again or not; so does one another vmchamp works on.
func TestRmLeftoversBack(t *testing.T) {
	old := leftoverLockWait
	leftoverLockWait = 50 * time.Millisecond
	t.Cleanup(func() { leftoverLockWait = old })
	home, conf, hostHome := goneContainer(t, onPodman, nil, nil)
	find := func() []check.Leftover { return check.FindLeftovers(leftoverEnv(t.Context(), hostHome, nil), false) }
	ls := find()
	i := slices.IndexFunc(ls, func(l check.Leftover) bool { return l.Home })
	if i < 0 {
		t.Fatalf("%+v", ls)
	}
	dir := ls[i].Dir
	for _, again := range []func() []check.Leftover{nil, find} {
		in := bufio.NewReader(&answerAfter{func() { os.MkdirAll(dir, 0o755) }})
		if err := removeLeftovers(t.Context(), slices.Clone(ls), false, true, in, io.Discard, again); err != nil || !isThere(home) || !isThere(conf) {
			t.Errorf("back: %v, home there %v, settings there %v", err, isThere(home), isThere(conf))
		}
		os.RemoveAll(dir)
	}
	cache, _ := project.ProjectsCacheDir()
	unlock, err := engine.LockFile(t.Context(), filepath.Join(cache, ls[i].Key+".machine.lock"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	var out strings.Builder
	if err := removeLeftovers(t.Context(), ls, true, false, nil, &out, find); err != nil || !isThere(home) || !strings.Contains(out.String(), "another vmchamp works on it") {
		t.Errorf("locked: %v, home there %v\n%s", err, isThere(home), out.String())
	}
}
