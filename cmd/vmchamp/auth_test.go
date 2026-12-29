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
	return fakeClaudeRun(path), path
}

// fakeClaudeRun is claudeRun on the credentials file at path.
func fakeClaudeRun(path string) claudeRun {
	return func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
		if in == nil {
			in = strings.NewReader("")
		}
		err := guestClaudeAuth(path, args[0], in, out)
		if e, ok := errors.AsType[*claudeExit](err); ok {
			return &engine.ExecError{Command: args, Code: e.code, Output: e.Error()}
		}
		return err
	}
}

// countRun counts run's calls of what ("install", "look", ...).
func countRun(run claudeRun, what string) (claudeRun, *atomic.Int32) {
	var n atomic.Int32
	return func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
		if args[0] == what {
			n.Add(1)
		}
		return run(ctx, args, in, out)
	}, &n
}

// farEnds is a sign-in end weeks ahead.
func farEnds() time.Time { return time.UnixMilli(time.Now().Add(28 * 24 * time.Hour).UnixMilli()) }

// watchMachine runs a machine's bridge part (watchClaudeMachine) on a new
// fake machine until the test ends, and returns its credentials file.
func watchMachine(t *testing.T, vm string, on func() (bool, error), log *authLog) string {
	t.Helper()
	machine, path := fakeClaudeMachine(t)
	runWatcher(t, func(ctx context.Context) { watchClaudeMachine(ctx, machine, vm, on, log.say) })
	return path
}

