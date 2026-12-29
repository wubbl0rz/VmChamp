package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/codexauth"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// Fake credentials only: no real token is ever in a test.
const fakeCodexRefresh = "rt_FAKE-codex-refresh-in-login-machine"

// fakeCodexToken is a token issued age ago with left of its life left;
// its JWTs end in ".FAKEsig" (noTokens finds them).
func fakeCodexToken(n int, age, left time.Duration) codexauth.Token {
	now := time.Now()
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	jwt := func(what string, exp time.Time) string {
		return enc(map[string]string{"alg": "none"}) + "." +
			enc(map[string]any{"iat": now.Add(-age).Unix(), "exp": exp.Unix(), "sub": fmt.Sprintf("%s-%04d", what, n)}) + ".FAKEsig"
	}
	return codexauth.Token{
		Tokens:      codexauth.Tokens{IDToken: jwt("id", now.Add(time.Hour)), AccessToken: jwt("access", now.Add(left)), AccountID: "acct-FAKE"},
		LastRefresh: now.Add(-age).UTC().Format(time.RFC3339),
	}
}

// freshCodex is a token just issued, codexAged one issued age ago; both
// with days left.
func freshCodex(n int) codexauth.Token { return fakeCodexToken(n, time.Minute, 240*time.Hour) }
func codexAged(n int, age time.Duration) codexauth.Token {
	return fakeCodexToken(n, age, 240*time.Hour-age)
}

// fakeCodexLogin writes the login machine's login file as Codex 0.174.0
// does: tok, the refresh token, and the fields no machine gets.
func fakeCodexLogin(t *testing.T, path string, tok codexauth.Token, refresh string) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{
		"auth_mode": "chatgpt", "OPENAI_API_KEY": nil, "last_refresh": tok.LastRefresh,
		"tokens": map[string]any{"id_token": tok.Tokens.IDToken, "access_token": tok.Tokens.AccessToken, "account_id": tok.Tokens.AccountID,
			"refresh_token": refresh, "login_owner_id": "owner-FAKE", "oauth_provenance": map[string]string{"issuer": "https://auth.openai.com"}},
	})
	os.MkdirAll(filepath.Dir(path), 0o700)
	tmp := path + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// fakeCodexRun is claudeRun for the guest tool codexauth on the login file
// at path: it runs in this process, its exit codes as the engine's.
func fakeCodexRun(path string) claudeRun {
	return func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
		if in == nil {
			in = strings.NewReader("")
		}
		err := guestCodexAuth(path, args[0], in, out)
		if e, ok := errors.AsType[*claudeExit](err); ok {
			return &engine.ExecError{Command: args, Code: e.code, Output: e.Error()}
		}
		return err
	}
}

// fakeCodexMachine is fakeCodexRun on a machine whose home is a temp dir.
func fakeCodexMachine(t *testing.T) (claudeRun, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), codexauth.AuthFile)
	return fakeCodexRun(path), path
}

// codexMachineFile reads a machine's login file: its token (the zero one
// without a file of ours), and the file.
func codexMachineFile(path string) (codexauth.Token, string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return codexauth.Token{}, ""
	}
	var f struct {
		Mode   string           `json:"auth_mode"`
		Tokens codexauth.Tokens `json:"tokens"`
		Last   string           `json:"last_refresh"`
	}
	if json.Unmarshal(b, &f) != nil || f.Mode != codexauth.ModeOurs {
		return codexauth.Token{}, string(b)
	}
	return codexauth.Token{Tokens: f.Tokens, LastRefresh: f.Last}, string(b)
}

func codexHas(path string, tok codexauth.Token) func() bool {
	return func() bool { got, _ := codexMachineFile(path); return got.Same(tok) }
}

func gone(path string) func() bool {
	return func() bool { _, err := os.Lstat(path); return os.IsNotExist(err) }
}

// codexTest is authTest for Codex: loginPath is the Codex login file in
// the login machine's home, where a fake codex is (fakeCodexIn). Codex was
// seen there and no update of it is due.
func codexTest(t *testing.T) (loginPath string, log *authLog) {
	t.Helper()
	// The login machine's rules and settings too (authProject): never the
	// user's config dir (go test ./... wrote its projects/auth-*.rules).
	for _, env := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(env, t.TempDir())
	}
	if rules, err := authProject().RulesFile(); err != nil || !strings.HasPrefix(rules, os.Getenv("XDG_DATA_HOME")+"/") {
		t.Fatalf("the login machine's rules are in %s (%v), not in the test's dir", rules, err)
	}
	claudePath, log := authTest(t)
	home := filepath.Dir(filepath.Dir(claudePath))
	fakeCodexIn(home)
	updated, _ := codexUpdatedFile()
	os.WriteFile(updated, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600)
	seen, _ := codexVersionFile()
	os.WriteFile(seen, []byte("0.174.0\n"), 0o600)
	return filepath.Join(home, codexauth.AuthFile), log
}

// codexLoginMachine is loginMachine for Codex's tests: claudeLoginRun
// starts the fake login machine, and while it runs codexLoginRunner
// reaches the guest tool on loginPath.
func codexLoginMachine(t *testing.T, loginPath string) *fakeLoginMachine {
	t.Helper()
	home := filepath.Dir(filepath.Dir(loginPath))
	lm := loginMachine(t, fakeClaudeRun(filepath.Join(home, ".claude", ".credentials.json")))
	old := codexLoginRunner
	codexLoginRunner = func(context.Context) (claudeRun, bool, error) {
		if !lm.running.Load() {
			return nil, false, nil
		}
		return fakeCodexRun(loginPath), true, nil
	}
	t.Cleanup(func() { codexLoginRunner = old })
	return lm
}

