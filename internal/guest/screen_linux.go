package guest

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// screenSystemctl runs systemctl (a seam for tests, which never run it).
var screenSystemctl = func(args ...string) (string, error) {
	out, err := exec.Command("systemctl", append([]string{"--no-ask-password"}, args...)...).CombinedOutput()
	return string(out), err
}

// screenUnitFile is ScreenUnitFile; tests change it.
var screenUnitFile = ScreenUnitFile

// screenCards are the machine's KMS devices; tests change it.
var screenCards = func() []string {
	c, _ := filepath.Glob("/dev/dri/card*")
	return c
}

// onScreen says whether the desktop goes on the machine's own screen: the
// unit is installed (a vm) and the machine has a screen (a vm of vmchamp on
// macOS). Else it is Xvnc.
func onScreen() bool {
	if _, err := os.Stat(screenUnitFile); err != nil {
		return false
	}
	return len(screenCards()) > 0
}

// screenDesktop is Desktop's action on the machine's screen.
func screenDesktop(w io.Writer, action string) error {
	u, err := user.Current()
	if err != nil {
		return err
	}
	unit := ScreenUnit(u.Username)
	running := screenActive(unit)
	switch action {
	case "socket":
		return errors.New("the desktop is on the machine's screen: it has no VNC socket")
	case "status":
		fmt.Fprintln(w, screenStatusText(running))
		if !running {
			return ErrDesktopStopped
		}
		return nil
	case "stop":
		if !running {
			fmt.Fprintln(w, "desktop: not running")
			return nil
		}
		if out, err := screenSystemctl("stop", unit); err != nil {
			return fmt.Errorf("systemctl stop %s: %v: %s", unit, err, strings.TrimSpace(out))
		}
		fmt.Fprintln(w, "desktop: stopped")
		return nil
	}
	if running && screenUp() {
		fmt.Fprintln(w, screenStatusText(true))
		return nil
	}
	if _, err := exec.LookPath("Xorg"); err != nil {
		return errors.New("this machine has no Xorg for its screen: on the host, vmchamp features add desktop again (vmchamp features update)")
	}
	if !running {
		if out, err := screenSystemctl("start", unit); err != nil {
			return fmt.Errorf("systemctl start %s: %v: %s", unit, err, strings.TrimSpace(out))
		}
	}
	deadline := time.Now().Add(screenStartWait * time.Second)
	for time.Now().Before(deadline) {
		if screenUp() {
			fmt.Fprintln(w, "desktop: started on the machine's screen, display :"+strconv.Itoa(DesktopDisplay))
			return nil
		}
		if !screenActive(unit) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("the desktop did not start on the machine's screen: journalctl -u %s, and the X log in the user's runtime dir", unit)
}

// screenActive says whether unit runs.
func screenActive(unit string) bool {
	out, _ := screenSystemctl("is-active", unit)
	s := strings.TrimSpace(out)
	return s == "active" || s == "activating"
}

// screenXSocket is the X server's socket; tests change it.
var screenXSocket = "/tmp/.X11-unix/X" + strconv.Itoa(DesktopDisplay)

// screenReady is the session's ready file (screenReadyName) in the user's
// runtime dir; tests change it.
var screenReady = func() string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = "/run/user/" + strconv.Itoa(os.Getuid())
	}
	return filepath.Join(dir, screenReadyName)
}

// screenUp says whether the X server takes the user's programs.
func screenUp() bool {
	fi, err := os.Stat(screenXSocket)
	if err != nil || fi.Mode().Type() != os.ModeSocket {
		return false
	}
	_, err = os.Stat(screenReady())
	return err == nil
}

func screenStatusText(running bool) string {
	if running {
		return "desktop: running on the machine's screen, display :" + strconv.Itoa(DesktopDisplay)
	}
	return "desktop: not running"
}

// screenSessionExec is the unit's ExecStart: the session, in place of
// this process.
func screenSessionExec() error {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" || ownDir(dir, os.Getuid()) != nil {
		return errors.New("the desktop session needs the user's runtime dir (a logind session)")
	}
	wall := filepath.Join(dir, "vmchamp-desktop-wallpaper.jpg")
	if err := os.WriteFile(wall, desktopWallpaper, 0o600); err != nil {
		return err
	}
	if err := IceWM(filepath.Join(dir, "icewm"), wall); err != nil {
		return err
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		return err
	}
	return syscall.Exec(sh, []string{"sh", "-c", screenSession, "vmchamp-desktop", dir}, os.Environ())
}