// fakeClaudeMachines makes ms (by name) the running machines with auth =
// claude: authMachines lists them, claudeMachineRun reaches them (nil: it
// fails).
func fakeClaudeMachines(t *testing.T, ms map[string]claudeRun) {
	t.Helper()
	oldList, oldRun := authMachines, claudeMachineRun
	var ams []authToolMachine
	for name := range ms {
		ams = append(ams, authToolMachine{name: name, state: "running", p: project.Scratch(name)})
	}
	slices.SortFunc(ams, func(a, b authToolMachine) int { return strings.Compare(a.name, b.name) })
	authMachines = func(context.Context, string) ([]authToolMachine, error, error) { return ams, nil, nil }
	claudeMachineRun = func(_ context.Context, p *project.Project) (claudeRun, bool, error) {
		if run := ms[p.Name]; run != nil {
			return run, true, nil
		}
		return nil, false, errors.New("the machine does not answer")
	}
	t.Cleanup(func() { authMachines, claudeMachineRun = oldList, oldRun })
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

// runWatcher runs f until the test ends, or until stop: it returns when f
// has returned.
func runWatcher(t *testing.T, f func(ctx context.Context)) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f(ctx) }()
	stop = func() { cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

// The login machine's token reaches the machine, a new one too; auth =
// none and a logout take it out again.
func TestClaudePushAfterChange(t *testing.T) {
	loginPath, log := authTest(t)
	var on atomic.Bool
	on.Store(true)
	t1, t2 := fakeClaudeToken(1, 8*time.Hour), fakeClaudeToken(2, 8*time.Hour)
	fakeLogin(t, loginPath, t1, farEnds())
	machinePath := watchMachine(t, "", func() (bool, error) { return on.Load(), nil }, log)
	eventually(t, "first token", func() bool { return machineToken(machinePath).Same(t1) })
	fakeLogin(t, loginPath, t2, farEnds())
	eventually(t, "the new token", func() bool { return machineToken(machinePath).Same(t2) })
	on.Store(false)
	eventually(t, "setting off: taken out", func() bool { _, err := os.Stat(machinePath); return os.IsNotExist(err) })
	on.Store(true)
	eventually(t, "on again", func() bool { return machineToken(machinePath).Same(t2) })
	os.Remove(loginPath) // vmchamp auth claude logout
	eventually(t, "logout: taken out", func() bool { _, err := os.Stat(machinePath); return os.IsNotExist(err) })
	noTokens(t, "the log", log.String())
}

// An expired token is not handed on.
func TestClaudePushNotExpired(t *testing.T) {
	loginPath, log := authTest(t)
	fakeLogin(t, loginPath, fakeClaudeToken(1, -time.Minute), farEnds())
	machinePath := watchMachine(t, "", always, log)
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(machinePath); !os.IsNotExist(err) {
		t.Errorf("expired token handed on: %v", err)
	}
}

// A machine whose Claude Code logged in itself keeps its login, whatever
// the setting says; the log says so once.
func TestClaudePushKeepsOwnLogin(t *testing.T) {
	loginPath, log := authTest(t)
	machine, machinePath := fakeClaudeMachine(t)
	own := `{"claudeAiOauth":{"accessToken":"own-FAKE","refreshToken":"own-refresh-FAKE","expiresAt":1,"scopes":["a"]}}`
	os.MkdirAll(filepath.Dir(machinePath), 0o700)
	os.WriteFile(machinePath, []byte(own), 0o600)
	fakeLogin(t, loginPath, fakeClaudeToken(1, 8*time.Hour), farEnds())
	var on atomic.Bool
	on.Store(true)
	runWatcher(t, func(ctx context.Context) {
		watchClaudeMachine(ctx, machine, "", func() (bool, error) { return on.Load(), nil }, log.say)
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
	// A start leaves it alone too, and a hand-over to all machines.
	fakeClaudeMachines(t, map[string]claudeRun{"own": machine})
	o := &fakeStartOut{}
	claudeStart(context.Background(), o, machine, "")
	if _, err := claudeSpread(context.Background(), fakeClaudeToken(2, 8*time.Hour), ""); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(machinePath); string(b) != own || !strings.Contains(strings.Join(o.warns, "\n"), "login of its own") {
		t.Errorf("own login after a start and a hand-over: %s, warns %q", b, o.warns)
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

// fakeStartOut is a machine start's task.
type fakeStartOut struct {
	warns, hints, phases []string
	paused               int
}

func (o *fakeStartOut) Warn(f string, a ...any)  { o.warns = append(o.warns, fmt.Sprintf(f, a...)) }
func (o *fakeStartOut) Hint(f string, a ...any)  { o.hints = append(o.hints, fmt.Sprintf(f, a...)) }
func (o *fakeStartOut) Pause() func()            { o.paused++; return func() {} }
func (o *fakeStartOut) Phase(f string, a ...any) { o.phases = append(o.phases, fmt.Sprintf(f, a...)) }

// A machine's start says when the sign-in ends within 3 days (a hint)
// or has ended (a warning), naming the login on the host; not before.
func TestClaudeEndsSay(t *testing.T) {
	authTest(t)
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
		o := &fakeStartOut{}
		claudeEndsSay(o, claudeauth.Login{Ends: now.Add(c.in)}, now)
		if len(o.warns) != c.warns || len(o.hints) != c.hints {
			t.Errorf("%v: warns %q hints %q", c.in, o.warns, o.hints)
			continue
		}
		if all := strings.Join(append(o.warns, o.hints...), ""); c.say != "" && (!strings.Contains(all, c.say) || !strings.Contains(all, "vmchamp auth claude login on the host (not /login in the machine)")) {
			t.Errorf("%v: %q, want %q", c.in, all, c.say)
		}
	}
}

// A machine's start looks in the machine. A token there that holds stays:
// nothing is installed and the login machine is not started. One that does
// not hold is replaced by the login machine's, read from its home, without
// a start of the login machine while that one holds. Only when that one is
// within 4 minutes of its end too, the login machine renews it first (a
// claude that starts with an invalid token exits), the other running
// machines get the new one as well, and it is stopped again.
func TestClaudeStartRenews(t *testing.T) {
	loginPath, _ := authTest(t)
	login := fakeClaudeRun(loginPath)
	lm := loginMachine(t, login)
	old, renewed := fakeClaudeToken(1, 2*time.Minute), fakeClaudeToken(2, 8*time.Hour)
	ends := farEnds()
	fakeLogin(t, loginPath, old, ends)
	refreshes := countRefresh(t, func() { fakeLogin(t, loginPath, renewed, ends) })
	other, otherPath := fakeClaudeMachine(t)
	fakeClaudeMachines(t, map[string]claudeRun{"other": other})

	machine, machinePath := fakeClaudeMachine(t)
	machine, installs := countRun(machine, "install")
	o := &fakeStartOut{}
	claudeStart(context.Background(), o, machine, "vmchamp-api")
	if got := machineToken(machinePath); !got.Same(renewed) || len(o.warns) != 0 {
		t.Fatalf("the machine has %v, want the renewed token; warns %q", got, o.warns)
	}
	if lm.starts.Load() != 1 || refreshes.Load() != 1 || lm.stops.Load() != 1 || lm.running.Load() {
		t.Errorf("login machine started %d times, stopped %d, refreshes %d", lm.starts.Load(), lm.stops.Load(), refreshes.Load())
	}
	if got := machineToken(otherPath); !got.Same(renewed) {
		t.Errorf("the other running machine has %v after the renewal", got)
	}
	if m, ok := claudeMarkLoad("vmchamp-api"); !ok || m.ID != renewed.ID() {
		t.Errorf("mark %+v %v", m, ok)
	}

	// It holds: neither an install nor the login machine.
	claudeStart(context.Background(), o, machine, "vmchamp-api")
	if installs.Load() != 1 || lm.calls.Load() != 1 || len(o.warns) != 0 {
		t.Errorf("a token that holds: %d installs, login machine used %d times, warns %q", installs.Load(), lm.calls.Load(), o.warns)
	}

	// A machine without a token, the login machine's holds: handed on
	// without a start of the login machine.
	fresh, freshPath := fakeClaudeMachine(t)
	claudeStart(context.Background(), o, fresh, "vmchamp-new")
	if got := machineToken(freshPath); !got.Same(renewed) || lm.calls.Load() != 1 || refreshes.Load() != 1 || len(o.warns) != 0 {
		t.Errorf("a new machine: %v, login machine used %d times, warns %q", got, lm.calls.Load(), o.warns)
	}

	// Its token expired while it was stopped: the same.
	os.WriteFile(freshPath, []byte(`{"claudeAiOauth":`+string(fakeClaudeToken(7, -time.Hour).Marshal())+`}`), 0o600)
	claudeStart(context.Background(), o, fresh, "vmchamp-new")
	if got := machineToken(freshPath); !got.Same(renewed) || lm.calls.Load() != 1 || len(o.warns) != 0 {
		t.Errorf("an expired token in the machine: %v, login machine used %d times, warns %q", got, lm.calls.Load(), o.warns)
	}
}

// Without a login the start names the login command and hands on nothing;
// with an expired one and no login machine to renew it, it says why and
// hands on nothing either.
func TestClaudeStartNoLoginMachine(t *testing.T) {
	loginPath, _ := authTest(t)
	loginMachine(t, nil)
	machine, machinePath := fakeClaudeMachine(t)
	o := &fakeStartOut{}
	claudeStart(context.Background(), o, machine, "")
	if len(o.warns) != 1 || !strings.Contains(o.warns[0], "no login yet: vmchamp auth claude login") {
		t.Errorf("no login: warns %q", o.warns)
	}
	fakeLogin(t, loginPath, fakeClaudeToken(1, -time.Minute), farEnds())
	o = &fakeStartOut{}
	claudeStart(context.Background(), o, machine, "")
	if len(o.warns) != 2 || !strings.Contains(o.warns[1], "vmchamp auth claude refresh") {
		t.Errorf("expired, no login machine: warns %q", o.warns)
	}
	if _, err := os.Stat(machinePath); !os.IsNotExist(err) {
		t.Errorf("something was handed on: %v", err)
	}
}

// Claude Code may write over the machine's copy after a 401 (expiresAt 0,
// anthropics/claude-code issue 76561): the bridge sees it in the machine
// and puts the token back without waiting for the next one, and says so.
func TestClaudePushPutsBack(t *testing.T) {
	loginPath, log := authTest(t)
	tok := fakeClaudeToken(1, 8*time.Hour)
	fakeLogin(t, loginPath, tok, farEnds())
	machinePath := watchMachine(t, "", always, log)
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

// vmchamp auth completes claude and codex, then their commands.
func TestAuthComplete(t *testing.T) {
	for _, c := range []struct {
		words []string
		want  string
	}{
		{[]string{""}, "claude codex ssh add rm"},
		{[]string{"codex", ""}, "status login refresh logout"},
		{[]string{"codex", "lo"}, "login logout"},
		{[]string{"codex", "login", ""}, ""},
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

// vmchamp auth ssh completes its commands; add's key file is the shell's
// (the path directive keyfiles), once, and nothing as --name's value; rm
// the machine's key names.
func TestAuthSSHComplete(t *testing.T) {
	p := isolatedProject(t)
	t.Chdir(p.Dir)
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer,
		Auth: []string{"ssh"}, SSHKeys: []string{"deploy", "github:confirm"}})
	for _, c := range []struct {
		words []string
		want  string
	}{
		{[]string{"ssh", ""}, "status\nadd\nrm\nload\nunload"},
		{[]string{"ssh", "add", ""}, "\tkeyfiles"},
		{[]string{"ssh", "add", "~/.ssh/gi"}, "\tkeyfiles"},
		{[]string{"ssh", "add", "--confirm", ""}, "\tkeyfiles"},
		{[]string{"ssh", "add", "--name", "gh", ""}, "\tkeyfiles"},
		{[]string{"ssh", "--name", "gh", "add", ""}, "\tkeyfiles"},
		{[]string{"ssh", "add", "--name", ""}, ""},
		{[]string{"ssh", "add", "~/.ssh/github", ""}, ""},
		{[]string{"ssh", "add", "--"}, "--machine\n--confirm\n--name\n--help"},
		{[]string{"ssh", "rm", ""}, "deploy\ngithub"},
		{[]string{"ssh", "rm", "g"}, "github"},
		{[]string{"ssh", "rm", "github", ""}, ""},
		{[]string{"ssh", "rm", "--"}, "--machine\n--help"},
		{[]string{"ssh", "load", ""}, ""},
		{[]string{"ssh", "unload", ""}, ""},
		{[]string{"ssh", "status", ""}, ""},
		{[]string{"ssh", "load", "--"}, "--help"},
	} {
		var b strings.Builder
		authComplete(context.Background(), &b, c.words)
		var got []string
		for _, l := range strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n") {
			if w, d, _ := strings.Cut(l, "\t"); w != "" {
				got = append(got, w)
			} else if d != "" {
				got = append(got, "\t"+d)
			}
		}
		if strings.Join(got, "\n") != c.want {
			t.Errorf("%q: %q, want %q", c.words, got, c.want)
		}
	}
}

// Usage errors name the valid words.
func TestAuthUsage(t *testing.T) {
	for args, want := range map[string]string{
		"auth other":        "one of claude, codex, ssh, add, rm",
		"auth codex":        "want one of status, login, refresh, logout",
		"auth codex other":  "want one of status, login, refresh, logout",
		"auth codex -m x":   "-m is an option of add and rm",
		"auth add":          "which tool? As in: vmchamp auth add claude",
		"auth claude -m x":  "-m is an option of add and rm",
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
	loginPath, _ := authTest(t)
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
	for _, want := range []string{"auth: claude added", "gets the login now, no restart", ruleCmd, "claude: no login yet: vmchamp auth claude login"} {
		if !strings.Contains(out, want) {
			t.Errorf("add: no %q in\n%s", want, out)
		}
	}
	// The warning before the hint (output style).
	if wi, hi := strings.Index(out, "warning: claude: no login yet"), strings.Index(out, "hint: Claude Code in it reaches Anthropic only with a rule"); wi < 0 || hi < wi {
		t.Errorf("add: warning at %d, hint at %d in\n%s", wi, hi, out)
	}
	if hasClaudeRule(p) {
		t.Error("add claude added the rule")
	}
	if out, err = change(true, "claude"); err != nil || !strings.Contains(out, "has auth claude already") || strings.Contains(out, "added") {
		t.Errorf("add again: %v\n%s", err, out)
	}
	if _, err = change(true, "gemini"); err == nil || !strings.Contains(err.Error(), "claude") {
		t.Errorf("unknown tool: %v", err)
	}
	if _, err = change(false, "claude", "gemini"); err == nil || !slices.Equal(load().Auth, []string{"claude"}) {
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
	fakeLogin(t, loginPath, fakeClaudeToken(1, 8*time.Hour), farEnds())
	if out, _ = change(true, "claude"); strings.Contains(out, "hint") || strings.Contains(out, "warning") {
		t.Errorf("hints with the rule and a login:\n%s", out)
	}
	// Network internet: no rule hint either.
	change(false, "claude")
	os.Remove(loginPath)
	s := load()
	s.Network = engine.NetInternet
	mustSave(t, p, s)
	path, _ := p.RulesFile()
	os.Remove(path)
	if out, _ = change(true, "claude"); strings.Contains(out, "filter add") || !strings.Contains(out, "no login yet") {
		t.Errorf("network internet:\n%s", out)
	}
}

// auth add with several tools: the results first, then every tool's
// warnings, then every tool's hints (output style).
func TestAuthAddProblemsLast(t *testing.T) {
	authTest(t)
	p := isolatedProject(t)
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Network: engine.NetFiltered})
	var b strings.Builder
	if err := authChange(context.Background(), &b, true, p.Dir, []string{"claude", "ssh"}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	var kinds []string
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(l, "warning: "):
			kinds = append(kinds, "warning")
		case strings.HasPrefix(l, "hint: "):
			kinds = append(kinds, "hint")
		case strings.Contains(l, "auth: "):
			kinds = append(kinds, "result")
		}
	}
	if want := []string{"result", "result", "warning", "hint", "hint"}; !slices.Equal(kinds, want) {
		t.Errorf("order %q, want %q in\n%s", kinds, want, out)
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
	if got := words("add", ""); got != "claude codex ssh" {
		t.Errorf("add, without: %q", got)
	}
	if got := words("rm", ""); got != "" {
		t.Errorf("rm, without: %q", got)
	}
	if got := words("add", "--"); got != "--machine --help" {
		t.Errorf("add --: %q", got)
	}
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Auth: []string{"claude"}})
	if got := words("add", ""); got != "codex ssh" {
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

// fakeClaudeHome is a login machine's home with a fake claude in mise's
// shims and a fake mise in ~/.local/bin, which record their environment
// and arguments; mise "updates" claude to 2.1.350. A request (claude -p)
// is answered, unless ~/says is there: then the fake claude prints that
// and fails, after ~/slow's seconds if that is there.
func fakeClaudeHome(t *testing.T) (home, record string) {
	t.Helper()
	home = t.TempDir()
	return home, fakeClaudeIn(home)
}

// fakeClaudeIn makes home a fakeClaudeHome.
func fakeClaudeIn(home string) (record string) {
	record = filepath.Join(home, "record")
	shims, bin := filepath.Join(home, claudeShims), filepath.Join(home, ".local", "bin")
	os.MkdirAll(shims, 0o755)
	os.MkdirAll(bin, 0o755)
	claude := func(v string) string {
		return "#!/bin/sh\n{ echo \"claude $*\"; echo \"cwd $(pwd)\"; env; } >> " + record + `
if [ "$1" = -p ]; then
	if [ -e "$HOME/slow" ]; then exec sleep "$(cat "$HOME/slow")"; fi
	if [ -e "$HOME/says" ]; then cat "$HOME/says"; exit 1; fi
	echo '{"type":"result","subtype":"success","is_error":false,"num_turns":1,"result":"OK"}'
	exit 0
fi
echo '` + v + ` (Claude Code)'
`
	}
	os.WriteFile(filepath.Join(shims, "claude"), []byte(claude("2.1.346")), 0o755)
	mise := "#!/bin/sh\n{ echo \"mise $*\"; env; } >> " + record + "\ncat > " + filepath.Join(shims, "claude") + " <<'EOF'\n" + claude("2.1.350") + "EOF\n"
	os.WriteFile(filepath.Join(bin, "mise"), []byte(mise), 0o755)
	return record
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
