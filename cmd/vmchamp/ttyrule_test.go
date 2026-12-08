package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// fakeTerminal makes canAsk say there is a terminal (or not) for the
// rest of the test.
func fakeTerminal(t *testing.T, yes bool) {
	t.Helper()
	old := canAsk
	canAsk = func() bool { return yes }
	t.Cleanup(func() { canAsk = old })
}

// fakeSession records start's ssh sessions (sessionExec) for the rest
// of the test, instead of becoming ssh.
func fakeSession(t *testing.T) *[]string {
	t.Helper()
	var aliases []string
	old := sessionExec
	sessionExec = func(conf, alias string, scratch bool) error {
		aliases = append(aliases, alias)
		return nil
	}
	t.Cleanup(func() { sessionExec = old })
	return &aliases
}

// Without a terminal, plain start (and scratch) refuses before it does
// anything, naming --detach, instead of skipping the session on its
// own; --detach starts the machine without a session, also in a
// terminal; in a terminal, without --detach, start opens it.
func TestStartDetach(t *testing.T) {
	e := fakeProject(t) // started with --detach, no terminal
	sessions := fakeSession(t)
	name, dir := e.p.Name, e.p.Dir
	e.vm.set(e.p.VM(), func(m *engine.Machine) { m.State = "exited" })

	for _, args := range [][]string{{dir}, {"-y", dir}} {
		out, err := plainOut(t, func() error { return start(e.ctx, args) })
		if err == nil || !strings.Contains(err.Error(), "start opens an ssh session, and there is no terminal for it: pass --detach") {
			t.Errorf("start %q, no terminal: %v\n%s", args, err, out)
		}
		if m, _ := e.vm.VM(e.ctx, io.Discard, e.p.VM()); m == nil || m.Running() {
			t.Errorf("start %q, no terminal: the machine started: %+v", args, m)
		}
	}
	if err := scratch(e.ctx, []string{"toy"}); err == nil || !strings.Contains(err.Error(), "scratch opens an ssh session, and there is no terminal for it: pass --detach") {
		t.Errorf("scratch, no terminal: %v", err)
	}
	if len(*sessions) > 0 {
		t.Errorf("no terminal: sessions %q", *sessions)
	}

	// -d without a terminal: started, the ready line, no session.
	out := e.run(t, start, "-d", dir)
	wantSaid(t, "-d", out, name+": starting the machine", name+"  ready in ")
	if len(*sessions) > 0 {
		t.Errorf("-d: sessions %q", *sessions)
	}

	fakeTerminal(t, true)
	e.run(t, start, "--detach", dir)
	if len(*sessions) > 0 {
		t.Errorf("--detach in a terminal: sessions %q", *sessions)
	}
	e.run(t, start, dir)
	if len(*sessions) != 1 || (*sessions)[0] != runcfg.Alias(name) {
		t.Errorf("in a terminal: sessions %q, want one into %s", *sessions, name)
	}
}

// The 7-day question (an old base image): without a terminal start does
// not go on with the old one silently, it refuses naming --yes; --yes
// rebuilds without asking; a running machine only gets the hint.
func TestOfferRebuildNoTerminal(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const eng, ref = "docker:7e1c", "vmchamp-base:abc"
	built := time.Now().Add(-9 * 24 * time.Hour).UTC().Format(time.RFC3339)
	if err := engine.SetBase(eng, ref, engine.Base{ID: "img1", Built: built}, false); err != nil {
		t.Fatal(err)
	}
	fakeTerminal(t, false)
	p := project.Scratch("old")
	s := &settings.Settings{Backend: engine.BackendContainer, Distro: "debian"}
	m := &engine.Machine{Name: p.VM(), State: "exited", Backend: engine.BackendContainer, Labels: map[string]string{engineLabel: eng}}
	task := ui.NewLineTask("old", time.Now(), io.Discard, io.Discard)
	defer task.Stop()
	built0 := 0
	cli := func() (*engineConn, error) { built0++; return nil, errors.New("no engine here") }

	_, err := offerRebuild(context.Background(), task, cli, p, s, ref, m, false)
	if err == nil || !strings.Contains(err.Error(), "start would ask: The image was built 9d ago. Rebuild it now with fresh packages?") ||
		!strings.Contains(err.Error(), "pass --yes") || built0 != 0 {
		t.Errorf("no terminal: %v, %d builds", err, built0)
	}
	// --yes: it builds (here: it connects, which fails).
	if _, err := offerRebuild(context.Background(), task, cli, p, s, ref, m, true); err == nil || !strings.Contains(err.Error(), "no engine here") || built0 != 1 {
		t.Errorf("--yes: %v, %d builds", err, built0)
	}
	// Running: a hint only, whatever the terminal.
	m.State = "running"
	if fresh, err := offerRebuild(context.Background(), task, cli, p, s, ref, m, false); fresh != "" || err != nil || built0 != 1 {
		t.Errorf("running: %q %v, %d builds", fresh, err, built0)
	}
}

// A stopped machine that is outdated: without a terminal start does not
// keep it silently (nor replace it), it refuses naming --yes; --yes
// replaces it without asking.
func TestStartYesReplaces(t *testing.T) {
	e := fakeProject(t)
	name, dir := e.p.Name, e.p.Dir
	e.vm.set(e.p.VM(), func(m *engine.Machine) {
		m.State = "exited"
		m.Labels[plan.HashLabel] = "older"
	})
	out, err := plainOut(t, func() error { return start(e.ctx, []string{"--detach", dir}) })
	if err == nil || !strings.Contains(err.Error(), "start would ask: "+name+" is outdated (a feature's manifest or the base changed). Replace it?") ||
		!strings.Contains(err.Error(), "pass --yes") {
		t.Errorf("no terminal: %v\n%s", err, out)
	}
	if m, _ := e.vm.VM(e.ctx, io.Discard, e.p.VM()); m == nil || m.Running() || m.Labels[plan.HashLabel] != "older" {
		t.Fatalf("no terminal: the machine changed: %+v", m)
	}

	out = e.run(t, start, "--detach", "--yes", dir)
	wantSaid(t, "--yes", out, name+": removing the old machine", name+": creating the machine", name+"  ready in ")
	if m, _ := e.vm.VM(e.ctx, io.Discard, e.p.VM()); m == nil || !m.Running() || m.Labels[plan.HashLabel] == "older" {
		t.Errorf("--yes: not replaced: %+v", m)
	}
}
