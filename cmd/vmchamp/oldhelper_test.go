package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// oldHelperSaid is what the helper of vmchamp 0.1.0-beta.2 printed for the
// tool codexauth (the user's report, 2026-12-15).
const oldHelperSaid = "error: unknown tool \"codexauth\"\n  vmchamp internal guest --help"

// guestBinOf makes dir the guest binary dir every vm booted with, and own
// the name of this vmchamp's.
func guestBinOf(t *testing.T, dir, own string) {
	t.Helper()
	oldDir, oldID := machineGuestBin, ownGuestBinID
	machineGuestBin = func(*engine.Machine) string { return dir }
	ownGuestBinID = func(string) (string, error) { return own, nil }
	t.Cleanup(func() { machineGuestBin, ownGuestBinID = oldDir, oldID })
}

// A running vm has another helper when it booted with another binary, a
// container when it was made at another revision; a stopped machine has
// none, and nothing is claimed where it is not known.
func TestOtherHelper(t *testing.T) {
	guestBinOf(t, "/cache/vm/guestbin/aaaa", "bbbb")
	vm := &engine.Machine{State: "running", Backend: engine.BackendVM}
	if !otherHelper(vm) {
		t.Error("a vm that booted with another binary")
	}
	if otherHelper(&engine.Machine{State: "stopped", Backend: engine.BackendVM}) || otherHelper(nil) {
		t.Error("a stopped machine, or none")
	}
	guestBinOf(t, "/cache/vm/guestbin/bbbb", "bbbb")
	if otherHelper(vm) {
		t.Error("a vm that booted with this binary")
	}
	guestBinOf(t, "", "bbbb")
	if otherHelper(vm) {
		t.Error("a vm whose runtime dir names no binary")
	}
	c := &engine.Machine{State: "running", Backend: engine.BackendContainer, Labels: map[string]string{engine.ContainerRevLabel: engine.ContainerRev}}
	if otherHelper(c) {
		t.Error("a container of this revision")
	}
	c.Labels[engine.ContainerRevLabel] = "1"
	if !otherHelper(c) {
		t.Error("a container of an older revision")
	}
}

type baffledBackend struct {
	engine.VMBackend
	said string
	code int
}

func (b baffledBackend) Exec(_ context.Context, _ io.Writer, _ string, o engine.ExecOptions) error {
	io.WriteString(o.Stderr, b.said)
	return &engine.ExecError{Command: o.Command, Code: b.code}
}

// A guest tool call that an older helper does not know says what is the
// matter and the restart, not "unknown tool"; the same answer from this
// vmchamp's own helper, and any other failure, stay as they are.
func TestOldHelperError(t *testing.T) {
	p := isolatedProject(t)
	p.Name = "proj"
	other := true
	old := helperOther
	helperOther = func(context.Context, *project.Project) bool { return other }
	t.Cleanup(func() { helperOther = old })

	run := codexRunner(baffledBackend{said: oldHelperSaid, code: 2}, p)
	err := run(context.Background(), []string{"look"}, nil, io.Discard)
	if !isOtherHelper(err) {
		t.Fatalf("an older helper: %v", err)
	}
	msg := ui.Plain(err.Error())
	if strings.Contains(msg, "unknown tool") || !strings.Contains(msg, "proj was started by another vmchamp version") ||
		!strings.HasSuffix(msg, restartCmd(hereOpt(p))) {
		t.Errorf("message: %s", msg)
	}
	if triesAgain(err, " · ") != "" || triesAgain(errors.New("timeout"), " · ") != " · its bridge tries again" {
		t.Error("triesAgain")
	}
	if a := ui.Plain(authApplies(p, "codex", true, true)); !strings.Contains(a, "after "+restartCmd(hereOpt(p))) || strings.Contains(a, "no restart") {
		t.Errorf("auth add, an older helper: %s", a)
	}
	other = false
	if err = run(context.Background(), []string{"look"}, nil, io.Discard); isOtherHelper(err) || !strings.Contains(err.Error(), "unknown tool") {
		t.Errorf("this vmchamp's helper said it: %v", err)
	}
	other = true
	run = codexRunner(baffledBackend{said: "error: codex: no such file", code: 1}, p)
	if err = run(context.Background(), []string{"look"}, nil, io.Discard); isOtherHelper(err) || !strings.Contains(err.Error(), "no such file") {
		t.Errorf("another failure: %v", err)
	}
	for said, want := range map[string]bool{
		oldHelperSaid: true,
		"error: codexauth: unknown \"ask\": look, install or remove":           true,
		"error: claudeauth wants 1 arguments\n  vmchamp internal guest --help": true,
		"usage: vmchamp internal guest claudeauth look|install|remove":         true,
		"error: Claude Code in it has a login of its own":                      false,
		"": false,
	} {
		if helperBaffled(said) != want {
			t.Errorf("helperBaffled(%q) = %v", said, !want)
		}
	}
}