// fakeCodexMachines makes ms (by name) the running machines with auth =
// codex (and no other tool's): authMachines lists them, codexMachineRun
// reaches them (nil: it fails).
func fakeCodexMachines(t *testing.T, ms map[string]claudeRun) {
	t.Helper()
	oldList, oldRun := authMachines, codexMachineRun
	var ams []authToolMachine
	for name := range ms {
		ams = append(ams, authToolMachine{name: name, state: "running", p: project.Scratch(name)})
	}
	slices.SortFunc(ams, func(a, b authToolMachine) int { return strings.Compare(a.name, b.name) })
	authMachines = func(_ context.Context, tool string) ([]authToolMachine, error, error) {
		if tool != "codex" {
			return nil, nil, nil
		}
		return ams, nil, nil
	}
	codexMachineRun = func(_ context.Context, p *project.Project) (claudeRun, bool, error) {
		if run := ms[p.Name]; run != nil {
			return run, true, nil
		}
		return nil, false, errors.New("the machine does not answer")
	}
	t.Cleanup(func() { authMachines, codexMachineRun = oldList, oldRun })
}

// codexRenews makes codexRefresh a fake that counts its calls and does do
// (nil: it writes a new login with the token next and another refresh
// token, as Codex does).
func codexRenews(t *testing.T, loginPath string, next codexauth.Token, do func() error) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	old := codexRefresh
	codexRefresh = func(context.Context, claudeRun) error {
		n.Add(1)
		if do != nil {
			return do()
		}
		fakeCodexLogin(t, loginPath, next, fakeCodexRefresh+"-rotated")
		return nil
	}
	t.Cleanup(func() { codexRefresh = old })
	return &n
}

// watchCodexTest runs a machine's bridge part on a new fake machine until
// the test ends, and returns its login file.
func watchCodexTest(t *testing.T, vm string, on func() (bool, error), log *authLog) string {
	t.Helper()
	machine, path := fakeCodexMachine(t)
	runWatcher(t, func(ctx context.Context) { watchCodexMachine(ctx, machine, vm, on, log.say) })
	return path
}

// hostFiles are the regular files below the host's runtime and notes dirs.
func hostFiles() (files []string) {
	for _, f := range []func() (string, error){authDir, claudeDir} {
		dir, _ := f()
		filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				files = append(files, path)
			}
			return nil
		})
	}
	return files
}

// The login machine's token reaches the machine, as Codex's login file in
// the mode chatgptAuthTokens with an empty refresh token; a new one too;
// auth = none and a logout take it out again.
func TestCodexPushAfterChange(t *testing.T) {
	loginPath, log := codexTest(t)
	var on atomic.Bool
	on.Store(true)
	t1, t2 := freshCodex(1), freshCodex(2)
	fakeCodexLogin(t, loginPath, t1, fakeCodexRefresh)
	machinePath := watchCodexTest(t, "vmchamp-api", func() (bool, error) { return on.Load(), nil }, log)
	eventually(t, "first token", codexHas(machinePath, t1))
	_, file := codexMachineFile(machinePath)
	var f map[string]json.RawMessage
	var toks map[string]any
	json.Unmarshal([]byte(file), &f)
	json.Unmarshal(f["tokens"], &toks)
	if string(f["auth_mode"]) != `"chatgptAuthTokens"` || string(f["OPENAI_API_KEY"]) != "null" || toks["refresh_token"] != "" || len(toks) != 4 || len(f) != 4 {
		t.Errorf("the machine's file: %s", file)
	}
	if fi, _ := os.Stat(machinePath); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	eventually(t, "the mark", func() bool { m, ok := codexNotes.markLoad("vmchamp-api"); return ok && m.ID == t1.ID() && !m.Own })
	fakeCodexLogin(t, loginPath, t2, fakeCodexRefresh)
	eventually(t, "the new token", codexHas(machinePath, t2))
	on.Store(false)
	eventually(t, "setting off: taken out", gone(machinePath))
	eventually(t, "the mark gone", func() bool { _, ok := codexNotes.markLoad("vmchamp-api"); return !ok })
	on.Store(true)
	eventually(t, "on again", codexHas(machinePath, t2))
	// A codex logout in the machine only deletes its file: put back.
	os.Remove(machinePath)
	eventually(t, "put back", codexHas(machinePath, t2))
	os.Remove(loginPath) // vmchamp auth codex logout
	eventually(t, "logout: taken out", gone(machinePath))
	noTokens(t, "the log", log.String())
	if strings.Contains(log.String(), "auth claude") {
		t.Errorf("the log names claude:\n%s", log)
	}
}

// An expired token is not handed on; nor is an API-key login of the login
// machine, nor a login file that is a symlink (and nothing is taken out
// for a file that cannot be read).
func TestCodexPushOnlyALogin(t *testing.T) {
	loginPath, log := codexTest(t)
	fakeCodexLogin(t, loginPath, fakeCodexToken(1, 250*time.Hour, -time.Minute), fakeCodexRefresh)
	codexNotes.failNote(errors.New("offline"), time.Now()) // no renewal in this test
	machinePath := watchCodexTest(t, "", always, log)
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(machinePath); !os.IsNotExist(err) {
		t.Errorf("expired token handed on: %v", err)
	}
	os.WriteFile(loginPath, []byte(`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-FAKE-key","tokens":null}`), 0o600)
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(machinePath); !os.IsNotExist(err) {
		t.Errorf("an API key handed on: %v", err)
	}
	if _, err := codexHostLogin(); !errors.Is(err, errCodexNoLogin) || !errors.Is(err, errCodexOtherLogin) {
		t.Errorf("an API-key login: %v", err)
	}
	if w := codexLoginWarning(time.Now()); !strings.Contains(w, "not logged in with ChatGPT") || !strings.Contains(w, "vmchamp auth codex login") {
		t.Errorf("warning %q", w)
	}

	// A login in the machine, then the login machine's file a symlink:
	// refused, and the machine keeps what it has.
	tok := freshCodex(2)
	fakeCodexLogin(t, loginPath, tok, fakeCodexRefresh)
	eventually(t, "a login again", codexHas(machinePath, tok))
	secret := filepath.Join(t.TempDir(), "elsewhere.json")
	fakeCodexLogin(t, secret, freshCodex(3), fakeCodexRefresh)
	os.Remove(loginPath)
	if err := os.Symlink(secret, loginPath); err != nil {
		t.Fatal(err)
	}
	eventually(t, "said", func() bool { return strings.Contains(log.String(), "reading the login") })
	time.Sleep(30 * time.Millisecond)
	if !codexHas(machinePath, tok)() {
		t.Error("the machine's login changed for a login file that is a symlink")
	}
	if _, err := codexHostLogin(); err == nil || errors.Is(err, errCodexNoLogin) {
		t.Errorf("a symlink: %v", err)
	}
	noTokens(t, "the log", log.String())
}

