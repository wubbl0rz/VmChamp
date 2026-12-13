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

	"github.com/wubbl0rz/VmChamp/internal/agentlogin"
	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// Fake credentials only: no real token is ever in a test.
const (
	fakeAgentRefresh = "sk-ant-ort01-FAKE-refresh-in-login-machine"
	fakeAgentAccess  = "sk-ant-oat01-FAKE-access-"
)

func fakeAgentToken(n int, until time.Duration) agentlogin.Token {
	return agentlogin.Token{AccessToken: fmt.Sprintf("%s%04d", fakeAgentAccess, n), ExpiresAt: time.Now().Add(until).UnixMilli(), Scopes: []string{"user:inference", "user:profile"}}
}

// fakeAgentMachine is agentRun on a machine whose home is a temp dir: the
// guest tool runs in this process, its exit codes as the engine's.
func fakeAgentMachine(t *testing.T) (agentRun, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), agentlogin.CredFile)
	return func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
		if in == nil {
			in = strings.NewReader("")
		}
		err := guestAgentToken(path, args[0], in, out)
		if e, ok := errors.AsType[*agentExit](err); ok {
			return &engine.ExecError{Command: args, Code: e.code, Output: e.Error()}
		}
		return err
	}, path
}

// agentTest points the host's token file at a temp dir and makes the
// watchers fast; log collects what they say.
func agentTest(t *testing.T) (tokenFile string, log *agentLog) {
	t.Helper()
	tokenFile = filepath.Join(t.TempDir(), "agentlogin", "token")
	oldFile, oldPush, oldSource, oldRecheck := agentTokenFile, agentPushEvery, agentSourceEvery, agentRecheckEvery
	agentTokenFile = func() (string, error) { return tokenFile, nil }
	agentPushEvery, agentSourceEvery, agentRecheckEvery = 5*time.Millisecond, 5*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() {
		agentTokenFile, agentPushEvery, agentSourceEvery, agentRecheckEvery = oldFile, oldPush, oldSource, oldRecheck
	})
	return tokenFile, &agentLog{}
}

type agentLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *agentLog) say(f string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(f, a...))
}

