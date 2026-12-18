package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/codexauth"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// What Codex 0.174.0 answered on app-server after a logout elsewhere, and
// for a refresh token that was revoked; another error; a result with the
// account's email.
const (
	codexSays401     = `{"id":2,"error":{"code":-32603,"message":"failed to fetch codex rate limits: GET https://chatgpt.com/backend-api/wham/usage failed: 401 Unauthorized"}}`
	codexSaysRevoked = `{"id":2,"error":{"code":-32603,"message":"Your access token could not be refreshed because your refresh token was revoked. Please log out and sign in again."}}`
	codexSays500     = `{"id":2,"error":{"code":-32603,"message":"Failed to refresh token: 500 Internal Server Error someone-FAKE@example.com"}}`
	codexSaysOther   = `{"id":2,"error":{"code":-32603,"message":"error sending request for url someone-FAKE@example.com"}}`
	codexSaysResult  = `{"id":2,"result":{"account":{"type":"chatgpt","email":"someone-FAKE@example.com","planType":"free"},"requiresOpenaiAuth":true}}`
)

// fakeCodexIn puts a fake codex into mise's shims of home (a
// fakeClaudeHome) and makes its fake mise install Codex 0.175.0 for
// `use -g codex@latest`. The fake codex records its arguments, dir and
// environment in ~/record-codex, and as app-server every line it reads
// ("in LINE"); it prints noise on stderr and stdout, answers initialize,
// and to the request with the id 2: ~/says if that is there, else a
// result; after ~/slow's seconds if that is there; it ends without an
// answer if ~/dies is there. For account/read with ~/renew there it first
// puts that file in place of its login file, as a refresh does.
func fakeCodexIn(home string) (record string) {
	record = filepath.Join(home, "record-codex")
	shims, bin := filepath.Join(home, claudeShims), filepath.Join(home, ".local", "bin")
	os.MkdirAll(shims, 0o755)
	os.MkdirAll(bin, 0o755)
	codex := func(v string) string {
		return "#!/bin/sh\n{ echo \"codex $*\"; echo \"cwd $(pwd)\"; env; } >> " + record + `
case "$1" in
--version) echo 'codex-cli ` + v + `'; exit 0 ;;
app-server) ;;
*) exit 9 ;;
esac
echo 'ERROR codex_core::sandbox: could not find bubblewrap' >&2
echo 'not JSON on stdout'
echo '{"method":"some/notification","params":{"id":2}}'
while IFS= read -r line; do
	echo "in $line" >> ` + record + `
	case "$line" in
	*'"id":1,'*) echo '{"id":1,"result":{"userAgent":"codex"}}' ;;
	*'"id":2,'*)
		if [ -e "$HOME/slow" ]; then sleep "$(cat "$HOME/slow")"; fi
		if [ -e "$HOME/dies" ]; then exit 3; fi
		case "$line" in *account/read*)
			if [ -e "$HOME/renew" ]; then cp "$HOME/renew" "$HOME/.codex/auth.json.new" && mv "$HOME/.codex/auth.json.new" "$HOME/.codex/auth.json"; fi ;;
		esac
		if [ -e "$HOME/says" ]; then cat "$HOME/says"; else echo '` + codexSaysResult + `'; fi ;;
	esac
done
echo "eof" >> ` + record + `
`
	}
	os.WriteFile(filepath.Join(shims, "codex"), []byte(codex("0.174.0")), 0o755)
	mise := filepath.Join(bin, "mise")
	os.Rename(mise, mise+"-claude") // fakeClaudeIn's, if any
	script := "#!/bin/sh\ncase \"$*\" in *codex@latest*) ;; *) exec " + mise + "-claude \"$@\" ;; esac\n" +
		"{ echo \"mise $*\"; env; } >> " + record + "\ncat > " + filepath.Join(shims, "codex") + " <<'EOF'\n" + codex("0.175.0") + "EOF\nchmod +x " + filepath.Join(shims, "codex") + "\n"
	os.WriteFile(mise, []byte(script), 0o755)
	return record
}

