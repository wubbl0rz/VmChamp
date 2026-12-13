package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// Fake credentials only: no real token is ever in a test.
const (
	fakeClaudeRefresh = "sk-ant-ort01-FAKE-refresh-in-login-machine"
	fakeClaudeAccess  = "sk-ant-oat01-FAKE-access-"
)

func fakeClaudeToken(n int, until time.Duration) claudeauth.Token {
	return claudeauth.Token{AccessToken: fmt.Sprintf("%s%04d", fakeClaudeAccess, n), ExpiresAt: time.Now().Add(until).UnixMilli(), Scopes: []string{"user:inference", "user:profile"}}
}

// fakeClaudeMachine is claudeRun on a machine whose home is a temp dir: the
// guest tool runs in this process, its exit codes as the engine's.
func fakeClaudeMachine(t *testing.T) (claudeRun, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), claudeauth.CredFile)
	return func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
		if in == nil {
			in = strings.NewReader("")
		}
		err := guestClaudeAuth(path, args[0], in, out)
		if e, ok := errors.AsType[*claudeExit](err); ok {
			return &engine.ExecError{Command: args, Code: e.code, Output: e.Error()}
		}
		return err
	}, path
}

// authTest points the host's auth dir at a temp dir and makes the
// watchers fast; log collects what they say.
func authTest(t *testing.T) (tokenFile string, log *authLog) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "auth")
	os.MkdirAll(dir, 0o700)
	oldDir, oldPush, oldSource, oldRecheck := authDir, claudePushEvery, claudeSourceEvery, claudeRecheckEvery
	authDir = func() (string, error) { return dir, nil }
	claudePushEvery, claudeSourceEvery, claudeRecheckEvery = 5*time.Millisecond, 5*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() {
		authDir, claudePushEvery, claudeSourceEvery, claudeRecheckEvery = oldDir, oldPush, oldSource, oldRecheck
	})
	tokenFile, _ = claudeTokenFile()
	return tokenFile, &authLog{}
}

type authLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *authLog) say(f string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(f, a...))
}

func (l *authLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

// noTokens fails if s shows any token.
func noTokens(t *testing.T, what, s string) {
	t.Helper()
	if strings.Contains(s, "FAKE") || strings.Contains(s, "sk-ant") {
		t.Errorf("%s shows a token: %s", what, s)
	}
}

// eventually waits up to 5 s for cond.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("not within 5 s: %s", what)
}

func machineToken(path string) claudeauth.Token {
	b, err := os.ReadFile(path)
	if err != nil {
		return claudeauth.Token{}
	}
	t, _ := claudeauth.FromLogin(b)
	return t
}

func runWatcher(t *testing.T, f func(ctx context.Context)) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

// The login machine's refresh token never leaves it: not to the host's
// token file, not into a machine, not into the log.
func TestClaudeSourceNeverForwardsRefresh(t *testing.T) {
	tokenFile, log := authTest(t)
	login, loginPath := fakeClaudeMachine(t)
	tok := fakeClaudeToken(1, 8*time.Hour)
	o := map[string]any{"accessToken": tok.AccessToken, "expiresAt": tok.ExpiresAt, "scopes": tok.Scopes, "refreshToken": fakeClaudeRefresh}
	b, _ := json.Marshal(map[string]any{"claudeAiOauth": o})
	os.MkdirAll(filepath.Dir(loginPath), 0o700)
	os.WriteFile(loginPath, b, 0o600)

	machine, machinePath := fakeClaudeMachine(t)
	runWatcher(t, func(ctx context.Context) { watchClaudeSource(ctx, login, log.say) })
	runWatcher(t, func(ctx context.Context) {
		watchClaudePush(ctx, machine, func() (bool, error) { return true, nil }, log.say)
	})
	eventually(t, "the machine has the token", func() bool { return machineToken(machinePath).Same(tok) })
	for _, f := range []string{tokenFile, machinePath} {
		got, _ := os.ReadFile(f)
		if strings.Contains(string(got), fakeClaudeRefresh) || strings.Contains(string(got), "refreshToken") {
			t.Errorf("%s has the refresh token: %s", f, got)
		}
		if fi, _ := os.Stat(f); fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v", f, fi.Mode())
		}
	}
	noTokens(t, "the log", log.String())
}