// A running login machine with the helper of another vmchamp, or of an
// older machine revision, is stopped and started again before a login or
// a renewal uses it; a current one is used as it runs.
func TestLoginMachineRestartsStale(t *testing.T) {
	isolatedProject(t)
	p := authProject()
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Network: engine.NetFiltered})
	oldSelf, oldM, oldStop := vmchampSelf, authMachine, claudeLoginStop
	t.Cleanup(func() { vmchampSelf, authMachine, claudeLoginStop = oldSelf, oldM, oldStop })
	current := map[string]string{engine.ContainerRevLabel: engine.ContainerRev, machineRevLabel: strconv.Itoa(plan.MachineRev)}
	fresh := func() *engine.Machine {
		return &engine.Machine{State: "running", Backend: engine.BackendContainer, Labels: current}
	}
	var m *engine.Machine
	var did []string
	claudeLoginStop = func(context.Context) error {
		did = append(did, "stop")
		m = &engine.Machine{State: "exited", Backend: engine.BackendContainer}
		return nil
	}
	vmchampSelf = func(_ context.Context, args ...string) error {
		did = append(did, strings.Join(args, " "))
		m = fresh()
		return nil
	}
	authMachine = func(context.Context, *project.Project) (*engine.Machine, error) { return m, nil }
	want := []string{"stop", "internal login-start"}
	for what, labels := range map[string]map[string]string{
		"an older helper":      {engine.ContainerRevLabel: "1", machineRevLabel: strconv.Itoa(plan.MachineRev)},
		"an older machine rev": {engine.ContainerRevLabel: engine.ContainerRev, machineRevLabel: "1"},
	} {
		for use, up := range map[string]func() (*engine.Machine, bool, error){
			"a renewal": func() (*engine.Machine, bool, error) { return loginMachineStart(context.Background()) },
			"a login":   func() (*engine.Machine, bool, error) { return loginMachineUp(context.Background(), p) },
		} {
			m, did = &engine.Machine{State: "running", Backend: engine.BackendContainer, Labels: labels}, nil
			got, started, err := up()
			// started stays false: it ran before, so its user does not stop it.
			if err != nil || started || !slices.Equal(did, want) || got == nil || loginStale(got) != "" {
				t.Errorf("%s, %s: %v, started %v, did %q, want %q", what, use, err, started, did, want)
			}
		}
	}
	// A halted one that the start continues keeps its helper: restarted too.
	for use, up := range map[string]func() (*engine.Machine, bool, error){
		"a renewal": func() (*engine.Machine, bool, error) { return loginMachineStart(context.Background()) },
		"a login":   func() (*engine.Machine, bool, error) { return loginMachineUp(context.Background(), p) },
	} {
		m, did = &engine.Machine{State: "paused", Backend: engine.BackendContainer}, nil
		n := 0
		vmchampSelf = func(_ context.Context, args ...string) error {
			did = append(did, strings.Join(args, " "))
			if n++; n == 1 { // continued as it was
				m = &engine.Machine{State: "running", Backend: engine.BackendContainer, Labels: map[string]string{engine.ContainerRevLabel: "1"}}
			} else {
				m = fresh()
			}
			return nil
		}
		got, started, err := up()
		if err != nil || !started || !slices.Equal(did, []string{"internal login-start", "stop", "internal login-start"}) || loginStale(got) != "" {
			t.Errorf("halted, %s: %v, started %v, did %q", use, err, started, did)
		}
	}
	vmchampSelf = func(_ context.Context, args ...string) error {
		did = append(did, strings.Join(args, " "))
		m = fresh()
		return nil
	}
	m, did = fresh(), nil
	if _, started, err := loginMachineStart(context.Background()); err != nil || started || len(did) != 0 {
		t.Errorf("current, a renewal: %v, started %v, did %q", err, started, did)
	}
	if _, started, err := loginMachineUp(context.Background(), p); err != nil || started || len(did) != 0 {
		t.Errorf("current, a login: %v, started %v, did %q", err, started, did)
	}
	// A stop that fails ends the use: the old helper is not asked.
	m = &engine.Machine{State: "running", Backend: engine.BackendContainer, Labels: map[string]string{engine.ContainerRevLabel: "1"}}
	claudeLoginStop = func(context.Context) error { return errors.New("no engine") }
	if _, _, err := loginMachineStart(context.Background()); err == nil || !strings.Contains(err.Error(), "no engine") {
		t.Errorf("a stop that fails: %v", err)
	}
}

