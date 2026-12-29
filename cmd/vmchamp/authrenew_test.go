package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// authTest makes the host of a test: its runtime dir, its notes dir and the
// login machine's home are temp dirs, the watchers fast; log collects what
// they say. loginPath is the login machine's credentials file in that home
// (fakeLogin writes it, fakeClaudeRun runs there). There is no login
// machine to start (loginMachine makes one), no machine with auth = claude
// (fakeClaudeMachines) and no update of Claude Code is due (updateDue).
func authTest(t *testing.T) (loginPath string, log *authLog) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "auth")
	os.MkdirAll(dir, 0o700)
	notes := filepath.Join(t.TempDir(), "notes")
	home := t.TempDir()
	oldDir, oldNotes, oldHome, oldPush, oldRecheck := authDir, claudeDir, claudeLoginHome, claudePushEvery, claudeRecheckEvery
	oldGap, oldWait := claudeRenewGap, claudeLockWait
	oldCodexGap, oldCodexOwn := codexFailGap, codexOwnGap
	oldUpdate, oldRun, oldStop := claudeUpdate, claudeLoginRun, claudeLoginStop
	oldList, oldMachine := authMachines, claudeMachineRun
	oldCodexMachine, oldCodexLogin, oldCodexUpdate := codexMachineRun, codexLoginRunner, codexUpdate
	// Codex's part reads the same home and notes; never the real machines.
	codexMachineRun = func(context.Context, *project.Project) (claudeRun, bool, error) { return nil, false, nil }
	codexLoginRunner = func(context.Context) (claudeRun, bool, error) { return nil, false, nil }
	codexUpdate = func(context.Context, claudeRun) (string, error) { return "", errors.New("no update in this test") }
	codexUpdateTried = time.Time{}
	authDir = func() (string, error) { return dir, nil }
	claudeDir = func() (string, error) { return notes, nil }
	claudeLoginHome = func() (string, error) { return home, nil }
	claudePushEvery, claudeRecheckEvery = 5*time.Millisecond, 20*time.Millisecond
	claudeRenewGap, claudeLockWait = 5*time.Millisecond, time.Second
	codexFailGap, codexOwnGap = 5*time.Millisecond, 5*time.Millisecond
	claudeUpdateTried = time.Time{}
	claudeUpdate = func(context.Context, claudeRun) (string, error) { return "", errors.New("no update in this test") }
	// Never the real vmchamp start and stop, nor the real machines.
	claudeLoginRun = func(context.Context) (claudeRun, bool, error) { return nil, false, nil }
	claudeLoginStop = func(context.Context) error { return nil }
	authMachines = func(context.Context, string) ([]authToolMachine, error, error) { return nil, nil, nil }
	oldBridge, oldGrace := authBridgeRuns, claudeRefreshGrace
	authBridgeRuns = func(*project.Project) bool { return true }
	claudeRefreshGrace = 10 * time.Millisecond
	t.Cleanup(func() { authBridgeRuns, claudeRefreshGrace = oldBridge, oldGrace })
	claudeMachineRun = func(context.Context, *project.Project) (claudeRun, bool, error) { return nil, false, nil }
	t.Cleanup(func() {
		authDir, claudeDir, claudeLoginHome, claudePushEvery, claudeRecheckEvery = oldDir, oldNotes, oldHome, oldPush, oldRecheck
		claudeRenewGap, claudeLockWait = oldGap, oldWait
		codexFailGap, codexOwnGap = oldCodexGap, oldCodexOwn
		claudeUpdate, claudeLoginRun, claudeLoginStop = oldUpdate, oldRun, oldStop
		authMachines, claudeMachineRun = oldList, oldMachine
		codexMachineRun, codexLoginRunner, codexUpdate = oldCodexMachine, oldCodexLogin, oldCodexUpdate
		claudeUpdateTried, codexUpdateTried = time.Time{}, time.Time{}
	})
	updated, _ := claudeUpdatedFile()
	os.MkdirAll(notes, 0o700)
	fakeClaudeIn(home) // a check in a test never finds a real claude on PATH
	os.WriteFile(updated, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600)
	return filepath.Join(home, claudeauth.CredFile), &authLog{}
}

