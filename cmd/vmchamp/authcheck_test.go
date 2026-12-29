package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// What Claude Code 2.1.346 printed for a sign-in ended at Anthropic: in the
// login machine, and with a handed-on token alone.
const (
	claudeSaysExpired = `{"type":"result","subtype":"success","is_error":true,"num_turns":1,"result":"Failed to authenticate: OAuth session expired and could not be refreshed"}`
	claudeSaysRevoked = "Failed to authenticate: OAuth token revoked. Please log in again or contact your administrator.\n"
	claudeSaysOther   = `{"type":"result","subtype":"success","is_error":true,"num_turns":1,"result":"API Error: Connection error. sk-ant-FAKE"}`
)

// check sends one small request in an empty dir of its own below the home,
// with claude's environment. An answer: active. Claude Code's words for an
// ended sign-in: exit code claudeAuthEnded. Anything else, or no answer in
// time: claudeAuthUnknown, never ended. Nothing Claude Code printed leaves
// it but a fixed word.
func TestClaudeCheckRun(t *testing.T) {
	home, record := fakeClaudeHome(t)
	path := filepath.Join(home, claudeauth.CredFile)
	says := filepath.Join(home, "says")
	check := func() (int, string) {
		t.Helper()
		var out strings.Builder
		err := guestClaudeAuth(path, "check", strings.NewReader(""), &out)
		if err == nil {
			return 0, out.String()
		}
		e, ok := errors.AsType[*claudeExit](err)
		if !ok {
			t.Fatalf("check: %v", err)
		}
		noTokens(t, "check's error", e.Error())
		return e.code, out.String()
	}

	dir := filepath.Join(home, claudeCheckDir)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("left over"), 0o644)
	if code, out := check(); code != 0 || out != "" {
		t.Errorf("an answer: exit %d, said %q", code, out)
	}
	got, _ := os.ReadFile(record)
	for _, want := range []string{"claude -p Reply with exactly: OK --model haiku --system-prompt Answer briefly. --tools  --no-session-persistence --output-format json\n",
		"cwd " + dir + "\n", "\nDISABLE_AUTOUPDATER=1\n", "\nHOME=" + home + "\n", "\nPATH=" + filepath.Join(home, claudeShims) + ":"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("no %q in what ran:\n%s", want, got)
		}
	}
	if strings.Count(string(got), "claude ") != 1 || strings.Contains(string(got), "/usage") {
		t.Errorf("more than the one request ran:\n%s", got)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("the check's dir: %v, %v", fi, err)
	}
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Errorf("the check's dir is not empty: %v", es)
	}

	for _, said := range []string{claudeSaysExpired, claudeSaysRevoked, "Error: the login could not be refreshed\n"} {
		os.WriteFile(says, []byte(said), 0o600)
		if code, out := check(); code != claudeAuthEnded || out != "" {
			t.Errorf("%q: exit %d, said %q", said, code, out)
		}
	}
	// No answer, a limit, a new wording, another's result: not ended.
	for _, said := range []string{claudeSaysOther, "", "You've hit your usage limit\n", `{"type":"result","is_error":"no"}`, `{"type":"system","is_error":false}`, `[]`} {
		os.WriteFile(says, []byte(said), 0o600)
		if code, out := check(); code != claudeAuthUnknown || out != "unclear\n" {
			t.Errorf("%q: exit %d, said %q", said, code, out)
		}
	}
	// An answer that only names the words is an answer; so is a list.
	for _, said := range []string{`{"type":"result","is_error":false,"result":"OAuth token revoked"}`, `[{"type":"system"},{"type":"result","is_error":false,"result":"OK"}]`} {
		os.WriteFile(says, []byte(said), 0o600)
		if code, _ := check(); code != 0 {
			t.Errorf("%q: exit %d", said, code)
		}
	}
	os.Remove(says)

	old := claudeAskWait
	claudeAskWait = 100 * time.Millisecond
	t.Cleanup(func() { claudeAskWait = old })
	os.WriteFile(filepath.Join(home, "slow"), []byte("5"), 0o600)
	start := time.Now()
	if code, out := check(); code != claudeAuthUnknown || out != "timeout\n" || time.Since(start) > 3*time.Second {
		t.Errorf("no answer in time: exit %d, said %q, after %s", code, out, time.Since(start))
	}
	for word := range claudeCheckWhy {
		if word != "timeout" && word != "unclear" {
			t.Errorf("a word check never says: %q", word)
		}
	}
}