// The bridge of a machine with the helper of another vmchamp says so once
// and then leaves the machine alone: no call every round.
func TestWatchOldHelperOnce(t *testing.T) {
	loginPath, _ := codexTest(t)
	fakeCodexLogin(t, loginPath, freshCodex(1), "refresh-1")
	p := project.Scratch("proj")
	for _, tool := range []string{"codex", "claude"} {
		var calls int
		run := func(context.Context, []string, io.Reader, io.Writer) error {
			calls++
			return &otherHelperError{p}
		}
		var said []string
		say := func(f string, a ...any) {
			said = append(said, ui.Plain(strings.TrimSpace(strings.ReplaceAll(f, "%v", "%s"))))
		}
		on := func() (bool, error) { return true, nil }
		round := func(context.Context) {}
		if tool == "codex" {
			w := &codexWatch{run: run, on: on, say: say, o: sayOnce{say: say, tool: "codex"}, first: true}
			round = func(ctx context.Context) { w.round(ctx); w.first = false }
		} else {
			w := &claudeWatch{run: run, on: on, say: say, o: sayOnce{say: say}, first: true}
			round = func(ctx context.Context) { w.round(ctx); w.first = false }
		}
		for range 4 {
			round(context.Background())
		}
		if calls != 1 || len(said) != 1 {
			t.Errorf("%s: %d calls into the machine, said %d times %q; want one each", tool, calls, len(said), said)
		}
	}
}

// vmchamp auth shows a running machine that waits for its restart, with
// the command; not one that has the login, nor one with this helper.
func TestAuthBehindShown(t *testing.T) {
	codexTest(t)
	cur := freshCodex(1).Stamp()
	a := authToolMachine{name: "proj", state: "running", p: project.Scratch("proj"), other: true}
	table := func() (string, authReport) {
		var b bytes.Buffer
		var r authReport
		codexNotes.machinesTable(&b, &r, []authToolMachine{a}, nil, cur, true)
		codexNotes.machinesTable(&b, &r, []authToolMachine{a}, nil, cur, true) // two tools: one warning
		return ui.Plain(b.String()), r
	}
	out, r := table()
	if !strings.Contains(out, "after a restart") || len(r.problems) != 1 || r.problems[0].kind != ui.KindWarning ||
		!strings.Contains(r.problems[0].what, "proj was started by another vmchamp version") || r.problems[0].fix != restartCmd(hereOpt(a.p)) {
		t.Errorf("waiting for a restart:\n%s%+v", out, r.problems)
	}
	if err := codexNotes.markSave(a.p.VM(), cur, false); err != nil {
		t.Fatal(err)
	}
	if out, r = table(); strings.Contains(out, "after a restart") || len(r.problems) != 0 {
		t.Errorf("it has the login:\n%s%+v", out, r.problems)
	}
	codexNotes.markRemove(a.p.VM())
	a.other = false
	if out, r = table(); strings.Contains(out, "after a restart") || len(r.problems) != 0 {
		t.Errorf("this vmchamp's helper:\n%s%+v", out, r.problems)
	}
}
