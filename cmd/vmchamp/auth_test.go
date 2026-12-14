package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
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
	oldUpdate, oldDelay := claudeUpdate, claudeUpdateDelay
	authDir = func() (string, error) { return dir, nil }
	claudePushEvery, claudeSourceEvery, claudeRecheckEvery = 5*time.Millisecond, 5*time.Millisecond, 20*time.Millisecond
	// No update unless a test asks for one (claudeUpdateDelay 0).
	claudeUpdateDelay = time.Hour
	claudeUpdate = func(context.Context, claudeRun) (string, error) { return "", errors.New("no update in this test") }
	t.Cleanup(func() {
		authDir, claudePushEvery, claudeSourceEvery, claudeRecheckEvery = oldDir, oldPush, oldSource, oldRecheck
		claudeUpdate, claudeUpdateDelay = oldUpdate, oldDelay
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
	loginP := isolatedProject(t)
	tok := fakeClaudeToken(1, 8*time.Hour)
	o := map[string]any{"accessToken": tok.AccessToken, "expiresAt": tok.ExpiresAt, "scopes": tok.Scopes, "refreshToken": fakeClaudeRefresh}
	b, _ := json.Marshal(map[string]any{"claudeAiOauth": o})
	os.MkdirAll(filepath.Dir(loginPath), 0o700)
	os.WriteFile(loginPath, b, 0o600)

	machine, machinePath := fakeClaudeMachine(t)
	runWatcher(t, func(ctx context.Context) { watchClaudeSource(ctx, loginP, login, log.say) })
	runWatcher(t, func(ctx context.Context) {
		watchClaudePush(ctx, machine, "", func() (bool, error) { return true, nil }, log.say)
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
		watchClaudePush(ctx, machine, "", func() (bool, error) { return on.Load(), nil }, log.say)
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
		watchClaudePush(ctx, machine, "", func() (bool, error) { return true, nil }, log.say)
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
		watchClaudePush(ctx, machine, "", func() (bool, error) { return on.Load(), nil }, log.say)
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
	loginP := isolatedProject(t)
	triggers := countRefresh(t, nil)
	fakeLogin(t, loginPath, fakeClaudeToken(1, 3*time.Minute), time.Now().Add(30*24*time.Hour))
	runWatcher(t, func(ctx context.Context) { watchClaudeSource(ctx, loginP, login, log.say) })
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
	loginP := isolatedProject(t)
	triggers := countRefresh(t, nil)
	tok := fakeClaudeToken(1, 10*time.Minute)
	fakeLogin(t, loginPath, tok, time.Now().Add(30*24*time.Hour))
	runWatcher(t, func(ctx context.Context) { watchClaudeSource(ctx, loginP, login, log.say) })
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
	loginP := isolatedProject(t)
	triggers := countRefresh(t, nil)
	fakeLogin(t, loginPath, fakeClaudeToken(1, time.Minute), time.Now().Add(30*24*time.Hour))
	start := time.Now()
	runWatcher(t, func(ctx context.Context) { watchClaudeSource(ctx, loginP, login, log.say) })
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
	loginP := isolatedProject(t)
	machine, machinePath := fakeClaudeMachine(t)
	ends1 := time.UnixMilli(time.Now().Add(28 * 24 * time.Hour).UnixMilli())
	fakeLogin(t, loginPath, fakeClaudeToken(1, 8*time.Hour), ends1)
	runWatcher(t, func(ctx context.Context) { watchClaudeSource(ctx, loginP, login, log.say) })
	runWatcher(t, func(ctx context.Context) {
		watchClaudePush(ctx, machine, "", func() (bool, error) { return true, nil }, log.say)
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
		watchClaudePush(ctx, machine, "", func() (bool, error) { return true, nil }, log.say)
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
		{[]string{""}, "claude ssh add rm"},
		{[]string{"claude", ""}, "status login refresh logout"},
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
		"auth other":        "one of claude, ssh, add, rm",
		"auth add":          "which tool? As in: vmchamp auth add claude",
		"auth claude -m x":  "-m is add's and rm's",
		"auth claude":       "want one of status, login, refresh, logout",
		"auth claude other": "want one of status, login, refresh, logout",
	} {
		_, stderr, code := runMain(t, strings.Fields(args)...)
		if code != 2 || !strings.Contains(stderr, want) {
			t.Errorf("%s: exit %d, %q, want %q", args, code, stderr, want)
		}
	}
}

// auth add|rm change the setting auth (sorted, once) and say so; again
// they change nothing and say that; an unknown tool is refused. After add
// claude: the rule hint only in network filtered without a rule for
// @claude-code (never the rule itself), the login hint only without a login.
func TestAuthAddRm(t *testing.T) {
	p := isolatedProject(t)
	tokenFile, _ := authTest(t)
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Network: engine.NetFiltered})
	load := func() *settings.Settings {
		path, _ := p.SettingsFile()
		s, err := settings.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	change := func(add bool, tools ...string) (string, error) {
		var b strings.Builder
		err := authChange(context.Background(), &b, add, p.Dir, tools)
		return b.String(), err
	}
	ruleCmd := "vmchamp filter add -m " + p.Name + " allow name/https @claude-code:@https"

	out, err := change(true, "claude", "claude")
	if err != nil || !slices.Equal(load().Auth, []string{"claude"}) {
		t.Fatalf("add: %v %q", err, load().Auth)
	}
	for _, want := range []string{"auth: claude added", "within seconds, no restart", ruleCmd, "claude: no shared login yet: vmchamp auth claude login"} {
		if !strings.Contains(out, want) {
			t.Errorf("add: no %q in\n%s", want, out)
		}
	}
	if hasClaudeRule(p) {
		t.Error("add claude added the rule")
	}
	if out, err = change(true, "claude"); err != nil || !strings.Contains(out, "has auth claude already") || strings.Contains(out, "added") {
		t.Errorf("add again: %v\n%s", err, out)
	}
	if _, err = change(true, "codex"); err == nil || !strings.Contains(err.Error(), "claude") {
		t.Errorf("unknown tool: %v", err)
	}
	if _, err = change(false, "claude", "codex"); err == nil || !slices.Equal(load().Auth, []string{"claude"}) {
		t.Errorf("rm with an unknown tool: %v %q", err, load().Auth)
	}

	out, err = change(false, "claude")
	if err != nil || load().Auth != nil || !strings.Contains(out, "auth: claude removed") || !strings.Contains(out, "takes the login out within seconds") {
		t.Errorf("rm: %v %q\n%s", err, load().Auth, out)
	}
	if out, err = change(false, "claude"); err != nil || !strings.Contains(out, "has no auth claude") || strings.Contains(out, "removed") {
		t.Errorf("rm again: %v\n%s", err, out)
	}

	// With the rule and a login: no hints.
	if err := claudeEnsureRule(p); err != nil {
		t.Fatal(err)
	}
	claudeauth.Save(tokenFile, fakeClaudeToken(1, 8*time.Hour))
	if out, _ = change(true, "claude"); strings.Contains(out, "hint") || strings.Contains(out, "warning") {
		t.Errorf("hints with the rule and a login:\n%s", out)
	}
	// Network internet: no rule hint either.
	change(false, "claude")
	os.Remove(tokenFile)
	s := load()
	s.Network = engine.NetInternet
	mustSave(t, p, s)
	path, _ := p.RulesFile()
	os.Remove(path)
	if out, _ = change(true, "claude"); strings.Contains(out, "filter add") || !strings.Contains(out, "no shared login yet") {
		t.Errorf("network internet:\n%s", out)
	}
}

// auth add completes the tools the project lacks, rm those it has; -m as
// features add.
func TestAuthCompleteTools(t *testing.T) {
	p := isolatedProject(t)
	t.Chdir(p.Dir)
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer})
	words := func(ws ...string) string {
		var b strings.Builder
		authComplete(context.Background(), &b, ws)
		var got []string
		for _, l := range strings.Split(strings.TrimSpace(b.String()), "\n") {
			if w, _, _ := strings.Cut(l, "\t"); w != "" {
				got = append(got, w)
			}
		}
		return strings.Join(got, " ")
	}
	if got := words("add", ""); got != "claude ssh" {
		t.Errorf("add, without: %q", got)
	}
	if got := words("rm", ""); got != "" {
		t.Errorf("rm, without: %q", got)
	}
	if got := words("add", "--"); got != "--machine --help" {
		t.Errorf("add --: %q", got)
	}
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Auth: []string{"claude"}})
	if got := words("add", ""); got != "ssh" {
		t.Errorf("add, with: %q", got)
	}
	if got := words("rm", ""); got != "claude" {
		t.Errorf("rm, with: %q", got)
	}
	if got := words("rm", "claude", ""); got != "" {
		t.Errorf("rm claude: %q", got)
	}
	t.Chdir(t.TempDir()) // -m names it, not the directory
	if got := words("rm", ""); got != "" {
		t.Errorf("rm, elsewhere: %q", got)
	}
	if got := words("rm", "-m", p.Dir, ""); got != "claude" {
		t.Errorf("rm -m DIR: %q", got)
	}
}

