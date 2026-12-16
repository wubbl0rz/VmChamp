package engine

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// machOViewer writes a vncviewer to dir that is a program: a thin copy of
// this test's own binary, with extra at its end.
func machOViewer(t *testing.T, dir, extra string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "vncviewer")
	if err := os.WriteFile(p, append(b, extra...), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// A bare viewer runs from a signed app that turns Retina off, made once.
func TestViewerApp(t *testing.T) {
	base := filepath.Join(t.TempDir(), "viewer")
	bare := machOViewer(t, t.TempDir(), "")
	// As Homebrew's: a link in bin.
	link := filepath.Join(t.TempDir(), "vncviewer")
	if err := os.Symlink(bare, link); err != nil {
		t.Fatal(err)
	}
	got, err := viewerApp(base, link)
	if err != nil {
		t.Fatal(err)
	}
	app, ok := strings.CutSuffix(got, "/Contents/MacOS/vncviewer")
	if !ok || filepath.Base(app) != viewerAppName || !strings.HasPrefix(app, base+"/") {
		t.Fatalf("viewer %s, want one in an app in %s", got, base)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--strict", app).CombinedOutput(); err != nil {
		t.Errorf("codesign --verify: %v: %s", err, out)
	}
	out, err := exec.Command("/usr/bin/plutil", "-extract", "NSHighResolutionCapable", "raw", filepath.Join(app, "Contents", "Info.plist")).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "false" {
		t.Errorf("NSHighResolutionCapable: %s (%v), want false", out, err)
	}
	if out, err := exec.Command(got, "-test.list", "^TestViewerApp$").CombinedOutput(); err != nil || !strings.Contains(string(out), "TestViewerApp") {
		t.Errorf("the copy does not run: %v: %s", err, out)
	}

	defer func(f func(string) error) { signApp = f }(signApp)
	signApp = func(string) error { t.Error("made again"); return nil }
	if again, err := viewerApp(base, link); err != nil || again != got {
		t.Errorf("again: %s (%v), want %s", again, err, got)
	}
}

// An updated viewer gets an app of its own; one that cannot be signed
// leaves nothing behind.
func TestViewerAppUpdate(t *testing.T) {
	defer func(f func(string) error) { signApp = f }(signApp)
	base := filepath.Join(t.TempDir(), "viewer")
	dir := t.TempDir()
	signApp = func(string) error { return errors.New("no codesign") }
	if _, err := viewerApp(base, machOViewer(t, dir, "")); err == nil || !strings.Contains(err.Error(), "no codesign") {
		t.Fatalf("err %v, want signApp's", err)
	}
	if apps, _ := filepath.Glob(filepath.Join(base, "*", viewerAppName)); len(apps) != 0 {
		t.Errorf("left: %q", apps)
	}
	signApp = func(string) error { return nil }
	a, err := viewerApp(base, machOViewer(t, dir, ""))
	if err != nil {
		t.Fatal(err)
	}
	b, err := viewerApp(base, machOViewer(t, dir, "new"))
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Errorf("the updated viewer runs from the old app %s", a)
	}
}

// A viewer in an app, and one a copy of which may not run, stay.
func TestViewerAppAsIs(t *testing.T) {
	defer func(f func(string) error) { signApp = f }(signApp)
	signApp = func(string) error { t.Error("an app was made"); return nil }
	base := filepath.Join(t.TempDir(), "viewer")

	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	macos := filepath.Join(tmp, "TigerVNC Viewer.app", "Contents", "MacOS")
	if err := os.MkdirAll(macos, 0o755); err != nil {
		t.Fatal(err)
	}
	inApp := machOViewer(t, macos, "")
	link := filepath.Join(t.TempDir(), "vncviewer")
	if err := os.Symlink(inApp, link); err != nil {
		t.Fatal(err)
	}
	// Not the link: macOS finds the app by the program's path.
	if got, err := viewerApp(base, link); err != nil || got != inApp {
		t.Errorf("in an app: %s (%v), want %s", got, err, inApp)
	}

	script := filepath.Join(t.TempDir(), "vncviewer")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := viewerApp(base, script); err != nil || got != script {
		t.Errorf("a script: %s (%v), want %s", got, err, script)
	}
}
