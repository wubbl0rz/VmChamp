package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// Security (DSK-1): ssh expands ${VAR} and %-tokens in -L's paths with
// the host's values; the machine's socket path must not carry any, nor
// "..", and must end in the desktop's socket name.
func TestMachineSocketNoExpansion(t *testing.T) {
	for _, out := range []string{
		"/${GITHUB_TOKEN}/vmchamp-desktop.sock",
		"/run/${HOME}/vmchamp-desktop.sock",
		"/run/%u/vmchamp-desktop.sock",
		"/run/%d/vmchamp-desktop.sock",
		"/run/%%L/vmchamp-desktop.sock",
		"/run/~/vmchamp-desktop.sock",
		"/run/{a}/vmchamp-desktop.sock",
		"/run/user/../../etc/vmchamp-desktop.sock",
		"/run/user/1000/..",
		"/run/user/1000/vmchamp-desktop.sock/..",
		"/run/user/1000/other.sock",
		"/run/user/1000/vmchamp-desktop.sock\x00",
		"/run/user/1000/vmchämp/vmchamp-desktop.sock",
	} {
		if got, err := machineSocket(out + "\n"); err == nil {
			t.Errorf("machineSocket(%q) = %q, want an error", out, got)
		}
	}
}

// Security (DSK-1): what desktopForwardArgs gives ssh comes back from
// ssh -G unchanged: nothing in an accepted socket path is expanded.
func TestDesktopForwardSSHRoundTrip(t *testing.T) {
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh")
	}
	t.Setenv("SECRETX", "hunter2")
	machineSock, err := machineSocket("/run/user/1000/vmchamp-desktop.sock\n")
	if err != nil {
		t.Fatal(err)
	}
	hostSock := "/run/user/1000/vmchamp/desktop/app-1.sock"
	args := desktopForwardArgs("/dev/null", "app.vmchamp", hostSock, machineSock)
	out, err := exec.Command(ssh, append([]string{"-G"}, args...)...).Output()
	if err != nil {
		t.Fatalf("ssh -G: %v", err)
	}
	want := "localforward " + hostSock + " " + machineSock
	if !slices.Contains(strings.Split(string(out), "\n"), want) {
		t.Errorf("ssh -G has no %q:\n%s", want, out)
	}
	// What the check guards against: ssh does fill in a ${VAR}, which
	// machineSocket refuses.
	bad := "/run/${SECRETX}/vmchamp-desktop.sock"
	if _, err := machineSocket(bad); err == nil {
		t.Errorf("%s taken", bad)
	}
	out, err = exec.Command(ssh, append([]string{"-G"}, desktopForwardArgs("/dev/null", "app.vmchamp", hostSock, bad)...)...).Output()
	if err == nil && !strings.Contains(string(out), "hunter2") {
		t.Logf("this ssh does not expand ${VAR} in -L")
	}
}