// updateDue makes the daily update of Claude Code due.
func updateDue(t *testing.T) {
	t.Helper()
	updated, _ := claudeUpdatedFile()
	os.Remove(updated)
	claudeUpdateTried = time.Time{}
}

// fakeLoginMachine is the login machine of a test: claudeLoginRun starts
// it (failStart: it fails) and claudeLoginStop stops it.
type fakeLoginMachine struct {
	calls, starts, stops atomic.Int32
	running, failStart   atomic.Bool
}

// loginMachine makes claudeLoginRun and claudeLoginStop a fake login
// machine that runs run (nil: there is none).
func loginMachine(t *testing.T, run claudeRun) *fakeLoginMachine {
	lm := &fakeLoginMachine{}
	oldRun, oldStop := claudeLoginRun, claudeLoginStop
	claudeLoginRun = func(context.Context) (claudeRun, bool, error) {
		lm.calls.Add(1)
		switch {
		case run == nil:
			return nil, false, nil
		case lm.failStart.Load():
			return nil, false, errors.New("the start failed")
		}
		started := !lm.running.Swap(true)
		if started {
			lm.starts.Add(1)
		}
		return run, started, nil
	}
	claudeLoginStop = func(context.Context) error {
		lm.stops.Add(1)
		lm.running.Store(false)
		return nil
	}
	t.Cleanup(func() { claudeLoginRun, claudeLoginStop = oldRun, oldStop })
	return lm
}

func always() (bool, error) { return true, nil }

// The login machine's refresh token never leaves its home when a bridge
// renews: not into a file of the host, not into a machine, not into the
// log. Nor does the sign-in end go into a machine.
func TestClaudeRenewNeverForwardsRefresh(t *testing.T) {
	loginPath, log := authTest(t)
	lm := loginMachine(t, fakeClaudeRun(loginPath))
	old, renewed := fakeClaudeToken(1, 2*time.Minute), fakeClaudeToken(2, 8*time.Hour)
	ends := farEnds()
	fakeLogin(t, loginPath, old, ends)
	countRefresh(t, func() { fakeLogin(t, loginPath, renewed, ends) })
	machine, machinePath := fakeClaudeMachine(t)
	stop := runWatcher(t, func(ctx context.Context) { watchClaudeMachine(ctx, machine, "vmchamp-api", always, log.say) })
	eventually(t, "the machine has the renewed token", func() bool { return machineToken(machinePath).Same(renewed) })
	eventually(t, "the login machine stopped", func() bool { return lm.stops.Load() == 1 })
	// The bridge ends before the files are looked at: it may be noting the
	// machine's new token (a temp file, renamed), which the walk would
	// catch half-way.
	stop()

	files := []string{machinePath}
	for _, f := range []func() (string, error){authDir, claudeDir} {
		dir, _ := f()
		filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				files = append(files, path)
			}
			return nil
		})
	}
	if len(files) < 3 {
		t.Errorf("only %q looked at", files)
	}
	for _, f := range files {
		got, _ := os.ReadFile(f)
		if bytes.Contains(got, []byte(fakeClaudeRefresh)) || bytes.Contains(got, []byte("refresh")) {
			t.Errorf("%s has the refresh token: %s", f, got)
		}
		if fi, _ := os.Stat(f); fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v", f, fi.Mode())
		}
	}
	if got, _ := os.ReadFile(machinePath); strings.Contains(string(got), strconv.FormatInt(ends.UnixMilli(), 10)) {
		t.Errorf("the machine got the sign-in end: %s", got)
	}
	noTokens(t, "the log", log.String())
}