// A machine whose Codex has a login of its own keeps it, whatever the
// setting and the login machine say: the bridge never overwrites nor
// removes it and says so once; nor do a start and a hand-over to all
// machines.
func TestCodexKeepsOwnLogin(t *testing.T) {
	for what, own := range map[string]string{
		"a ChatGPT login":               `{"auth_mode":"chatgpt","OPENAI_API_KEY":null,"tokens":{"id_token":"a.b.c","access_token":"own.FAKE.token","refresh_token":"rt_own-FAKE","account_id":"x"},"last_refresh":"2026-12-01T00:00:00Z"}`,
		"an API key":                    `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-own-FAKE","tokens":null}`,
		"our mode with a refresh token": `{"auth_mode":"chatgptAuthTokens","OPENAI_API_KEY":null,"tokens":{"id_token":"a.b.c","access_token":"own.FAKE.token","refresh_token":"rt_own-FAKE","account_id":"x"},"last_refresh":"2026-12-01T00:00:00Z"}`,
		"not readable":                  "{ own FAKE",
	} {
		t.Run(what, func(t *testing.T) {
			loginPath, log := codexTest(t)
			machine, machinePath := fakeCodexMachine(t)
			os.MkdirAll(filepath.Dir(machinePath), 0o700)
			os.WriteFile(machinePath, []byte(own), 0o600)
			fakeCodexLogin(t, loginPath, freshCodex(1), fakeCodexRefresh)
			var on atomic.Bool
			on.Store(true)
			runWatcher(t, func(ctx context.Context) {
				watchCodexMachine(ctx, machine, "vmchamp-own", func() (bool, error) { return on.Load(), nil }, log.say)
			})
			eventually(t, "said once", func() bool { return strings.Contains(log.String(), "login of its own") })
			time.Sleep(30 * time.Millisecond)
			if m, ok := codexNotes.markLoad("vmchamp-own"); !ok || !m.Own || m.ID != "" {
				t.Errorf("mark %+v %v", m, ok)
			}
			on.Store(false) // auth rm codex
			time.Sleep(30 * time.Millisecond)
			on.Store(true)
			os.Remove(loginPath) // a logout
			time.Sleep(30 * time.Millisecond)
			fakeCodexLogin(t, loginPath, freshCodex(2), fakeCodexRefresh)
			time.Sleep(30 * time.Millisecond)
			if b, _ := os.ReadFile(machinePath); string(b) != own {
				t.Errorf("own login changed: %s", b)
			}
			// A start leaves it alone too, and a hand-over to all machines.
			fakeCodexMachines(t, map[string]claudeRun{"own": machine})
			o := &fakeStartOut{}
			codexStart(context.Background(), o, machine, "")
			res, err := codexSpread(context.Background(), freshCodex(3), "")
			if err != nil || len(res) != 1 || !errors.Is(res[0].err, errCodexOwnLogin) {
				t.Errorf("spread: %+v %v", res, err)
			}
			if removed, err := codexRemove(context.Background(), machine); removed || err != nil {
				t.Errorf("remove: %v %v", removed, err)
			}
			if b, _ := os.ReadFile(machinePath); string(b) != own || !strings.Contains(strings.Join(o.warns, "\n"), "login of its own") {
				t.Errorf("own login after a start and a hand-over: %s, warns %q", b, o.warns)
			}
			noTokens(t, "the log", log.String())
			noTokens(t, "the start's warnings", strings.Join(o.warns, "\n"))
		})
	}
}

// recordInstalls returns run with what was sent to its install recorded.
func recordInstalls(run claudeRun) (claudeRun, func() []string) {
	var mu sync.Mutex
	var sent []string
	return func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
			if args[0] == "install" && in != nil {
				b, _ := io.ReadAll(in)
				mu.Lock()
				sent = append(sent, string(b))
				mu.Unlock()
				in = bytes.NewReader(b)
			}
			return run(ctx, args, in, out)
		}, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(sent)
		}
}