// checkHost is authTest with a login machine that is stopped (home: its
// home, with authTest's fake claude), and the machines api (running) and
// web.
func checkHost(t *testing.T) (loginPath, home string, lm *fakeLoginMachine) {
	t.Helper()
	loginPath, _ = authTest(t)
	home = filepath.Dir(filepath.Dir(loginPath))
	lm = loginMachine(t, fakeClaudeRun(loginPath))
	oldM := authMachine
	authMachine = func(context.Context, *project.Project) (*engine.Machine, error) {
		return &engine.Machine{State: "stopped"}, nil
	}
	authMachines = func(context.Context, string) ([]authToolMachine, error, error) {
		return []authToolMachine{{name: "api", state: "running"}, {name: "web", state: "stopped"}}, nil, nil
	}
	t.Cleanup(func() { authMachine = oldM })
	return loginPath, home, lm
}

// vmchamp auth claude status asks Claude Code in the login machine whether
// the login is active. Expired or revoked: noted as ended (no secret),
// said in red with the fix, also once Claude Code has emptied its login
// file; vmchamp auth shows the note without asking. No answer changes
// nothing and is a warning. Active again: the note goes. A login machine
// that ran already is not stopped. Without a login nothing is asked.
func TestClaudeStatusAsks(t *testing.T) {
	loginPath, home, lm := checkHost(t)
	says := filepath.Join(home, "says")
	status := func() string {
		t.Helper()
		var b strings.Builder
		if err := claudeStatus(context.Background(), &b, authProject(), time.Now()); err != nil {
			t.Fatal(err)
		}
		noTokens(t, "the status", b.String())
		return b.String()
	}
	const asking = "vmchamp-auth: asking Claude Code whether the login is active\n"

	// Without a login nothing is asked.
	if got := status(); lm.calls.Load() != 0 || !strings.HasPrefix(got, "claude  not logged in · experimental\n") {
		t.Errorf("without a login, the login machine used %d times:\n%s", lm.calls.Load(), got)
	}

	tok := fakeClaudeToken(1, 5*time.Hour)
	fakeLogin(t, loginPath, tok, farEnds())
	claudeMarkSave(project.Scratch("api").VM(), tok.Stamp(), false)

	// Active.
	got := status()
	if !strings.HasPrefix(got, asking+"vmchamp-auth: stopping the machine\nclaude  logged in · experimental\n") || strings.Contains(got, "warning:") || strings.Contains(got, "ended") || !strings.Contains(got, "up to date") {
		t.Errorf("active:\n%s", got)
	}
	if lm.starts.Load() != 1 || lm.stops.Load() != 1 || lm.running.Load() {
		t.Errorf("the login machine: %d starts, %d stops", lm.starts.Load(), lm.stops.Load())
	}

	// No answer: as read, with a warning; nothing is noted.
	os.WriteFile(says, []byte(claudeSaysOther), 0o600)
	got = status()
	if !strings.Contains(got, "\nclaude  logged in · experimental\n") || strings.Contains(got, "ended") ||
		!strings.HasSuffix(got, "\n\nwarning: auth claude: Claude Code in the login machine did not say whether the login is active: an answer vmchamp does not know\n") {
		t.Errorf("no answer:\n%s", got)
	}
	if _, ok := claudeEndLoad(); ok {
		t.Error("no answer noted an end")
	}

	// The session ended at Anthropic.
	os.WriteFile(says, []byte(claudeSaysExpired), 0o600)
	got = status()
	e, _ := claudeEndLoad()
	want := asking + `vmchamp-auth: stopping the machine
claude  sign-in ended · experimental
    login machine  vmchamp-auth · stopped
    sign-in        ended · found ` + e.Found.Local().Format("Mon 02.01. 15:04") + `

machines
  name  state    login
  api   running  old token
  web   stopped  none yet

error: the Claude sign-in ended · Claude Code says expired or revoked · found just now
  vmchamp auth claude login
`
	// The last events follow the machines (TestClaudeStatusSaysWhy).
	if i := strings.Index(got, "\nlast events\n"); i >= 0 {
		got = got[:i] + got[i+strings.Index(got[i:], "\nerror: "):]
	}
	if got != want {
		t.Errorf("ended:\n%s\nwant:\n%s", got, want)
	}
	if e.ID != tok.ID() || time.Since(e.Found) > time.Minute {
		t.Errorf("the note %+v", e)
	}
	path, _ := claudeEndFile()
	if b, _ := os.ReadFile(path); len(b) == 0 || bytes.Contains(b, []byte("FAKE")) || bytes.Contains(b, []byte("sk-ant")) {
		t.Errorf("the note's file: %s", b)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the note's file: %v", err)
	}
	if w := claudeLoginWarning(time.Now()); w != "claude: the sign-in ended, expired or revoked: vmchamp auth claude login" {
		t.Errorf("the warning %q", w)
	}

	// Asked again, still ended: found when it was. The login machine runs
	// already (another's): not stopped.
	lm.running.Store(true)
	got = status()
	if again, _ := claudeEndLoad(); again != e || !strings.HasPrefix(got, asking+"claude  sign-in ended") || lm.stops.Load() != 3 {
		t.Errorf("again: %+v, %d stops\n%s", again, lm.stops.Load(), got)
	}
	lm.running.Store(false)

	// Claude Code emptied its token after the failed request: the host
	// reads no login, the status still says what happened, asking nothing.
	os.WriteFile(loginPath, []byte(`{"claudeAiOauth":{"accessToken":"","refreshToken":"`+fakeClaudeRefresh+`","expiresAt":0}}`), 0o600)
	calls := lm.calls.Load()
	got = status()
	if lm.calls.Load() != calls || !strings.HasPrefix(got, "claude  sign-in ended · experimental\n") || !strings.Contains(got, "sign-in        ended · found ") ||
		!strings.Contains(got, "\nerror: the Claude sign-in ended · Claude Code says expired or revoked · found just now\n  vmchamp auth claude login\n") || strings.Contains(got, "not logged in") {
		t.Errorf("ended, the login file emptied (the login machine used %d times):\n%s", lm.calls.Load()-calls, got)
	}

	// vmchamp auth's part: the note, without the login machine.
	fakeLogin(t, loginPath, tok, farEnds())
	var b strings.Builder
	var r authReport
	if err := claudePart(context.Background(), &b, &r, authProject(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if lm.calls.Load() != calls || !strings.HasPrefix(b.String(), "claude  sign-in ended · experimental\n") || strings.Contains(b.String(), "token ") {
		t.Errorf("vmchamp auth, the login machine used %d times:\n%s", lm.calls.Load()-calls, b.String())
	}

	// Another token there: a new login, the note says nothing of it.
	fakeLogin(t, loginPath, fakeClaudeToken(2, 5*time.Hour), farEnds())
	if w := claudeLoginWarning(time.Now()); w != "" {
		t.Errorf("a new login: %q", w)
	}
	fakeLogin(t, loginPath, tok, farEnds())

	// Active after all: the note goes.
	os.Remove(says)
	got = status()
	now, _, _ := strings.Cut(got, "\nlast events\n") // they still say that it was
	if _, ok := claudeEndLoad(); ok || !strings.Contains(got, "\nclaude  logged in · experimental\n") || strings.Contains(now, "ended") {
		t.Errorf("active again: note %v\n%s", ok, got)
	}

	// A sign-in that ended by its date is known: nothing is asked.
	fakeLogin(t, loginPath, tok, time.Now().Add(-time.Hour))
	calls = lm.calls.Load()
	if got = status(); lm.calls.Load() != calls || strings.Contains(got, "asking") {
		t.Errorf("ended by its date:\n%s", got)
	}
}

// The login machine in use for longer than a command waits, or its start
// fails: the status as read, with a warning, nothing noted.
func TestClaudeStatusNotAsked(t *testing.T) {
	loginPath, home, lm := checkHost(t)
	os.WriteFile(filepath.Join(home, "says"), []byte(claudeSaysExpired), 0o600)
	fakeLogin(t, loginPath, fakeClaudeToken(1, 5*time.Hour), farEnds())
	status := func() string {
		t.Helper()
		var b strings.Builder
		if err := claudeStatus(context.Background(), &b, authProject(), time.Now()); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	claudeLockWait = 50 * time.Millisecond // authTest puts it back
	unlock, err := claudeLock(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	got := status()
	unlock()
	if !strings.HasPrefix(got, "vmchamp-auth: waiting for the login machine\nclaude  logged in · experimental\n") || lm.calls.Load() != 0 ||
		!strings.HasSuffix(got, "\n\nwarning: auth claude: the login machine was not asked whether the login is active: "+errClaudeBusy.Error()+"\n") {
		t.Errorf("the login machine in use:\n%s", got)
	}

	lm.failStart.Store(true)
	got = status()
	if !strings.HasPrefix(got, "claude  logged in · experimental\n") ||
		!strings.HasSuffix(got, "\n\nwarning: auth claude: the login machine was not asked whether the login is active: the start failed\n") {
		t.Errorf("the start failed:\n%s", got)
	}
	if _, ok := claudeEndLoad(); ok {
		t.Error("an end noted without an answer")
	}
}

// A sign-in found ended: the bridge takes the handed-on token out of its
// machine, as after a logout, also while the login machine's file still
// has the dead token; a start hands nothing on and warns. A machine's own
// login is never touched. Once the login is active again it is handed on.
func TestClaudeEndedTakenOut(t *testing.T) {
	loginPath, log := authTest(t)
	tok := fakeClaudeToken(1, 8*time.Hour)
	fakeLogin(t, loginPath, tok, farEnds())
	machinePath := watchMachine(t, "", always, log)
	eventually(t, "handed on", func() bool { return machineToken(machinePath).Same(tok) })

	ownRun, ownPath := fakeClaudeMachine(t)
	own := `{"claudeAiOauth":{"accessToken":"own-FAKE","refreshToken":"own-refresh-FAKE","expiresAt":1,"scopes":["a"]}}`
	os.MkdirAll(filepath.Dir(ownPath), 0o700)
	os.WriteFile(ownPath, []byte(own), 0o600)
	runWatcher(t, func(ctx context.Context) { watchClaudeMachine(ctx, ownRun, "", always, log.say) })

	if err := claudeEndNote(tok.ID(), time.Now()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "taken out of the machine", func() bool { _, err := os.Stat(machinePath); return os.IsNotExist(err) })
	// Logged right after the removal: not always yet (seen on a Mac).
	eventually(t, "logged", func() bool { return strings.Contains(log.String(), "auth claude: taken out of the machine") })

	// A bridge that starts now, its machine with the dead token from before.
	late, latePath := fakeClaudeMachine(t)
	if _, err := claudeInstall(context.Background(), late, tok); err != nil {
		t.Fatal(err)
	}
	runWatcher(t, func(ctx context.Context) { watchClaudeMachine(ctx, late, "", always, log.say) })
	eventually(t, "taken out at the bridge's start", func() bool { _, err := os.Stat(latePath); return os.IsNotExist(err) })

	// A start: nothing handed on, the warning with the fix.
	fresh, freshPath := fakeClaudeMachine(t)
	o := &fakeStartOut{}
	claudeStart(context.Background(), o, fresh, "")
	if _, err := os.Stat(freshPath); !os.IsNotExist(err) || len(o.warns) != 1 || o.warns[0] != "auth claude: the sign-in ended, expired or revoked: vmchamp auth claude login" {
		t.Errorf("a start: %v, warns %q", err, o.warns)
	}

	time.Sleep(30 * time.Millisecond)
	if b, _ := os.ReadFile(ownPath); string(b) != own {
		t.Errorf("the machine's own login was touched: %s", b)
	}
	if _, err := os.Stat(machinePath); !os.IsNotExist(err) {
		t.Error("the dead token was handed on again")
	}

	claudeEndClear()
	eventually(t, "handed on again", func() bool { return machineToken(machinePath).Same(tok) })
	noTokens(t, "the log", log.String())
}

// vmchamp auth claude login after a sign-in found ended: the browser login
// runs also while the login file still has the dead token, the note goes
// and the machines get the new token. A login that is still the ended one
// after it is an error. A logout clears the note too.
func TestClaudeLoginAfterEnded(t *testing.T) {
	loginPath, _, walk := claudeHostTree(t)
	loginRun := fakeClaudeRun(loginPath)
	lm := loginMachine(t, func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
		if args[0] == "setup" || args[0] == "version" {
			return nil
		}
		return loginRun(ctx, args, in, out)
	})
	oldUp, oldTerm, oldOut, oldM := claudeLoginUp, claudeLoginTerminal, claudeLogoutIn, authMachine
	t.Cleanup(func() { claudeLoginUp, claudeLoginTerminal, claudeLogoutIn, authMachine = oldUp, oldTerm, oldOut, oldM })
	claudeLoginUp = func(ctx context.Context, _ *project.Project) (claudeRun, error) {
		run, _, err := claudeLoginRun(ctx)
		return run, err
	}
	dead, fresh := fakeClaudeToken(1, 5*time.Hour), fakeClaudeToken(2, 8*time.Hour)
	logins := 0
	next := dead
	claudeLoginTerminal = func(context.Context, *project.Project) error {
		logins++
		fakeLogin(t, loginPath, next, farEnds())
		return nil
	}
	claudeLogoutIn = func(context.Context, *project.Project, *engine.Machine) error { return os.Remove(loginPath) }
	authMachine = func(context.Context, *project.Project) (*engine.Machine, error) {
		return &engine.Machine{State: "stopped"}, nil
	}
	api, apiPath := fakeClaudeMachine(t)
	fakeClaudeMachines(t, map[string]claudeRun{"api": api})
	fakeLogin(t, loginPath, dead, farEnds())
	claudeEndNote(dead.ID(), time.Now())
	walk("an end noted")

	var out bytes.Buffer
	err := claudeLogin(context.Background(), &out, authProject())
	if err == nil || !strings.Contains(err.Error(), "still has the login that ended") || logins != 1 {
		t.Errorf("the ended login again: %v, %d browser logins", err, logins)
	}
	if _, ok := claudeEndLoad(); !ok || machineToken(apiPath).AccessToken != "" {
		t.Error("the dead login was taken for a new one")
	}

	next = fresh
	if err := claudeLogin(context.Background(), &out, authProject()); err != nil {
		t.Fatal(err)
	}
	if _, ok := claudeEndLoad(); ok || logins != 2 || !machineToken(apiPath).Same(fresh) || lm.running.Load() {
		t.Errorf("after the new login: note %v, %d browser logins, the machine has %v", ok, logins, machineToken(apiPath))
	}

	claudeEndNote(fresh.ID(), time.Now())
	if err := claudeLogout(context.Background(), &out, authProject()); err != nil {
		t.Fatal(err)
	}
	if _, ok := claudeEndLoad(); ok {
		t.Error("the note stays after a logout")
	}
	if w := claudeLoginWarning(time.Now()); !strings.Contains(w, "no login yet") {
		t.Errorf("after the logout: %q", w)
	}
}
