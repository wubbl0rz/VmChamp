package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/codexauth"
)

// A machine that was stopped while it held our login file, the setting
// and the login both gone meanwhile (auth rm, then a logout or the login
// machine removed): its bridge takes the file out at its start.
func TestCodexWatchTakesStaleOut(t *testing.T) {
	_, log := codexTest(t)
	machine, path := fakeCodexMachine(t)
	if _, err := codexauth.Install(path, freshCodex(1)); err != nil {
		t.Fatal(err)
	}
	never := func() (bool, error) { return false, nil }
	runWatcher(t, func(ctx context.Context) { watchCodexMachine(ctx, machine, "", never, log.say) })
	eventually(t, "taken out: no setting, no login", gone(path))

	// A login of the machine's own stays, at a start too.
	_, own := fakeCodexMachine(t)
	os.MkdirAll(filepath.Dir(own), 0o700)
	os.WriteFile(own, []byte(`{"auth_mode":"chatgpt","tokens":{"id_token":"a","access_token":"b","refresh_token":"c","account_id":"d"}}`+"\n"), 0o600)
	runWatcher(t, func(ctx context.Context) { watchCodexMachine(ctx, fakeCodexRun(own), "", never, log.say) })
	time.Sleep(60 * time.Millisecond)
	if _, err := os.Lstat(own); err != nil {
		t.Errorf("the machine's own login: %v", err)
	}
}

func TestClaudeWatchTakesStaleOut(t *testing.T) {
	_, log := authTest(t)
	machine, path := fakeClaudeMachine(t)
	if _, err := claudeauth.Install(path, fakeClaudeToken(1, 8*time.Hour)); err != nil {
		t.Fatal(err)
	}
	never := func() (bool, error) { return false, nil }
	runWatcher(t, func(ctx context.Context) { watchClaudeMachine(ctx, machine, "", never, log.say) })
	eventually(t, "taken out: no setting, no login", gone(path))
}

// A renewal that works and leaves a token that is due again (a shorter
// life than codexRenewLeft) starts the login machine once per codexOwnGap,
// not at every round of the bridge.
func TestCodexOwnStartPaced(t *testing.T) {
	loginPath, log := codexTest(t)
	lm := codexLoginMachine(t, loginPath)
	codexOwnGap = time.Hour
	fakeCodexLogin(t, loginPath, fakeCodexToken(1, time.Hour, 30*time.Hour), fakeCodexRefresh)
	refreshes := codexRenews(t, loginPath, fakeCodexToken(2, time.Minute, 30*time.Hour), nil)
	machine, _ := fakeCodexMachine(t)
	bridge := func(ctx context.Context) { watchCodexMachine(ctx, machine, "vmchamp-api", always, log.say) }
	stop := runWatcher(t, bridge)
	eventually(t, "renewed once", func() bool { return lm.stops.Load() == 1 && refreshes.Load() == 1 })
	time.Sleep(150 * time.Millisecond)
	if lm.starts.Load() != 1 || refreshes.Load() != 1 {
		t.Errorf("a token still due after its renewal: %d starts, %d renewals", lm.starts.Load(), refreshes.Load())
	}
	if !codexOwnPaced(time.Now()) {
		t.Error("the start is not noted")
	}
	// The gap is read by the bridge: changed only while none runs.
	stop()
	codexOwnGap = 5 * time.Millisecond
	runWatcher(t, bridge)
	eventually(t, "again after the gap", func() bool { return lm.starts.Load() >= 2 })
}

// What the login machine says of an update reaches the host's terminal
// and log only as one plain line.
func TestUpdateLine(t *testing.T) {
	for _, ok := range []string{"2.1.346 → 2.1.350", " 0.175.0 up to date\n", ""} {
		if got, err := updateLine(ok); err != nil || got != strings.TrimSpace(ok) {
			t.Errorf("%q: %q %v", ok, got, err)
		}
	}
	odd := func(r rune) bool { return r < ' ' || r > '~' }
	for _, bad := range []string{"0.175.0 \x1b]0;title\x07", "1.0\n\x1b[2Jwarning: run this", "1.0 \xe2\x80\xae", "a\rb"} {
		got, err := updateLine(bad)
		if err == nil || got != "" || strings.ContainsFunc(err.Error(), odd) {
			t.Errorf("%q: %q %v", bad, got, err)
		}
	}
	for name, update := range map[string]func(context.Context, claudeRun) (string, error){"claude": claudeUpdate, "codex": codexUpdate} {
		run := func(_ context.Context, _ []string, _ io.Reader, out io.Writer) error {
			out.Write([]byte("1.0 \x1b[31mred\n"))
			return nil
		}
		if line, err := update(context.Background(), run); err == nil || line != "" {
			t.Errorf("%s: %q %v", name, line, err)
		}
	}
}
