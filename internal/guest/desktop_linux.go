package guest

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Desktop is vmchamp-desktop ACTION (DesktopUsage), as the machine's
// user: start, stop, status or socket. It writes what it says to w;
// ErrUsage, ErrHelp, and ErrDesktopStopped from status if it does not run.
func Desktop(w io.Writer, args []string) error {
	if len(args) != 1 {
		return ErrUsage
	}
	switch args[0] {
	case "-h", "--help", "help":
		return ErrHelp
	case "screen-session": // the unit's, not in the usage
		return screenSessionExec()
	case "clipboard": // the host's viewer's (clipwire.go), not in the usage
		return desktopClipboard()
	case "start", "stop", "status", "socket":
	default:
		return ErrUsage
	}
	if onScreen() {
		return screenDesktop(w, args[0])
	}
	dir, err := desktopDir()
	if err != nil {
		return err
	}
	sock := filepath.Join(dir, DesktopSocketName)
	pid := desktopPid(dir)
	switch args[0] {
	case "socket":
		fmt.Fprintln(w, sock)
		return nil
	case "status":
		fmt.Fprintln(w, desktopStatusText(pid > 0, sock))
		if pid == 0 {
			return ErrDesktopStopped
		}
		return nil
	case "stop":
		if pid == 0 {
			fmt.Fprintln(w, "desktop: not running")
			return nil
		}
		return desktopStop(w, dir, pid)
	}
	if pid > 0 {
		fmt.Fprintln(w, desktopStatusText(true, sock))
		return nil
	}
	if _, err := exec.LookPath("Xvnc"); err != nil {
		return errors.New("this machine has no desktop (no Xvnc): on the host, vmchamp features add desktop")
	}
	return desktopStart(w, dir, sock)
}

// desktopDir is the desktop's dir: the user's runtime dir, else
// /tmp/vmchamp-desktop-UID, made 0700 if missing and refused unless it
// is a dir of the user's that no one else may enter.
func desktopDir() (string, error) {
	uid := os.Getuid()
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" && ownDir(d, uid) == nil {
		return d, nil
	}
	d := filepath.Join(os.TempDir(), "vmchamp-desktop-"+strconv.Itoa(uid))
	if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	if err := ownDir(d, uid); err != nil {
		return "", fmt.Errorf("the desktop's dir %s: %w", d, err)
	}
	return d, nil
}

// ownDir checks that d is a dir (not a link) of uid's, mode 0700.
func ownDir(d string, uid int) error {
	fi, err := os.Lstat(d)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	switch {
	case !fi.IsDir():
		return errors.New("not a dir")
	case !ok || int(st.Uid) != uid:
		return errors.New("not the user's")
	case fi.Mode().Perm()&0o077 != 0:
		return errors.New("others may enter it")
	}
	return nil
}

// desktopPid is the pid of the desktop's Xvnc, 0 if it does not run.
func desktopPid(dir string) int {
	b, err := os.ReadFile(filepath.Join(dir, "vmchamp-desktop.pid"))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0
	}
	// Not a pid used again by another program.
	comm, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil || strings.TrimSpace(string(comm)) != "Xvnc" {
		return 0
	}
	return pid
}

func desktopStop(w io.Writer, dir string, pid int) error {
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	for range 50 {
		if desktopPid(dir) == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	os.Remove(filepath.Join(dir, "vmchamp-desktop.pid"))
	os.Remove(filepath.Join(dir, DesktopSocketName))
	os.Remove(filepath.Join(dir, DesktopAuthName))
	fmt.Fprintln(w, "desktop: stopped")
	return nil
}

func desktopStart(w io.Writer, dir, sock string) error {
	wall := filepath.Join(dir, "vmchamp-desktop-wallpaper.jpg")
	if err := os.WriteFile(wall, desktopWallpaper, 0o600); err != nil {
		return err
	}
	if err := IceWM(filepath.Join(dir, "icewm"), wall); err != nil {
		return err
	}
	// A socket left by an Xvnc that died: Xvnc would not take its place.
	os.Remove(sock)
	logPath := filepath.Join(dir, "vmchamp-desktop.log")
	log, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	c := exec.Command("sh", "-c", desktopSession, "vmchamp-desktop", dir, sock)
	c.Stdout, c.Stderr = log, log
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	// Ends with Xvnc; no one waits for it here.
	_ = c.Process.Release()

	up := false
	for range 100 {
		if fi, err := os.Lstat(sock); err == nil && fi.Mode().Type() == fs.ModeSocket && desktopPid(dir) > 0 {
			up = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !up {
		b, _ := os.ReadFile(logPath)
		if pid := desktopPid(dir); pid > 0 {
			_ = desktopStop(io.Discard, dir, pid)
		}
		return fmt.Errorf("the desktop did not start, its log:\n%s", b)
	}
	// Xvnc must not be reachable over TCP: everyone on the machine (and
	// a forward) could open the desktop then, without a password.
	if ports := desktopTCPListens(); len(ports) > 0 {
		_ = desktopStop(io.Discard, dir, desktopPid(dir))
		return fmt.Errorf("the desktop is stopped again: something listens on TCP port %v, which the desktop must never use", ports)
	}
	fmt.Fprintln(w, "desktop: started on display :"+strconv.Itoa(DesktopDisplay))
	return nil
}

// desktopTCPListens are desktopTCPPorts a TCP socket listens on.
func desktopTCPListens() []int {
	var found []int
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		r, err := os.Open(f)
		if err != nil {
			continue
		}
		found = append(found, tcpListens(r, desktopTCPPorts)...)
		r.Close()
	}
	return found
}