// The login machine runs only to renew: not while the token has time left,
// started (and no more) from 10 minutes before its end, a refresh from 4
// minutes before (claude doctor renews at 5 or less), stopped once renewed.
func TestClaudeRenewOnDemand(t *testing.T) {
	loginPath, log := authTest(t)
	lm := loginMachine(t, fakeClaudeRun(loginPath))
	ends := farEnds()
	renewed := fakeClaudeToken(9, 8*time.Hour)
	refreshes := countRefresh(t, func() { fakeLogin(t, loginPath, renewed, ends) })
	set := func(tok claudeauth.Token) { fakeLogin(t, loginPath, tok, ends) }
	set(fakeClaudeToken(1, 8*time.Hour))
	machinePath := watchMachine(t, "", always, log)
	time.Sleep(50 * time.Millisecond)
	if lm.calls.Load() != 0 {
		t.Fatalf("the login machine was used with 8 h left: %d", lm.calls.Load())
	}

	set(fakeClaudeToken(2, 9*time.Minute))
	eventually(t, "started 9 minutes before the end", func() bool { return lm.starts.Load() == 1 })
	time.Sleep(50 * time.Millisecond)
	if refreshes.Load() != 0 || lm.stops.Load() != 0 || lm.calls.Load() != 1 {
		t.Fatalf("at 9 minutes left: %d refreshes, %d stops, %d looks, want it up and no more", refreshes.Load(), lm.stops.Load(), lm.calls.Load())
	}

	set(fakeClaudeToken(3, 3*time.Minute))
	eventually(t, "stopped after the renewal", func() bool { return lm.stops.Load() == 1 })
	if got, _ := claudeHostLogin(); !got.Token.Same(renewed) || refreshes.Load() != 1 {
		t.Errorf("login %v after %d refreshes", got.Token, refreshes.Load())
	}
	// In the machine before the login machine was stopped.
	if got := machineToken(machinePath); !got.Same(renewed) {
		t.Errorf("the machine has %v at the stop", got)
	}
	time.Sleep(50 * time.Millisecond)
	if lm.starts.Load() != 1 || lm.stops.Load() != 1 || lm.running.Load() {
		t.Errorf("after the renewal: %d starts, %d stops", lm.starts.Load(), lm.stops.Load())
	}
	if _, ok := claudeFailLoad(); ok {
		t.Error("a failure noted")
	}
	noTokens(t, "the log", log.String())
}

// Nothing starts the login machine for a machine without auth = claude,
// without a login, or after the sign-in's end.
func TestClaudeRenewNotNeeded(t *testing.T) {
	loginPath, log := authTest(t)
	lm := loginMachine(t, fakeClaudeRun(loginPath))
	for _, c := range []struct {
		what string
		on   bool
		prep func()
	}{
		{"auth off", false, func() { fakeLogin(t, loginPath, fakeClaudeToken(1, time.Minute), farEnds()) }},
		{"no login", true, func() { os.Remove(loginPath) }},
		{"sign-in ended", true, func() { fakeLogin(t, loginPath, fakeClaudeToken(1, time.Minute), time.Now().Add(-time.Hour)) }},
	} {
		c.prep()
		machine, _ := fakeClaudeMachine(t)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			watchClaudeMachine(ctx, machine, "", func() (bool, error) { return c.on, nil }, log.say)
		}()
		time.Sleep(40 * time.Millisecond)
		cancel()
		<-done
		if lm.calls.Load() != 0 {
			t.Errorf("%s: the login machine was used", c.what)
		}
	}
}

