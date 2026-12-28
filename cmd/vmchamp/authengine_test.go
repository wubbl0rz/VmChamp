package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// emptyEngine is a Docker without containers on a socket; its host.
func emptyEngine(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "e") // short: a socket's path is limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			fmt.Fprint(w, "[]")
		case strings.HasSuffix(r.URL.Path, "/info"):
			fmt.Fprint(w, `{"ID":"other"}`)
		case strings.HasSuffix(r.URL.Path, "/version"):
			fmt.Fprint(w, `{"Version":"29.0.0","ApiVersion":"1.50"}`)
		default:
			fmt.Fprint(w, "OK")
		}
	})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return "unix://" + sock
}

// loginOn is codexTest with both logins on the host and the login machine
// recorded on the engine host, while this run's engine is another one that
// answers and has no machine (issue 28: OrbStack quit, Docker Desktop
// running). ran are vmchamp's own runs.
func loginOn(t *testing.T, host string) (ran *[]string) {
	t.Helper()
	realRun, realStop, realCodex := claudeLoginRun, claudeLoginStop, codexLoginRunner
	codexPath, _ := codexTest(t)
	claudeLoginRun, claudeLoginStop, codexLoginRunner = realRun, realStop, realCodex
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DOCKER_HOST", emptyEngine(t))
	home := filepath.Dir(filepath.Dir(codexPath))
	fakeLogin(t, filepath.Join(home, ".claude", ".credentials.json"), fakeClaudeToken(1, time.Minute), farEnds())
	fakeCodexLogin(t, codexPath, freshCodex(1), fakeCodexRefresh)
	t.Cleanup(engine.UseEndpoint(engine.Endpoint{Host: os.Getenv("DOCKER_HOST"), Source: "$DOCKER_HOST"}))

	conf, err := project.Login().SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(conf), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, []byte("name = \"vmchamp-auth\"\nbackend = \"container\"\ndistro = \"debian\"\nnetwork = \"filtered\"\nengine = \"docker\"\nengine_host = \""+host+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ran = new([]string)
	oldSelf, oldQuiet := vmchampSelf, vmchampSelfQuiet
	t.Cleanup(func() { vmchampSelf, vmchampSelfQuiet = oldSelf, oldQuiet })
	vmchampSelf = func(_ context.Context, args ...string) error {
		*ran = append(*ran, strings.Join(args, " "))
		return nil
	}
	vmchampSelfQuiet = vmchampSelf
	return ran
}

// The engine of the login machine does not answer, another one does: no
// command calls the machine gone or not made, asks for a new login or
// makes a second login machine; each names the engine.
func TestLoginEngineDown(t *testing.T) {
	host := "unix://" + filepath.Join(t.TempDir(), "off.sock")
	ran := loginOn(t, host)
	claudeFailNote(errors.New("a renewal said the same"), time.Now())
	t.Cleanup(claudeFailClear)
	ctx, p := context.Background(), authProject()
	const what = "the login machine vmchamp-auth is on "
	for name, cmd := range map[string]func() error{
		"claude login":   func() error { return claudeLogin(ctx, io.Discard, p) },
		"claude refresh": func() error { return claudeRefreshCmd(ctx, io.Discard) },
		"claude logout":  func() error { return claudeLogout(ctx, io.Discard, p) },
		"codex login":    func() error { return codexCmd(ctx, io.Discard, p, "login") },
		"codex refresh":  func() error { return codexCmd(ctx, io.Discard, p, "refresh") },
		"codex logout":   func() error { return codexCmd(ctx, io.Discard, p, "logout") },
		"a renewal":      func() error { _, _, err := claudeLoginRun(ctx); return err },
	} {
		if err := cmd(); err == nil || !strings.Contains(plainText(err.Error()), what) || !strings.Contains(err.Error(), "which is not running") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(*ran) != 0 {
		t.Errorf("vmchamp ran %q", *ran)
	}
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
		if i := strings.Index(out, "\nlast events\n"); i >= 0 {
			// What was, not what is: the failure may be named there.
			out = out[:i] + out[i+strings.Index(out[i:], "\nwarning: "):]
		}
		if strings.Contains(out, "not made yet") || strings.Contains(out, "gone") || strings.Contains(out, "said the same") || !strings.Contains(out, " · not running\n") || !strings.Contains(out, "login machine  vmchamp-auth · on ") || strings.Count(out, "warning: "+what) != 1 {
			t.Errorf("%s:\n%s", name, out)
		}
	}
}

// Its engine answers and has no login machine: gone, not "not made yet";
// refresh says how it is made again, not that there is no login.
func TestLoginMachineGone(t *testing.T) {
	loginOn(t, emptyEngine(t))
	ctx, p := context.Background(), authProject()
	var b strings.Builder
	if err := authStatus(ctx, &b, p, time.Now()); err != nil {
		t.Fatal(err)
	}
	out := plainText(b.String())
	for _, want := range []string{"login machine  vmchamp-auth · gone\n", "warning: the login machine vmchamp-auth is gone: the login of claude is not renewed\n  vmchamp auth claude login · makes it again\n", "the login of codex is not renewed\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if err := claudeRefreshCmd(ctx, io.Discard); err != errNoLoginMachine {
		t.Errorf("claude refresh: %v", err)
	}
	if err := codexCmd(ctx, io.Discard, p, "refresh"); err != errNoCodexLoginMachine {
		t.Errorf("codex refresh: %v", err)
	}
}

// The fix of the message is the engine's start command.
func TestLoginEngineError(t *testing.T) {
	e := &loginEngineError{ep: engine.Endpoint{Host: "unix:///run/user/1000/podman/podman.sock", Kind: engine.KindPodman}, err: os.ErrPermission}
	if e.fix() != "" || strings.HasSuffix(e.Error(), ": ") {
		t.Errorf("no permission: %q", e.Error())
	}
	if !strings.Contains(e.Error(), "does not answer (permission denied)") {
		t.Errorf("no permission: %q", e.Error())
	}
	e.err = io.EOF
	if e.fix() == "" || strings.HasPrefix(e.fix(), "start it") {
		t.Errorf("fix %q", e.fix())
	}
}
