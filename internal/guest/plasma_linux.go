package guest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"
)

// plasmaSystemctl runs systemctl (a seam for tests, which never run it).
var plasmaSystemctl = func(args ...string) (string, error) {
	out, err := exec.Command("systemctl", append([]string{"--no-ask-password"}, args...)...).CombinedOutput()
	return string(out), err
}

// Plasma is vmchamp-plasma ACTION (PlasmaUsage), as the machine user:
// start, stop or status; session is the unit's ExecStart. It writes
// what it says to w; ErrUsage, ErrHelp, and ErrPlasmaStopped from
// status if it does not run.
func Plasma(w io.Writer, args []string) error {
	if len(args) != 1 {
		return ErrUsage
	}
	switch args[0] {
	case "-h", "--help", "help":
		return ErrHelp
	case "session":
		return plasmaSessionExec()
	case "paste":
		return plasmaPaste(plasmaStdin)
	case "start", "stop", "status":
	default:
		return ErrUsage
	}
	u, err := user.Current()
	if err != nil {
		return err
	}
	unit, err := PlasmaUnit(u.Username)
	if err != nil {
		return err
	}
	logPath := filepath.Join(runtimeDir(), PlasmaLogName)
	state := plasmaState(unit)
	running := state["ActiveState"] == "active" || state["ActiveState"] == "activating"
	switch args[0] {
	case "status":
		fmt.Fprintln(w, plasmaStatusText(running, logPath))
		if !running {
			return ErrPlasmaStopped
		}
		return nil
	case "stop":
		if !running {
			fmt.Fprintln(w, "plasma: not running")
			return nil
		}
		if out, err := plasmaSystemctl("stop", unit); err != nil {
			return fmt.Errorf("systemctl stop %s: %v: %s", unit, err, strings.TrimSpace(out))
		}
		fmt.Fprintln(w, "plasma: stopped")
		return nil
	}
	if running && plasmaUp() {
		fmt.Fprintln(w, plasmaStatusText(true, logPath))
		return nil
	}
	if _, err := os.Stat(PlasmaUnitFile); err != nil {
		return errors.New("this machine has no Plasma: on the host, vmchamp features add plasma")
	}
	if cards, _ := filepath.Glob("/dev/dri/card*"); len(cards) == 0 {
		return errors.New("this machine has no GPU screen (no /dev/dri/card*): on the host, turn on the setting gpu")
	}
	if !running {
		if out, err := plasmaSystemctl("start", unit); err != nil {
			return fmt.Errorf("systemctl start %s: %v: %s", unit, err, strings.TrimSpace(out))
		}
	}
	return plasmaWait(w, unit, logPath)
}

// plasmaWait waits until KWin takes connections, the unit ends, or
// plasmaStartWait passes (then it stops the unit).
func plasmaWait(w io.Writer, unit, logPath string) error {
	fail := func(why string) error {
		b, _ := os.ReadFile(logPath)
		return errors.New(plasmaFailText(why, logPath, b, unit))
	}
	deadline := time.Now().Add(plasmaStartWait * time.Second)
	for time.Now().Before(deadline) {
		if plasmaUp() {
			fmt.Fprintln(w, "plasma: started on the GPU screen")
			return nil
		}
		st := plasmaState(unit)
		switch st["ActiveState"] {
		case "failed", "inactive", "deactivating":
			return fail("the unit ended (" + st["Result"] + ")")
		}
		time.Sleep(250 * time.Millisecond)
	}
	_, _ = plasmaSystemctl("stop", unit)
	return fail("KWin was not up after " + strconv.Itoa(plasmaStartWait) + "s, stopped again")
}

// plasmaState is the unit's ActiveState and Result (empty if unknown).
func plasmaState(unit string) map[string]string {
	out, _ := plasmaSystemctl("show", "-p", "ActiveState", "-p", "Result", unit)
	return systemdProps(out)
}

// plasmaUp tells whether KWin's socket takes connections (a socket left
// by a KWin that died does not).
func plasmaUp() bool { return waylandUp(runtimeDir()) }