// The whole of vmchamp's talk with codex app-server: initialize,
// initialized and the one request, a JSON object per line; then Codex's
// stdin is closed. refresh asks account/read with refreshToken, check the
// rate limits (no model request, no other call). A result: fine, and
// nothing of it (the account's email) comes out. An error that says the
// login was ended: exit code claudeAuthEnded. Any other error, no answer
// in time, a Codex that ends without one: claudeAuthUnknown with one fixed
// word, never ended. stderr and other lines are ignored.
func TestCodexServerAsk(t *testing.T) {
	home := t.TempDir()
	record := fakeCodexIn(home)
	path := filepath.Join(home, codexauth.AuthFile)
	says := filepath.Join(home, "says")
	ask := func(what string) (int, string) {
		t.Helper()
		var out strings.Builder
		err := guestCodexAuth(path, what, strings.NewReader(""), &out)
		if strings.Contains(out.String(), "FAKE") || strings.Contains(out.String(), "@") {
			t.Errorf("%s said %q", what, out.String())
		}
		if err == nil {
			return 0, out.String()
		}
		e, ok := errors.AsType[*claudeExit](err)
		if !ok {
			t.Fatalf("%s: %v", what, err)
		}
		if strings.Contains(e.Error(), "FAKE") || strings.Contains(e.Error(), "@") {
			t.Errorf("%s's error shows what Codex said: %v", what, e)
		}
		return e.code, out.String()
	}

	dir := filepath.Join(home, claudeCheckDir)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("left over"), 0o644)
	if code, out := ask("check"); code != 0 || out != "" {
		t.Errorf("check, a result: exit %d, said %q", code, out)
	}
	got, _ := os.ReadFile(record)
	wantLines := []string{
		"codex app-server\n",
		"cwd " + dir + "\n",
		"\nHOME=" + home + "\n",
		"\nPATH=" + filepath.Join(home, claudeShims) + ":",
		`in {"id":1,"method":"initialize","params":{"clientInfo":{"name":"vmchamp","title":"vmchamp","version":"`,
		"\nin {\"method\":\"initialized\"}\n",
		"\nin {\"id\":2,\"method\":\"account/rateLimits/read\"}\n",
		"\neof\n", // its stdin was closed: it ended by itself
	}
	for _, want := range wantLines {
		if !strings.Contains(string(got), want) {
			t.Errorf("check: no %q in what ran:\n%s", want, got)
		}
	}
	if n := strings.Count(string(got), "\nin "); n != 3 || strings.Count(string(got), "codex ") != 1 {
		t.Errorf("check: %d lines sent, want 3, in one run:\n%s", n, got)
	}
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Errorf("the dir it ran in is not empty: %v", es)
	}

	os.Remove(record)
	if code, out := ask("refresh"); code != 0 || out != "" {
		t.Errorf("refresh, a result: exit %d, said %q", code, out)
	}
	got, _ = os.ReadFile(record)
	if !strings.Contains(string(got), "\nin {\"id\":2,\"method\":\"account/read\",\"params\":{\"refreshToken\":true}}\n") || strings.Count(string(got), "\nin ") != 3 {
		t.Errorf("refresh sent:\n%s", got)
	}

	for _, what := range []string{"check", "refresh"} {
		for _, said := range []string{codexSays401, codexSaysRevoked} {
			os.WriteFile(says, []byte(said+"\n"), 0o600)
			if code, out := ask(what); code != claudeAuthEnded || out != "" {
				t.Errorf("%s, %q: exit %d, said %q", what, said, code, out)
			}
		}
		for said, word := range map[string]string{
			codexSays500:   "http 500\n",
			codexSaysOther: "unclear\n",
			`{"id":2}`:     "unclear\n",
			`{"id":2,"error":{"message":"rate limited: 429"}}`: "http 429\n",
			// A 401 inside an id or another number is no ended login.
			`{"id":2,"error":{"message":"request req_8401f2 failed: 503 Service Unavailable"}}`: "http 503\n",
			`{"id":2,"error":{"message":"request 14013 failed, try again"}}`:                    "unclear\n",
			`{"id":2,"error":{"message":"failed after 2401 ms (trace x401-77a)"}}`:              "unclear\n",
		} {
			os.WriteFile(says, []byte(said+"\n"), 0o600)
			if code, out := ask(what); code != claudeAuthUnknown || out != word {
				t.Errorf("%s, %q: exit %d, said %q, want %q", what, said, code, out, word)
			}
		}
	}
	// No answer with our id while Codex stays up: no answer in time.
	old := codexServerWait
	t.Cleanup(func() { codexServerWait = old })
	codexServerWait = 300 * time.Millisecond
	for _, said := range []string{`{"id":3,"result":{}}`, ""} {
		os.WriteFile(says, []byte(said+"\n"), 0o600)
		if code, out := ask("check"); code != claudeAuthUnknown || out != "timeout\n" {
			t.Errorf("check, %q: exit %d, said %q", said, code, out)
		}
	}
	codexServerWait = old
	os.Remove(says)
	os.WriteFile(filepath.Join(home, "dies"), nil, 0o600)
	if code, out := ask("check"); code != claudeAuthUnknown || out != "none\n" {
		t.Errorf("a Codex that ends: exit %d, said %q", code, out)
	}
	os.Remove(filepath.Join(home, "dies"))

	codexServerWait = 150 * time.Millisecond
	os.WriteFile(filepath.Join(home, "slow"), []byte("5"), 0o600)
	start := time.Now()
	if code, out := ask("refresh"); code != claudeAuthUnknown || out != "timeout\n" || time.Since(start) > 4*time.Second {
		t.Errorf("no answer in time: exit %d, said %q, after %s", code, out, time.Since(start))
	}
	// The host's words for each: nothing else of the guest's gets through.
	for word, want := range map[string]string{"timeout\n": "no answer in time", "http 503\n": "Codex named the HTTP status 503", "http 5033": "an error vmchamp does not know",
		"someone@example.com": "an error vmchamp does not know", "none": "codex app-server ended without an answer"} {
		if got := codexWhy(word); got != want {
			t.Errorf("codexWhy(%q) = %q", word, got)
		}
	}
	// No codex there: an error, not "ended".
	os.Remove(filepath.Join(home, claudeShims, "codex"))
	t.Setenv("PATH", "/usr/bin:/bin")
	if err := guestCodexAuth(path, "check", strings.NewReader(""), &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "no codex in the login machine") {
		t.Errorf("without codex: %v", err)
	}
}