// Several bridges renew as one: one holds the lock, starts the login
// machine and refreshes; the others find the new token, and every machine
// has it.
func TestClaudeRenewOneAtATime(t *testing.T) {
	loginPath, log := authTest(t)
	lm := loginMachine(t, fakeClaudeRun(loginPath))
	old, renewed := fakeClaudeToken(1, 2*time.Minute), fakeClaudeToken(2, 8*time.Hour)
	ends := farEnds()
	fakeLogin(t, loginPath, old, ends)
	refreshes := countRefresh(t, func() {
		time.Sleep(40 * time.Millisecond) // the others look meanwhile
		fakeLogin(t, loginPath, renewed, ends)
	})
	var paths []string
	for range 4 {
		paths = append(paths, watchMachine(t, "", always, log))
	}
	eventually(t, "stopped", func() bool { return lm.stops.Load() >= 1 })
	for i, path := range paths {
		eventually(t, "every machine has the new token", func() bool { return machineToken(paths[i]).Same(renewed) })
		_ = path
	}
	time.Sleep(60 * time.Millisecond)
	if lm.starts.Load() != 1 || refreshes.Load() != 1 || lm.stops.Load() != 1 {
		t.Errorf("%d starts, %d refreshes, %d stops, want 1 each", lm.starts.Load(), refreshes.Load(), lm.stops.Load())
	}

	// The lock itself: a second user is refused until the first is done.
	unlock, err := claudeLock(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := claudeLock(context.Background(), 20*time.Millisecond); !errors.Is(err, errClaudeBusy) {
		t.Errorf("a second lock: %v", err)
	}
	unlock()
	if unlock, err = claudeLock(context.Background(), 0); err != nil {
		t.Fatalf("after the unlock: %v", err)
	}
	unlock()
}

// A renewal puts the new token into every running machine with auth =
// claude before the login machine stops, not only into the machine whose
// bridge renewed: also one whose bridge is not there, never over a login
// of its own; one that does not answer is said and does not hold the stop.
func TestClaudeRenewSpreads(t *testing.T) {
	loginPath, log := authTest(t)
	lm := loginMachine(t, fakeClaudeRun(loginPath))
	old, renewed := fakeClaudeToken(1, 2*time.Minute), fakeClaudeToken(2, 8*time.Hour)
	ends := farEnds()
	fakeLogin(t, loginPath, old, ends)
	web, webPath := fakeClaudeMachine(t)
	db, dbPath := fakeClaudeMachine(t)
	own, ownPath := fakeClaudeMachine(t)
	fakeLogin(t, ownPath, fakeClaudeToken(8, 8*time.Hour), ends) // a login of its own
	ownBefore, _ := os.ReadFile(ownPath)
	fakeClaudeMachines(t, map[string]claudeRun{"web": web, "db": db, "own": own, "gone": nil})
	var atStop [2]claudeauth.Token
	stop := claudeLoginStop
	claudeLoginStop = func(ctx context.Context) error {
		atStop = [2]claudeauth.Token{machineToken(webPath), machineToken(dbPath)}
		return stop(ctx)
	}
	countRefresh(t, func() { fakeLogin(t, loginPath, renewed, ends) })
	apiPath := watchMachine(t, "vmchamp-api", always, log)
	eventually(t, "the login machine stopped", func() bool { return lm.stops.Load() == 1 })
	if !atStop[0].Same(renewed) || !atStop[1].Same(renewed) || !machineToken(apiPath).Same(renewed) {
		t.Errorf("at the stop: web %v, db %v, api %v, want the renewed token in each", atStop[0], atStop[1], machineToken(apiPath))
	}
	if got, _ := os.ReadFile(ownPath); !bytes.Equal(got, ownBefore) {
		t.Errorf("a login of its own was written over: %s", got)
	}
	if m, ok := claudeMarkLoad(project.Scratch("web").VM()); !ok || m.ID != renewed.ID() {
		t.Errorf("web's mark: %+v %v", m, ok)
	}
	if m, ok := claudeMarkLoad(project.Scratch("own").VM()); !ok || !m.Own {
		t.Errorf("own's mark: %+v %v", m, ok)
	}
	if !strings.Contains(log.String(), "handing the login to gone") || !strings.Contains(log.String(), "handed on to web") {
		t.Errorf("log:\n%s", log)
	}
	noTokens(t, "the log", log.String())
}

// One failure does not let the login go: a failed start is tried again
// after the gap (not before), a refresh that leaves the token is too, with
// the login machine left up, also after the token has expired; the failure
// is noted for the status meanwhile. When a renewal works, the machines
// get the new token, the note goes and the login machine stops.
func TestClaudeRenewRetries(t *testing.T) {
	loginPath, log := authTest(t)
	claudeRenewGap = 40 * time.Millisecond
	lm := loginMachine(t, fakeClaudeRun(loginPath))
	old, renewed := fakeClaudeToken(1, -time.Minute), fakeClaudeToken(2, 8*time.Hour)
	ends := farEnds()
	fakeLogin(t, loginPath, old, ends)
	var works atomic.Bool
	refreshes := countRefresh(t, func() {
		if works.Load() {
			fakeLogin(t, loginPath, renewed, ends)
		}
	})
	lm.failStart.Store(true)
	machinePath := watchMachine(t, "", always, log)

	var first claudeFail
	eventually(t, "the failed start noted", func() bool {
		f, ok := claudeFailLoad()
		first = f
		return ok
	})
	if !strings.Contains(first.What, "starting the login machine") {
		t.Errorf("noted %q", first.What)
	}
	var second claudeFail
	eventually(t, "a second try", func() bool { second, _ = claudeFailLoad(); return second.Last.After(first.Last) })
	if d := second.Last.Sub(first.Last); d < claudeRenewGap {
		t.Errorf("second try %v after the first, within the gap %v", d, claudeRenewGap)
	}
	if !second.Since.Equal(first.Since) {
		t.Errorf("since %v, was %v", second.Since, first.Since)
	}

	lm.failStart.Store(false)
	eventually(t, "two refreshes that leave the token", func() bool { return refreshes.Load() >= 2 })
	if lm.starts.Load() != 1 || lm.stops.Load() != 0 || !lm.running.Load() {
		t.Errorf("while it fails: %d starts, %d stops, want the login machine left up", lm.starts.Load(), lm.stops.Load())
	}
	if f, ok := claudeFailLoad(); !ok || !strings.Contains(f.What, "left the token as it was") || !f.Since.Equal(first.Since) {
		t.Errorf("noted %+v %v", f, ok)
	}
	if machineToken(machinePath).AccessToken != "" {
		t.Error("an expired token was handed on")
	}

	works.Store(true)
	eventually(t, "the machine has the renewed token", func() bool { return machineToken(machinePath).Same(renewed) })
	eventually(t, "the login machine stopped", func() bool { return lm.stops.Load() == 1 })
	if _, ok := claudeFailLoad(); ok {
		t.Error("the failure is still noted")
	}
	if n := strings.Count(log.String(), "starting the login machine"); n != 1 {
		t.Errorf("the failed start logged %d times:\n%s", n, log)
	}
	noTokens(t, "the log", log.String())
}

// A failure that lasts is tried at a slower pace; one noted long ago does
// not slow a new one down.
func TestClaudeFailWait(t *testing.T) {
	authTest(t)
	claudeRenewGap = time.Minute
	t0 := time.Now().Add(-3 * time.Hour)
	boom := errors.New("boom")
	for i := range 32 {
		claudeFailNote(boom, t0.Add(time.Duration(i)*time.Minute))
		f, _ := claudeFailLoad()
		want := claudeRenewGap
		switch {
		case i >= 30:
			want = claudeRenewSlowGap
		case i < 2:
			want = claudeRenewFastGap // the host just woke up, say
		}
		if got := claudeFailWait(f); got != want {
			t.Fatalf("after %d minutes of failing: next try in %v, want %v", i, got, want)
		}
	}
	claudeFailNote(boom, t0.Add(2*time.Hour))
	if f, _ := claudeFailLoad(); claudeFailWait(f) != claudeRenewFastGap || !f.Since.Equal(f.Last) {
		t.Errorf("a new failure: %+v", f)
	}
	path, _ := claudeFailFile()
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
}

// A bridge that started the login machine and goes before the renewal
// stops it: no other may be left. One that found it running leaves it.
func TestClaudeRenewEndStops(t *testing.T) {
	loginPath, log := authTest(t)
	lm := loginMachine(t, fakeClaudeRun(loginPath))
	fakeLogin(t, loginPath, fakeClaudeToken(1, 9*time.Minute), farEnds())
	countRefresh(t, nil)
	bridge := func() {
		machine, _ := fakeClaudeMachine(t)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); watchClaudeMachine(ctx, machine, "", always, log.say) }()
		eventually(t, "the login machine used", func() bool { return lm.calls.Load() >= 1 })
		cancel()
		<-done
	}
	bridge()
	if lm.starts.Load() != 1 || lm.stops.Load() != 1 {
		t.Errorf("its own: %d starts, %d stops", lm.starts.Load(), lm.stops.Load())
	}
	lm.running.Store(true) // another's
	lm.calls.Store(0)
	bridge()
	if lm.stops.Load() != 1 {
		t.Errorf("another's: stopped (%d stops)", lm.stops.Load())
	}
}

