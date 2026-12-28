package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// The states in which Claude Code in a machine asks for a login although
// vmchamp auth says "logged in" (issue 28, tried with Claude Code 2.1.354).

// auth add on a running machine hands the login on before it returns, an
// expired one renewed first: a claude typed right after it in a new home
// asks for a login when no valid token is there, and keeps asking when the
// token comes later.
func TestAuthAddHandsNow(t *testing.T) {
	p := isolatedProject(t)
	loginPath, _ := authTest(t)
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Network: engine.NetInternet})
	lm := loginMachine(t, fakeClaudeRun(loginPath))
	ends, renewed := farEnds(), fakeClaudeToken(2, 8*time.Hour)
	fakeLogin(t, loginPath, fakeClaudeToken(1, -time.Hour), ends)
	countRefresh(t, func() { fakeLogin(t, loginPath, renewed, ends) })
	machine, machinePath := fakeClaudeMachine(t)
	claudeMachineRun = func(context.Context, *project.Project) (claudeRun, bool, error) { return machine, true, nil }

	var b strings.Builder
	if err := authChange(context.Background(), &b, true, p.Dir, []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if got := machineToken(machinePath); !got.Same(renewed) || lm.stops.Load() != 1 {
		t.Errorf("after auth add the machine has %v, %d stops; said\n%s", got, lm.stops.Load(), b.String())
	}
	noTokens(t, "auth add", b.String())

	// A login of its own stays, and auth add says how to change that.
	authChange(context.Background(), &strings.Builder{}, false, p.Dir, []string{"claude"})
	fakeLogin(t, machinePath, fakeClaudeToken(5, time.Hour), ends)
	b.Reset()
	if err := authChange(context.Background(), &b, true, p.Dir, []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "login of its own") || !strings.Contains(b.String(), "claude auth logout") {
		t.Errorf("a login of its own: said\n%s", b.String())
	}
}