// Security (DSK-3, DSK-4): the machine never sets the host's PRIMARY,
// with clipboard=no not its clipboard either, and the viewer takes no
// security type but None (no password dialog the machine could ask for):
// a vncviewer by its options; ours by itself (--vnc), clipboard=no is
// --no-clipboard.
func TestDesktopViewerArgs(t *testing.T) {
	for _, off := range []bool{false, true} {
		args := desktopViewerArgs(false, off, "app", "/run/d.sock")
		if !slices.Contains(args, "-SecurityTypes=None") {
			t.Errorf("clipOff %v: no -SecurityTypes=None in %q", off, args)
		}
		// macOS's vncviewer has no PRIMARY options and ends on them.
		for _, primary := range []string{"-SendPrimary=0", "-SetPrimary=0"} {
			if got, want := slices.Contains(args, primary), runtime.GOOS != "darwin"; got != want {
				t.Errorf("clipOff %v: %s %v, want %v, in %q", off, primary, got, want, args)
			}
		}
		if got := slices.Contains(args, "-AcceptClipboard=0"); got != off {
			t.Errorf("clipOff %v: -AcceptClipboard=0 %v in %q", off, got, args)
		}
		if args[len(args)-1] != "/run/d.sock" {
			t.Errorf("clipOff %v: the socket is not last: %q", off, args)
		}
		own := desktopViewerArgs(true, off, "app", "/run/d.sock")
		if want := []string{"--vnc", "/run/d.sock", "--title", "app"}; !slices.Equal(own[:4], want) {
			t.Errorf("ours, clipOff %v: %q, want %q first", off, own, want)
		}
		if got := slices.Contains(own, "--no-clipboard"); got != off {
			t.Errorf("ours, clipOff %v: --no-clipboard %v in %q", off, got, own)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := &project.Project{Name: "app", Dir: t.TempDir()}
	path, err := p.SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if desktopClipOff(p) {
		t.Error("no settings: clipboard off")
	}
	for clip, off := range map[settings.Clipboard]bool{settings.ClipboardYes: false, settings.ClipboardQuiet: false, settings.ClipboardNo: true} {
		s := settings.Defaults(settings.DetectHost())
		s.Clipboard = clip
		if err := s.Save(path, p.Dir); err != nil {
			t.Fatal(err)
		}
		if got := desktopClipOff(p); got != off {
			t.Errorf("clipboard=%s: off %v", clip, got)
		}
	}
	os.WriteFile(path, []byte("{{{ broken"), 0o600)
	if !desktopClipOff(p) {
		t.Error("unreadable settings: clipboard not off")
	}
}

// Without XDG_RUNTIME_DIR the socket dir is in engine's runtime dir of
// the user (on macOS not the long temp dir, too long for sockets).
func TestDesktopSocketDirEngineRun(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	run := t.TempDir()
	t.Setenv(engine.TestUserRunEnv, run)
	if dir, err := desktopSocketDir(); err != nil || dir != filepath.Join(run, "vmchamp", "desktop") {
		t.Errorf("got %q %v, want it in %s", dir, err, run)
	}
}

// Security (DSK-2): without XDG_RUNTIME_DIR the host's socket dir falls
// back to logind's dir, then to the temp dir; there every part is
// checked: no link followed, no part left open to others.
func TestDesktopSocketDirFallback(t *testing.T) {
	defer func(f func() string) { desktopUserRunDir = f }(desktopUserRunDir)
	t.Setenv("XDG_RUNTIME_DIR", "")
	run := t.TempDir()
	desktopUserRunDir = func() string { return run }
	if dir, err := desktopSocketDir(); err != nil || dir != filepath.Join(run, "vmchamp", "desktop") {
		t.Errorf("logind's dir: %q %v", dir, err)
	}

	desktopUserRunDir = func() string { return filepath.Join(run, "missing") }
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	top := filepath.Join(tmp, "vmchamp-"+strconv.Itoa(os.Getuid()))
	// A part open to others is made 0700.
	os.Mkdir(top, 0o777)
	os.Chmod(top, 0o777)
	if dir, err := desktopSocketDir(); err != nil || dir != filepath.Join(top, "vmchamp", "desktop") {
		t.Fatalf("temp dir: %q %v", dir, err)
	}
	for _, d := range []string{top, filepath.Join(top, "vmchamp")} {
		if fi, err := os.Lstat(d); err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v", d, fi.Mode(), err)
		}
	}
	// A link for a part is refused, not followed.
	os.RemoveAll(top)
	elsewhere := t.TempDir()
	os.Symlink(elsewhere, top)
	if dir, err := desktopSocketDir(); err == nil {
		t.Errorf("a link for %s taken: %s", top, dir)
	}
	if _, err := os.Lstat(filepath.Join(elsewhere, "vmchamp")); err == nil {
		t.Error("made a dir through the link")
	}
}

// Security (DSK-2): the helper's log is made anew, never written through
// a link put in its place.
func TestOpenDesktopLogNoFollow(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	os.WriteFile(target, []byte("keep"), 0o600)
	log := filepath.Join(dir, "app-1.log")
	os.Symlink(target, log)
	f, err := openDesktopLog(log)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("log")
	f.Close()
	if b, _ := os.ReadFile(target); string(b) != "keep" {
		t.Errorf("target now %q", b)
	}
	if fi, err := os.Lstat(log); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Errorf("log: %v %v", fi.Mode(), err)
	}
}