// rulesText is p's rules file.
func rulesText(t *testing.T, p *project.Project) string {
	t.Helper()
	_, b, err := readRulesFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The temporary rules (@mise, @github, with their note) are there while f
// runs and gone after, also when it fails; other rules stay as they are,
// a rule of the user's for the same thing too.
func TestClaudeTempRules(t *testing.T) {
	p := isolatedProject(t)
	for _, r := range []string{claudeRule, "allow name/https example.com:@https"} {
		if err := rulesAdd(p, io.Discard, r, "mine", 0, false); err != nil {
			t.Fatal(err)
		}
	}
	before := rulesText(t, p)
	failed := errors.New("mise failed")
	err := claudeWithTempRules(p, func() error {
		during := rulesText(t, p)
		for _, r := range claudeTempRules {
			if !strings.Contains(during, r+"  # "+claudeTempNote) {
				t.Errorf("no %s with its note while installing:\n%s", r, during)
			}
		}
		return failed
	})
	if !errors.Is(err, failed) {
		t.Errorf("err %v", err)
	}
	if after := rulesText(t, p); after != before {
		t.Errorf("rules after a failed install:\n%s\nwant:\n%s", after, before)
	}
	// The user's own @github rule: kept, not duplicated, not taken out.
	if err := rulesAdd(p, io.Discard, "allow name/https @github:@https", "", 0, false); err != nil {
		t.Fatal(err)
	}
	before = rulesText(t, p)
	if err := claudeWithTempRules(p, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if after := rulesText(t, p); after != before {
		t.Errorf("rules after an install, with the user's @github:\n%s\nwant:\n%s", after, before)
	}
}

// At its start the login machine's bridge takes out temporary rules a
// crash left, by their note only.
func TestClaudeSourceTakesOutLeftovers(t *testing.T) {
	_, log := authTest(t)
	login, _ := fakeClaudeMachine(t)
	loginP := isolatedProject(t)
	rulesAdd(loginP, io.Discard, claudeRule, "", 0, false)
	rulesAdd(loginP, io.Discard, "allow name/https @npm:@https", "vmchamp auth: something else", 0, false)
	for _, r := range claudeTempRules {
		rulesAdd(loginP, io.Discard, r, claudeTempNote, 0, false)
	}
	runWatcher(t, func(ctx context.Context) { watchClaudeSource(ctx, loginP, login, log.say) })
	eventually(t, "leftovers gone", func() bool { return !strings.Contains(rulesText(t, loginP), claudeTempNote) })
	got := rulesText(t, loginP)
	for _, want := range []string{claudeRule, "allow name/https @npm:@https  # vmchamp auth: something else"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q gone:\n%s", want, got)
		}
	}
}

// The login machine's bridge updates Claude Code at most once per
// claudeUpdateEvery, with the temporary rules open only meanwhile, and
// saves when (0600); a failed update is not saved and waits for
// claudeUpdateRetry.
func TestClaudeUpdateDaily(t *testing.T) {
	_, log := authTest(t)
	claudeUpdateDelay = 0
	oldRetry := claudeUpdateRetry
	t.Cleanup(func() { claudeUpdateRetry = oldRetry })
	login, loginPath := fakeClaudeMachine(t)
	loginP := isolatedProject(t)
	fakeLogin(t, loginPath, fakeClaudeToken(1, 8*time.Hour), time.Now().Add(30*24*time.Hour))
	var n atomic.Int32
	var fail atomic.Bool
	var rulesOpen atomic.Bool
	claudeUpdate = func(context.Context, claudeRun) (string, error) {
		n.Add(1)
		rulesOpen.Store(strings.Contains(rulesText(t, loginP), "@github:@https  # "+claudeTempNote))
		if fail.Load() {
			return "", errors.New("mise failed")
		}
		return "2.1.346 → 2.1.350", nil
	}
	updated, _ := claudeUpdatedFile()

	fail.Store(true)
	claudeUpdateRetry = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); watchClaudeSource(ctx, loginP, login, log.say) }()
	eventually(t, "a first try", func() bool { return n.Load() == 1 })
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	if n.Load() != 1 {
		t.Errorf("%d tries within claudeUpdateRetry", n.Load())
	}
	if _, err := os.Stat(updated); !os.IsNotExist(err) {
		t.Errorf("a failed update saved: %v", err)
	}
	if !strings.Contains(log.String(), "mise failed") || strings.Contains(rulesText(t, loginP), claudeTempNote) {
		t.Errorf("log:\n%s\nrules:\n%s", log, rulesText(t, loginP))
	}

	fail.Store(false)
	runWatcher(t, func(ctx context.Context) { watchClaudeSource(ctx, loginP, login, log.say) })
	eventually(t, "updated", func() bool { _, ok := claudeLastUpdate(updated); return ok })
	time.Sleep(50 * time.Millisecond)
	if n.Load() != 2 {
		t.Errorf("%d updates, want 2 (one failed, one done)", n.Load())
	}
	if !rulesOpen.Load() || strings.Contains(rulesText(t, loginP), claudeTempNote) {
		t.Errorf("temporary rules not only during the update:\n%s", rulesText(t, loginP))
	}
	if fi, _ := os.Stat(updated); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if !strings.Contains(log.String(), "Claude Code 2.1.346 → 2.1.350") {
		t.Errorf("log:\n%s", log)
	}
	// A new bridge (the login machine restarted) within the day: no update.
	runWatcher(t, func(ctx context.Context) { watchClaudeSource(ctx, loginP, login, log.say) })
	time.Sleep(50 * time.Millisecond)
	if n.Load() != 2 {
		t.Errorf("%d updates after a restart within the day, want 2", n.Load())
	}
	if claudeUpdateDue(time.Now()) || !claudeUpdateDue(time.Now().Add(25*time.Hour)) {
		t.Error("claudeUpdateDue: not by claudeUpdateEvery")
	}
}

