package plan

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
)

// notifyEnv is an openEnv whose vmchamp-notify looks for terminals in
// a /proc of the test's own: never the real one, whose ssh logins are
// the user's.
type notifyEnv struct {
	*openEnv
	link string // vmchamp-notify
	proc string
}

func newNotifyEnv(t *testing.T, shell []string) *notifyEnv {
	t.Helper()
	e := newOpenEnv(t, shell)
	proc := t.TempDir()
	b, err := os.ReadFile(e.script)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(b), "\nproc=/proc\n", "\nproc='"+proc+"'\n", 1)
	if text == string(b) {
		t.Fatal("no proc=/proc in the script: the test would look at the real /proc")
	}
	// vmchamp-notify - waits 1 s for stdin, not 5.
	wait := strings.Replace(text, fmt.Sprintf("\nnwait=%d\n", notifyStdinWait), "\nnwait=1\n", 1)
	if wait == text {
		t.Fatal("no nwait= in the script")
	}
	text = wait
	if err := os.WriteFile(e.script, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(e.script), "vmchamp-notify")
	if err := os.Symlink(e.script, link); err != nil {
		t.Fatal(err)
	}
	return &notifyEnv{openEnv: e, link: link, proc: proc}
}

// notify runs vmchamp-notify with args and stdin; its output and exit
// status.
func (e *notifyEnv) notify(stdin string, args ...string) (string, int) {
	e.t.Helper()
	return e.notifyFrom(strings.NewReader(stdin), args...)
}

// notifyFrom is notify with stdin from r.
func (e *notifyEnv) notifyFrom(r io.Reader, args ...string) (string, int) {
	e.t.Helper()
	c := exec.Command(e.shell[0], slices.Concat(e.shell[1:], []string{e.link}, args)...)
	c.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+e.openEnv.run)
	c.Stdin = r
	start := time.Now()
	out, err := c.CombinedOutput()
	if d := time.Since(start); d > 15*time.Second {
		e.t.Errorf("vmchamp-notify %q took %s", args, d)
	}
	code := 0
	if x := (*exec.ExitError)(nil); errors.As(err, &x) {
		code = x.ExitCode()
	} else if err != nil {
		e.t.Fatal(err)
	}
	if code == 2 {
		e.t.Errorf("vmchamp-notify %q: exit 2, which a Claude Code hook takes as \"keep going\"", args)
	}
	return string(out), code
}

// login adds an ssh login to the fake /proc: a session leader under
// sshd-session with tty on stdin.
func (e *notifyEnv) login(pid int, tty string) {
	e.t.Helper()
	addFakeProc(e.t, e.proc, pid+1, 1, pid+1, 0, "sshd-session", "")
	addFakeProc(e.t, e.proc, pid, pid+1, pid, 34816, "bash", tty)
}

// addFakeProc adds a process: pid, parent, session, tty_nr, comm, and
// what fd/0 links to ("" none).
func addFakeProc(t *testing.T, proc string, pid, ppid, session, tty int, comm, fd0 string) {
	t.Helper()
	dir := filepath.Join(proc, strconv.Itoa(pid))
	mkdir(t, filepath.Join(dir, "fd"))
	stat := fmt.Sprintf("%d (%s) S %d %d %d %d -1 4194560 0 0 0 0\n", pid, comm, ppid, pid, session, tty)
	os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644)
	os.WriteFile(filepath.Join(dir, "comm"), []byte(comm+"\n"), 0o644)
	if fd0 != "" {
		os.Symlink(fd0, filepath.Join(dir, "fd", "0"))
	}
}

// testPty is a pty pair of the test's: what the slave gets, read on the
// master.
type testPty struct {
	master *os.File
	path   string
}

