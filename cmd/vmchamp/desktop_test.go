package main

import (
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// Security: the host's end of the forward is a Unix socket, 0600 by
// ssh's bind mask, never a TCP port (host:port, port:host:port). Fails
// if a TCP listener comes back.
func TestDesktopForwardSocketsOnly(t *testing.T) {
	args := desktopForwardArgs("/c.conf", "app.vmchamp", "/run/user/1000/vmchamp/desktop/app-1.sock", "/run/user/1000/vmchamp-desktop.sock")
	i := slices.Index(args, "-L")
	if i < 0 || i+1 >= len(args) {
		t.Fatalf("no -L in %q", args)
	}
	if got := args[i+1]; got != "/run/user/1000/vmchamp/desktop/app-1.sock:/run/user/1000/vmchamp-desktop.sock" {
		t.Errorf("-L %q", got)
	}
	joined := strings.Join(args, " ")
	if regexp.MustCompile(`(^|[ :])[0-9]+:`).MatchString(joined) || strings.Contains(joined, "127.0.0.1") || strings.Contains(joined, "localhost") {
		t.Errorf("a TCP forward: %q", args)
	}
	for _, want := range []string{"StreamLocalBindMask=0177", "ExitOnForwardFailure=yes", "BatchMode=yes", "-N"} {
		if !slices.Contains(args, want) {
			t.Errorf("no %s in %q", want, args)
		}
	}
	// Unix sockets only: no TCP anywhere.
	src, err := os.ReadFile("desktop.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`net.Listen("tcp"`, `net.Dial("tcp"`, "freePort", "127.0.0.1::"} {
		if strings.Contains(string(src), bad) {
			t.Errorf("desktop.go has %q", bad)
		}
	}
}

// The machine's socket path must be one absolute path: nothing that
// could make ssh's -L listen on TCP or read as an option.
func TestMachineSocket(t *testing.T) {
	for out, ok := range map[string]bool{
		"/run/user/1000/vmchamp-desktop.sock\n":          true,
		"/tmp/vmchamp-desktop-1000/vmchamp-desktop.sock": true,
		"/tmp/vmchamp-desktop-1000/x.sock":               false,
		"":                                               false,
		"x.sock\n":                                       false,
		"5920\n":                                         false,
		"localhost:5920\n":                               false,
		"/a b.sock\n":                                    false,
		"/a.sock\n/b.sock\n":                             false,
		"/" + strings.Repeat("a", 120) + ".sock":         false,
	} {
		got, err := machineSocket(out)
		if (err == nil) != ok {
			t.Errorf("machineSocket(%q) = %q, %v", out, got, err)
		}
	}
}

// The host's sockets are in a 0700 dir of the user's, one per forward.
func TestHostDesktopSocket(t *testing.T) {
	// Not t.TempDir: too long for a socket on macOS.
	rt, err := os.MkdirTemp("/tmp", "vmc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(rt)
	t.Setenv("XDG_RUNTIME_DIR", rt)
	s, err := hostDesktopSocket("app")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(s) != filepath.Join(rt, "vmchamp", "desktop") || !strings.HasPrefix(filepath.Base(s), "app-") || !strings.HasSuffix(s, ".sock") {
		t.Errorf("socket %s", s)
	}
	fi, err := os.Stat(filepath.Dir(s))
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("dir: %v %v", fi.Mode(), err)
	}
	// Too open: made 0700.
	os.Chmod(filepath.Dir(s), 0o755)
	if _, err := hostDesktopSocket("app"); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Dir(s)); fi.Mode().Perm() != 0o700 {
		t.Errorf("not made 0700: %v", fi.Mode())
	}
	// A link in its place is refused.
	rt2 := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", rt2)
	os.MkdirAll(filepath.Join(rt2, "vmchamp"), 0o700)
	os.Symlink(t.TempDir(), filepath.Join(rt2, "vmchamp", "desktop"))
	if _, err := hostDesktopSocket("app"); err == nil {
		t.Error("a link taken")
	}
}