// fakeClaudeHome is a login machine's home with a fake claude in mise's
// shims and a fake mise in ~/.local/bin, which record their environment
// and arguments; mise "updates" claude to 2.1.350.
func fakeClaudeHome(t *testing.T) (home, record string) {
	t.Helper()
	home = t.TempDir()
	record = filepath.Join(home, "record")
	shims, bin := filepath.Join(home, claudeShims), filepath.Join(home, ".local", "bin")
	os.MkdirAll(shims, 0o755)
	os.MkdirAll(bin, 0o755)
	claude := func(v string) string {
		return "#!/bin/sh\n{ echo \"claude $*\"; env; } >> " + record + "\necho '" + v + " (Claude Code)'\n"
	}
	os.WriteFile(filepath.Join(shims, "claude"), []byte(claude("2.1.346")), 0o755)
	mise := "#!/bin/sh\n{ echo \"mise $*\"; env; } >> " + record + "\ncat > " + filepath.Join(shims, "claude") + " <<'EOF'\n" + claude("2.1.350") + "EOF\n"
	os.WriteFile(filepath.Join(bin, "mise"), []byte(mise), 0o755)
	return home, record
}

// claude runs in the login machine with its auto-updater off and mise's
// shims first on PATH; mise installs claude-code@latest, releases at
// least 24 h old; an update says before → after.
func TestClaudeGuestEnv(t *testing.T) {
	home, record := fakeClaudeHome(t)
	if err := claudeRefreshRun(home); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(record)
	shims := filepath.Join(home, claudeShims)
	if !strings.Contains(string(got), "claude doctor") || !strings.Contains(string(got), "\nDISABLE_AUTOUPDATER=1\n") || !strings.Contains(string(got), "\nPATH="+shims+":") {
		t.Errorf("refresh ran:\n%s", got)
	}
	var out, log strings.Builder
	if err := claudeSetup(home, &out); err != nil || !strings.Contains(out.String(), "2.1.346 is there") {
		t.Errorf("setup with claude there: %v %s", err, out.String())
	}
	if got, _ := os.ReadFile(record); strings.Contains(string(got), "mise ") {
		t.Error("setup ran mise with claude there")
	}
	os.Remove(record)
	if err := claudeUpdateRun(home, &out, &log); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "2.1.346 → 2.1.350") {
		t.Errorf("update said %q", out.String())
	}
	got, _ = os.ReadFile(record)
	for _, want := range []string{"mise use -g claude-code@latest\n", "\nMISE_MINIMUM_RELEASE_AGE=24h\n", "\nDISABLE_AUTOUPDATER=1\n"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("update: no %q in\n%s", want, got)
		}
	}
	if !strings.Contains(claudeLoginCommand, "DISABLE_AUTOUPDATER=1 exec claude") || !strings.Contains(claudeLoginCommand, "$HOME/"+claudeShims+":") {
		t.Errorf("login command %s", claudeLoginCommand)
	}
	if !slices.Contains(authMachineArgs(true), "features=mise") {
		t.Errorf("login machine %q without mise", authMachineArgs(true))
	}
}
