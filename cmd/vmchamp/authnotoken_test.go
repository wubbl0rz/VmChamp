package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// claudeHostTree makes every dir vmchamp can write on the host a subdir of
// one tree (runtime dir, notes and data dir, config, cache, the home, the
// temp dir), the login machine's home among them where it really is, below
// the data dir. The machines' own files are not in it: fakeClaudeMachine's
// temp dirs were made before TMPDIR moved. walk fails the test when any
// file in the tree but the login machine's own credentials file holds a
// token, access or refresh.
func claudeHostTree(t *testing.T) (loginPath string, log *authLog, walk func(after string)) {
	t.Helper()
	root := t.TempDir() // first: later temp dirs are its siblings
	host := filepath.Join(root, "host")
	_, log = authTest(t)
	dirs := map[string]string{}
	for _, d := range []string{"run", "data", "config", "cache", "home", "tmp"} {
		dirs[d] = filepath.Join(host, d)
		if err := os.MkdirAll(dirs[d], 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", dirs["home"])
	t.Setenv("XDG_RUNTIME_DIR", dirs["run"])
	t.Setenv("XDG_DATA_HOME", dirs["data"])
	t.Setenv("XDG_CONFIG_HOME", dirs["config"])
	t.Setenv("XDG_CACHE_HOME", dirs["cache"])
	t.Setenv("VMCHAMP_DIR", "")
	// authTest's cleanup puts these back.
	run := filepath.Join(dirs["run"], "vmchamp", "auth")
	authDir = func() (string, error) { return run, os.MkdirAll(run, 0o700) }
	claudeDir = project.AuthDir
	claudeLoginHome = func() (string, error) { return authProject().HomeDir() }
	home, err := claudeLoginHome()
	if err != nil || !strings.HasPrefix(home, dirs["data"]+"/") {
		t.Fatalf("the login machine's home %s is not below the data dir %s: %v", home, dirs["data"], err)
	}
	if notes, err := claudeDir(); err != nil || !strings.HasPrefix(notes, dirs["data"]+"/") {
		t.Fatalf("the notes dir %s is not below the data dir: %v", notes, err)
	}
	updated, _ := claudeUpdatedFile()
	os.MkdirAll(filepath.Dir(updated), 0o700)
	os.WriteFile(updated, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600)
	loginPath = filepath.Join(home, claudeauth.CredFile)
	walk = func(after string) {
		t.Helper()
		n := 0
		err := filepath.WalkDir(host, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			if path == loginPath {
				return nil // Claude Code's own, in the login machine's home
			}
			b, err := os.ReadFile(path)
			if errors.Is(err, fs.ErrNotExist) {
				// A note a bridge was writing: its temp file is renamed
				// over the note, which comes later in the walk ("." first).
				return nil
			}
			if err != nil {
				return err
			}
			n++
			if bytes.Contains(b, []byte("FAKE")) || bytes.Contains(b, []byte("sk-ant")) {
				t.Errorf("after %s: the host file %s holds a token: %.80s", after, path, b)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Fatalf("after %s: no host file looked at", after)
		}
	}
	return loginPath, log, walk
}

// No token ever lands in a file of vmchamp on the host: through a login, a
// start's hand-over, a renewal into several machines, a refresh and a
// logout, every file in every dir vmchamp writes on the host is read, and
// none but the login machine's own credentials file (Claude Code's, in its
// home) holds a token. The machines get it all the same.
func TestClaudeNoTokenOnHost(t *testing.T) {
	loginPath, log, walk := claudeHostTree(t)
	ends := farEnds()
	login := fakeClaudeRun(loginPath)
	// The login machine: what installs or asks Claude Code for its version
	// is not there in a test.
	loginRun := func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
		switch args[0] {
		case "setup", "check":
			return nil
		case "version":
			_, err := io.WriteString(out, "2.1.346\n")
			return err
		}
		return login(ctx, args, in, out)
	}
	lm := loginMachine(t, loginRun)
	oldUp, oldTerm, oldOut, oldM := claudeLoginUp, claudeLoginTerminal, claudeLogoutIn, authMachine
	t.Cleanup(func() { claudeLoginUp, claudeLoginTerminal, claudeLogoutIn, authMachine = oldUp, oldTerm, oldOut, oldM })
	claudeLoginUp = func(ctx context.Context, _ *project.Project) (claudeRun, error) {
		run, _, err := claudeLoginRun(ctx)
		return run, err
	}
	t1, t2 := fakeClaudeToken(1, 2*time.Minute), fakeClaudeToken(2, 8*time.Hour)
	t3, t4 := fakeClaudeToken(3, 8*time.Hour), fakeClaudeToken(4, 9*time.Hour)
	claudeLoginTerminal = func(context.Context, *project.Project) error {
		fakeLogin(t, loginPath, t1, ends) // the browser login
		return nil
	}
	claudeLogoutIn = func(context.Context, *project.Project, *engine.Machine) error { return os.Remove(loginPath) }
	authMachine = func(context.Context, *project.Project) (*engine.Machine, error) {
		return &engine.Machine{State: "stopped"}, nil
	}
	api, apiPath := fakeClaudeMachine(t)
	web, webPath := fakeClaudeMachine(t)
	db, dbPath := fakeClaudeMachine(t)
	fakeClaudeMachines(t, map[string]claudeRun{"api": api, "web": web, "db": db})
	has := func(path string, tok claudeauth.Token) func() bool {
		return func() bool { return machineToken(path).Same(tok) }
	}
	ctx := context.Background()
	var out bytes.Buffer

	// The login, the running machines get the token.
	if err := claudeLogin(ctx, &out, authProject()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{apiPath, webPath, dbPath} {
		if !has(path, t1)() {
			t.Fatalf("after the login a machine has %v", machineToken(path))
		}
	}
	if lm.running.Load() || lm.stops.Load() != 1 {
		t.Errorf("after the login: the login machine runs (%d stops)", lm.stops.Load())
	}
	walk("the login")

	// A renewal by a start (the token is in its last minutes), into the
	// starting machine and the others.
	refreshTo := t2
	countRefresh(t, func() { fakeLogin(t, loginPath, refreshTo, ends) })
	fresh, freshPath := fakeClaudeMachine(t)
	o := &fakeStartOut{}
	claudeStart(ctx, o, fresh, "vmchamp-fresh")
	if !has(freshPath, t2)() || !has(webPath, t2)() || len(o.warns) != 0 {
		t.Fatalf("after a start: %v, web %v, warns %q", machineToken(freshPath), machineToken(webPath), o.warns)
	}
	walk("a start that renewed")

	// A start's hand-over without the login machine.
	uses := lm.calls.Load()
	late, latePath := fakeClaudeMachine(t)
	claudeStart(ctx, o, late, "vmchamp-late")
	if !has(latePath, t2)() || lm.calls.Load() != uses {
		t.Fatalf("a hand-over: %v, the login machine used", machineToken(latePath))
	}
	walk("a start's hand-over")

	// A bridge's renewal, into every running machine.
	refreshTo = t3
	runWatcher(t, func(ctx context.Context) {
		watchClaudeMachine(ctx, api, project.Scratch("api").VM(), always, log.say)
	})
	fakeLogin(t, loginPath, fakeClaudeToken(22, 2*time.Minute), ends)
	for _, path := range []string{apiPath, webPath, dbPath} {
		eventually(t, "the bridge's renewal in every machine", has(path, t3))
	}
	eventually(t, "the login machine stopped", func() bool { return !lm.running.Load() })
	walk("a bridge's renewal")

	// A renewal that fails is noted, without a token.
	claudeFailNote(errors.New("claude doctor in the login machine: exit status 1"), time.Now())
	out.Reset()
	if err := claudeStatus(ctx, &out, authProject(), time.Now()); err != nil {
		t.Fatal(err)
	}
	noTokens(t, "the status", out.String())
	walk("a failure and the status")

	// vmchamp auth claude refresh.
	refreshTo = t4
	if err := claudeRefreshCmd(ctx, &out); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{apiPath, webPath, dbPath} {
		eventually(t, "the refresh in every machine", has(path, t4))
	}
	walk("a refresh")

	// The logout: the host keeps nothing of the login, the bridge takes it
	// out of its machine.
	if err := claudeLogout(ctx, &out, authProject()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "taken out of the bridge's machine", func() bool { _, err := os.Stat(apiPath); return os.IsNotExist(err) })
	if w := claudeLoginWarning(time.Now()); !strings.Contains(w, "no login yet") {
		t.Errorf("after the logout: %q", w)
	}
	walk("the logout")
	noTokens(t, "the commands' output", out.String())
	noTokens(t, "the log", log.String())

	// The notes that are there are the ones meant, each 0600.
	notes, _ := claudeDir()
	for _, name := range []string{"claude-machines/" + project.Scratch("api").VM(), "claude-machines/" + project.Scratch("web").VM(), "claude-version", "claude-updated"} {
		path := filepath.Join(notes, name)
		if name == "claude-machines/"+project.Scratch("api").VM() {
			continue // gone with the login
		}
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("the note %s: %v", name, err)
		}
	}
}
