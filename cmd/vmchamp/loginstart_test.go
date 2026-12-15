package main

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The login machine with updates: the user's own start asks (an error
// without a terminal), vmchamp's own start of it (startLogin) replaces it
// without a question and its phase says why. One without an ssh port
// likewise; a newer base is taken, an old image stays as it is.
func TestStartLogin(t *testing.T) {
	oldAsk, oldLogin, oldYes, oldNo := canAsk, startLogin, startYes, startNo
	t.Cleanup(func() { canAsk, startLogin, startYes, startNo = oldAsk, oldLogin, oldYes, oldNo })
	canAsk = func() bool { return false }
	startYes, startNo = false, false

	p := project.Scratch(authName)
	s := &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Network: engine.NetFiltered}
	m := &engine.Machine{Name: p.VM(), State: "exited", Backend: engine.BackendContainer,
		Labels: map[string]string{engine.ContainerRevLabel: "0", plan.HashLabel: "h"}}
	for k, v := range s.VM() {
		m.Labels[engine.SettingLabel(k)] = v
	}
	var phases bytes.Buffer
	st := &starter{ctx: context.Background(), p: p, s: s, hash: "h", m: m, task: ui.NewLineTask(p.Name, time.Now(), &phases, io.Discard)}

	startLogin = false
	ok, err := st.outdated()
	if ok || err == nil || !strings.Contains(err.Error(), "no terminal to answer: vmchamp-auth has updates (container of an older vmchamp). Rebuild it?") {
		t.Errorf("the user's start: %v %v", ok, err)
	}
	if _, err := replaceNoSSH(p, m, st.confirm); err == nil || !strings.Contains(err.Error(), "no terminal to answer") {
		t.Errorf("the user's start, no ssh port: %v", err)
	}
	if imageAnswer() != answerAsk || newerAnswer() != answerAsk || phases.Len() != 0 {
		t.Errorf("the user's start: answers %v %v, phases %q", imageAnswer(), newerAnswer(), phases.String())
	}

	startLogin = true
	if ok, err = st.outdated(); !ok || err != nil {
		t.Errorf("vmchamp's start: %v %v", ok, err)
	}
	if got, want := phases.String(), "vmchamp-auth: replacing the machine (container of an older vmchamp)\n"; got != want {
		t.Errorf("phases %q, want %q", got, want)
	}
	phases.Reset()
	if ok, err = replaceNoSSH(p, m, st.confirm); !ok || err != nil || phases.String() != "vmchamp-auth: replacing the machine (it has no ssh port)\n" {
		t.Errorf("vmchamp's start, no ssh port: %v %v, phases %q", ok, err, phases.String())
	}
	if imageAnswer() != answerNo || newerAnswer() != answerYes {
		t.Errorf("vmchamp's start: answers %v %v", imageAnswer(), newerAnswer())
	}

	// Up to date: nothing to replace, nothing said.
	phases.Reset()
	m.Labels[engine.ContainerRevLabel] = engine.ContainerRev
	if ok, err = st.outdated(); ok || err != nil || phases.Len() != 0 {
		t.Errorf("up to date: %v %v, phases %q", ok, err, phases.String())
	}
}

// Every start of the stopped login machine by vmchamp (a login, a
// renewal, a machine's start) is vmchamp internal login-start, never the
// user's vmchamp start, which asks.
func TestLoginMachineBoot(t *testing.T) {
	isolatedProject(t)
	p := authProject()
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Network: engine.NetFiltered})
	oldSelf, oldM := vmchampSelf, authMachine
	t.Cleanup(func() { vmchampSelf, authMachine = oldSelf, oldM })
	var m *engine.Machine
	var runs [][]string
	vmchampSelf = func(_ context.Context, args ...string) error {
		runs = append(runs, args)
		m = &engine.Machine{State: "running"}
		return nil
	}
	authMachine = func(context.Context, *project.Project) (*engine.Machine, error) { return m, nil }
	want := []string{"internal", "login-start"}
	check := func(what string, got *engine.Machine, started bool, err error) {
		t.Helper()
		if err != nil || got == nil || !got.Running() || !started || len(runs) != 1 || !slices.Equal(runs[0], want) {
			t.Errorf("%s: %v, started %v, ran %q, want %q", what, err, started, runs, want)
		}
		runs = nil
	}

	m = &engine.Machine{State: "exited"}
	got, started, err := loginMachineStart(context.Background())
	check("a renewal", got, started, err)
	m = &engine.Machine{State: "exited"}
	got, started, err = loginMachineUp(context.Background(), p)
	check("a login", got, started, err)
	m = nil // removed, its settings still there
	got, started, err = loginMachineUp(context.Background(), p)
	check("a login, no machine", got, started, err)

	// Running: no start.
	if _, started, err = loginMachineStart(context.Background()); err != nil || started || len(runs) != 0 {
		t.Errorf("running: %v, started %v, ran %q", err, started, runs)
	}
}