func newTestPty(t *testing.T) *testPty {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	rc, _ := m.SyscallConn()
	n := 0
	rc.Control(func(fd uintptr) {
		if err = unix.IoctlSetPointerInt(int(fd), unix.TIOCSPTLCK, 0); err == nil {
			n, err = unix.IoctlGetInt(int(fd), unix.TIOCGPTN)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return &testPty{master: m, path: "/dev/pts/" + strconv.Itoa(n)}
}

func (p *testPty) read(t *testing.T) string {
	t.Helper()
	p.master.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := p.master.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			return b.String()
		}
	}
}

// vmchamp-notify: usage errors exit 1; the host's way is printed with
// --test; nobody on the host, or no host: the machine's own ssh login
// terminal, OSC 777 without control characters; never exit 2.
func TestNotifyScript(t *testing.T) {
	if _, err := os.Stat("/dev/ptmx"); err != nil {
		t.Skip("no ptys")
	}
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testNotifyScript(t, shell)
		})
	}
}

func testNotifyScript(t *testing.T, shell []string) {
	e := newNotifyEnv(t, shell)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "error: no text: give it as words, or - to read it from stdin\n  vmchamp-notify --help\n"},
		{[]string{"--bogus"}, "error: unknown option --bogus\n  vmchamp-notify --help\n"},
		{[]string{"--title"}, "error: --title takes a label\n  vmchamp-notify --help\n"},
		{[]string{"  "}, "error: the text is empty\n"},
	} {
		if out, code := e.notify("", tc.args...); code != 1 || !strings.HasSuffix(out, tc.want) {
			t.Errorf("%q: %d %q, want 1 …%q", tc.args, code, out, tc.want)
		}
	}
	if out, code := e.notify("", "--help"); code != 0 || !strings.HasPrefix(out, "usage: vmchamp-notify") {
		t.Errorf("--help: %d %q", code, out)
	}

	// No bridge, no terminal: exit 0, silent; --test says so, exit 1.
	if out, code := e.notify("", "build", "done"); code != 0 || out != "" {
		t.Errorf("nobody: %d %q", code, out)
	}
	if out, code := e.notify("", "--test"); code != 1 || out != "not shown: not connected to the host (vmchamp start), and no ssh login terminal here\n" {
		t.Errorf("nobody, --test: %d %q", code, out)
	}

	// The machine's own terminal: of the logins, the one used last;
	// processes not under sshd, not leading a session, without a pty,
	// with another's file or a symlink on stdin do not count.
	a, b := newTestPty(t), newTestPty(t)
	e.login(100, a.path)
	e.login(200, b.path)
	addFakeProc(t, e.proc, 300, 1, 300, 0, "tmux: server", "")
	addFakeProc(t, e.proc, 301, 300, 301, 34816, "bash", a.path)
	addFakeProc(t, e.proc, 302, 201, 201, 34816, "bash", a.path)
	addFakeProc(t, e.proc, 303, 201, 303, 0, "bash", a.path)
	addFakeProc(t, e.proc, 304, 201, 304, 34816, "bash", "/dev/null")
	other := filepath.Join(t.TempDir(), "3")
	os.WriteFile(other, nil, 0o600)
	addFakeProc(t, e.proc, 305, 201, 305, 34816, "bash", other)
	now := time.Now()
	ts := func(p string, at time.Time) {
		unix.UtimesNano(p, []unix.Timespec{unix.NsecToTimespec(at.UnixNano()), unix.NsecToTimespec(at.UnixNano())})
	}
	ts(a.path, now.Add(-time.Hour))
	ts(b.path, now)
	host, _ := os.Hostname()
	out, code := e.notify("", "--test", "--title", "lab;el", "hi\x1b]0;x\x07", "you")
	if code != 0 || out != "shown in the terminal "+b.path+" of this machine\n" {
		t.Errorf("own terminal: %d %q", code, out)
	}
	if got, want := b.read(t), "\x1b]777;notify;vmchamp · "+host+" · lab,el;hi]0,x you\x1b\\"; got != want {
		t.Errorf("written %q, want %q", got, want)
	}
	if got := a.read(t); got != "" {
		t.Errorf("the other login got %q", got)
	}
	// Only the newest: now a.
	ts(a.path, now.Add(time.Minute))
	if out, code := e.notify("x\ny\n", "-"); code != 0 || out != "" {
		t.Errorf("stdin: %d %q", code, out)
	}
	if got := a.read(t); got != "\x1b]777;notify;vmchamp · "+host+";x y\x1b\\" {
		t.Errorf("stdin, written %q", got)
	}

	// With the bridge: the host's way; none falls back to the
	// machine's terminal, off and dropped do not.
	var mu sync.Mutex
	way, on := bridge.NoticeDBus, true
	var notes []string
	e.notice = func(title, body string) (string, string) {
		mu.Lock()
		defer mu.Unlock()
		notes = append(notes, title+"|"+body)
		return way, "why"
	}
	e.notifyOn = func() (bool, error) { mu.Lock(); defer mu.Unlock(); return on, nil }
	e.withBridge(func(string) (bridge.Editor, string, []string, error) {
		return bridge.Editor{}, "", nil, errors.New("no")
	})
	set := func(w string, o bool) { mu.Lock(); way, on = w, o; mu.Unlock() }
	for _, tc := range []struct {
		way  string
		on   bool
		code int
		out  string
		pty  bool // the machine's terminal gets it
	}{
		{bridge.NoticeDBus, true, 0, "shown on the host's desktop\n", false},
		{bridge.NoticePty + " /dev/pts/9", true, 0, "shown in the host terminal /dev/pts/9\n", false},
		{bridge.NoticePopup, true, 0, "shown in a popup on the host\n", false},
		{bridge.NoticeNone, true, 0, "shown in the terminal " + a.path + " of this machine\n", true},
		{bridge.NoticeDBus, false, 1, "not shown: notices are off; on the host: vmchamp setup notify=yes\n", false},
	} {
		set(tc.way, tc.on)
		if out, code := e.notify("", "--test", "--", "-n", "x"); code != tc.code || out != tc.out {
			t.Errorf("%s %v: %d %q, want %d %q", tc.way, tc.on, code, out, tc.code, tc.out)
		}
		if got := a.read(t); (got != "") != tc.pty {
			t.Errorf("%s %v: the machine's terminal got %q", tc.way, tc.on, got)
		}
	}
	set(bridge.NoticeDBus, true)
	mu.Lock()
	notes = nil
	mu.Unlock()
	if out, code := e.notify("", "--title", "claude", "needs", "input"); code != 0 || out != "" {
		t.Errorf("titled: %d %q", code, out)
	}
	mu.Lock()
	if len(notes) != 1 || notes[0] != "vmchamp · m_1 (machine) · claude|needs input" {
		t.Errorf("host got %q", notes)
	}
	mu.Unlock()
	// Empty once the host filtered it: an error.
	if out, code := e.notify("", "​"); code != 1 || !strings.Contains(out, "error: the text is empty once control and invisible characters are taken out") {
		t.Errorf("empty on the host: %d %q", code, out)
	}
	// Over the rate: dropped, exit 0; --test says so. (4 so far; the
	// bucket refills in real time, so some more may get through.)
	out, code = "", 0
	for i := 0; i < 20 && code == 0; i++ {
		out, code = e.notify("", "--test", "n")
	}
	if code != 1 || out != "not shown: too many notices (5 at once, then one every 5 s)\n" {
		t.Errorf("over the rate: %d %q", code, out)
	}
	if out, code := e.notify("", "n"); code != 0 || out != "" {
		t.Errorf("over the rate, no --test: %d %q", code, out)
	}
	if left, _ := filepath.Glob(filepath.Join(e.openEnv.run, filepath.Dir(bridge.FIFO), "r.*")); len(left) > 0 {
		t.Errorf("left behind: %q", left)
	}
}