// The login machine's refresh token never leaves its home, also over a
// renewal that rotates it: not in what the host sends to a machine, not in
// a machine's file, not in a file of the host, not in the log. Nor do the
// fields of the login file that are no token's.
func TestCodexNeverForwardsRefresh(t *testing.T) {
	loginPath, log := codexTest(t)
	lm := codexLoginMachine(t, loginPath)
	old, renewed := codexAged(1, 27*time.Hour), freshCodex(2)
	fakeCodexLogin(t, loginPath, old, fakeCodexRefresh)
	codexRenews(t, loginPath, renewed, nil)
	api, apiPath := fakeCodexMachine(t)
	api, apiSent := recordInstalls(api)
	web, webPath := fakeCodexMachine(t)
	web, webSent := recordInstalls(web)
	fakeCodexMachines(t, map[string]claudeRun{"api": api, "web": web})
	stop := runWatcher(t, func(ctx context.Context) { watchCodexMachine(ctx, api, "vmchamp-api", always, log.say) })
	eventually(t, "the machines have the renewed token", func() bool { return codexHas(apiPath, renewed)() && codexHas(webPath, renewed)() })
	eventually(t, "the login machine stopped", func() bool { return lm.stops.Load() == 1 })
	// The bridge ends before the files are looked at: right after the
	// renewal it notes the machine's new token (a temp file, renamed),
	// which a walk of the dirs would catch half-way.
	stop()
	sent := append(apiSent(), webSent()...)
	if len(sent) < 2 {
		t.Fatalf("only %d installs seen", len(sent))
	}
	for _, s := range sent {
		if strings.Contains(s, "rt_FAKE") || strings.Contains(s, "refresh_token") || strings.Contains(s, "owner-FAKE") || strings.Contains(s, "oauth_provenance") || strings.Contains(s, "auth_mode") {
			t.Errorf("sent to a machine: %s", s)
		}
		if _, err := codexauth.ParseForward([]byte(s)); err != nil {
			t.Errorf("what was sent is no token: %v", err)
		}
	}
	for _, path := range []string{apiPath, webPath} {
		_, file := codexMachineFile(path)
		if strings.Contains(file, "rt_FAKE") || !strings.Contains(file, `"refresh_token":""`) || strings.Contains(file, "owner-FAKE") {
			t.Errorf("%s: %s", path, file)
		}
	}
	files := hostFiles()
	if len(files) < 3 {
		t.Errorf("only %q looked at", files)
	}
	for _, f := range files {
		got, _ := os.ReadFile(f)
		if bytes.Contains(got, []byte("rt_FAKE")) || bytes.Contains(got, []byte("refresh_token")) || bytes.Contains(got, []byte("FAKEsig")) || bytes.Contains(got, []byte("acct-FAKE")) {
			t.Errorf("%s has a token: %s", f, got)
		}
		if fi, _ := os.Stat(f); fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v", f, fi.Mode())
		}
	}
	noTokens(t, "the log", log.String())
	if strings.Contains(log.String(), "rt_") || strings.Contains(log.String(), "refresh_token") {
		t.Errorf("the log:\n%s", log)
	}
}

