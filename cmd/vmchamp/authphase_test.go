package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// A start that renews the login in the login machine says every step as a
// phase of its task, never waiting without a word: the start of the login
// machine (its own lines, the task's line paused), the renewal, the new
// token handed on, the daily update, the stop.
func TestClaudeStartRenewPhases(t *testing.T) {
	loginPath, _ := authTest(t)
	isolatedProject(t) // the update opens the login machine's rules
	lm := loginMachine(t, fakeClaudeRun(loginPath))
	ends := farEnds()
	fakeLogin(t, loginPath, fakeClaudeToken(1, -time.Minute), ends)
	countRefresh(t, func() { fakeLogin(t, loginPath, fakeClaudeToken(2, 8*time.Hour), ends) })
	updateDue(t)
	claudeUpdate = func(context.Context, claudeRun) (string, error) { return "2.1.346 → 2.1.350", nil }
	machine, _ := fakeClaudeMachine(t)

	o := &fakeStartOut{}
	claudeStart(context.Background(), o, machine, "")
	want := []string{
		"starting the login machine " + authName,
		"renewing the Claude login in " + authName,
		"handing the new login to the running machines",
		"updating Claude Code in " + authName,
		"stopping the login machine " + authName,
	}
	if !slices.Equal(o.phases, want) || o.paused != 1 || len(o.warns) != 0 || lm.stops.Load() != 1 {
		t.Errorf("phases %q (want %q), paused %d, warns %q, %d stops", o.phases, want, o.paused, o.warns, lm.stops.Load())
	}
}

// A start whose renewal runs out of claudeStartWait warns with the step it
// ran out in and after how long; the login machine is stopped all the
// same. Waiting for another user of the login machine is a step too.
func TestClaudeStartRenewGivesUp(t *testing.T) {
	loginPath, _ := authTest(t)
	isolatedProject(t)
	lm := loginMachine(t, fakeClaudeRun(loginPath))
	fakeLogin(t, loginPath, fakeClaudeToken(1, -time.Minute), farEnds())
	oldWait, oldRefresh := claudeStartWait, claudeRefresh
	t.Cleanup(func() { claudeStartWait, claudeRefresh = oldWait, oldRefresh })
	claudeStartWait = 100 * time.Millisecond
	claudeRefresh = func(ctx context.Context, _ claudeRun) error { <-ctx.Done(); return ctx.Err() }
	machine, _ := fakeClaudeMachine(t)

	o := &fakeStartOut{}
	claudeStart(context.Background(), o, machine, "")
	if len(o.warns) != 2 || !strings.Contains(o.warns[0], "gave up after") || !strings.HasSuffix(o.warns[0], " · renewing the Claude login in "+authName) || lm.stops.Load() != 1 {
		t.Errorf("a renewal without an end: warns %q, %d stops", o.warns, lm.stops.Load())
	}

	// Another holds the lock all along.
	claudeFailClear()
	unlock, err := claudeLock(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	o = &fakeStartOut{}
	claudeStart(context.Background(), o, machine, "")
	busy := "waiting for the login machine · another vmchamp uses it"
	if len(o.phases) != 1 || o.phases[0] != busy || len(o.warns) == 0 || !strings.HasSuffix(o.warns[0], " · "+busy) {
		t.Errorf("a busy login machine: phases %q, warns %q", o.phases, o.warns)
	}
}

// Codex: a start that renews the login says its steps the same way.
func TestCodexStartRenewPhases(t *testing.T) {
	loginPath, _ := codexTest(t)
	lm := codexLoginMachine(t, loginPath)
	machine, _ := fakeCodexMachine(t)
	fakeCodexLogin(t, loginPath, fakeCodexToken(3, 250*time.Hour, -time.Hour), fakeCodexRefresh)
	codexRenews(t, loginPath, freshCodex(2), nil)

	o := &fakeStartOut{}
	codexStart(context.Background(), o, machine, "vmchamp-api")
	want := []string{
		"starting the login machine " + authName,
		"renewing the Codex login in " + authName,
		"handing the new Codex login to the running machines",
		"stopping the login machine " + authName,
	}
	if !slices.Equal(o.phases, want) || o.paused != 1 || len(o.warns) != 0 || lm.stops.Load() != 1 {
		t.Errorf("phases %q (want %q), paused %d, warns %q", o.phases, want, o.paused, o.warns)
	}

	// A renewal that fails: the warning says the step.
	fakeCodexLogin(t, loginPath, fakeCodexToken(4, 250*time.Hour, -time.Hour), fakeCodexRefresh)
	codexRenews(t, loginPath, freshCodex(5), func() error { return errors.New("no answer in time") })
	codexNotes.failClear()
	codexNotes.triedNote(time.Time{})
	o = &fakeStartOut{}
	codexStart(context.Background(), o, machine, "vmchamp-api")
	if len(o.warns) == 0 || !strings.Contains(o.warns[0], "renewing the Codex login") || !slices.Contains(o.phases, "renewing the Codex login in "+authName) {
		t.Errorf("a failing renewal: phases %q, warns %q", o.phases, o.warns)
	}
}

// A start that waits for the login machine while another renews (the
// bridge of the machine that starts) goes on as soon as the new token is
// on the host, not after the rest of the other's use (update, stop).
func TestClaudeStartTakesRenewalMeanwhile(t *testing.T) {
	loginPath, _ := authTest(t)
	isolatedProject(t)
	lm := loginMachine(t, fakeClaudeRun(loginPath))
	ends := farEnds()
	fakeLogin(t, loginPath, fakeClaudeToken(1, -time.Minute), ends)
	oldWait, oldPoll := claudeStartWait, startLockPoll
	t.Cleanup(func() { claudeStartWait, startLockPoll = oldWait, oldPoll })
	claudeStartWait, startLockPoll = 10*time.Second, 5*time.Millisecond
	machine, machinePath := fakeClaudeMachine(t)

	unlock, err := claudeLock(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock() // held all along: the other's update and stop
	renewed := fakeClaudeToken(2, 8*time.Hour)
	go func() {
		time.Sleep(50 * time.Millisecond)
		fakeLogin(t, loginPath, renewed, ends)
	}()
	o := &fakeStartOut{}
	began := time.Now()
	claudeStart(context.Background(), o, machine, "")
	if took := time.Since(began); took > 2*time.Second || len(o.warns) != 0 || lm.calls.Load() != 0 || !machineToken(machinePath).Same(renewed) {
		t.Errorf("took %s, warns %q, login machine used %d times, phases %q", took, o.warns, lm.calls.Load(), o.phases)
	}
}