// Codex is installed and updated by mise with releases at least 7 days
// old, and only when none is there (setup); an update says before → after;
// its version is the last word of codex --version.
func TestCodexGuestSetup(t *testing.T) {
	home, _ := fakeClaudeHome(t)
	record := fakeCodexIn(home)
	path := filepath.Join(home, codexauth.AuthFile)
	run := func(what string) string {
		t.Helper()
		var out strings.Builder
		if err := guestCodexAuth(path, what, strings.NewReader(""), &out); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		return out.String()
	}
	if out := run("version"); out != "0.174.0\n" {
		t.Errorf("version %q", out)
	}
	if out := run("setup"); !strings.Contains(out, "Codex 0.174.0 is there") {
		t.Errorf("setup with codex there: %s", out)
	}
	if got, _ := os.ReadFile(record); strings.Contains(string(got), "mise ") {
		t.Error("setup ran mise with codex there")
	}
	os.Remove(record)
	if out := run("update"); out != "0.174.0 → 0.175.0\n" {
		t.Errorf("update said %q", out)
	}
	got, _ := os.ReadFile(record)
	for _, want := range []string{"mise use -g codex@latest\n", "\nMISE_MINIMUM_RELEASE_AGE=7d\n", "\nHOME=" + home + "\n"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("update: no %q in\n%s", want, got)
		}
	}
	if out := run("update"); out != "0.175.0 up to date\n" {
		t.Errorf("update again said %q", out)
	}
	// None there: setup installs it.
	os.Remove(filepath.Join(home, claudeShims, "codex"))
	t.Setenv("PATH", "/usr/bin:/bin")
	if out := run("setup"); !strings.Contains(out, "MISE_MINIMUM_RELEASE_AGE=7d mise use -g codex@latest") || !strings.Contains(out, "Codex 0.175.0 installed") {
		t.Errorf("setup without codex: %s", out)
	}
	// Claude Code's install is as it was: its own age, its own tool.
	os.Remove(record)
	var out, log strings.Builder
	if err := claudeUpdateRun(home, &out, &log); err != nil || !strings.Contains(out.String(), "2.1.350") {
		t.Errorf("claude's update beside it: %v %q", err, out.String())
	}
	if !strings.Contains(codexLoginCommand, "exec codex login --device-auth") || !strings.Contains(codexLoginCommand, "$HOME/"+claudeShims+":") ||
		!strings.Contains(codexLogoutScript, "exec codex logout") {
		t.Errorf("login %s, logout %s", codexLoginCommand, codexLogoutScript)
	}
	if strings.Contains(codexLoginCommand+codexLogoutScript, "CODEX_HOME") {
		t.Error("CODEX_HOME is set")
	}
	if !slices.Contains(authMachineArgs(true), "features=mise") || !slices.Contains(authMachineArgs(true), "sudo=no") {
		t.Errorf("login machine %q", authMachineArgs(true))
	}
}