// Claude Code in the login machine logs itself out at a renewal (a login
// revoked elsewhere): the machines lose the login, and the login machine
// stops.
func TestClaudeRenewNoLogin(t *testing.T) {
	loginPath, log := authTest(t)
	lm := loginMachine(t, fakeClaudeRun(loginPath))
	tok := fakeClaudeToken(1, time.Minute)
	fakeLogin(t, loginPath, tok, farEnds())
	countRefresh(t, func() { os.Remove(loginPath) })
	machinePath := watchMachine(t, "", always, log)
	eventually(t, "stopped", func() bool { return lm.stops.Load() == 1 })
	eventually(t, "taken out of the machine", func() bool { _, err := os.Stat(machinePath); return os.IsNotExist(err) })
	if !strings.Contains(log.String(), "login taken back from the machines") {
		t.Errorf("log:\n%s", log)
	}
}

// The login machine's home is the machine's to write: a credentials file
// (or ~/.claude) that is a symlink there is not followed. Nothing is
// handed on, and nothing is taken out of a machine for it either; the
// status says the login is not readable.
func TestClaudeHostLoginHostile(t *testing.T) {
	loginPath, log := authTest(t)
	tok := fakeClaudeToken(1, 8*time.Hour)
	fakeLogin(t, loginPath, tok, farEnds())
	machinePath := watchMachine(t, "", always, log)
	eventually(t, "handed on", func() bool { return machineToken(machinePath).Same(tok) })

	// Another file of the user, with a login in it, behind a symlink.
	elsewhere := filepath.Join(t.TempDir(), "cred")
	other := fakeClaudeToken(66, 8*time.Hour)
	fakeLogin(t, elsewhere, other, farEnds())
	os.Remove(loginPath)
	if err := os.Symlink(elsewhere, loginPath); err != nil {
		t.Fatal(err)
	}
	if l, err := claudeHostLogin(); err == nil || errors.Is(err, errNoLogin) || l.AccessToken != "" {
		t.Fatalf("a symlinked credentials file: %v", err)
	}
	eventually(t, "said", func() bool { return strings.Contains(log.String(), "reading the login") })
	time.Sleep(40 * time.Millisecond)
	if got := machineToken(machinePath); !got.Same(tok) {
		t.Errorf("the machine has %v, want what it had", got)
	}
	o := &fakeStartOut{}
	fresh, freshPath := fakeClaudeMachine(t)
	claudeStart(context.Background(), o, fresh, "")
	if _, err := os.Stat(freshPath); !os.IsNotExist(err) || len(o.warns) != 1 {
		t.Errorf("a start: %v, warns %q", err, o.warns)
	}
	oldM := authMachine
	authMachine = func(context.Context, *project.Project) (*engine.Machine, error) {
		return &engine.Machine{State: "stopped"}, nil
	}
	t.Cleanup(func() { authMachine = oldM })
	var b bytes.Buffer
	if err := claudeStatus(context.Background(), &b, authProject(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "login not readable") || !strings.Contains(b.String(), "error: ") {
		t.Errorf("status:\n%s", b.String())
	}
	noTokens(t, "the log", log.String())
	noTokens(t, "the status", b.String())
}

// Claude Code is updated at a start of the login machine when the daily
// update is due, not on a timer: with the temporary rules open only
// meanwhile, the time saved (0600); not again within the day; a failed
// update is not saved and waits for claudeUpdateRetry.
func TestClaudeUpdateAtStart(t *testing.T) {
	loginPath, log := authTest(t)
	isolatedProject(t)
	loginP := authProject()
	login := fakeClaudeRun(loginPath)
	lm := loginMachine(t, login)
	ends := farEnds()
	renewed := fakeClaudeToken(2, 8*time.Hour)
	countRefresh(t, func() { fakeLogin(t, loginPath, renewed, ends) })
	var n atomic.Int32
	var fail, rulesOpen atomic.Bool
	claudeUpdate = func(context.Context, claudeRun) (string, error) {
		n.Add(1)
		rulesOpen.Store(strings.Contains(rulesText(t, loginP), "@github:@https  # "+claudeTempNote))
		if fail.Load() {
			return "", errors.New("mise failed")
		}
		return "2.1.346 → 2.1.350", nil
	}
	updated, _ := claudeUpdatedFile()

	// Not due: a start of the login machine updates nothing.
	tok := fakeClaudeToken(1, 9*time.Minute)
	fakeLogin(t, loginPath, tok, ends)
	machine, _ := fakeClaudeMachine(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); watchClaudeMachine(ctx, machine, "", always, log.say) }()
	eventually(t, "started", func() bool { return lm.starts.Load() == 1 })
	cancel()
	<-done
	if n.Load() != 0 {
		t.Fatalf("%d updates, none due", n.Load())
	}

	// Due: the start before a renewal does it, the renewal's end not again.
	updateDue(t)
	watchMachine(t, "", always, log)
	eventually(t, "updated", func() bool { _, ok := claudeLastUpdate(updated); return ok })
	if !rulesOpen.Load() || strings.Contains(rulesText(t, loginP), claudeTempNote) {
		t.Errorf("temporary rules not only during the update:\n%s", rulesText(t, loginP))
	}
	if fi, _ := os.Stat(updated); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	tok = fakeClaudeToken(3, 2*time.Minute)
	fakeLogin(t, loginPath, tok, ends)
	eventually(t, "renewed and stopped", func() bool { return lm.stops.Load() == 2 })
	if n.Load() != 1 {
		t.Errorf("%d updates within the day, want 1", n.Load())
	}
	if !strings.Contains(log.String(), "Claude Code 2.1.346 → 2.1.350") {
		t.Errorf("log:\n%s", log)
	}
	if claudeUpdateDue(time.Now()) || !claudeUpdateDue(time.Now().Add(25*time.Hour)) {
		t.Error("claudeUpdateDue: not by claudeUpdateEvery")
	}

	// A command's end (claudeDone) updates too; a failure is not saved,
	// not tried again at once, and the login machine stops all the same.
	updateDue(t)
	fail.Store(true)
	if _, err := claudeDone(context.Background(), login); err == nil || !strings.Contains(err.Error(), "mise failed") {
		t.Errorf("a failed update: %v", err)
	}
	if _, err := os.Stat(updated); !os.IsNotExist(err) {
		t.Errorf("a failed update saved: %v", err)
	}
	if _, err := claudeDone(context.Background(), login); err != nil {
		t.Errorf("within claudeUpdateRetry: %v", err)
	}
	if n.Load() != 2 || lm.stops.Load() != 4 {
		t.Errorf("%d updates, %d stops, want 2 and 4", n.Load(), lm.stops.Load())
	}
	if strings.Contains(rulesText(t, loginP), claudeTempNote) {
		t.Errorf("temporary rules left:\n%s", rulesText(t, loginP))
	}
}