// The socket's path always fits a Unix socket: a long name is cut, the pid
// stays; a dir with no room is an error, not a forward that fails.
func TestDesktopSocketIn(t *testing.T) {
	// As macOS's: the user's temp dir, vmchamp-UID and ours.
	dir := "/var/folders/nk/n9yjwmy52mlg8ngqfp_d2vjc0000gn/T/vmchamp-501/vmchamp/desktop"
	for _, name := range []string{"app", strings.Repeat("n", 32)} {
		for _, pid := range []int{7, 4194304} {
			s, err := desktopSocketIn(dir, name, pid)
			if err != nil {
				t.Fatal(err)
			}
			if len(s) > maxSocketPath || filepath.Dir(s) != dir || !strings.HasSuffix(s, "-"+strconv.Itoa(pid)+".sock") {
				t.Errorf("%s, %d: %s (%d bytes, at most %d)", name, pid, s, len(s), maxSocketPath)
			}
		}
	}
	if s, _ := desktopSocketIn(dir, "app", 7); filepath.Base(s) != "app-7.sock" {
		t.Errorf("a short name is cut: %s", s)
	}
	if s, err := desktopSocketIn("/"+strings.Repeat("d", maxSocketPath), "app", 7); err == nil {
		t.Errorf("a dir too long taken: %s", s)
	} else if strings.Contains(err.Error(), "'s ") {
		t.Errorf("a possessive (output style 16, review R6): %v", err)
	}
	// The longest one is one the system takes.
	tmp, err := os.MkdirTemp("/tmp", "vmc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	s, err := desktopSocketIn(tmp, strings.Repeat("n", 200), 7)
	if err != nil || len(s) != maxSocketPath {
		t.Fatalf("%s (%d bytes, want %d): %v", s, len(s), maxSocketPath, err)
	}
	l, err := net.Listen("unix", s)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}

// A viewer that fails at once is an error with what it said; one that runs,
// or whose window is closed at once, is not.
func TestStartViewer(t *testing.T) {
	run := func(script string, grace time.Duration) (chan error, error) {
		logPath := filepath.Join(t.TempDir(), "app-1.log")
		log, err := openDesktopLog(logPath)
		if err != nil {
			t.Fatal(err)
		}
		defer log.Close()
		v := exec.Command("/bin/sh", "-c", script)
		v.Stdout, v.Stderr = log, log
		return startViewer(v, logPath, grace)
	}
	_, err := run(`printf 'TigerVNC\n\nvncviewer: Unrecognized \033[31moption\n' >&2; exit 1`, time.Minute)
	if err == nil || !strings.Contains(err.Error(), "exit status 1\n  TigerVNC\n  vncviewer: Unrecognized [31moption") {
		t.Errorf("failed at once: %q", err)
	}
	if done, err := run("exit 0", time.Minute); err != nil || <-done != nil {
		t.Errorf("closed at once: %v", err)
	}
	done, err := run("sleep 0.5; exit 3", 10*time.Millisecond)
	if err != nil {
		t.Fatalf("runs: %v", err)
	}
	if err := <-done; err == nil {
		t.Error("its later end is lost")
	}
	if _, err := startViewer(exec.Command("/nonexistent/vncviewer"), "", time.Minute); err == nil {
		t.Error("no such viewer: no error")
	}
	// No grace: ready at once, the end comes on done (review R4: Linux
	// does not wait a second for its viewer).
	start := time.Now()
	done, err = run("sleep 0.3; exit 4", viewerGrace("linux"))
	if err != nil || time.Since(start) > 200*time.Millisecond {
		t.Errorf("linux: waited %v, %v", time.Since(start), err)
	}
	if err := <-done; err == nil {
		t.Error("linux: its end is lost")
	}
	if viewerGrace("darwin") != time.Second {
		t.Errorf("darwin grace %v", viewerGrace("darwin"))
	}
}

// --desktop is checked before anything starts: the feature, then (not
// with --no-viewer) a display and a viewer.
func TestCheckDesktop(t *testing.T) {
	defer func(d, n bool, v func() (string, bool, error)) { startDesktop, startNoViewer, desktopViewer = d, n, v }(startDesktop, startNoViewer, desktopViewer)
	p := &project.Project{Name: "app", Dir: "/src/app"}
	with := &settings.Settings{Features: "desktop,mise"}
	without := &settings.Settings{Features: "mise"}
	viewerErr := errors.New("no VNC viewer")
	desktopViewer = func() (string, bool, error) { return "/usr/bin/vncviewer", false, nil }
	t.Setenv("DISPLAY", ":0")
	t.Setenv("WAYLAND_DISPLAY", "")

	startDesktop = false
	if err := checkDesktop(p, without, ""); err != nil {
		t.Errorf("without --desktop: %v", err)
	}
	startDesktop = true
	if err := checkDesktop(p, without, " -m app"); err == nil || !strings.Contains(err.Error(), "vmchamp features add -m app desktop") {
		t.Errorf("no feature: %v", err)
	}
	if err := checkDesktop(p, with, ""); err != nil {
		t.Errorf("all there: %v", err)
	}
	desktopViewer = func() (string, bool, error) { return "", false, viewerErr }
	if err := checkDesktop(p, with, ""); !errors.Is(err, viewerErr) {
		t.Errorf("no viewer: %v", err)
	}
	t.Setenv("DISPLAY", "")
	// A macOS viewer needs no DISPLAY (hostHasDisplay).
	if err := checkDesktop(p, with, ""); runtime.GOOS == "linux" && (err == nil || !strings.Contains(err.Error(), "--no-viewer")) {
		t.Errorf("no display: %v", err)
	}
	startNoViewer = true
	if err := checkDesktop(p, with, ""); err != nil {
		t.Errorf("--no-viewer needs no display or viewer: %v", err)
	}
}

// unattended desktop needs the feature desktop; the GPU desktop
// (desktop-gpu) is refused with the command that shows it.
func TestUnattendedDesktopFeature(t *testing.T) {
	if err := unattendedDesktopFeature("app", "", []string{"mise", "desktop"}); err != nil {
		t.Errorf("desktop: %v", err)
	}
	err := unattendedDesktopFeature("app", " -m app", []string{"mise"})
	if err == nil || err.Error() != "app has no desktop: vmchamp features add -m app desktop, then vmchamp start -m app -d" {
		t.Errorf("none: %v", err)
	}
	err = unattendedDesktopFeature("app", " -m app", []string{"desktop-gpu"})
	if err == nil || err.Error() != "app has the GPU desktop (feature desktop-gpu), which shows only in the viewer of vmchamp: vmchamp start -m app -d --desktop" {
		t.Errorf("desktop-gpu: %v", err)
	}
	if err := unattendedDesktopFeature("app", "", []string{"desktop-gpu", "desktop"}); err != nil {
		t.Errorf("both: %v", err)
	}
}

// start --desktop without the feature fails before anything starts,
// naming features add; -d --desktop needs no terminal for that check.
func TestStartDesktopNoFeature(t *testing.T) {
	e := fakeProject(t)
	sessions := fakeSession(t)
	dir := e.p.Dir
	e.vm.set(e.p.VM(), func(m *engine.Machine) { m.State = "exited" })
	for _, args := range [][]string{{"-d", "--desktop", "-m", dir}, {"--desktop", "--no-viewer", "-m", dir}} {
		out, err := plainOut(t, func() error { return start(e.ctx, args) })
		if err == nil || !strings.Contains(err.Error(), "has no desktop: vmchamp features add") {
			t.Errorf("start %q: %v\n%s", args, err, out)
		}
		if m, _ := e.vm.VM(e.ctx, io.Discard, e.p.VM()); m == nil || m.Running() {
			t.Errorf("start %q: the machine started: %+v", args, m)
		}
	}
	if len(*sessions) > 0 {
		t.Errorf("sessions %q", *sessions)
	}
}