// codexHost is codexTest with a login machine that is stopped (lm) and the
// machines api (running) and web.
func codexHost(t *testing.T) (loginPath, home string, lm *fakeLoginMachine) {
	t.Helper()
	loginPath, _ = codexTest(t)
	home = filepath.Dir(filepath.Dir(loginPath))
	lm = codexLoginMachine(t, loginPath)
	fakeAuthMachine(t, "stopped")
	authMachines = func(_ context.Context, tool string) ([]authToolMachine, error, error) {
		if tool != "codex" {
			return nil, nil, nil
		}
		return []authToolMachine{{name: "api", state: "running"}, {name: "web", state: "stopped"}}, nil, nil
	}
	return loginPath, home, lm
}

// vmchamp auth codex status asks Codex in the login machine whether the
// login is active (the real guest tool against the fake codex): the rate
// limits read, started for it and stopped after. A 401: noted as ended (no
// secret) and said in red with the fix; vmchamp auth shows the note
// without asking or starting anything. No answer changes nothing and is a
// warning. Active again: the note goes. Without a login nothing is asked.
func TestCodexStatusAsks(t *testing.T) {
	loginPath, home, lm := codexHost(t)
	record := filepath.Join(home, "record-codex")
	says := filepath.Join(home, "says")
	status := func() string {
		t.Helper()
		var b strings.Builder
		if err := codexStatus(context.Background(), &b, authProject(), time.Now()); err != nil {
			t.Fatal(err)
		}
		noTokens(t, "the status", b.String())
		if strings.Contains(b.String(), "@example.com") {
			t.Errorf("the status shows the account:\n%s", b.String())
		}
		return b.String()
	}
	overview := func() string {
		t.Helper()
		calls := lm.calls.Load()
		var b strings.Builder
		if err := authStatus(context.Background(), &b, authProject(), time.Now()); err != nil {
			t.Fatal(err)
		}
		if lm.calls.Load() != calls {
			t.Error("vmchamp auth used the login machine")
		}
		noTokens(t, "vmchamp auth", b.String())
		return b.String()
	}

	// No login: nothing asked, nothing started.
	out := status()
	if lm.calls.Load() != 0 || !strings.Contains(out, "codex  not logged in · experimental") || !strings.Contains(out, "warning: no Codex login yet\n  vmchamp auth codex login") {
		t.Errorf("without a login (%d uses of the login machine):\n%s", lm.calls.Load(), out)
	}

	tok := codexAged(1, 3*time.Hour)
	fakeCodexLogin(t, loginPath, tok, fakeCodexRefresh)
	codexNotes.markSave(project.Scratch("api").VM(), tok.Stamp(), false)
	out = status()
	for _, want := range []string{"codex  logged in · experimental", "login machine  vmchamp-auth · stopped · starts to renew", "codex          0.174.0", "token          until ", "(10 days left) · renewed 3h ago",
		"\nmachines\n  name  state    login\n  api   running  up to date\n  web   stopped  at its next start\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("active: no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "warning") || strings.Contains(out, "error") || lm.starts.Load() != 1 || lm.stops.Load() != 1 {
		t.Errorf("active: %d starts, %d stops\n%s", lm.starts.Load(), lm.stops.Load(), out)
	}
	got, _ := os.ReadFile(record)
	if !strings.Contains(string(got), "account/rateLimits/read") || strings.Contains(string(got), "account/read") || strings.Contains(string(got), "codex exec") {
		t.Errorf("the status ran:\n%s", got)
	}
	if out := overview(); !strings.Contains(out, "codex  logged in · experimental") || !strings.Contains(out, "claude  not logged in") || !strings.Contains(out, "ssh  ") {
		t.Errorf("vmchamp auth:\n%s", out)
	}

	// No answer: a warning, nothing noted.
	os.WriteFile(says, []byte(codexSays500+"\n"), 0o600)
	out = status()
	if !strings.Contains(out, "warning: auth codex: Codex in the login machine did not say whether the login is active: Codex named the HTTP status 500") || !strings.Contains(out, "codex  logged in") {
		t.Errorf("no answer:\n%s", out)
	}
	if _, ok := codexNotes.endLoad(); ok {
		t.Error("no answer noted as ended")
	}

	// A 401: ended.
	os.WriteFile(says, []byte(codexSays401+"\n"), 0o600)
	out = status()
	for _, want := range []string{"codex  login ended · experimental", "login machine  vmchamp-auth · stopped\n", "login          ended · found ", "error: the Codex login was ended · Codex says OpenAI refuses it · found just now\n  vmchamp auth codex login",
		"api   running  old token"} {
		if !strings.Contains(out, want) {
			t.Errorf("ended: no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "token  ") {
		t.Errorf("ended: a token row:\n%s", out)
	}
	e, ok := codexNotes.endLoad()
	if !ok || e.ID != tok.ID() {
		t.Fatalf("the end noted: %+v %v", e, ok)
	}
	file, _ := codexNotes.endFile()
	if b, _ := os.ReadFile(file); strings.Contains(string(b), "FAKE") || !strings.Contains(string(b), tok.ID()) {
		t.Errorf("the note: %s", b)
	}
	if out := overview(); !strings.Contains(out, "codex  login ended") || !strings.Contains(out, "error: the Codex login was ended") {
		t.Errorf("vmchamp auth after it:\n%s", out)
	}
	if ws := authLogins(); ws["codex"] != "codex: the login was ended: vmchamp auth codex login" {
		t.Errorf("the logins row: %q", ws)
	}

	// Active again (the user logged in elsewhere into the same session,
	// or the 401 was a passing one): the note goes.
	os.Remove(says)
	if out = status(); !strings.Contains(out, "codex  logged in") {
		t.Errorf("active again:\n%s", out)
	}
	if _, ok := codexNotes.endLoad(); ok {
		t.Error("the note stays for an active login")
	}
	// A login machine that ran already is not stopped.
	lm.running.Store(true)
	stops := lm.stops.Load()
	status()
	if lm.stops.Load() != stops {
		t.Error("a login machine that ran already was stopped")
	}
}

// The status is one of the starts the renewal rides on: with a token
// issued more than 20 h ago, vmchamp auth codex status has Codex renew it
// while the login machine is up (the real guest tool: account/read with
// refreshToken on app-server), and so does vmchamp auth claude status.
// vmchamp auth codex refresh renews at any age and says what it did.
func TestCodexStatusAndRefreshRenew(t *testing.T) {
	loginPath, home, lm := codexHost(t)
	record := filepath.Join(home, "record-codex")
	api, apiPath := fakeCodexMachine(t)
	authMachines = func(_ context.Context, tool string) ([]authToolMachine, error, error) {
		if tool != "codex" {
			return nil, nil, nil
		}
		return []authToolMachine{{name: "api", state: "running", p: project.Scratch("api")}}, nil, nil
	}
	codexMachineRun = func(context.Context, *project.Project) (claudeRun, bool, error) { return api, true, nil }
	// What Codex's refresh will write: the fake codex puts ~/renew in place.
	next := func(n int) codexauth.Token {
		t.Helper()
		tok := freshCodex(n)
		fakeCodexLogin(t, filepath.Join(home, "renew"), tok, fakeCodexRefresh+"-rotated")
		return tok
	}
	renewals := func() int {
		got, _ := os.ReadFile(record)
		return strings.Count(string(got), `"method":"account/read","params":{"refreshToken":true}`)
	}

	// 19 h old: asked, not renewed.
	fakeCodexLogin(t, loginPath, codexAged(1, 19*time.Hour), fakeCodexRefresh)
	want := next(2)
	var b strings.Builder
	if err := codexStatus(context.Background(), &b, authProject(), time.Now()); err != nil || renewals() != 0 {
		t.Fatalf("at 19 h: %v, %d renewals\n%s", err, renewals(), b.String())
	}
	// 21 h old: renewed in the status's start, handed on before the stop.
	fakeCodexLogin(t, loginPath, codexAged(3, 21*time.Hour), fakeCodexRefresh)
	b.Reset()
	if err := codexStatus(context.Background(), &b, authProject(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _ := codexHostLogin(); renewals() != 1 || !got.Token.Same(want) || !codexHas(apiPath, want)() || lm.running.Load() {
		t.Errorf("at 21 h: %d renewals, renewed %v, in the machine %v\n%s", renewals(), got.Token.Same(want), codexHas(apiPath, want)(), b.String())
	}
	if !strings.Contains(b.String(), "renewed 1m ago") || strings.Contains(b.String(), "warning") {
		t.Errorf("the status after it:\n%s", b.String())
	}
	// vmchamp auth claude status: the same ride (Claude has a login).
	fakeLogin(t, filepath.Join(home, ".claude", ".credentials.json"), fakeClaudeToken(1, 8*time.Hour), farEnds())
	fakeCodexLogin(t, loginPath, codexAged(4, 21*time.Hour), fakeCodexRefresh)
	want = next(5)
	b.Reset()
	if err := claudeStatus(context.Background(), &b, authProject(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _ := codexHostLogin(); renewals() != 2 || !got.Token.Same(want) || !codexHas(apiPath, want)() || lm.running.Load() {
		t.Errorf("claude status at 21 h: %d renewals, renewed %v\n%s", renewals(), got.Token.Same(want), b.String())
	}
	if !strings.Contains(b.String(), "claude  logged in") || strings.Contains(b.String(), "warning") {
		t.Errorf("claude's status:\n%s", b.String())
	}

	// refresh: now, whatever the age.
	want = next(6)
	b.Reset()
	if err := codexRefreshCmd(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	if got, _ := codexHostLogin(); renewals() != 3 || !got.Token.Same(want) || !codexHas(apiPath, want)() || lm.running.Load() {
		t.Errorf("refresh: %d renewals, renewed %v", renewals(), got.Token.Same(want))
	}
	if out := b.String(); !strings.HasPrefix(out, "vmchamp-auth  renewed · token until ") || !strings.Contains(out, "handed on to api") {
		t.Errorf("refresh said %q", out)
	}
	noTokens(t, "refresh", b.String())
	// A refresh that leaves the token as it was is a failure, noted.
	if err := codexRefreshCmd(context.Background(), &b); err == nil || !strings.Contains(err.Error(), "left the token as it was") {
		t.Errorf("a refresh that changes nothing: %v", err)
	}
	if _, ok := codexNotes.failLoad(); !ok {
		t.Error("not noted")
	}
	// Codex says the login was ended: said with the fix, noted.
	os.WriteFile(filepath.Join(home, "says"), []byte(codexSaysRevoked+"\n"), 0o600)
	if err := codexRefreshCmd(context.Background(), &b); !errors.Is(err, errCodexEnded) || !strings.Contains(err.Error(), "vmchamp auth codex login") {
		t.Errorf("a refresh of an ended login: %v", err)
	}
	if _, ok := codexNotes.endLoad(); !ok {
		t.Error("the end not noted")
	}
	// Without a login: said, nothing started.
	os.Remove(loginPath)
	starts := lm.starts.Load()
	if err := codexRefreshCmd(context.Background(), &b); !errors.Is(err, errCodexNotLoggedIn) || lm.starts.Load() != starts {
		t.Errorf("refresh without a login: %v", err)
	}
}

// vmchamp auth codex login: the login machine gets the rule for @codex
// (beside what it has), Codex is installed there with the temporary rules
// open only meanwhile, the user logs in on the terminal, the running
// machines with auth = codex get the token, and the login machine is
// stopped whatever happens. Already logged in: no terminal.
func TestCodexLoginCmd(t *testing.T) {
	loginPath, home, lm := codexHost(t)
	p := authProject()
	api, apiPath := fakeCodexMachine(t)
	authMachines = func(_ context.Context, tool string) ([]authToolMachine, error, error) {
		if tool != "codex" {
			return nil, nil, nil
		}
		return []authToolMachine{{name: "api", state: "running", p: project.Scratch("api")}}, nil, nil
	}
	codexMachineRun = func(context.Context, *project.Project) (claudeRun, bool, error) { return api, true, nil }
	if err := claudeEnsureRule(p); err != nil {
		t.Fatal(err)
	}
	var openAtSetup bool
	oldUp, oldTerm := codexLoginUp, codexLoginTerminal
	codexLoginUp = func(ctx context.Context, _ *project.Project) (claudeRun, claudeRun, error) {
		run, _, err := claudeLoginRun(ctx)
		if err != nil {
			return nil, nil, err
		}
		codex := fakeCodexRun(loginPath)
		return run, func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
			if args[0] == "setup" {
				openAtSetup = strings.Contains(rulesText(t, p), "@github:@https  # "+codexTempNote) && strings.Contains(rulesText(t, p), "@mise:@https  # "+codexTempNote)
			}
			return codex(ctx, args, in, out)
		}, nil
	}
	tok := freshCodex(1)
	terminals := 0
	codexLoginTerminal = func(context.Context, *project.Project) error {
		terminals++
		if !lm.running.Load() {
			return errors.New("the login machine does not run")
		}
		fakeCodexLogin(t, loginPath, tok, fakeCodexRefresh)
		return nil
	}
	t.Cleanup(func() { codexLoginUp, codexLoginTerminal = oldUp, oldTerm })
	codexNotes.endNote("0badc0de", time.Now())
	os.Remove(filepath.Join(home, claudeShims, "codex")) // not installed yet
	t.Setenv("PATH", "/usr/bin:/bin")

	var b strings.Builder
	if err := codexLogin(context.Background(), &b, p); err != nil {
		t.Fatal(err)
	}
	rules := rulesText(t, p)
	if strings.Count(rules, codexRule+"\n") != 1 || strings.Count(rules, claudeRule+"\n") != 1 || strings.Contains(rules, "@codex-run:") {
		t.Errorf("the login machine's rules:\n%s", rules)
	}
	if !openAtSetup || strings.Contains(rules, codexTempNote) || strings.Contains(rules, "@github:") {
		t.Errorf("the temporary rules: open at setup %v, after it:\n%s", openAtSetup, rules)
	}
	if terminals != 1 || !codexHas(apiPath, tok)() || lm.running.Load() || lm.stops.Load() != 1 {
		t.Errorf("%d terminals, in the machine %v, %d stops", terminals, codexHas(apiPath, tok)(), lm.stops.Load())
	}
	out := b.String()
	for _, want := range []string{"auth  logged in · token until ", "handed on to api", "the login machine stops now and starts to renew", "vmchamp auth add -m NAME codex"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in %q", want, out)
		}
	}
	noTokens(t, "login", out)
	if _, ok := codexNotes.endLoad(); ok {
		t.Error("the end note stays after a login")
	}
	if v := codexVersionLine(time.Now()); !strings.HasPrefix(v, "0.175.0") || !strings.Contains(v, "updated just now") {
		t.Errorf("the version noted: %q", v)
	}
	// Again: logged in already, no terminal, the rule once.
	if err := codexLogin(context.Background(), &b, p); err != nil || terminals != 1 || strings.Count(rulesText(t, p), codexRule+"\n") != 1 || lm.stops.Load() != 2 {
		t.Errorf("again: %v, %d terminals, %d stops", err, terminals, lm.stops.Load())
	}
	// The terminal fails: an error, and the login machine stopped.
	os.Remove(loginPath)
	codexLoginTerminal = func(context.Context, *project.Project) error { return errors.New("device code login is not allowed") }
	if err := codexLogin(context.Background(), &b, p); err == nil || lm.running.Load() || lm.stops.Load() != 3 {
		t.Errorf("a failed login: %v, %d stops", err, lm.stops.Load())
	}
}

// A use of the login machine for Codex alone leaves Claude Code alone: no
// update of it there (none is installed), unless it was seen there.
func TestCodexDoneLeavesClaude(t *testing.T) {
	loginPath, _, lm := codexHost(t)
	fakeCodexLogin(t, loginPath, freshCodex(1), fakeCodexRefresh)
	updateDue(t)
	updates := 0
	claudeUpdate = func(context.Context, claudeRun) (string, error) { updates++; return "2.1.346 → 2.1.350", nil }
	use := func(claudeToo bool) loginNews {
		t.Helper()
		run, _, err := claudeLoginRun(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		n, err := loginDone(context.Background(), run, claudeToo, nil)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := use(false); updates != 0 || n.claude != "" || lm.stops.Load() != 1 {
		t.Errorf("Codex's use updated Claude Code: %d updates, %q", updates, n.claude)
	}
	if claudeThere() {
		t.Error("Claude Code noted as there")
	}
	// Seen there (a use for Claude noted its version): updated when due.
	path, _ := claudeVersionFile()
	os.WriteFile(path, []byte("2.1.346\n"), 0o600)
	if n := use(false); updates != 1 || n.claude != "2.1.346 → 2.1.350" {
		t.Errorf("with Claude Code there: %d updates, %q", updates, n.claude)
	}
	// Codex's own daily update rides the same way, with the temporary
	// rules; a version that did not change is no news.
	updated, _ := codexUpdatedFile()
	os.Remove(updated)
	codexUpdateTried = time.Time{}
	codexUpdate = func(context.Context, claudeRun) (string, error) {
		if !strings.Contains(rulesText(t, authProject()), "@github:@https  # "+codexTempNote) {
			return "", errors.New("the temporary rules are not open")
		}
		return "0.174.0 → 0.175.0", nil
	}
	if n := use(true); n.codex.updated != "0.174.0 → 0.175.0" || strings.Contains(rulesText(t, authProject()), codexTempNote) {
		t.Errorf("Codex's update: %+v", n.codex)
	}
	if codexUpdateDue(time.Now()) {
		t.Error("due again right after")
	}
}