// A new token reaches the machine; auth = none and a logout take it
// out again.
func TestClaudePushAfterChange(t *testing.T) {
	tokenFile, log := authTest(t)
	machine, machinePath := fakeClaudeMachine(t)
	var on atomic.Bool
	on.Store(true)
	t1, t2 := fakeClaudeToken(1, 8*time.Hour), fakeClaudeToken(2, 8*time.Hour)
	if err := claudeauth.Save(tokenFile, t1); err != nil {
		t.Fatal(err)
	}
	runWatcher(t, func(ctx context.Context) {
		watchClaudePush(ctx, machine, func() (bool, error) { return on.Load(), nil }, log.say)
	})
	eventually(t, "first token", func() bool { return machineToken(machinePath).Same(t1) })
	claudeauth.Save(tokenFile, t2)
	eventually(t, "the new token", func() bool { return machineToken(machinePath).Same(t2) })
	on.Store(false)
	eventually(t, "setting off: taken out", func() bool { _, err := os.Stat(machinePath); return os.IsNotExist(err) })
	on.Store(true)
	eventually(t, "on again", func() bool { return machineToken(machinePath).Same(t2) })
	os.Remove(tokenFile) // vmchamp auth claude logout
	eventually(t, "logout: taken out", func() bool { _, err := os.Stat(machinePath); return os.IsNotExist(err) })
	noTokens(t, "the log", log.String())
}

// An expired token is not handed on.
func TestClaudePushNotExpired(t *testing.T) {
	tokenFile, log := authTest(t)
	machine, machinePath := fakeClaudeMachine(t)
	claudeauth.Save(tokenFile, fakeClaudeToken(1, -time.Minute))
	runWatcher(t, func(ctx context.Context) {
		watchClaudePush(ctx, machine, func() (bool, error) { return true, nil }, log.say)
	})
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(machinePath); !os.IsNotExist(err) {
		t.Errorf("expired token handed on: %v", err)
	}
}

// A machine whose Claude Code logged in itself keeps its login, whatever
// the setting says; the log says so once.
func TestClaudePushKeepsOwnLogin(t *testing.T) {
	tokenFile, log := authTest(t)
	machine, machinePath := fakeClaudeMachine(t)
	own := `{"claudeAiOauth":{"accessToken":"own-FAKE","refreshToken":"own-refresh-FAKE","expiresAt":1,"scopes":["a"]}}`
	os.MkdirAll(filepath.Dir(machinePath), 0o700)
	os.WriteFile(machinePath, []byte(own), 0o600)
	claudeauth.Save(tokenFile, fakeClaudeToken(1, 8*time.Hour))
	var on atomic.Bool
	on.Store(true)
	runWatcher(t, func(ctx context.Context) {
		watchClaudePush(ctx, machine, func() (bool, error) { return on.Load(), nil }, log.say)
	})
	eventually(t, "said once", func() bool { return strings.Contains(log.String(), "login of its own") })
	time.Sleep(30 * time.Millisecond)
	on.Store(false)
	time.Sleep(30 * time.Millisecond)
	if b, _ := os.ReadFile(machinePath); string(b) != own {
		t.Errorf("own login changed: %s", b)
	}
	if n := strings.Count(log.String(), "login of its own"); n != 1 {
		t.Errorf("said %d times:\n%s", n, log)
	}
}

