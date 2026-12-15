package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// takenAuth is codexTest on the fake backends with a running project
// machine that has the name of the login machine (a project in a directory
// named auth, made before the first login), and a login of both tools in
// the home the host reads. ran are vmchamp's own runs (a start, a stop).
func takenAuth(t *testing.T) (vm *cmdBackend, dir string, ran *[]string) {
	t.Helper()
	realRun, realStop, realCodex := claudeLoginRun, claudeLoginStop, codexLoginRunner
	codexPath, _ := codexTest(t)
	claudeLoginRun, claudeLoginStop, codexLoginRunner = realRun, realStop, realCodex
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "none.sock"))
	home := filepath.Dir(filepath.Dir(codexPath))
	fakeLogin(t, filepath.Join(home, ".claude", ".credentials.json"), fakeClaudeToken(1, time.Minute), farEnds())
	fakeCodexLogin(t, codexPath, freshCodex(1), fakeCodexRefresh)

	vm, _ = fakeBackends(t, 0)
	dir = filepath.Join(t.TempDir(), authName)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{engine.ProjectLabel: dir}
	engine.MarkSetup(labels)
	name := authProject().VM()
	vm.ms[name] = &engine.Machine{Name: name, State: "running", Backend: engine.BackendVM, Labels: labels}

	ran = new([]string)
	oldSelf, oldQuiet := vmchampSelf, vmchampSelfQuiet
	t.Cleanup(func() { vmchampSelf, vmchampSelfQuiet = oldSelf, oldQuiet })
	vmchampSelf = func(_ context.Context, args ...string) error {
		*ran = append(*ran, strings.Join(args, " "))
		return nil
	}
	vmchampSelfQuiet = vmchampSelf
	return vm, dir, ran
}

// A project machine named auth is not the login machine: login, refresh
// and logout of both tools refuse and say who has the name and how to free
// it; a start does not renew in it; the status prints with the reason.
// Nothing is started, stopped or run in that machine.
func TestAuthNameTaken(t *testing.T) {
	vm, dir, ran := takenAuth(t)
	ctx := context.Background()
	p := authProject()
	const what = "the login machine needs the name vmchamp-auth, taken by "
	fix := "vmchamp rm -m " + dir

	m, err := authMachine(ctx, p)
	if _, ok := err.(*loginTakenError); m != nil || !ok {
		t.Fatalf("authMachine: %+v, %v", m, err)
	}
	if got, want := plainText(err.Error()), what+dir+": "+fix+" · removes that machine, then run this again"; got != want {
		t.Errorf("the error:\n got %q\nwant %q", got, want)
	}
	cmds := map[string]func() error{
		"claude login":   func() error { return claudeLogin(ctx, io.Discard, p) },
		"claude refresh": func() error { return claudeRefreshCmd(ctx, io.Discard) },
		"claude logout":  func() error { return claudeLogout(ctx, io.Discard, p) },
		"codex login":    func() error { return codexCmd(ctx, io.Discard, p, "login") },
		"codex refresh":  func() error { return codexCmd(ctx, io.Discard, p, "refresh") },
		"codex logout":   func() error { return codexCmd(ctx, io.Discard, p, "logout") },
		"login-start":    func() error { return loginStart(ctx, nil) },
		"the stop":       func() error { return claudeLoginStop(ctx) },
	}
	for name, cmd := range cmds {
		if err := cmd(); err == nil || !strings.Contains(plainText(err.Error()), what+dir+": "+fix) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if run, _, err := codexLoginRunner(ctx); run != nil || err == nil {
		t.Errorf("codexLoginRunner: %v", err)
	}
	// A start of a machine with auth = claude whose token is near its end.
	o := &fakeStartOut{}
	fresh, _ := fakeClaudeMachine(t)
	claudeStart(ctx, o, fresh, "vmchamp-fresh")
	if len(o.warns) == 0 || !strings.Contains(plainText(o.warns[0]), what+dir) {
		t.Errorf("a start: warns %q", o.warns)
	}

	// The status: every part prints, the reason once, last.
	for name, status := range map[string]func(io.Writer) error{
		"auth":               func(w io.Writer) error { return authStatus(ctx, w, p, time.Now()) },
		"auth claude status": func(w io.Writer) error { return claudeStatus(ctx, w, p, time.Now()) },
		"auth codex status":  func(w io.Writer) error { return codexStatus(ctx, w, p, time.Now()) },
	} {
		var b strings.Builder
		if err := status(&b); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		out := plainText(b.String())
		if n := strings.Count(out, "error: "+what+dir+"\n  "+fix+"\n"); n != 1 {
			t.Errorf("%s: the reason %d times in:\n%s", name, n, out)
		}
		if name == "auth" && (!strings.Contains(out, "claude  ") || !strings.Contains(out, "codex  ") || !strings.Contains(out, "login machine  vmchamp-auth · not made yet")) {
			t.Errorf("%s: parts missing in:\n%s", name, out)
		}
	}

	if got, _ := vm.VM(ctx, io.Discard, p.VM()); got == nil || !got.Running() || vm.execs != 0 || len(*ran) != 0 {
		t.Errorf("the project machine: %+v, %d execs in it, vmchamp ran %q", got, vm.execs, *ran)
	}
}

// plainText is s without escape sequences, its lines kept.
func plainText(s string) string {
	ls := strings.Split(s, "\n")
	for i, l := range ls {
		ls[i] = ui.Plain(l)
	}
	return strings.Join(ls, "\n")
}

// vmchamp internal login-start starts the scratch machine auth, also from
// a directory that has a subdirectory auth (start -m auth takes that).
func TestLoginStartNotADir(t *testing.T) {
	e := fakeProject(t)
	oldLogin, oldDetach, oldPairs := startLogin, detach, startPairs
	t.Cleanup(func() { startLogin, detach, startPairs = oldLogin, oldDetach, oldPairs })
	p := authProject()
	conf, err := p.SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(conf), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, []byte("backend = \"vm\"\ndistro = \"debian\"\ncpus = 1\nmemory = 1024\nnetwork = \"all\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := settings.Load(conf)
	if err != nil || s == nil {
		t.Fatalf("settings: %v", err)
	}
	s.TakeHost(settings.DetectHost())
	b := engine.Base{ID: "sha256:" + strings.Repeat("ab", 32), Built: time.Now().UTC().Format(time.RFC3339), Disk: "d0"}
	if err := engine.SetBase("docker:fake", baseRef(p, s), b, false); err != nil {
		t.Fatal(err)
	}
	here := t.TempDir()
	if err := os.Mkdir(filepath.Join(here, authName), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(here)
	out, err := plainOut(t, func() error { return loginStart(e.ctx, nil) })
	if err != nil {
		t.Fatalf("login-start: %v\n%s", err, out)
	}
	m, _ := e.vm.VM(e.ctx, io.Discard, p.VM())
	if m == nil || !m.Running() || m.Labels[engine.ScratchLabel] != "true" || m.Labels[engine.ProjectLabel] != "" {
		t.Errorf("the machine made: %+v\n%s", m, out)
	}
}