// At its start the login machine's bridge takes out temporary rules a
// crash left, by their note only.
func TestClaudeLeftovers(t *testing.T) {
	_, log := authTest(t)
	loginP := isolatedProject(t)
	rulesAdd(loginP, io.Discard, claudeRule, "", 0, false)
	rulesAdd(loginP, io.Discard, "allow name/https @npm:@https", "vmchamp auth: something else", 0, false)
	for _, r := range claudeTempRules {
		rulesAdd(loginP, io.Discard, r, claudeTempNote, 0, false)
	}
	claudeLeftovers(loginP, log.say)
	got := rulesText(t, loginP)
	if strings.Contains(got, claudeTempNote) || !strings.Contains(log.String(), "took out 2 temporary rules") {
		t.Errorf("rules:\n%s\nlog:\n%s", got, log)
	}
	for _, want := range []string{claudeRule, "allow name/https @npm:@https  # vmchamp auth: something else"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q gone:\n%s", want, got)
		}
	}
}

// The login machine has no sudo; as a vm it is small.
func TestAuthMachineArgs(t *testing.T) {
	for _, engineHere := range []bool{true, false} {
		args := strings.Join(authMachineArgs(engineHere), " ")
		for _, want := range []string{"sudo=no", "network=filtered", "features=mise"} {
			if !strings.Contains(args, want) {
				t.Errorf("engine %v: no %s in %q", engineHere, want, args)
			}
		}
		if small := strings.Contains(args, "cpus=1 memory=1G"); small == engineHere {
			t.Errorf("engine %v: %q", engineHere, args)
		}
	}
}