// waylandUp tells whether a Wayland socket (wayland-N) in dir takes
// connections. KWin takes the first free name, not always wayland-0
// (live test 2026-12-17: wayland-1).
func waylandUp(dir string) bool {
	socks, _ := filepath.Glob(filepath.Join(dir, plasmaWayland+"[0-9]*"))
	for _, s := range socks {
		if strings.HasSuffix(s, ".lock") {
			continue
		}
		if c, err := net.DialTimeout("unix", s, time.Second); err == nil {
			c.Close()
			return true
		}
	}
	return false
}

// runtimeDir is the user's runtime dir (pam_systemd's).
func runtimeDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d
	}
	return "/run/user/" + strconv.Itoa(os.Getuid())
}

// plasmaSessionExec is the unit's ExecStart, as the user in the new
// logind session: Plasma's output into PlasmaLogName in the runtime
// dir (0600, new each start), then exec plasmaSession.
func plasmaSessionExec() error {
	if os.Getenv("INVOCATION_ID") == "" || os.Getenv("XDG_SESSION_ID") == "" {
		return errors.New("session is the unit's: run vmchamp-plasma start")
	}
	d := os.Getenv("XDG_RUNTIME_DIR")
	if d == "" {
		return errors.New("no XDG_RUNTIME_DIR: the unit's PAM session (pam_systemd) is missing")
	}
	f, err := os.OpenFile(filepath.Join(d, PlasmaLogName), os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	for _, fd := range []int{1, 2} {
		if err := syscall.Dup3(int(f.Fd()), fd, 0); err != nil {
			return err
		}
	}
	f.Close()
	for _, e := range plasmaEnv {
		k, v, _ := strings.Cut(e, "=")
		if os.Getenv(k) == "" {
			os.Setenv(k, v)
		}
	}
	argv := plasmaSession
	if _, err := os.Stat(argv[0]); err != nil {
		argv = argv[1:]
	}
	return syscall.Exec(argv[0], argv, os.Environ())
}

// plasmaStdin is what paste reads (a seam for tests).
var plasmaStdin io.Reader = os.Stdin

// plasmaClipboard sets Plasma's clipboard (a seam for tests).
var plasmaClipboard = klipperSet

// plasmaPaste is vmchamp-plasma paste: stdin, valid UTF-8 of at most
// PlasmaPasteMax bytes, into Plasma's clipboard. Through Klipper (the
// clipboard of plasmashell), on the session bus: no wl-copy whose
// process would have to serve the text, nothing to install.
func plasmaPaste(in io.Reader) error {
	b, err := io.ReadAll(io.LimitReader(in, PlasmaPasteMax+1))
	if err != nil {
		return err
	}
	switch {
	case len(b) > PlasmaPasteMax:
		return fmt.Errorf("paste: more than %d bytes", PlasmaPasteMax)
	case !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0:
		return errors.New("paste: only text (UTF-8, no NUL)")
	}
	return plasmaClipboard(string(b))
}

// klipperSet puts text into Klipper's clipboard on the user's session
// bus ($XDG_RUNTIME_DIR/bus, also over ssh without a session's env).
func klipperSet(text string) error {
	conn, err := dbus.Dial("unix:path=" + filepath.Join(runtimeDir(), "bus"))
	if err != nil {
		return fmt.Errorf("paste: the session bus: %w", err)
	}
	defer conn.Close()
	if err := conn.Auth(nil); err != nil {
		return fmt.Errorf("paste: the session bus: %w", err)
	}
	if err := conn.Hello(); err != nil {
		return fmt.Errorf("paste: the session bus: %w", err)
	}
	obj := conn.Object("org.kde.klipper", "/klipper")
	call := obj.Call("org.kde.klipper.klipper.setClipboardContents", 0, text)
	if call.Err != nil {
		return fmt.Errorf("paste: Plasma's clipboard (Klipper; does Plasma run? vmchamp-plasma status): %w", call.Err)
	}
	return nil
}