// The renewal rides along: whenever the login machine is up for Claude
// (the end of its use, claudeDone) and the Codex token was issued more
// than 20 h ago, Codex renews in the same start and every running machine
// with auth = codex gets the new token before the stop. Below that age
// nothing is renewed, unless less than 2 days of the token are left.
func TestCodexRidesWithClaude(t *testing.T) {
	loginPath, log := codexTest(t)
	lm := codexLoginMachine(t, loginPath)
	renewed := freshCodex(9)
	api, apiPath := fakeCodexMachine(t)
	fakeCodexMachines(t, map[string]claudeRun{"api": api})
	var atStop codexauth.Token
	oldStop := claudeLoginStop
	claudeLoginStop = func(ctx context.Context) error {
		atStop, _ = codexMachineFile(apiPath)
		return oldStop(ctx)
	}
	t.Cleanup(func() { claudeLoginStop = oldStop })

	// A use of the login machine for Claude: started, then ended.
	claudeUse := func() error {
		t.Helper()
		unlock, err := claudeLock(context.Background(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		run, _, err := claudeLoginRun(context.Background())
		if err != nil || run == nil {
			t.Fatalf("the login machine: %v", err)
		}
		_, err = claudeDone(context.Background(), run)
		return err
	}

	for _, c := range []struct {
		what    string
		tok     codexauth.Token
		renewal bool
	}{
		{"issued 19 h ago", codexAged(1, 19*time.Hour), false},
		{"issued 21 h ago", codexAged(2, 21*time.Hour), true},
		{"issued 25 h ago", codexAged(3, 25*time.Hour), true},
		{"issued 1 h ago, 47 h left", fakeCodexToken(4, time.Hour, 47*time.Hour), true},
		{"issued 1 h ago, 49 h left", fakeCodexToken(5, time.Hour, 49*time.Hour), false},
	} {
		fakeCodexLogin(t, loginPath, c.tok, fakeCodexRefresh)
		refreshes := codexRenews(t, loginPath, renewed, nil)
		if err := claudeUse(); err != nil {
			t.Errorf("%s: %v", c.what, err)
		}
		want := int32(0)
		if c.renewal {
			want = 1
		}
		if refreshes.Load() != want {
			t.Errorf("%s: %d renewals, want %d", c.what, refreshes.Load(), want)
		}
		if got, _ := codexHostLogin(); c.renewal != got.Token.Same(renewed) {
			t.Errorf("%s: the login after it: renewed %v", c.what, got.Token.Same(renewed))
		}
		// In the machine before the login machine was stopped.
		if c.renewal && !atStop.Same(renewed) {
			t.Errorf("%s: the machine had %v at the stop", c.what, atStop)
		}
		if lm.starts.Load() != 1 || lm.stops.Load() != 1 || lm.running.Load() {
			t.Errorf("%s: %d starts, %d stops", c.what, lm.starts.Load(), lm.stops.Load())
		}
		lm.starts.Store(0)
		lm.stops.Store(0)
	}
	if _, ok := codexNotes.failLoad(); ok {
		t.Error("a failure noted")
	}
	noTokens(t, "the log", log.String())

	// A renewal that fails there is a warning of Claude's action, never
	// its failure, and is noted; while it is fresh the next use of the
	// login machine does not try again.
	fakeCodexLogin(t, loginPath, codexAged(6, 21*time.Hour), fakeCodexRefresh)
	refreshes := codexRenews(t, loginPath, renewed, func() error { return errors.New("Codex named the HTTP status 500") })
	err := claudeUse()
	if err == nil || !strings.Contains(err.Error(), "renewing the Codex login") || lm.stops.Load() != 1 {
		t.Errorf("a failing renewal: %v, %d stops", err, lm.stops.Load())
	}
	if f, ok := codexNotes.failLoad(); !ok || !strings.Contains(f.What, "500") {
		t.Errorf("the failure noted: %+v %v", f, ok)
	}
	if _, ok := claudeFailLoad(); ok {
		t.Error("noted as a failure of Claude's renewal")
	}
	oldGap := codexFailGap
	codexFailGap = time.Hour
	t.Cleanup(func() { codexFailGap = oldGap })
	if err := claudeUse(); err != nil || refreshes.Load() != 1 {
		t.Errorf("right after a failure: %v, %d renewals", err, refreshes.Load())
	}
}

// A start of the login machine of its own: only the bridge of a running
// machine with auth = codex does it, when the token was issued more than
// 26 h ago (or has less than 2 days left) and nobody else uses the login
// machine; it renews, hands the new token to every running machine and
// stops the login machine. Not below that, not for a machine without the
// setting, not without a login.
func TestCodexOwnStart(t *testing.T) {
	loginPath, log := codexTest(t)
	lm := codexLoginMachine(t, loginPath)
	renewed := freshCodex(9)
	refreshes := codexRenews(t, loginPath, renewed, nil)
	api, apiPath := fakeCodexMachine(t)
	web, webPath := fakeCodexMachine(t)
	fakeCodexMachines(t, map[string]claudeRun{"api": api, "web": web})
	var on atomic.Bool
	runWatcher(t, func(ctx context.Context) {
		watchCodexMachine(ctx, api, "vmchamp-api", func() (bool, error) { return on.Load(), nil }, log.say)
	})

	// Without the setting: nothing, however old the token.
	fakeCodexLogin(t, loginPath, codexAged(1, 30*time.Hour), fakeCodexRefresh)
	time.Sleep(50 * time.Millisecond)
	if lm.calls.Load() != 0 {
		t.Fatalf("the login machine was used for a machine without auth = codex")
	}
	// With it, 25 h old: handed on, no start.
	tok := codexAged(2, 25*time.Hour)
	fakeCodexLogin(t, loginPath, tok, fakeCodexRefresh)
	on.Store(true)
	eventually(t, "handed on", codexHas(apiPath, tok))
	time.Sleep(50 * time.Millisecond)
	if lm.calls.Load() != 0 || refreshes.Load() != 0 {
		t.Fatalf("at 25 h: %d uses of the login machine, %d renewals", lm.calls.Load(), refreshes.Load())
	}
	// While another uses the login machine: nothing.
	unlock, err := claudeLock(context.Background(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	fakeCodexLogin(t, loginPath, codexAged(3, 27*time.Hour), fakeCodexRefresh)
	time.Sleep(50 * time.Millisecond)
	if lm.calls.Load() != 0 {
		t.Fatalf("the login machine was used while another had its lock")
	}
	unlock()
	// 27 h old and the lock free: its own start.
	eventually(t, "stopped after the renewal", func() bool { return lm.stops.Load() == 1 })
	if got, _ := codexHostLogin(); !got.Token.Same(renewed) || refreshes.Load() != 1 || lm.starts.Load() != 1 {
		t.Errorf("after it: renewed %v, %d renewals, %d starts", got.Token.Same(renewed), refreshes.Load(), lm.starts.Load())
	}
	if !codexHas(apiPath, renewed)() || !codexHas(webPath, renewed)() {
		t.Error("not every running machine had the new token at the stop")
	}
	time.Sleep(50 * time.Millisecond)
	if lm.starts.Load() != 1 || lm.stops.Load() != 1 || lm.running.Load() {
		t.Errorf("after the renewal: %d starts, %d stops", lm.starts.Load(), lm.stops.Load())
	}
	if _, ok := codexNotes.failLoad(); ok {
		t.Error("a failure noted")
	}
	for _, want := range []string{"due for its renewal: login machine started", "auth codex: new token ", "handed on to "} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("no %q in the log:\n%s", want, log)
		}
	}
	// Less than 2 days left, whatever the age.
	fakeCodexLogin(t, loginPath, fakeCodexToken(4, time.Hour, 47*time.Hour), fakeCodexRefresh)
	eventually(t, "renewed near its end", func() bool { return lm.stops.Load() == 2 && refreshes.Load() == 2 })
	// No login: nothing.
	os.Remove(loginPath)
	eventually(t, "taken out", gone(apiPath))
	time.Sleep(40 * time.Millisecond)
	if lm.starts.Load() != 2 {
		t.Errorf("%d starts without a login", lm.starts.Load())
	}
	noTokens(t, "the log", log.String())
}

// A renewal that fails is noted for the status, the login machine stopped
// all the same, and tried again after claude's gap; the first one that
// works clears the note. No login machine is a failure too.
func TestCodexRenewRetries(t *testing.T) {
	loginPath, log := codexTest(t)
	lm := codexLoginMachine(t, loginPath)
	old, renewed := codexAged(1, 27*time.Hour), freshCodex(2)
	fakeCodexLogin(t, loginPath, old, fakeCodexRefresh)
	var works atomic.Bool
	refreshes := codexRenews(t, loginPath, renewed, func() error {
		if !works.Load() {
			return nil // Codex said yes and wrote nothing
		}
		fakeCodexLogin(t, loginPath, renewed, fakeCodexRefresh+"-rotated")
		return nil
	})
	codexFailGap = 30 * time.Millisecond
	machinePath := watchCodexTest(t, "", always, log)
	eventually(t, "two tries", func() bool { return refreshes.Load() >= 2 })
	f, ok := codexNotes.failLoad()
	if !ok || !strings.Contains(f.What, "left the token as it was") {
		t.Errorf("the failure noted: %+v %v", f, ok)
	}
	if !codexHas(machinePath, old)() {
		t.Error("the machine lost the token that still holds")
	}
	if lm.stops.Load() < 1 {
		t.Error("the login machine was left up after a failed renewal")
	}
	if n := strings.Count(log.String(), "auth codex: renewing the login: "); n != 1 {
		t.Errorf("the failure said %d times:\n%s", n, log)
	}
	works.Store(true)
	eventually(t, "renewed", codexHas(machinePath, renewed))
	eventually(t, "the note cleared", func() bool { _, ok := codexNotes.failLoad(); return !ok })
	noTokens(t, "the log", log.String())
}

// A login that Codex calls ended (its refresh fails for good, or the
// check's 401): noted without a secret, nothing is handed on any more, the
// bridges take our file out of the machines, a start warns, the status
// says it in red; no renewal is tried again. A new login ends the note.
func TestCodexEnded(t *testing.T) {
	loginPath, log := codexTest(t)
	lm := codexLoginMachine(t, loginPath)
	tok := codexAged(1, 27*time.Hour)
	fakeCodexLogin(t, loginPath, tok, fakeCodexRefresh)
	var ended atomic.Bool
	refreshes := codexRenews(t, loginPath, tok, func() error {
		if ended.Load() {
			return errCodexEnded
		}
		return errors.New("offline")
	})
	codexFailGap = 20 * time.Millisecond
	machinePath := watchCodexTest(t, "vmchamp-api", always, log)
	eventually(t, "handed on, a renewal failed", func() bool { return codexHas(machinePath, tok)() && refreshes.Load() >= 1 })
	ended.Store(true)
	eventually(t, "taken out", gone(machinePath))
	e, ok := codexNotes.endLoad()
	if !ok || e.ID != tok.ID() {
		t.Fatalf("the end noted: %+v %v", e, ok)
	}
	if _, ok := codexNotes.failLoad(); ok {
		t.Error("an ended login noted as a failing renewal")
	}
	n := refreshes.Load()
	stops := lm.stops.Load()
	time.Sleep(80 * time.Millisecond)
	if refreshes.Load() != n || lm.stops.Load() != stops {
		t.Errorf("tried again after the end: %d renewals, %d stops", refreshes.Load()-n, lm.stops.Load()-stops)
	}
	if _, err := codexShared(); !errors.Is(err, errCodexNoLogin) {
		t.Errorf("an ended login is handed on: %v", err)
	}
	if w := codexLoginWarning(time.Now()); w != "codex: the login was ended: vmchamp auth codex login" {
		t.Errorf("warning %q", w)
	}
	machine, startPath := fakeCodexMachine(t)
	o := &fakeStartOut{}
	codexStart(context.Background(), o, machine, "")
	if _, err := os.Stat(startPath); !os.IsNotExist(err) || len(o.warns) != 1 || !strings.Contains(o.warns[0], "the login was ended") {
		t.Errorf("a start with an ended login: %v, warns %q", err, o.warns)
	}
	// A use of the login machine for Claude does not renew it either.
	if _, err := codexRide(context.Background(), false); err != nil || refreshes.Load() != n {
		t.Errorf("a ride with an ended login: %v", err)
	}

	fakeAuthMachine(t, "stopped")
	var b strings.Builder
	var r authReport
	if err := codexPart(context.Background(), &b, &r, authProject(), time.Now()); err != nil {
		t.Fatal(err)
	}
	r.write(&b)
	out := b.String()
	for _, want := range []string{"codex  login ended · experimental", "login          ended · found ", "error: the Codex login was ended", "  vmchamp auth codex login"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	noTokens(t, "the status", out)
	for _, f := range hostFiles() {
		got, _ := os.ReadFile(f)
		noTokens(t, f, string(got))
	}

	// Another token there: a new login; the note says nothing of it.
	fresh := freshCodex(2)
	fakeCodexLogin(t, loginPath, fresh, fakeCodexRefresh)
	eventually(t, "the new login handed on", codexHas(machinePath, fresh))
	noTokens(t, "the log", log.String())
}

// fakeAuthMachine makes authMachine a login machine in state.
func fakeAuthMachine(t *testing.T, state string) {
	t.Helper()
	old := authMachine
	authMachine = func(context.Context, *project.Project) (*engine.Machine, error) {
		if state == "" {
			return nil, nil
		}
		return &engine.Machine{State: state}, nil
	}
	t.Cleanup(func() { authMachine = old })
}

// vmchamp auth codex logout: Codex's logout in the login machine, which is
// stopped after; the notes go, the bridges take our file out of the
// machines and leave a login of its own. A login still there after it is
// an error. Without a login nothing is started.
func TestCodexLogout(t *testing.T) {
	loginPath, log := codexTest(t)
	lm := codexLoginMachine(t, loginPath)
	fakeAuthMachine(t, "stopped")
	tok := freshCodex(1)
	fakeCodexLogin(t, loginPath, tok, fakeCodexRefresh)
	codexNotes.endNote("0badc0de", time.Now())
	codexNotes.failNote(errors.New("old"), time.Now())
	machinePath := watchCodexTest(t, "vmchamp-api", always, log)
	own, ownPath := fakeCodexMachine(t)
	ownFile := `{"auth_mode":"chatgpt","tokens":{"id_token":"a.b.c","access_token":"own.FAKE.t","refresh_token":"rt_own-FAKE","account_id":"x"},"last_refresh":"2026-12-01T00:00:00Z"}`
	os.MkdirAll(filepath.Dir(ownPath), 0o700)
	os.WriteFile(ownPath, []byte(ownFile), 0o600)
	runWatcher(t, func(ctx context.Context) { watchCodexMachine(ctx, own, "vmchamp-own", always, log.say) })
	eventually(t, "handed on", codexHas(machinePath, tok))

	var ran atomic.Int32
	removes := true
	oldIn := codexLogoutIn
	codexLogoutIn = func(context.Context, *project.Project, *engine.Machine) error {
		ran.Add(1)
		if !lm.running.Load() {
			return errors.New("the login machine does not run")
		}
		if removes {
			return os.Remove(loginPath)
		}
		return nil
	}
	t.Cleanup(func() { codexLogoutIn = oldIn })

	// Codex's logout that leaves the login: an error, nothing cleared.
	removes = false
	var b strings.Builder
	if err := codexLogout(context.Background(), &b, authProject()); err == nil || !strings.Contains(err.Error(), "still logged in") {
		t.Errorf("a logout that left the login: %v", err)
	}
	if _, ok := codexNotes.endLoad(); !ok {
		t.Error("the notes cleared after a failed logout")
	}
	removes = true
	if err := codexLogout(context.Background(), &b, authProject()); err != nil {
		t.Fatal(err)
	}
	if ran.Load() != 2 || lm.stops.Load() != 2 || lm.running.Load() {
		t.Errorf("logout ran %d times, %d stops", ran.Load(), lm.stops.Load())
	}
	for _, want := range []string{"logged out", "refuses the tokens of the machines at once", "vmchamp self repair removes it"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %q in %q", want, b.String())
		}
	}
	if _, ok := codexNotes.endLoad(); ok {
		t.Error("the end note stays after a logout")
	}
	if _, ok := codexNotes.failLoad(); ok {
		t.Error("the failure note stays after a logout")
	}
	eventually(t, "taken out of the machine", gone(machinePath))
	time.Sleep(30 * time.Millisecond)
	if got, _ := os.ReadFile(ownPath); string(got) != ownFile {
		t.Errorf("a machine's own login after a logout: %s", got)
	}
	// Again: nothing to log out of, nothing started.
	b.Reset()
	if err := codexLogout(context.Background(), &b, authProject()); err != nil || !strings.Contains(b.String(), "already logged out") || ran.Load() != 2 || lm.starts.Load() != 2 {
		t.Errorf("again: %v %q, ran %d, %d starts", err, b.String(), ran.Load(), lm.starts.Load())
	}
	noTokens(t, "the log", log.String())
}

// vmchamp rm -m auth removes the login machine with its home: the Codex
// login is gone with it, so the bridges take our file out of the machines,
// and a machine's own login stays.
func TestCodexRmAuthMachine(t *testing.T) {
	loginPath, log := codexTest(t)
	home := filepath.Dir(filepath.Dir(loginPath))
	tok := freshCodex(1)
	fakeCodexLogin(t, loginPath, tok, fakeCodexRefresh)
	machinePath := watchCodexTest(t, "vmchamp-api", always, log)
	own, ownPath := fakeCodexMachine(t)
	ownFile := `{"OPENAI_API_KEY":"sk-own-FAKE"}`
	os.MkdirAll(filepath.Dir(ownPath), 0o700)
	os.WriteFile(ownPath, []byte(ownFile), 0o600)
	runWatcher(t, func(ctx context.Context) { watchCodexMachine(ctx, own, "vmchamp-own", always, log.say) })
	eventually(t, "handed on", codexHas(machinePath, tok))
	if err := os.RemoveAll(home); err != nil { // rm -m auth: the home too
		t.Fatal(err)
	}
	eventually(t, "taken out", gone(machinePath))
	eventually(t, "the mark gone", func() bool { _, ok := codexNotes.markLoad("vmchamp-api"); return !ok })
	time.Sleep(30 * time.Millisecond)
	if got, _ := os.ReadFile(ownPath); string(got) != ownFile {
		t.Errorf("a machine's own login: %s", got)
	}
	if w := codexLoginWarning(time.Now()); w != "codex: no login yet: vmchamp auth codex login" {
		t.Errorf("warning %q", w)
	}
	// A machine that was stopped meanwhile loses a stale file at its start.
	stale, stalePath := fakeCodexMachine(t)
	if _, err := codexInstall(context.Background(), stale, tok); err != nil {
		t.Fatal(err)
	}
	runWatcher(t, func(ctx context.Context) { watchCodexMachine(ctx, stale, "", always, log.say) })
	eventually(t, "a stale file taken out at the start", gone(stalePath))
	noTokens(t, "the log", log.String())
}

// A machine's start hands the login on before the session; a machine that
// has it is not written again. With a token that has expired (or is older
// than 26 h) the login machine is started first to renew it; a failure is
// a warning and the token that still holds is handed on.
func TestCodexStart(t *testing.T) {
	loginPath, log := codexTest(t)
	lm := codexLoginMachine(t, loginPath)
	machine, machinePath := fakeCodexMachine(t)
	counted, installs := countRun(machine, "install")

	o := &fakeStartOut{}
	codexStart(context.Background(), o, counted, "vmchamp-api")
	if len(o.warns) != 1 || o.warns[0] != "auth codex: no login yet: vmchamp auth codex login" || lm.calls.Load() != 0 {
		t.Errorf("without a login: %q, %d uses of the login machine", o.warns, lm.calls.Load())
	}

	tok := freshCodex(1)
	fakeCodexLogin(t, loginPath, tok, fakeCodexRefresh)
	for range 2 {
		o = &fakeStartOut{}
		codexStart(context.Background(), o, counted, "vmchamp-api")
	}
	if !codexHas(machinePath, tok)() || installs.Load() != 1 || len(o.warns) != 0 || lm.calls.Load() != 0 {
		t.Errorf("a fresh login: %d installs, warns %q, %d uses of the login machine", installs.Load(), o.warns, lm.calls.Load())
	}
	if m, ok := codexNotes.markLoad("vmchamp-api"); !ok || m.ID != tok.ID() {
		t.Errorf("mark %+v %v", m, ok)
	}

	// Expired: renewed first, in a start of the login machine.
	renewed := freshCodex(2)
	fakeCodexLogin(t, loginPath, fakeCodexToken(3, 250*time.Hour, -time.Hour), fakeCodexRefresh)
	refreshes := codexRenews(t, loginPath, renewed, nil)
	o = &fakeStartOut{}
	codexStart(context.Background(), o, counted, "vmchamp-api")
	if !codexHas(machinePath, renewed)() || refreshes.Load() != 1 || lm.starts.Load() != 1 || lm.stops.Load() != 1 || len(o.warns) != 0 || o.paused != 1 {
		t.Errorf("an expired login: %d renewals, %d starts, %d stops, warns %q", refreshes.Load(), lm.starts.Load(), lm.stops.Load(), o.warns)
	}

	// 27 h old and the renewal fails: a warning, the old token handed on.
	// The start just before tried a renewal: no reason to wait here (the
	// pacing is TestCodexStartNotesFailedStart's), whatever the clock says.
	codexOwnGap = 0
	old := codexAged(4, 27*time.Hour)
	fakeCodexLogin(t, loginPath, old, fakeCodexRefresh)
	codexRenews(t, loginPath, renewed, func() error { return errors.New("no answer in time") })
	o = &fakeStartOut{}
	codexStart(context.Background(), o, counted, "vmchamp-api")
	if !codexHas(machinePath, old)() || len(o.warns) != 1 || !strings.Contains(o.warns[0], "renewing the login") || lm.stops.Load() != 2 {
		t.Errorf("a failing renewal: warns %q, %d stops", o.warns, lm.stops.Load())
	}
	// Right after a failure: no start for it again.
	o = &fakeStartOut{}
	codexFailGap = time.Hour
	codexStart(context.Background(), o, counted, "vmchamp-api")
	if lm.starts.Load() != 2 || len(o.warns) != 0 {
		t.Errorf("after a failure: %d starts, warns %q", lm.starts.Load(), o.warns)
	}
	noTokens(t, "the log", log.String())
	noTokens(t, "the warnings", strings.Join(o.warns, "\n"))
}

// auth add codex: the rule hint only in network filtered without a rule
// for @codex-run or @codex (never the rule itself), the login warning only
// without a login; the warning before the hint.
func TestCodexAddHints(t *testing.T) {
	p := isolatedProject(t)
	loginPath, _ := codexTest(t)
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Network: engine.NetFiltered})
	change := func(add bool, tools ...string) string {
		t.Helper()
		var b strings.Builder
		if err := authChange(context.Background(), &b, add, p.Dir, tools); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	ruleCmd := "vmchamp filter add -m " + p.Name + " allow name/https @codex-run:@https"
	out := change(true, "codex")
	for _, want := range []string{"auth: codex added", "gets the login now, no restart", ruleCmd, "warning: codex: no login yet: vmchamp auth codex login", "hint: Codex in it reaches OpenAI only with a rule (network filtered)"} {
		if !strings.Contains(out, want) {
			t.Errorf("add: no %q in\n%s", want, out)
		}
	}
	if wi, hi := strings.Index(out, "warning: codex"), strings.Index(out, "hint: Codex"); wi < 0 || hi < wi {
		t.Errorf("add: warning at %d, hint at %d in\n%s", wi, hi, out)
	}
	if strings.Contains(out, "claude") || strings.Contains(out, "@claude-code") {
		t.Errorf("add codex speaks of claude:\n%s", out)
	}
	if hasGroupRule(p, "@codex-run") || hasGroupRule(p, "@codex") {
		t.Error("add codex added a rule")
	}
	path, _ := p.SettingsFile()
	if s, err := settings.Load(path); err != nil || !s.AuthCodex() || s.AuthClaude() {
		t.Errorf("the setting: %+v %v", s, err)
	}
	if out = change(false, "codex"); !strings.Contains(out, "auth: codex removed") || !strings.Contains(out, "takes the login out within seconds") {
		t.Errorf("rm:\n%s", out)
	}
	// With either rule and a login: no hint, no warning.
	fakeCodexLogin(t, loginPath, freshCodex(1), fakeCodexRefresh)
	for _, rule := range []string{codexRunRule, codexRule} {
		rules, _ := p.RulesFile()
		os.Remove(rules)
		if err := authEnsureRule(p, rule); err != nil {
			t.Fatal(err)
		}
		if out = change(true, "codex"); strings.Contains(out, "hint") || strings.Contains(out, "warning") {
			t.Errorf("with %s and a login:\n%s", rule, out)
		}
		change(false, "codex")
	}
	// Network internet: no rule hint either.
	rules, _ := p.RulesFile()
	os.Remove(rules)
	s, _ := settings.Load(path)
	s.Network = engine.NetInternet
	mustSave(t, p, s)
	if out = change(true, "codex"); strings.Contains(out, "filter add") {
		t.Errorf("network internet:\n%s", out)
	}
	if ws := authLogins(); ws["codex"] != "" || ws["claude"] == "" {
		t.Errorf("the logins row's warnings: %q", ws)
	}
}

// A failing renewal of Codex is tried again slowly: each try by a bridge
// is a start of the login machine, and the token holds for days.
func TestCodexFailWait(t *testing.T) {
	since := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	for failing, want := range map[time.Duration]time.Duration{
		0:                                codexFailGap,
		codexFailSlowAfter - time.Minute: codexFailGap,
		codexFailSlowAfter:               codexFailSlowGap,
		5 * codexFailSlowAfter:           codexFailSlowGap,
	} {
		if got := codexFailWait(claudeFail{Since: since, Last: since.Add(failing)}); got != want {
			t.Errorf("failing for %v: the next try after %v, want %v", failing, got, want)
		}
	}
	if codexFailGap < 10*time.Minute || codexFailSlowGap < time.Hour {
		t.Errorf("tries every %v, then every %v: each is a start of the login machine", codexFailGap, codexFailSlowGap)
	}
	if got := everyText(codexFailSlowGap); got != "every hour" {
		t.Errorf("everyText: %q", got)
	}
}