// The status reads the login from the login machine's home, stopped or
// not, and says truthfully that the login machine is stopped and starts to
// renew; an expired token is a problem only while a machine runs that
// would renew it; a renewal that fails is said last, with the command.
func TestClaudeStatusOnDemand(t *testing.T) {
	loginPath, _ := authTest(t)
	loginMachine(t, fakeClaudeRun(loginPath))
	state := "stopped"
	oldM, oldMs := authMachine, authMachines
	var ams []authToolMachine
	authMachine = func(context.Context, *project.Project) (*engine.Machine, error) {
		return &engine.Machine{State: state}, nil
	}
	authMachines = func(context.Context, string) ([]authToolMachine, error, error) { return ams, nil, nil }
	t.Cleanup(func() { authMachine, authMachines = oldM, oldMs })
	now := time.Now()
	version, _ := claudeVersionFile()
	os.WriteFile(version, []byte("2.1.346\n"), 0o600)
	status := func() string {
		var b bytes.Buffer
		if err := claudeStatus(context.Background(), &b, authProject(), now); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}

	fakeLogin(t, loginPath, fakeClaudeToken(1, 5*time.Hour), farEnds())
	got := status()
	for _, want := range []string{"claude  logged in · experimental\n", "login machine  vmchamp-auth · stopped · starts to renew\n", "claude code    2.1.346 · updated just now\n",
		"token          until " + now.Add(5*time.Hour).Format("15:04"), "· renewed just now\n", "sign-in        until "} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "warning:") || strings.Contains(got, "error:") {
		t.Errorf("a problem with a valid token:\n%s", got)
	}

	// Expired, no machine to renew it: no problem, the next start does.
	fakeLogin(t, loginPath, fakeClaudeToken(1, -time.Hour), farEnds())
	got = status()
	if strings.Contains(got, "warning:") || strings.Contains(got, "error:") || !strings.Contains(got, "renewed again when a machine with auth = claude starts") {
		t.Errorf("expired, nothing running:\n%s", got)
	}

	// Expired while a machine runs: its bridge should have renewed it.
	ams = []authToolMachine{{name: "api", state: "running"}}
	if got = status(); !strings.Contains(got, "warning: the token expired") || !strings.Contains(got, "vmchamp auth claude refresh") {
		t.Errorf("expired, a machine running:\n%s", got)
	}

	// A renewal that fails: an error after the facts, with the command.
	claudeFailNote(errors.New("claude doctor in the login machine: exit status 1"), now.Add(-2*time.Minute))
	claudeFailNote(errors.New("claude doctor in the login machine: exit status 1"), now.Add(-time.Minute))
	state = "running"
	got = status()
	i, j := strings.Index(got, "machines\n"), strings.Index(got, "error: renewing the token fails since "+now.Add(-2*time.Minute).Format("15:04"))
	if i < 0 || j < i || !strings.Contains(got[j:], "exit status 1") || !strings.Contains(got[j:], "\n  vmchamp auth claude refresh") ||
		!strings.Contains(got, "auth · running · stops after the renewal") {
		t.Errorf("a failing renewal:\n%s", got)
	}
	noTokens(t, "the status", got)
}