// --serve passes on notify requests (base64, - and digits) and drops
// ones with other characters.
func TestOpenScriptServeNotify(t *testing.T) {
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newOpenEnv(t, shell)
			s := e.serve()
			fifo := filepath.Join(e.run, bridge.FIFO)
			b64 := base64.StdEncoding.EncodeToString
			ok1 := bridge.Prefix + "notify " + b64([]byte("done")) + " - 12"
			ok2 := bridge.Prefix + "notify " + b64([]byte("x")) + " " + b64([]byte("claude")) + " 13"
			for _, l := range []string{
				bridge.Prefix + "notify $(id) - 11",
				ok1,
				bridge.Prefix + "notify " + b64([]byte("x")) + " - 1\x1b",
				bridge.Prefix + "notify a;b - 1",
				ok2,
			} {
				f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				f.WriteString(l + "\n")
				f.Close()
			}
			for _, want := range []string{ok1, ok2} {
				if got := s.next(t); got != want {
					t.Errorf("got %q, want %q", got, want)
				}
			}
			s.none(t)
		})
	}
}

// vmchamp-notify -: the text from stdin, the first 4 KiB, what came
// within the wait (1 s here), white space as one space; nothing there
// is no notice, exit 0; -- - is the text -.
func TestNotifyStdin(t *testing.T) {
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testNotifyStdin(t, shell)
		})
	}
}

