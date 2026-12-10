package bridge

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/popup"
)

// popupShowWait bounds how long the window may take to show (an X
// display a few ssh hops away included); popupTimeout how long it waits
// for the user.
var popupShowWait, popupTimeout = 10 * time.Second, 5 * time.Minute

// popupShown is the line `vmchamp internal popup` writes once the window
// is drawn.
const popupShown = "shown"

// displayRE is an X display: [host]:number[.screen], host a name or an
// address, or a unix socket path before the colon.
var displayRE = regexp.MustCompile(`^[A-Za-z0-9._/\-\[\]]*:[0-9]{1,5}(\.[0-9]{1,3})?$`)

// loginDisplayRE is an X display taken from an ssh login: only one of
// this host, ":N" or what ssh -X/-Y sets ("localhost:N"), never another
// host or a socket path.
var loginDisplayRE = regexp.MustCompile(`^(localhost|127\.0\.0\.1)?:[0-9]{1,4}(\.[0-9]{1,3})?$`)

// xDisplay is the X display for the popup and its Xauthority file ("":
// the default, ~/.Xauthority): those of the user's ssh login used last
// (from its login shell's environment, so a login with ssh -Y), else
// those vmchamp start ran with; where they came from, or why none.
func (d *Desktop) xDisplay() (display, xauth, from, why string) {
	_, _, leader, _ := d.loginSession()
	if leader != "" {
		if env, err := d.environ(leader); err == nil {
			if v := env["DISPLAY"]; loginDisplayRE.MatchString(v) {
				return v, d.loginXauth(env["XAUTHORITY"]), "ssh login (pid " + leader + ")", ""
			}
		}
	}
	if v := d.getenv("DISPLAY"); displayRE.MatchString(v) {
		return v, absOrEmpty(d.getenv("XAUTHORITY")), "vmchamp start", ""
	}
	return "", "", "", "no X display: the ssh login used last has no DISPLAY (ssh -Y), nor had vmchamp start"
}

func absOrEmpty(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return ""
}

// loginXauth is the Xauthority file p of a login if it is a regular
// file of the user's, not a link, in the user's home, /run/user/UID or
// /tmp; else "" (the default file).
func (d *Desktop) loginXauth(p string) string {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return ""
	}
	in := false
	for _, dir := range []string{d.getenv("HOME"), filepath.Join(d.runUser, strconv.Itoa(d.uid)), "/tmp"} {
		if filepath.IsAbs(dir) && strings.HasPrefix(p, filepath.Clean(dir)+"/") {
			in = true
		}
	}
	var st syscall.Stat_t
	if !in || syscall.Lstat(p, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFREG || int(st.Uid) != d.uid {
		return ""
	}
	return p
}

// environ is the environment of process pid, if it is the user's.
func (d *Desktop) environ(pid string) (map[string]string, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(filepath.Join(d.proc, pid), &st); err != nil {
		return nil, err
	}
	if int(st.Uid) != d.uid {
		return nil, errors.New("not the user's")
	}
	b, err := os.ReadFile(filepath.Join(d.proc, pid, "environ"))
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for _, kv := range bytes.Split(b, []byte{0}) {
		if k, v, ok := strings.Cut(string(kv), "="); ok {
			env[k] = v
		}
	}
	return env, nil
}

// popupEnv is the environment of the popup: vmchamp's own, with DISPLAY
// and XAUTHORITY (none: the default file) set.
func popupEnv(base []string, display, xauth string) []string {
	env := make([]string, 0, len(base)+2)
	for _, kv := range base {
		if !strings.HasPrefix(kv, "DISPLAY=") && !strings.HasPrefix(kv, "XAUTHORITY=") {
			env = append(env, kv)
		}
	}
	env = append(env, "DISPLAY="+display)
	if xauth != "" {
		env = append(env, "XAUTHORITY="+xauth)
	}
	return env
}

// Popup shows body (NoticeText's) from machine, label (NoticeLabel's)
// in the title, in the host's own window: `vmchamp internal popup` on
// the X display xDisplay finds, with one button, OK. It is NoticePopup
// once the window shows (within popupShowWait), else NoticeNone and
// why; done gets what the user did once the window is gone (or after
// popupTimeout). One window per machine at a time: while one is open
// another is a NoticeNone.
func (d *Desktop) Popup(machine, label, body string, done func(result string)) (way, why string) {
	d.popMu.Lock()
	if d.popOpen {
		d.popMu.Unlock()
		return NoticeNone, "a popup of this machine is open"
	}
	d.popOpen = true
	d.popMu.Unlock()
	closed := func() {
		d.popMu.Lock()
		d.popOpen = false
		d.popMu.Unlock()
	}
	display, xauth, from, why := d.xDisplay()
	if display == "" {
		closed()
		return NoticeNone, why
	}
	req, err := json.Marshal(popup.Request{
		Machine: machine, Label: label, Text: body,
		Buttons:    []popup.Button{{ID: "ok", Label: "OK"}},
		TimeoutSec: int(popupTimeout / time.Second),
	})
	if err != nil {
		closed()
		return NoticeNone, err.Error()
	}
	argv, err := d.popupArgv()
	if err != nil {
		closed()
		return NoticeNone, err.Error()
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = popupEnv(os.Environ(), display, xauth)
	cmd.Stdin = bytes.NewReader(req)
	var stderr bytes.Buffer
	cmd.Stderr = &limitWriter{w: &stderr, n: 4 << 10}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		closed()
		return NoticeNone, err.Error()
	}
	if err := cmd.Start(); err != nil {
		closed()
		return NoticeNone, "starting the popup: " + oneLine(err)
	}
	lines := make(chan string, 2)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(io.LimitReader(out, 64<<10))
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	finish := func() string {
		err := cmd.Wait()
		closed()
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return oneLine(errors.New(strings.TrimPrefix(msg, "vmchamp: ")))
		}
		if err != nil {
			return oneLine(err)
		}
		return "no answer"
	}
	timer := time.NewTimer(popupShowWait)
	defer timer.Stop()
	select {
	case l, ok := <-lines:
		if !ok || l != popupShown {
			for range lines {
			}
			return NoticeNone, fmt.Sprintf("the popup on %s (DISPLAY of the %s) failed: %s", display, from, finish())
		}
	case <-timer.C:
		cmd.Process.Kill()
		for range lines {
		}
		finish()
		return NoticeNone, fmt.Sprintf("the popup on %s (DISPLAY of the %s) did not show in %s", display, from, popupShowWait)
	}
	go func() {
		result := ""
		for l := range lines {
			var r popup.Result
			if json.Unmarshal([]byte(l), &r) == nil {
				switch {
				case r.Answer != "":
					result = "the user pressed " + r.Answer
				case r.Closed != "":
					result = "closed without an answer (" + r.Closed + ")"
				}
			}
		}
		why := finish()
		if result == "" {
			result = why
		}
		if done != nil {
			done(result)
		}
	}()
	return NoticePopup, ""
}

// popupArgv is the command of the popup: this vmchamp's `internal
// popup`.
func (d *Desktop) popupArgv() ([]string, error) {
	if d.popupCmd != nil {
		return d.popupCmd(), nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("finding vmchamp: %w", err)
	}
	return []string{exe, "internal", "popup"}, nil
}

// limitWriter keeps the first n bytes written, drops the rest.
type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}