// A token in the machine that would still hold by its date but is not the
// login machine's (a new login meanwhile, the old one revoked) is replaced
// by the start, before the session.
func TestClaudeStartReplacesOlderToken(t *testing.T) {
	loginPath, _ := authTest(t)
	cur := fakeClaudeToken(2, 8*time.Hour)
	fakeLogin(t, loginPath, cur, farEnds())
	machine, machinePath := fakeClaudeMachine(t)
	if _, err := claudeInstall(context.Background(), machine, fakeClaudeToken(1, 5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	o := &fakeStartOut{}
	claudeStart(context.Background(), o, machine, "vmchamp-api")
	if got := machineToken(machinePath); !got.Same(cur) || len(o.warns) != 0 {
		t.Errorf("the machine has %v, warns %q", got, o.warns)
	}
}

// Claude Code empties its login (tokens "", expiresAt 0) when the renewal
// is refused: the status says the sign-in ended, not that there was none.
func TestClaudeEmptiedIsEnded(t *testing.T) {
	loginPath, _, _ := checkHost(t)
	fakeLogin(t, loginPath, fakeClaudeToken(1, time.Hour), farEnds())
	b, _ := os.ReadFile(loginPath)
	s := strings.Replace(string(b), fakeClaudeToken(1, 0).AccessToken, "", 1)
	os.WriteFile(loginPath, []byte(strings.Replace(s, fakeClaudeRefresh, "", 1)), 0o600)
	if w := claudeLoginWarning(time.Now()); !strings.Contains(w, "sign-in ended") {
		t.Errorf("a start warns %q", w)
	}
	var out strings.Builder
	var r authReport
	if err := claudePart(context.Background(), &out, &r, authProject(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plainText(out.String()), "claude  sign-in ended") {
		t.Errorf("status:\n%s", out.String())
	}
}

// A credentials file cut off half way is no login to Claude Code ("Not
// logged in"): once nobody writes it any more, the bridge replaces it.
func TestClaudeBrokenFileReplaced(t *testing.T) {
	loginPath, log := authTest(t)
	tok := fakeClaudeToken(1, 8*time.Hour)
	fakeLogin(t, loginPath, tok, farEnds())
	machine, path := fakeClaudeMachine(t)
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(`{"claudeAiOauth":{"accessToken":"sk-ant-oat01-FAKE-acc`), 0o600)
	runWatcher(t, func(ctx context.Context) { watchClaudeMachine(ctx, machine, "", always, log.say) })
	time.Sleep(60 * time.Millisecond)
	if machineToken(path).Same(tok) {
		t.Fatal("replaced a file that is being written")
	}
	old := time.Now().Add(-5 * time.Minute)
	os.Chtimes(path, old, old)
	eventually(t, "replaced", func() bool { return machineToken(path).Same(tok) })
}

// vmchamp auth claude login with a login whose token has expired renews
// it; when Claude Code finds the sign-in ended by that, it logs in anew.
func TestClaudeLoginRenewsExpired(t *testing.T) {
	loginPath, _ := authTest(t)
	isolatedProject(t)
	run := fakeClaudeRun(loginPath)
	loginMachine(t, run)
	oldUp, oldTerm := claudeLoginUp, claudeLoginTerminal
	t.Cleanup(func() { claudeLoginUp, claudeLoginTerminal = oldUp, oldTerm })
	claudeLoginUp = func(context.Context, *project.Project) (claudeRun, error) { return run, nil }
	browser := 0
	claudeLoginTerminal = func(context.Context, *project.Project) error {
		browser++
		fakeLogin(t, loginPath, fakeClaudeToken(3, 8*time.Hour), farEnds())
		return nil
	}
	fakeLogin(t, loginPath, fakeClaudeToken(1, -time.Hour), farEnds())
	refreshes := countRefresh(t, func() { fakeLogin(t, loginPath, fakeClaudeToken(2, 8*time.Hour), farEnds()) })
	if err := claudeLogin(context.Background(), &strings.Builder{}, authProject()); err != nil {
		t.Fatal(err)
	}
	if l, _ := claudeHostLogin(); refreshes.Load() != 1 || browser != 0 || !l.Valid(time.Now(), time.Hour) {
		t.Errorf("%d renewals, %d browser logins, login %v", refreshes.Load(), browser, l.Token)
	}
	fakeLogin(t, loginPath, fakeClaudeToken(1, -time.Hour), farEnds())
	countRefresh(t, func() {
		os.WriteFile(loginPath, []byte(`{"claudeAiOauth":{"accessToken":"","refreshToken":"","expiresAt":0}}`), 0o600)
	})
	if err := claudeLogin(context.Background(), &strings.Builder{}, authProject()); err != nil || browser != 1 {
		t.Errorf("a sign-in that ended: %v, %d browser logins", err, browser)
	}
}

// A bridge that ends while Claude Code renews (its machine stops) lets the
// renewal finish before the login machine stops: the old refresh token is
// used up by then, only the answer has the new one.
func TestClaudeRenewNotCutOff(t *testing.T) {
	loginPath, log := authTest(t)
	lm := loginMachine(t, fakeClaudeRun(loginPath))
	fakeLogin(t, loginPath, fakeClaudeToken(1, time.Minute), farEnds())
	renewed, began := fakeClaudeToken(2, 8*time.Hour), make(chan struct{})
	oldRefresh, oldGrace := claudeRefresh, claudeRefreshGrace
	claudeRefreshGrace = 5 * time.Second
	t.Cleanup(func() { claudeRefresh, claudeRefreshGrace = oldRefresh, oldGrace })
	claudeRefresh = func(ctx context.Context, _ claudeRun) error {
		close(began)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		if lm.stops.Load() == 0 {
			fakeLogin(t, loginPath, renewed, farEnds())
		}
		return nil
	}
	machine, _ := fakeClaudeMachine(t)
	stop := runWatcher(t, func(ctx context.Context) { watchClaudeMachine(ctx, machine, "", always, log.say) })
	<-began
	stop()
	if l, err := claudeHostLogin(); err != nil || !l.Token.Same(renewed) || lm.running.Load() {
		t.Errorf("login %v %v, login machine still up %v", l.Token, err, lm.running.Load())
	}
}

// The status names a bridge that does not run and a login of the
// machine's own, each with the command, and shows the last events of the
// login per machine, without a token.
func TestClaudeStatusSaysWhy(t *testing.T) {
	loginPath, log := authTest(t)
	loginMachine(t, fakeClaudeRun(loginPath))
	first, renewed := fakeClaudeToken(1, 2*time.Minute), fakeClaudeToken(2, 8*time.Hour)
	fakeLogin(t, loginPath, first, farEnds())
	works := false
	countRefresh(t, func() {
		if works {
			fakeLogin(t, loginPath, renewed, farEnds())
		}
		works = true
	})
	api, own := project.Scratch("api"), project.Scratch("own")
	path := watchMachine(t, api.VM(), always, log)
	eventually(t, "renewed", func() bool { return machineToken(path).Same(renewed) })
	eventually(t, "noted", func() bool { m, _ := claudeMarkLoad(api.VM()); return m.ID == renewed.ID() })
	claudeMarkSave(own.VM(), renewed.Stamp(), true)
	claudeMarkSave(own.VM(), renewed.Stamp(), true)
	authMachines = func(context.Context, string) ([]authToolMachine, error, error) {
		return []authToolMachine{{name: "api", state: "running", p: api}, {name: "own", state: "running", p: own}}, nil, nil
	}
	authBridgeRuns = func(p *project.Project) bool { return p.Name != "api" }
	oldM := authMachine
	authMachine = func(context.Context, *project.Project) (*engine.Machine, error) {
		return &engine.Machine{State: "stopped"}, nil
	}
	t.Cleanup(func() { authMachine = oldM })
	var out strings.Builder
	if err := claudeStatus(context.Background(), &out, authProject(), time.Now()); err != nil {
		t.Fatal(err)
	}
	s := plainText(out.String())
	for _, want := range []string{
		"warning: the bridge of api does not run", "vmchamp start -m api",
		"hint: own has a claude login of its own", "claude auth logout",
		"last events", "renewing failed: claude doctor in the login machine left the token as it was", "renewed the token, until ", "has the token until ",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in\n%s", want, s)
		}
	}
	if n := strings.Count(s, "own            has a login") + strings.Count(s, "own           has a login"); n > 1 {
		t.Errorf("the own login is there %d times", n)
	}
	noTokens(t, "the status", s)
	f, _ := claudeNotes.eventsFile()
	b, _ := os.ReadFile(f)
	noTokens(t, "the events", string(b))
	if strings.Contains(string(b), renewed.ID()) {
		t.Error("the events name the fingerprint of a token")
	}
	if fi, _ := os.Stat(f); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
}

// The events keep to a size, and a status shows the newest.
func TestAuthEventsBounded(t *testing.T) {
	authTest(t)
	for i := range 2000 {
		claudeNotes.event("api", strings.Repeat("x", 100)+string(rune('a'+i%26)))
	}
	f, _ := claudeNotes.eventsFile()
	for _, p := range []string{f, f + ".old"} {
		if fi, err := os.Stat(p); err != nil || fi.Size() > authEventsMax+512 {
			t.Errorf("%s: %v %v", p, fi, err)
		}
	}
	es := claudeNotes.events(authEventsShown)
	if len(es) != authEventsShown || !strings.HasSuffix(es[len(es)-1].What, string(rune('a'+1999%26))) {
		t.Errorf("events %+v", es)
	}
}

// A ~/.claude the machine's user may not write to is said as that.
func TestClaudeInstallNoRight(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	loginPath, _ := authTest(t)
	fakeLogin(t, loginPath, fakeClaudeToken(1, 8*time.Hour), farEnds())
	machine, path := fakeClaudeMachine(t)
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.Chmod(filepath.Dir(path), 0o500)
	t.Cleanup(func() { os.Chmod(filepath.Dir(path), 0o700) })
	o := &fakeStartOut{}
	claudeStart(context.Background(), o, machine, "")
	if len(o.warns) == 0 || !strings.Contains(o.warns[0], "may not write ~/.claude/.credentials.json") {
		t.Errorf("warns %q", o.warns)
	}
}

// A bridge whose engine fails as it starts asks again: else it looks after
// no login for as long as it lives. Without an answer it says so.
func TestBridgeFindsMachineLater(t *testing.T) {
	log := &authLog{}
	n := 0
	m := bridgeMachine(context.Background(), func(context.Context) (*engine.Machine, error) {
		if n++; n < 3 {
			return nil, errors.New("the engine is busy")
		}
		return &engine.Machine{}, nil
	}, log.say)
	if m == nil || n != 3 || log.String() != "" {
		t.Errorf("machine %v after %d asks, log %q", m, n, log)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if m := bridgeMachine(ctx, func(context.Context) (*engine.Machine, error) { return nil, errors.New("down") }, log.say); m != nil || !strings.Contains(log.String(), "until the next vmchamp start") {
		t.Errorf("machine %v, log %q", m, log)
	}
}

// auth add hands the login on itself: taken away again before the bridge
// looked, the bridge takes it out all the same (seen live).
func TestAuthRmRightAfterAdd(t *testing.T) {
	loginPath, log := authTest(t)
	tok := fakeClaudeToken(1, 8*time.Hour)
	fakeLogin(t, loginPath, tok, farEnds())
	machine, path := fakeClaudeMachine(t)
	machine, removes := countRun(machine, "remove")
	off := func() (bool, error) { return false, nil }
	runWatcher(t, func(ctx context.Context) { watchClaudeMachine(ctx, machine, "vmchamp-api", off, log.say) })
	eventually(t, "the bridge's first look", func() bool { return removes.Load() == 1 })
	time.Sleep(20 * time.Millisecond)
	if _, err := claudeHand(context.Background(), machine, "vmchamp-api", tok); err != nil {
		t.Fatal(err)
	}
	eventually(t, "taken out", func() bool { _, err := os.Stat(path); return os.IsNotExist(err) })
	time.Sleep(50 * time.Millisecond)
	if n := removes.Load(); n != 2 {
		t.Errorf("%d looks to take it out, want 2", n)
	}
}

func TestCodexRmRightAfterAdd(t *testing.T) {
	loginPath, log := codexTest(t)
	fakeCodexLogin(t, loginPath, freshCodex(1), fakeCodexRefresh)
	machine, path := fakeCodexMachine(t)
	machine, removes := countRun(machine, "remove")
	off := func() (bool, error) { return false, nil }
	runWatcher(t, func(ctx context.Context) { watchCodexMachine(ctx, machine, "vmchamp-api", off, log.say) })
	eventually(t, "the bridge's first look", func() bool { return removes.Load() == 1 })
	time.Sleep(20 * time.Millisecond)
	l, err := codexHostLogin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := codexHand(context.Background(), machine, "vmchamp-api", l.Token); err != nil {
		t.Fatal(err)
	}
	eventually(t, "taken out", func() bool { _, err := os.Stat(path); return os.IsNotExist(err) })
}

// setup auth=claude,codex hands the logins to the running machine before it
// returns, as auth add does; a tool it had already is not handed again, and
// a machine that does not run gets them at its start.
func TestSetupHandsLoginsNow(t *testing.T) {
	e := fakeProject(t)
	codexPath, _ := codexTest(t)
	loginPath := filepath.Join(filepath.Dir(filepath.Dir(codexPath)), ".claude", ".credentials.json")
	tok := fakeClaudeToken(1, 8*time.Hour)
	fakeLogin(t, loginPath, tok, farEnds())
	fakeCodexLogin(t, codexPath, freshCodex(1), fakeCodexRefresh)
	claude, claudePath := fakeClaudeMachine(t)
	codex, codexIn := fakeCodexMachine(t)
	claude, looks := countRun(claude, "look")
	running := true
	claudeMachineRun = func(context.Context, *project.Project) (claudeRun, bool, error) { return claude, running, nil }
	codexMachineRun = func(context.Context, *project.Project) (claudeRun, bool, error) { return codex, running, nil }

	out := e.run(t, setup, "-m", e.p.Dir, "auth=claude")
	if got := machineToken(claudePath); !got.Same(tok) {
		t.Errorf("after setup the machine has %v; said\n%s", got, out)
	}
	wantSaid(t, "setup auth=claude", out, "auth: claude login handed on", "settings saved")
	noTokens(t, "setup", out)
	n := looks.Load()
	out = e.run(t, setup, "-m", e.p.Dir, "auth=claude,codex")
	if _, err := os.Stat(codexIn); err != nil || looks.Load() != n {
		t.Errorf("codex added: %v, claude looked at %d times again; said\n%s", err, looks.Load()-n, out)
	}

	e.run(t, setup, "-m", e.p.Dir, "auth=none")
	os.Remove(claudePath)
	running = false
	if out = e.run(t, setup, "-m", e.p.Dir, "auth=claude"); strings.Contains(out, "handed on") {
		t.Errorf("a stopped machine:\n%s", out)
	}
}