// fakeLogin writes the login machine's credentials: tok, a refresh token
// and the sign-in end ends.
func fakeLogin(t *testing.T, path string, tok claudeauth.Token, ends time.Time) {
	t.Helper()
	o := map[string]any{"accessToken": tok.AccessToken, "expiresAt": tok.ExpiresAt, "scopes": tok.Scopes,
		"refreshToken": fakeClaudeRefresh, "refreshTokenExpiresAt": ends.UnixMilli()}
	b, _ := json.Marshal(map[string]any{"claudeAiOauth": o})
	os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// countRefresh makes claudeRefresh count its calls (and do do, if set).
func countRefresh(t *testing.T, do func()) *atomic.Int32 {
	var n atomic.Int32
	old := claudeRefresh
	claudeRefresh = func(context.Context, claudeRun) error {
		n.Add(1)
		if do != nil {
			do()
		}
		return nil
	}
	t.Cleanup(func() { claudeRefresh = old })
	return &n
}

// In the token's last 4 minutes the login machine is made to refresh
// (claudeRefresh: claude doctor renews at 5 or less), at most once a
// minute; a logout there takes the host's token back.
func TestClaudeSourceRefreshTrigger(t *testing.T) {
	tokenFile, log := authTest(t)
	login, loginPath := fakeClaudeMachine(t)
	triggers := countRefresh(t, nil)
	fakeLogin(t, loginPath, fakeClaudeToken(1, 3*time.Minute), time.Now().Add(30*24*time.Hour))
	runWatcher(t, func(ctx context.Context) { watchClaudeSource(ctx, login, log.say) })
	eventually(t, "trigger", func() bool { return triggers.Load() > 0 })
	time.Sleep(50 * time.Millisecond)
	if n := triggers.Load(); n != 1 {
		t.Errorf("%d triggers within claudeRefreshGap", n)
	}
	os.Remove(loginPath) // claude auth logout there
	eventually(t, "host token gone", func() bool { _, err := os.Stat(tokenFile); return os.IsNotExist(err) })
	noTokens(t, "the log", log.String())
}

// At 10 minutes left nothing is triggered yet (claude doctor would not
// renew it then).
func TestClaudeSourceNoTriggerEarly(t *testing.T) {
	tokenFile, log := authTest(t)
	login, loginPath := fakeClaudeMachine(t)
	triggers := countRefresh(t, nil)
	tok := fakeClaudeToken(1, 10*time.Minute)
	fakeLogin(t, loginPath, tok, time.Now().Add(30*24*time.Hour))
	runWatcher(t, func(ctx context.Context) { watchClaudeSource(ctx, login, log.say) })
	eventually(t, "token saved", func() bool { got, _ := claudeauth.Load(tokenFile); return got.Same(tok) })
	time.Sleep(50 * time.Millisecond)
	if n := triggers.Load(); n != 0 {
		t.Errorf("%d triggers at 10 minutes left", n)
	}
}

// A refresh that left the token near its end is tried again after the
// gap, not before.
func TestClaudeSourceRefreshRetry(t *testing.T) {
	_, log := authTest(t)
	old := claudeRefreshGap
	claudeRefreshGap = 30 * time.Millisecond
	t.Cleanup(func() { claudeRefreshGap = old })
	login, loginPath := fakeClaudeMachine(t)
	triggers := countRefresh(t, nil)
	fakeLogin(t, loginPath, fakeClaudeToken(1, time.Minute), time.Now().Add(30*24*time.Hour))
	start := time.Now()
	runWatcher(t, func(ctx context.Context) { watchClaudeSource(ctx, login, log.say) })
	eventually(t, "a second trigger", func() bool { return triggers.Load() >= 2 })
	if d := time.Since(start); d < claudeRefreshGap {
		t.Errorf("second trigger after %v, within the gap %v", d, claudeRefreshGap)
	}
}

// The login machine's bridge keeps the sign-in end on the host, 0600, a
// number only, new with each new token; never a refresh token, and never
// in a machine.
func TestClaudeSourceSavesEnds(t *testing.T) {
	tokenFile, log := authTest(t)
	endsFile, _ := claudeEndsFile()
	login, loginPath := fakeClaudeMachine(t)
	machine, machinePath := fakeClaudeMachine(t)
	ends1 := time.UnixMilli(time.Now().Add(28 * 24 * time.Hour).UnixMilli())
	fakeLogin(t, loginPath, fakeClaudeToken(1, 8*time.Hour), ends1)
	runWatcher(t, func(ctx context.Context) { watchClaudeSource(ctx, login, log.say) })
	runWatcher(t, func(ctx context.Context) {
		watchClaudePush(ctx, machine, func() (bool, error) { return true, nil }, log.say)
	})
	eventually(t, "ends saved", func() bool { got, err := claudeauth.LoadEnds(endsFile); return err == nil && got.Equal(ends1) })
	tok2 := fakeClaudeToken(2, 8*time.Hour)
	ends2 := ends1.Add(24 * time.Hour)
	fakeLogin(t, loginPath, tok2, ends2)
	eventually(t, "new ends saved", func() bool { got, err := claudeauth.LoadEnds(endsFile); return err == nil && got.Equal(ends2) })
	eventually(t, "the machine has the new token", func() bool { return machineToken(machinePath).Same(tok2) })
	b, _ := os.ReadFile(endsFile)
	if string(b) != claudeauth.FormatEnds(ends2)+"\n" {
		t.Errorf("ends file %q", b)
	}
	if fi, _ := os.Stat(endsFile); fi.Mode().Perm() != 0o600 {
		t.Errorf("ends file mode %v", fi.Mode())
	}
	for _, f := range []string{tokenFile, endsFile, machinePath} {
		got, _ := os.ReadFile(f)
		if strings.Contains(string(got), fakeClaudeRefresh) || strings.Contains(string(got), "refresh") {
			t.Errorf("%s has the refresh token: %s", f, got)
		}
	}
	if got, _ := os.ReadFile(machinePath); strings.Contains(string(got), claudeauth.FormatEnds(ends2)) {
		t.Errorf("the machine got the sign-in end: %s", got)
	}
	os.Remove(loginPath) // logged out there
	eventually(t, "ends gone", func() bool { _, err := os.Stat(endsFile); return os.IsNotExist(err) })
	noTokens(t, "the log", log.String())
}

// fakeStartOut is a machine start's task.
type fakeStartOut struct {
	warns, hints []string
	paused       int
}

func (o *fakeStartOut) Warn(f string, a ...any) { o.warns = append(o.warns, fmt.Sprintf(f, a...)) }
func (o *fakeStartOut) Hint(f string, a ...any) { o.hints = append(o.hints, fmt.Sprintf(f, a...)) }
func (o *fakeStartOut) Pause() func()           { o.paused++; return func() {} }

// A machine's start says when the sign-in ends within 3 days (a hint)
// or has ended (a warning), naming the login on the host; not before.
func TestClaudeEndsSay(t *testing.T) {
	authTest(t)
	endsFile, _ := claudeEndsFile()
	now := time.Now()
	for _, c := range []struct {
		in           time.Duration
		warns, hints int
		say          string
	}{
		{5 * 24 * time.Hour, 0, 0, ""},
		{3*24*time.Hour + time.Hour, 0, 0, ""},
		{2 * 24 * time.Hour, 0, 1, "ends " + whenLong(now.Add(2*24*time.Hour)) + " (in 2 days)"},
		{-time.Hour, 1, 0, "ended " + whenLong(now.Add(-time.Hour)) + " (1 h ago)"},
	} {
		if err := claudeauth.SaveEnds(endsFile, now.Add(c.in)); err != nil {
			t.Fatal(err)
		}
		o := &fakeStartOut{}
		claudeEndsSay(o, now)
		if len(o.warns) != c.warns || len(o.hints) != c.hints {
			t.Errorf("%v: warns %q hints %q", c.in, o.warns, o.hints)
			continue
		}
		if all := strings.Join(append(o.warns, o.hints...), ""); c.say != "" && (!strings.Contains(all, c.say) || !strings.Contains(all, "vmchamp auth claude login on the host (not /login in the machine)")) {
			t.Errorf("%v: %q, want %q", c.in, all, c.say)
		}
	}
}

// loginMachine makes claudeLoginRun the fake login machine run (nil: none)
// and counts its calls.
func loginMachine(t *testing.T, run claudeRun) *atomic.Int32 {
	var n atomic.Int32
	old := claudeLoginRun
	claudeLoginRun = func(context.Context) (claudeRun, error) { n.Add(1); return run, nil }
	t.Cleanup(func() { claudeLoginRun = old })
	return &n
}

// A machine starting while the host's token is within 4 minutes of its
// end has the login machine renew it first and hands on the new one (a
// claude that starts with an invalid token exits); a token with time left
// does not wake the login machine.
func TestClaudeStartRenews(t *testing.T) {
	tokenFile, _ := authTest(t)
	endsFile, _ := claudeEndsFile()
	login, loginPath := fakeClaudeMachine(t)
	starts := loginMachine(t, login)
	old, renewed := fakeClaudeToken(1, 2*time.Minute), fakeClaudeToken(2, 8*time.Hour)
	ends := time.UnixMilli(time.Now().Add(28 * 24 * time.Hour).UnixMilli())
	fakeLogin(t, loginPath, old, ends)
	claudeauth.Save(tokenFile, old)
	refreshes := countRefresh(t, func() { fakeLogin(t, loginPath, renewed, ends) })

	o := &fakeStartOut{}
	got, ok := claudeStartToken(context.Background(), o)
	if !ok || !got.Same(renewed) {
		t.Fatalf("got %v %v, want the renewed token; warns %q", got, ok, o.warns)
	}
	if starts.Load() != 1 || refreshes.Load() != 1 {
		t.Errorf("login machine %d times, refreshes %d", starts.Load(), refreshes.Load())
	}
	if host, _ := claudeauth.Load(tokenFile); !host.Same(renewed) {
		t.Errorf("host token %v", host)
	}
	if e, err := claudeauth.LoadEnds(endsFile); err != nil || !e.Equal(ends) {
		t.Errorf("host ends %v %v", e, err)
	}
	if len(o.warns) != 0 {
		t.Errorf("warned %q", o.warns)
	}

	// Time left: neither the login machine nor a refresh.
	got, ok = claudeStartToken(context.Background(), &fakeStartOut{})
	if !ok || !got.Same(renewed) || starts.Load() != 1 || refreshes.Load() != 1 {
		t.Errorf("valid token: %v %v, login machine %d, refreshes %d", got, ok, starts.Load(), refreshes.Load())
	}
}

// Without a login machine an expired token is not handed on, and the
// start says why; without a login at all it names the login command.
func TestClaudeStartNoLoginMachine(t *testing.T) {
	tokenFile, _ := authTest(t)
	loginMachine(t, nil)
	o := &fakeStartOut{}
	if _, ok := claudeStartToken(context.Background(), o); ok || !strings.Contains(strings.Join(o.warns, "\n"), "vmchamp auth claude login") {
		t.Errorf("no login: ok %v, warns %q", ok, o.warns)
	}
	claudeauth.Save(tokenFile, fakeClaudeToken(1, -time.Minute))
	o = &fakeStartOut{}
	if _, ok := claudeStartToken(context.Background(), o); ok || len(o.warns) != 2 {
		t.Errorf("expired, no login machine: ok %v, warns %q", ok, o.warns)
	}
}

// Claude Code may write over the machine's copy after a 401 (expiresAt 0,
// anthropics/claude-code issue 76561): the bridge puts the token back
// without waiting for the next one, and says so.
func TestClaudePushPutsBack(t *testing.T) {
	tokenFile, log := authTest(t)
	machine, machinePath := fakeClaudeMachine(t)
	tok := fakeClaudeToken(1, 8*time.Hour)
	claudeauth.Save(tokenFile, tok)
	runWatcher(t, func(ctx context.Context) {
		watchClaudePush(ctx, machine, func() (bool, error) { return true, nil }, log.say)
	})
	eventually(t, "handed on", func() bool { return machineToken(machinePath).Same(tok) })
	gutted := tok
	gutted.ExpiresAt = 0
	b, _ := json.Marshal(map[string]any{"claudeAiOauth": gutted})
	os.WriteFile(machinePath, b, 0o600)
	eventually(t, "put back", func() bool { return machineToken(machinePath).Same(tok) })
	eventually(t, "said", func() bool { return strings.Contains(log.String(), "put back") })
	noTokens(t, "the log", log.String())
}

// A first vmchamp auth claude login that stopped after the settings were saved left the
// login machine without its rule; the next one adds it, once.
func TestClaudeEnsureRule(t *testing.T) {
	p := isolatedProject(t)
	for range 2 {
		if err := claudeEnsureRule(p); err != nil {
			t.Fatal(err)
		}
	}
	path, _ := p.RulesFile()
	b, _ := os.ReadFile(path)
	if n := strings.Count(string(b), "\n"+claudeRule+"\n"); n != 1 {
		t.Fatalf("rule %d times in\n%s", n, b)
	}
}

// vmchamp auth completes claude, then claude's commands.
func TestAuthComplete(t *testing.T) {
	for _, c := range []struct {
		words []string
		want  string
	}{
		{[]string{""}, "claude"},
		{[]string{"claude", ""}, "login refresh logout"},
		{[]string{"claude", "re"}, "refresh"},
		{[]string{"claude", "login", ""}, ""},
		{[]string{"other", ""}, ""},
	} {
		var b strings.Builder
		authComplete(context.Background(), &b, c.words)
		var got []string
		for _, l := range strings.Split(strings.TrimSpace(b.String()), "\n") {
			if w, _, _ := strings.Cut(l, "\t"); w != "" {
				got = append(got, w)
			}
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%q: %q, want %q", c.words, got, c.want)
		}
	}
	if c := findComp(t, compCommands(), "auth"); c.dynamic != "internal complete auth" {
		t.Errorf("auth completes with %q", c.dynamic)
	}
}

// Usage errors name the valid words.
func TestAuthUsage(t *testing.T) {
	for args, want := range map[string]string{
		"auth other":         "want claude",
		"auth claude":        "want one of login, refresh, logout",
		"auth claude status": "want one of login, refresh, logout",
	} {
		_, stderr, code := runMain(t, strings.Fields(args)...)
		if code != 2 || !strings.Contains(stderr, want) {
			t.Errorf("%s: exit %d, %q, want %q", args, code, stderr, want)
		}
	}
}
