package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// A start of a machine with auth = claude does not start the login machine
// again while a renewal failed less than its wait ago (as a bridge paces
// its tries): it warns and goes on. That holds for a renewal that failed
// and for a login machine that did not start.
func TestClaudeStartPaced(t *testing.T) {
	loginPath, _ := authTest(t)
	lm := loginMachine(t, fakeClaudeRun(loginPath))
	fakeLogin(t, loginPath, fakeClaudeToken(1, -time.Minute), farEnds())
	refreshes := countRefresh(t, nil) // Claude Code leaves the token as it is
	claudeRenewGap = time.Hour
	machine, _ := fakeClaudeMachine(t)
	ctx := context.Background()

	o := &fakeStartOut{}
	claudeStart(ctx, o, machine, "")
	if lm.starts.Load() != 1 || refreshes.Load() != 1 || len(o.warns) != 1 || !strings.Contains(o.warns[0], "vmchamp auth claude refresh") {
		t.Fatalf("the first start: %d starts, %d renewals, warns %q", lm.starts.Load(), refreshes.Load(), o.warns)
	}
	f, ok := claudeFailLoad()
	if !ok || !strings.Contains(f.What, "left the token as it was") {
		t.Fatalf("the failure is not noted: %+v", f)
	}
	for range 3 {
		o = &fakeStartOut{}
		claudeStart(ctx, o, machine, "")
	}
	want := "auth claude: renewing the login fails since " + f.Since.Local().Format("15:04") + " · not tried again at this start · " + f.What
	if lm.calls.Load() != 1 || refreshes.Load() != 1 || len(o.warns) != 2 || o.warns[0] != want || !strings.Contains(o.warns[1], "vmchamp auth claude refresh") {
		t.Errorf("starts after a failure: login machine used %d times, %d renewals, warns %q, want first %q", lm.calls.Load(), refreshes.Load(), o.warns, want)
	}
	// After the wait it is tried again.
	claudeRenewGap = 0
	claudeStart(ctx, &fakeStartOut{}, machine, "")
	if lm.calls.Load() != 2 || refreshes.Load() != 2 {
		t.Errorf("after the wait: login machine used %d times, %d renewals", lm.calls.Load(), refreshes.Load())
	}

	// The login machine does not start: noted and paced the same.
	claudeFailClear()
	claudeRenewGap = time.Hour
	lm.failStart.Store(true)
	calls := lm.calls.Load()
	for range 3 {
		claudeStart(ctx, &fakeStartOut{}, machine, "")
	}
	if f, ok := claudeFailLoad(); !ok || !strings.HasPrefix(f.What, "starting the login machine: ") || lm.calls.Load() != calls+1 {
		t.Errorf("a login machine that does not start: note %+v %v, tried %d times", f, ok, lm.calls.Load()-calls)
	}
}

// A start of a machine with auth = codex whose login machine does not
// start notes the failure, so the next starts wait (codexBackoff) and do
// not try at every start, also with an expired token.
func TestCodexStartNotesFailedStart(t *testing.T) {
	loginPath, _ := codexTest(t)
	lm := codexLoginMachine(t, loginPath)
	lm.failStart.Store(true)
	codexFailGap = time.Hour
	fakeCodexLogin(t, loginPath, fakeCodexToken(1, 30*time.Hour, -time.Minute), fakeCodexRefresh)
	machine, _ := fakeCodexMachine(t)
	for range 3 {
		codexStart(context.Background(), &fakeStartOut{}, machine, "")
	}
	f, ok := codexNotes.failLoad()
	if !ok || !strings.HasPrefix(f.What, "starting the login machine: ") {
		t.Errorf("the failure noted: %+v %v", f, ok)
	}
	if lm.calls.Load() != 1 {
		t.Errorf("the login machine was tried %d times in 3 starts", lm.calls.Load())
	}
}

// The pacing of the renewals holds when its notes cannot be written (the
// runtime dir read-only or full): a bridge keeps the last try and the last
// failure in memory and does not start the login machine at every round.
func TestRenewPacedWithoutNotes(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into a read-only dir")
	}
	loginPath, log := codexTest(t)
	claudePath := strings.TrimSuffix(loginPath, ".codex/auth.json") + ".claude/.credentials.json"
	lm := codexLoginMachine(t, loginPath)
	// The lock file is there (a bridge made it), then nothing can be written.
	unlock, err := claudeLock(context.Background(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	dir, _ := authDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		os.Chmod(dir, 0o700)
		noteMem.Lock()
		clear(noteMem.fail)
		clear(noteMem.tried)
		noteMem.Unlock()
	})
	codexOwnGap, codexFailGap, claudeRenewGap = time.Hour, time.Hour, time.Hour

	// Codex: a token that is due, a renewal that leaves it as it is.
	fakeCodexLogin(t, loginPath, codexAged(1, 27*time.Hour), fakeCodexRefresh)
	renewals := codexRenews(t, loginPath, freshCodex(2), func() error { return nil })
	watchCodexTest(t, "", always, log)
	eventually(t, "a try", func() bool { return renewals.Load() >= 1 && lm.stops.Load() >= 1 })
	time.Sleep(200 * time.Millisecond)
	if lm.starts.Load() != 1 || renewals.Load() != 1 {
		t.Errorf("codex, no note written: %d starts of the login machine, %d renewals", lm.starts.Load(), renewals.Load())
	}
	if f, ok := codexNotes.failLoad(); !ok || !codexBackoff(time.Now()) || !codexOwnPaced(time.Now()) {
		t.Errorf("codex: failure %+v %v, backoff %v, paced %v", f, ok, codexBackoff(time.Now()), codexOwnPaced(time.Now()))
	}
	if path, _ := codexNotes.failFile(); exists(path) {
		t.Fatal("the note was written: the dir is not read-only")
	}

	// Claude: a token near its end, a renewal that leaves it as it is.
	fakeLogin(t, claudePath, fakeClaudeToken(1, 2*time.Minute), farEnds())
	refreshes := countRefresh(t, nil)
	machine, _ := fakeClaudeMachine(t)
	stop := runWatcher(t, func(ctx context.Context) { watchClaudeMachine(ctx, machine, "", always, log.say) })
	eventually(t, "a try noted in memory", func() bool { _, ok := claudeFailLoad(); return refreshes.Load() >= 1 && ok })
	time.Sleep(200 * time.Millisecond)
	if refreshes.Load() != 1 {
		t.Errorf("claude, no note written: %d renewals", refreshes.Load())
	}
	// A renewal that works ends it. The bridge is stopped first: with the
	// failure gone it would try again at once (no pacing left) and note a
	// new one between the clear and the look.
	stop()
	claudeFailClear()
	if _, ok := claudeFailLoad(); ok {
		t.Error("the failure stays after claudeFailClear")
	}
}