func testNotifyStdin(t *testing.T, shell []string) {
	e := newNotifyEnv(t, shell)
	var mu sync.Mutex
	var notes []string
	e.notice = func(title, body string) (string, string) {
		mu.Lock()
		defer mu.Unlock()
		notes = append(notes, title+"|"+body)
		return bridge.NoticeDBus, "why"
	}
	e.notifyOn = func() (bool, error) { return true, nil }
	e.withBridge(func(string) (bridge.Editor, string, []string, error) {
		return bridge.Editor{}, "", nil, errors.New("no")
	})
	// took checks the notices the host got since the last call.
	took := func(what string, want ...string) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(notes, want) {
			t.Errorf("%s: host got %q, want %q", what, notes, want)
		}
		notes = nil
	}
	// timed runs it with stdin from r, at most 4 s.
	timed := func(r io.Reader, args ...string) (string, int) {
		t.Helper()
		start := time.Now()
		out, code := e.notifyFrom(r, args...)
		if d := time.Since(start); d > 4*time.Second {
			t.Errorf("%q took %s", args, d)
		}
		return out, code
	}
	const title = "vmchamp · m_1 (machine)"

	// Lines, NULs, tabs and bytes that are not UTF-8: one line.
	if out, code := e.notify("\x00multi\nline\xff\x01\n\tend\r\n\n", "-"); code != 0 || out != "" {
		t.Errorf("lines: %d %q", code, out)
	}
	took("lines", title+"|multi line\ufffd end")

	// More than 4 KiB: the first 4 KiB, the writer does not hang.
	big := io.MultiReader(strings.NewReader(strings.Repeat("\n", 4090)+"early "), strings.NewReader(strings.Repeat("late ", 1<<20)))
	if out, code := timed(big, "-"); code != 0 || out != "" {
		t.Errorf("big: %d %q", code, out)
	}
	took("big", title+"|early")

	// No EOF within the wait: what came so far; nothing came: no
	// notice, exit 0 (--test: exit 1, says so).
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pw.Close()
	pw.WriteString("slow\n")
	if out, code := timed(pr, "-"); code != 0 || out != "" {
		t.Errorf("slow: %d %q", code, out)
	}
	pr.Close()
	took("slow", title+"|slow")
	pr, pw2, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pw2.Close()
	if out, code := timed(pr, "-"); code != 0 || out != "" {
		t.Errorf("silent: %d %q", code, out)
	}
	pr.Close()
	for _, in := range []string{"", " \n\t\n", "\x00"} {
		if out, code := e.notify(in, "-"); code != 0 || out != "" {
			t.Errorf("empty %q: %d %q", in, code, out)
		}
		if out, code := e.notify(in, "--test", "-"); code != 1 || out != "not shown: the text from stdin is empty\n" {
			t.Errorf("empty %q, --test: %d %q", in, code, out)
		}
	}
	took("empty")

	// --title, and -- -: the text -, stdin not read.
	if out, code := e.notify("x\ty", "--title", "T", "-"); code != 0 || out != "" {
		t.Errorf("titled: %d %q", code, out)
	}
	if out, code := e.notify("not read", "--", "-"); code != 0 || out != "" {
		t.Errorf("-- -: %d %q", code, out)
	}
	took("titled, -- -", title+" · T|x y", title+"|-")
}