func (l *agentLog) String() string {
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

func machineToken(path string) agentlogin.Token {
	b, err := os.ReadFile(path)
	if err != nil {
		return agentlogin.Token{}
	}
	t, _ := agentlogin.FromLogin(b)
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
func TestAgentSourceNeverForwardsRefresh(t *testing.T) {
	tokenFile, log := agentTest(t)
	login, loginPath := fakeAgentMachine(t)
	tok := fakeAgentToken(1, 8*time.Hour)
	o := map[string]any{"accessToken": tok.AccessToken, "expiresAt": tok.ExpiresAt, "scopes": tok.Scopes, "refreshToken": fakeAgentRefresh}
	b, _ := json.Marshal(map[string]any{"claudeAiOauth": o})
	os.MkdirAll(filepath.Dir(loginPath), 0o700)
	os.WriteFile(loginPath, b, 0o600)

	machine, machinePath := fakeAgentMachine(t)
	runWatcher(t, func(ctx context.Context) { watchAgentSource(ctx, login, log.say) })
	runWatcher(t, func(ctx context.Context) {
		watchAgentPush(ctx, machine, func() (bool, error) { return true, nil }, log.say)
	})
	eventually(t, "the machine has the token", func() bool { return machineToken(machinePath).Same(tok) })
	for _, f := range []string{tokenFile, machinePath} {
		got, _ := os.ReadFile(f)
		if strings.Contains(string(got), fakeAgentRefresh) || strings.Contains(string(got), "refreshToken") {
			t.Errorf("%s has the refresh token: %s", f, got)
		}
		if fi, _ := os.Stat(f); fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v", f, fi.Mode())
		}
	}
	noTokens(t, "the log", log.String())
}

// A new token reaches the machine; agent_login = no and a logout take it
// out again.
func TestAgentPushAfterChange(t *testing.T) {
	tokenFile, log := agentTest(t)
	machine, machinePath := fakeAgentMachine(t)
	var on atomic.Bool
	on.Store(true)
	t1, t2 := fakeAgentToken(1, 8*time.Hour), fakeAgentToken(2, 8*time.Hour)
	if err := agentlogin.Save(tokenFile, t1); err != nil {
		t.Fatal(err)
	}
	runWatcher(t, func(ctx context.Context) {
		watchAgentPush(ctx, machine, func() (bool, error) { return on.Load(), nil }, log.say)
	})
	eventually(t, "first token", func() bool { return machineToken(machinePath).Same(t1) })
	agentlogin.Save(tokenFile, t2)
	eventually(t, "the new token", func() bool { return machineToken(machinePath).Same(t2) })
	on.Store(false)
	eventually(t, "setting off: taken out", func() bool { _, err := os.Stat(machinePath); return os.IsNotExist(err) })
	on.Store(true)
	eventually(t, "on again", func() bool { return machineToken(machinePath).Same(t2) })
	os.Remove(tokenFile) // vmchamp agent logout
	eventually(t, "logout: taken out", func() bool { _, err := os.Stat(machinePath); return os.IsNotExist(err) })
	noTokens(t, "the log", log.String())
}

// An expired token is not handed on.
func TestAgentPushNotExpired(t *testing.T) {
	tokenFile, log := agentTest(t)
	machine, machinePath := fakeAgentMachine(t)
	agentlogin.Save(tokenFile, fakeAgentToken(1, -time.Minute))
	runWatcher(t, func(ctx context.Context) {
		watchAgentPush(ctx, machine, func() (bool, error) { return true, nil }, log.say)
	})
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(machinePath); !os.IsNotExist(err) {
		t.Errorf("expired token handed on: %v", err)
	}
}

// A machine whose Claude Code logged in itself keeps its login, whatever
// the setting says; the log says so once.
func TestAgentPushKeepsOwnLogin(t *testing.T) {
	tokenFile, log := agentTest(t)
	machine, machinePath := fakeAgentMachine(t)
	own := `{"claudeAiOauth":{"accessToken":"own-FAKE","refreshToken":"own-refresh-FAKE","expiresAt":1,"scopes":["a"]}}`
	os.MkdirAll(filepath.Dir(machinePath), 0o700)
	os.WriteFile(machinePath, []byte(own), 0o600)
	agentlogin.Save(tokenFile, fakeAgentToken(1, 8*time.Hour))
	var on atomic.Bool
	on.Store(true)
	runWatcher(t, func(ctx context.Context) {
		watchAgentPush(ctx, machine, func() (bool, error) { return on.Load(), nil }, log.say)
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

// Near its end the login machine is made to refresh (agentRefresh), not
// at every look; a logout there takes the host's token back.
func TestAgentSourceRefreshTrigger(t *testing.T) {
	tokenFile, log := agentTest(t)
	login, loginPath := fakeAgentMachine(t)
	var triggers atomic.Int32
	old := agentRefresh
	agentRefresh = func(context.Context, agentRun) error { triggers.Add(1); return nil }
	t.Cleanup(func() { agentRefresh = old })
	tok := fakeAgentToken(1, 5*time.Minute) // within agentRefreshBefore
	b, _ := json.Marshal(map[string]any{"claudeAiOauth": tok})
	os.MkdirAll(filepath.Dir(loginPath), 0o700)
	os.WriteFile(loginPath, b, 0o600)
	runWatcher(t, func(ctx context.Context) { watchAgentSource(ctx, login, log.say) })
	eventually(t, "trigger", func() bool { return triggers.Load() > 0 })
	time.Sleep(50 * time.Millisecond)
	if n := triggers.Load(); n != 1 {
		t.Errorf("%d triggers within agentRefreshGap", n)
	}
	os.Remove(loginPath) // claude auth logout there
	eventually(t, "host token gone", func() bool { _, err := os.Stat(tokenFile); return os.IsNotExist(err) })
	noTokens(t, "the log", log.String())
}

// Claude Code may write over the machine's copy after a 401 (expiresAt 0,
// anthropics/claude-code issue 76561): the bridge puts the token back
// without waiting for the next one, and says so.
func TestAgentPushPutsBack(t *testing.T) {
	tokenFile, log := agentTest(t)
	machine, machinePath := fakeAgentMachine(t)
	tok := fakeAgentToken(1, 8*time.Hour)
	agentlogin.Save(tokenFile, tok)
	runWatcher(t, func(ctx context.Context) {
		watchAgentPush(ctx, machine, func() (bool, error) { return true, nil }, log.say)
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

// A first agent login that stopped after the settings were saved left the
// login machine without its rule; the next one adds it, once.
func TestAgentEnsureRule(t *testing.T) {
	p := isolatedProject(t)
	for range 2 {
		if err := agentEnsureRule(p); err != nil {
			t.Fatal(err)
		}
	}
	path, _ := p.RulesFile()
	b, _ := os.ReadFile(path)
	if n := strings.Count(string(b), "\n"+agentRule+"\n"); n != 1 {
		t.Fatalf("rule %d times in\n%s", n, b)
	}
}
