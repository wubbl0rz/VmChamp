package main

// Security tests for the bridge's host side: clipboard and log escapes.

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// stdoutOf runs f with os.Stdout a pipe (not a terminal) and returns its output.
func stdoutOf(t *testing.T, f func() error) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	got := make(chan string)
	go func() { b, _ := io.ReadAll(r); got <- string(b) }()
	ferr := f()
	os.Stdout = old
	w.Close()
	out := <-got
	if ferr != nil {
		t.Fatal(ferr)
	}
	return out
}

// logs --console (and --bridge) strip the machine's escape sequences also
// into a pipe (logs --console | less -R); --raw keeps the bytes.
func TestPageLogsFiltered(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	p := project.Scratch("toy")
	console := sourcesOf(engine.BackendVM, logSources)[3]
	path, _ := consoleFile(engine.BackendVM)(p)
	text := "boot \x1b]52;c;ZXZpbA==\x07ok\n\x1b]0;title\x07\x1b[2Jfaked line\n\x9b31mC1\n"
	writeLog(t, path, text)
	out := stdoutOf(t, func() error { return pageLogs(context.Background(), p, []logSource{console}, false) })
	if strings.ContainsAny(out, "\x1b\x07\u009b") || strings.IndexByte(out, 0x9b) >= 0 {
		t.Errorf("escape sequences in the output: %q", out)
	}
	if !strings.Contains(out, "boot ok\n") || !strings.Contains(out, "faked line\n") {
		t.Errorf("output: %q", out)
	}
	if raw := stdoutOf(t, func() error { return pageLogs(context.Background(), p, []logSource{console}, true) }); raw != text {
		t.Errorf("--raw: %q, want %q", raw, text)
	}
}

func TestLogsRawCommandLine(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"logs", "--raw"}, "--raw needs one log (--build, "},
		{[]string{"logs", "--raw", "--console", "-f"}, "--raw and --follow do not go together"},
		{[]string{"logs", "--raw", "--bridge", "--path"}, "--raw and --path do not go together"},
	} {
		_, stderr, code := runMain(t, c.args...)
		if code != 2 || !strings.Contains(stderr, c.want) {
			t.Errorf("%q: exit %d, %q", c.args, code, stderr)
		}
	}

	stdout, _, code := runMain(t, "logs", "--help")
	if code != 0 || !strings.Contains(stdout, "--raw") {
		t.Errorf("logs --help: exit %d, %q", code, stdout)
	}
}

// clipboard=no refuses copies, read at each copy; yes (the default, also
// without settings) uses the host's clipboard command quietly.
func TestProjectClipboard(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := project.Scratch("toy")
	path, err := p.SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	clip := func() ([]string, error) { return []string{"wl-copy"}, nil }
	if argv, quiet, err := projectClipboard(p, clip); err != nil || argv[0] != "wl-copy" || quiet {
		t.Errorf("no settings: %q %v %v", argv, quiet, err)
	}
	writeLog(t, path, "backend = \"container\"\nclipboard = \"no\"\n")
	if _, _, err := projectClipboard(p, clip); !errors.Is(err, errCopyOff) ||
		!strings.Contains(err.Error(), "copying into the host's clipboard is off for this project (setting clipboard, vmchamp setup on the host)") {
		t.Errorf("clipboard=no: %v", err)
	}
	writeLog(t, path, "backend = \"container\"\nclipboard = \"quiet\"\n")
	if argv, quiet, err := projectClipboard(p, clip); err != nil || argv[0] != "wl-copy" || !quiet {
		t.Errorf("clipboard=quiet: %q %v %v", argv, quiet, err)
	}
	writeLog(t, path, "backend = \"container\"\nclipboard = \"yes\"\n")
	if argv, quiet, err := projectClipboard(p, clip); err != nil || argv[0] != "wl-copy" || quiet {
		t.Errorf("clipboard=yes: %q %v %v", argv, quiet, err)
	}
	writeLog(t, path, "backend = \"container\"\nclipboard = \"maybe\"\n")
	if _, _, err := projectClipboard(p, clip); err == nil {
		t.Error("unreadable settings: no error")
	}
}

// notify=no turns the machine's notices off, read at each; on by
// default, also without settings; unreadable settings are an error
// (the bridge takes it as off).
func TestProjectNotify(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := project.Scratch("toy")
	path, err := p.SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if on, err := projectNotify(p); !on || err != nil {
		t.Errorf("no settings: %v %v", on, err)
	}
	for text, want := range map[string]bool{"": true, "notify = \"yes\"\n": true, "notify = \"no\"\n": false} {
		writeLog(t, path, "backend = \"container\"\n"+text)
		if on, err := projectNotify(p); on != want || err != nil {
			t.Errorf("%q: %v %v, want %v", text, on, err, want)
		}
	}
	writeLog(t, path, "backend = \"container\"\nnotify = \"maybe\"\n")
	if on, err := projectNotify(p); on || err == nil {
		t.Errorf("unreadable settings: %v %v", on, err)
	}
}

// status lists the bridge's forwards at their URLs.
func TestForwardsText(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	p := project.Scratch("my_toy")
	lockPath, err := p.BridgeLockFile()
	if err != nil {
		t.Fatal(err)
	}
	if got := forwardsText(p); got != "" {
		t.Errorf("no bridge: %q", got)
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		t.Fatal(err)
	}
	release, ok, err := bridge.Lock(lockPath)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer release()
	if err := bridge.SetForwards(lockPath, []bridge.Fwd{{Port: 8080, HostPort: 5000}, {Port: 3000, HostPort: 13000}}); err != nil {
		t.Fatal(err)
	}
	if got, want := forwardsText(p), "http://my-toy.localhost:5000 → 8080, http://my-toy.localhost:13000 → 3000"; got != want {
		t.Errorf("forwardsText %q, want %q", got, want)
	}
}
