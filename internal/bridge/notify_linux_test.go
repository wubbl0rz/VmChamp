package bridge

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

// fakeBus is a session bus with or without a notification server.
type fakeBus struct {
	has, act bool
	owner    string // who has it, "": ":1.7"
	caps     []string
	err      error // of Notify
	closeErr error // of CloseNote
	hang     bool  // CloseNote never answers
	mu       sync.Mutex
	shown    []fakeNote
	next     uint32
	closed   int
	ended    []uint32 // CloseNote's ids
	calls    []string // "notify ID", "close ID", in order
}

type fakeNote struct {
	title, body string
	urgent      bool
}

func (b *fakeBus) CloseNote(ctx context.Context, id uint32) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ended = append(b.ended, id)
	b.calls = append(b.calls, fmt.Sprint("close ", id))
	if b.hang {
		<-ctx.Done()
		return ctx.Err()
	}
	return b.closeErr
}

func (b *fakeBus) Owner(context.Context) (string, error) {
	switch {
	case !b.has:
		return "", nil
	case b.owner == "":
		return ":1.7", nil
	}
	return b.owner, nil
}
func (b *fakeBus) Activatable(context.Context) (bool, error) { return b.act, nil }
func (b *fakeBus) Caps(context.Context) ([]string, error)    { return b.caps, nil }
func (b *fakeBus) Notify(ctx context.Context, title, body string, urgent bool) (uint32, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if b.err != nil {
		return 0, b.err
	}
	b.has = true // D-Bus started it, if it did not run
	b.shown = append(b.shown, fakeNote{title, body, urgent})
	b.next += 7
	b.calls = append(b.calls, fmt.Sprint("notify ", b.next))
	return b.next, nil
}
func (b *fakeBus) Close() error { b.closed++; return nil }

// testDesktop is a Desktop on bus (nil: none), env, an empty /proc and
// /run/user of its own.
func testDesktop(t *testing.T, bus *fakeBus, env map[string]string) *Desktop {
	return &Desktop{
		getenv: func(k string) string { return env[k] },
		connect: func(ctx context.Context, addr string) (noticeBus, error) {
			if bus == nil {
				return nil, errors.New("connection refused")
			}
			return bus, nil
		},
		proc: t.TempDir(), pts: "/dev/pts", runUser: t.TempDir(), uid: os.Getuid(),
	}
}

// D-Bus only with a server that owns the name, or one D-Bus starts
// where there is a display; each notice closes the one before; markup
// is escaped where the server reads it.
func TestDesktopBus(t *testing.T) {
	addr := map[string]string{"DBUS_SESSION_BUS_ADDRESS": "unix:path=/x/bus"}
	bus := &fakeBus{has: true}
	d := testDesktop(t, bus, addr)
	for range 2 {
		if way, why := d.Notice("vmchamp · p", "<b>x</b> & y"); way != NoticeDBus {
			t.Fatalf("owned: %s %s", way, why)
		}
	}
	if len(bus.shown) != 2 || bus.shown[0] != (fakeNote{"vmchamp · p", "<b>x</b> & y", false}) || fmt.Sprint(bus.ended) != "[7]" || bus.closed != 2 {
		t.Errorf("shown %+v, ended %v, closed %d", bus.shown, bus.ended, bus.closed)
	}
	bus.caps = []string{"body", "body-markup"}
	d.Notice("t <b>", "<a href='x'>&")
	if got := bus.shown[2]; got.title != "t &lt;b&gt;" || got.body != "&lt;a href='x'&gt;&amp;" || fmt.Sprint(bus.ended) != "[7 14]" {
		t.Errorf("markup: %+v, ended %v", got, bus.ended)
	}

	// Activatable: only with a display.
	bus = &fakeBus{act: true}
	if way, why := testDesktop(t, bus, addr).Notice("t", "b"); way != NoticeNone || !strings.Contains(why, "no notification server on the session bus") || len(bus.shown) != 0 {
		t.Errorf("activatable, headless: %s %q %+v", way, why, bus.shown)
	}
	addr["WAYLAND_DISPLAY"] = "wayland-0"
	if way, _ := testDesktop(t, bus, addr).Notice("t", "b"); way != NoticeDBus || len(bus.shown) != 1 {
		t.Errorf("activatable, display: %s %+v", way, bus.shown)
	}
	bus = &fakeBus{}
	if way, why := testDesktop(t, bus, addr).Notice("t", "b"); way != NoticeNone || len(bus.shown) != 0 {
		t.Errorf("no server: %s %q", way, why)
	}
	bus = &fakeBus{has: true, err: errors.New("org.freedesktop.DBus.Error.NoReply")}
	if way, why := testDesktop(t, bus, addr).Notice("t", "b"); way != NoticeNone || !strings.Contains(why, "the notification server refused: org.freedesktop.DBus.Error.NoReply; no ssh login terminal") {
		t.Errorf("refused: %s %q", way, why)
	}
	if way, why := testDesktop(t, nil, addr).Notice("t", "b"); way != NoticeNone || !strings.Contains(why, "the session bus does not answer: connection refused") {
		t.Errorf("no bus: %s %q", way, why)
	}
}

// Each notice pops up (user, 2026-12-23): the one before is closed, then
// a new one shown, never one in place of it, which many servers do not
// show again. Nothing stacks up, in a flood neither. The user may have
// closed it already (an error, or none), the server may be slow to close
// or be another one by now, whose ids are other programs' notices.
func TestDesktopEachPopsUp(t *testing.T) {
	addr := map[string]string{"DBUS_SESSION_BUS_ADDRESS": "unix:path=/x/bus"}
	notice := func(d *Desktop) {
		t.Helper()
		if way, why := d.Notice("t", "b"); way != NoticeDBus {
			t.Fatalf("%s %s", way, why)
		}
	}
	calls := func(bus *fakeBus, want string) {
		t.Helper()
		if got := strings.Join(bus.calls, ", "); got != want {
			t.Errorf("calls %s, want %s", got, want)
		}
	}

	bus := &fakeBus{has: true}
	d := testDesktop(t, bus, addr)
	for range NotifyBurst {
		notice(d)
	}
	calls(bus, "notify 7, close 7, notify 14, close 14, notify 21, close 21, notify 28, close 28, notify 35")

	bus = &fakeBus{has: true, closeErr: errors.New("org.freedesktop.Notifications.Error: no such id")}
	d = testDesktop(t, bus, addr)
	notice(d)
	notice(d)
	calls(bus, "notify 7, close 7, notify 14")

	defer func(w time.Duration) { closeWait = w }(closeWait)
	closeWait = 20 * time.Millisecond
	bus = &fakeBus{has: true, hang: true}
	d = testDesktop(t, bus, addr)
	notice(d)
	notice(d)
	calls(bus, "notify 7, close 7, notify 14")

	bus = &fakeBus{has: true}
	d = testDesktop(t, bus, addr)
	notice(d)
	bus.owner = ":1.99"
	notice(d)
	notice(d)
	calls(bus, "notify 7, notify 14, close 14, notify 21")

	// One that D-Bus starts for the first notice is the same server for
	// the second.
	addr["DISPLAY"] = ":0"
	bus = &fakeBus{act: true}
	d = testDesktop(t, bus, addr)
	notice(d)
	notice(d)
	calls(bus, "notify 7, close 7, notify 14")

	// A refused one leaves nothing to close.
	bus.err = errors.New("refused")
	d.Notice("t", "b")
	bus.err = nil
	notice(d)
	calls(bus, "notify 7, close 7, notify 14, close 14, notify 21")
}

// A question is a notification of its own each time: it closes no notice
// (the user's second question was never seen, 2026-12-14), no
// later notice closes it, it is urgent (stands out, does not expire),
// and its end takes it away. Other notices stay as they were.
func TestDesktopQuestion(t *testing.T) {
	addr := map[string]string{"DBUS_SESSION_BUS_ADDRESS": "unix:path=/x/bus"}
	bus := &fakeBus{has: true}
	d := testDesktop(t, bus, addr)
	d.Notice("vmchamp · p", "a notice") // id 7
	end1, way, why := d.Question("p · sign with k", "allow with: vmchamp-confirm cloud-fox")
	if way != NoticeDBus {
		t.Fatalf("%s %s", way, why)
	}
	end2, _, _ := d.Question("p · sign with k", "allow with: vmchamp-confirm blue-lamp")
	d.Notice("vmchamp · p", "another notice")
	if len(bus.shown) != 4 {
		t.Fatalf("shown %+v", bus.shown)
	}
	if q := bus.shown[1]; !q.urgent || q.body != "allow with: vmchamp-confirm cloud-fox" {
		t.Errorf("first question: %+v", q)
	}
	if q := bus.shown[2]; !q.urgent {
		t.Errorf("second question is not urgent: %+v", q)
	}
	if bus.shown[0].urgent || bus.shown[3].urgent {
		t.Errorf("a plain notice is urgent: %+v", bus.shown)
	}
	if fmt.Sprint(bus.ended) != "[7]" {
		t.Errorf("ended %v, want the notice before (7), not a question", bus.ended)
	}
	end1()
	end2()
	if fmt.Sprint(bus.ended) != "[7 14 21]" {
		t.Errorf("ended %v, want the questions (14, 21) too", bus.ended)
	}
	// Nobody to tell: said so, and an end that does nothing.
	end, way, why := testDesktop(t, nil, map[string]string{}).Question("t", "b")
	if end(); way != NoticeNone || why == "" {
		t.Errorf("nobody: %s %q", way, why)
	}
}

// The bus: DBUS_SESSION_BUS_ADDRESS if all unix, else the socket bus
// of XDG_RUNTIME_DIR or /run/user/UID.
func TestBusAddress(t *testing.T) {
	d := testDesktop(t, nil, map[string]string{"DBUS_SESSION_BUS_ADDRESS": "unix:path=/run/user/1/bus"})
	if a := d.busAddress(); a != "unix:path=/run/user/1/bus" {
		t.Errorf("env: %q", a)
	}
	for _, a := range []string{"tcp:host=10.0.0.1,port=1", "unix:path=/x;tcp:host=h,port=1", "autolaunch:"} {
		d.getenv = func(string) string { return a }
		if got := d.busAddress(); got != "" {
			t.Errorf("%s: %q, want none", a, got)
		}
	}
	xdg := t.TempDir()
	env := map[string]string{"XDG_RUNTIME_DIR": xdg}
	d = testDesktop(t, nil, env)
	if a := d.busAddress(); a != "" {
		t.Errorf("no socket: %q", a)
	}
	// A file is no bus; a socket is.
	os.WriteFile(filepath.Join(xdg, "bus"), nil, 0o600)
	user := filepath.Join(d.runUser, strconv.Itoa(d.uid))
	os.MkdirAll(user, 0o700)
	ln := listenUnix(t, filepath.Join(user, "bus"))
	defer ln.Close()
	if a := d.busAddress(); a != "unix:path="+dbus.EscapeBusAddressValue(filepath.Join(user, "bus")) {
		t.Errorf("/run/user: %q", a)
	}
	env["XDG_RUNTIME_DIR"] = "relative"
	if a := d.busAddress(); !strings.HasSuffix(a, filepath.Join(user, "bus")) {
		t.Errorf("relative XDG_RUNTIME_DIR: %q", a)
	}
}

func listenUnix(t *testing.T, p string) io.Closer {
	t.Helper()
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: p}); err != nil {
		t.Fatal(err)
	}
	return os.NewFile(uintptr(fd), p)
}

// testPty is a pty pair of the test's: the master, to read what is
// written, the slave's number and path.
type testPty struct {
	master *os.File
	n      int
	path   string
}

func newTestPty(t *testing.T) *testPty {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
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
	return &testPty{master: m, n: n, path: "/dev/pts/" + strconv.Itoa(n)}
}

// ttyNr is the pty's tty_nr, as /proc/PID/stat has it.
func (p *testPty) ttyNr() uint64 {
	major, minor := uint64(136+p.n/256), uint64(p.n%256)
	return minor | major<<8
}

// read is what the master reads within a moment.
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

// addProc adds a process to the fake /proc: pid, its parent, session
// and tty_nr, with comm.
func addProc(t *testing.T, proc string, pid, ppid, session int, tty uint64, comm string) {
	t.Helper()
	dir := filepath.Join(proc, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	stat := fmt.Sprintf("%d (%s) S %d %d %d %d -1 4194560 0 0 0 0 0 0 0 0 20 0 1 0\n", pid, comm, ppid, pid, session, tty)
	os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644)
	os.WriteFile(filepath.Join(dir, "comm"), []byte(comm+"\n"), 0o644)
	// In the namespaces of the fake self, as a process of the host.
	setNS(t, proc, "self", "pid:[4026531836]", "mnt:[4026531841]")
	setNS(t, proc, strconv.Itoa(pid), "pid:[4026531836]", "mnt:[4026531841]")
}

// setNS makes the fake /proc/WHO/ns/pid and ns/mnt links to pidNS and
// mntNS ("": none).
func setNS(t *testing.T, proc, who, pidNS, mntNS string) {
	t.Helper()
	dir := filepath.Join(proc, who, "ns")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, to := range map[string]string{"pid": pidNS, "mnt": mntNS} {
		os.Remove(filepath.Join(dir, name))
		if to != "" {
			if err := os.Symlink(to, filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A container machine's processes are in the host's /proc, may have the
// user's uid and a tty number of the host's pty: a leader in another pid
// or mount namespace than vmchamp's (or whose are unreadable) is no
// login on the host.
func TestLoginSessionOtherNamespace(t *testing.T) {
	a := newTestPty(t)
	d := testDesktop(t, nil, nil)
	addProc(t, d.proc, 10, 1, 10, 0, "sshd")
	addProc(t, d.proc, 31, 10, 31, a.ttyNr(), "bash")
	if p, _, _, _ := d.loginSession(); p != a.path {
		t.Fatalf("same namespaces: %q, want %s", p, a.path)
	}
	for _, ns := range [][2]string{
		{"pid:[4026532999]", "mnt:[4026531841]"},
		{"pid:[4026531836]", "mnt:[4026532998]"},
		{"", "mnt:[4026531841]"},
		{"pid:[4026531836]", ""},
	} {
		setNS(t, d.proc, "31", ns[0], ns[1])
		if p, _, leader, why := d.loginSession(); p != "" || leader != "" || why == "" {
			t.Errorf("namespaces %q: %q leader %q", ns, p, leader)
		}
	}
}

// The host pty: of the user's session leaders with a pty under sshd,
// the one used last; OSC 777 written once, without blocking. Each
// limit: not under sshd, no session leader, no tty, another user's, no
// char device of the user's (file, symlink), another device.
func TestDesktopPty(t *testing.T) {
	a, b := newTestPty(t), newTestPty(t)
	d := testDesktop(t, nil, nil)
	proc := d.proc
	addProc(t, proc, 10, 1, 10, 0, "sshd-session")
	addProc(t, proc, 11, 1, 11, 0, "sshd")
	addProc(t, proc, 12, 1, 12, 0, "tmux: server")
	// Not under sshd, not leading its session, no tty: not taken, a used
	// last or not.
	addProc(t, proc, 20, 12, 20, b.ttyNr(), "bash")
	addProc(t, proc, 21, 10, 10, b.ttyNr(), "bash")
	addProc(t, proc, 22, 10, 22, 0, "bash")
	if p, _, why := d.loginPty(); p != "" || why != "no ssh login terminal of yours on the host" {
		t.Fatalf("none fits: %q %q", p, why)
	}
	// A comm with ") " in it.
	addProc(t, proc, 30, 10, 30, a.ttyNr(), "x) S 1 31 31 0")
	addProc(t, proc, 31, 11, 31, b.ttyNr(), "zsh")
	now := time.Now()
	unix.UtimesNano(a.path, []unix.Timespec{unix.NsecToTimespec(now.UnixNano()), unix.NsecToTimespec(now.UnixNano())})
	old := now.Add(-time.Hour)
	unix.UtimesNano(b.path, []unix.Timespec{unix.NsecToTimespec(old.UnixNano()), unix.NsecToTimespec(old.UnixNano())})
	if p, _, _ := d.loginPty(); p != a.path {
		t.Errorf("used last: %q, want %s", p, a.path)
	}
	unix.UtimesNano(b.path, []unix.Timespec{unix.NsecToTimespec(now.Add(time.Minute).UnixNano()), unix.NsecToTimespec(now.UnixNano())})
	way, why := d.Notice("vmchamp · p · claude", "done; next")
	if way != NoticePty+" "+b.path {
		t.Fatalf("way %q %q, want pty %s", way, why, b.path)
	}
	if got := b.read(t); got != "\x1b]777;notify;vmchamp · p · claude;done, next\x1b\\" {
		t.Errorf("written %q", got)
	}
	if got := a.read(t); got != "" {
		t.Errorf("the other pty got %q", got)
	}

	// Another user's processes: none.
	d.uid++
	if p, _, _ := d.loginPty(); p != "" {
		t.Errorf("another uid: %q", p)
	}
	d.uid--
	// /dev/pts/N a file or a symlink of the user's: no pty.
	for _, mk := range []func(string) error{
		func(p string) error { return os.WriteFile(p, nil, 0o600) },
		func(p string) error { return os.Symlink(b.path, p) },
	} {
		d.pts = t.TempDir()
		for _, n := range []int{a.n, b.n} {
			if err := mk(filepath.Join(d.pts, strconv.Itoa(n))); err != nil {
				t.Fatal(err)
			}
		}
		if p, _, _ := d.loginPty(); p != "" {
			t.Errorf("not a char device: %q", p)
		}
	}
	d.pts = "/dev/pts"
	// Opened, it must still be that device.
	if err := d.writePty(b.path, unix.Mkdev(136, 4095&0xff)+1<<40, "x"); err == nil || err.Error() != "not the terminal it was" {
		t.Errorf("another device: %v", err)
	}
	if got := b.read(t); got != "" {
		t.Errorf("written to another device: %q", got)
	}
	// Nobody reads: dropped, not blocked.
	_, dev, _ := d.loginPty()
	done := make(chan error)
	go func() {
		for {
			if err := d.writePty(b.path, dev, strings.Repeat("y", 4096)); err != nil {
				done <- err
				return
			}
		}
	}()
	select {
	case err := <-done:
		if !strings.Contains(err.Error(), "the terminal takes nothing now") && !strings.Contains(err.Error(), "written in part") {
			t.Errorf("full: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("writing to a full pty blocks")
	}
}

// With a real dbus-daemon and a notification server on it (as in the
// live check): the notice arrives with the fixed title, plain text, no
// actions, urgency normal, and closes the one before.
func TestDesktopRealBus(t *testing.T) {
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("no dbus-daemon")
	}
	addr := privateBus(t)
	out := filepath.Join(t.TempDir(), "notes")
	stop, err := serveTestNotifications(addr, out, []string{"body", "body-markup"})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	d := testDesktop(t, nil, map[string]string{"DBUS_SESSION_BUS_ADDRESS": addr})
	d.connect = dialBus
	for _, body := range []string{"first <b>", "second"} {
		if way, why := d.Notice("vmchamp · p", body); way != NoticeDBus {
			t.Fatalf("%s %s", way, why)
		}
	}
	end, way, why := d.Question("p · sign with k", "allow with: vmchamp-confirm cloud-fox")
	if way != NoticeDBus {
		t.Fatalf("question: %s %s", way, why)
	}
	end()
	b, _ := os.ReadFile(out)
	want := "app=vmchamp replaces=0 icon= title=\"vmchamp · p\" body=\"first &lt;b&gt;\" actions=0 hints=urgency:1 timeout=-1\n" +
		"closed=1\n" +
		"app=vmchamp replaces=0 icon= title=\"vmchamp · p\" body=\"second\" actions=0 hints=urgency:1 timeout=-1\n" +
		"app=vmchamp replaces=0 icon=dialog-password title=\"p · sign with k\" body=\"allow with: vmchamp-confirm cloud-fox\" actions=0 hints=urgency:2 timeout=0\n" +
		"closed=3\n"
	if string(b) != want {
		t.Errorf("server got:\n%s\nwant:\n%s", b, want)
	}
	stop()
	// The name has no owner now: not on D-Bus.
	if way, _ := d.Notice("t", "b"); way == NoticeDBus {
		t.Error("shown without a server")
	}
}

// privateBus starts a dbus-daemon of the test's own and is its address.
func privateBus(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	conf := filepath.Join(dir, "bus.conf")
	os.WriteFile(conf, []byte(`<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:path=`+filepath.Join(dir, "bus")+`</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`), 0o644)
	cmd := exec.Command("dbus-daemon", "--nofork", "--print-address", "--config-file="+conf)
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	sc := bufio.NewScanner(stdout)
	if !sc.Scan() {
		t.Fatal("dbus-daemon printed no address")
	}
	return strings.TrimSpace(sc.Text())
}

// TestNotifyServerHelper is a notification server for the live check
// when NOTIFY_SERVER_ADDR is set: on that bus, a line per notice to
// NOTIFY_SERVER_OUT, until killed.
func TestNotifyServerHelper(t *testing.T) {
	addr := os.Getenv("NOTIFY_SERVER_ADDR")
	if addr == "" {
		return
	}
	if _, err := serveTestNotifications(addr, os.Getenv("NOTIFY_SERVER_OUT"), []string{"body", "body-markup"}); err != nil {
		t.Fatal(err)
	}
	select {}
}

// testServer is a notification server that writes what it gets to a
// file, a line each.
type testServer struct {
	mu   sync.Mutex
	out  string
	caps []string
	ids  uint32
}

func (s *testServer) GetCapabilities() ([]string, *dbus.Error) { return s.caps, nil }

func (s *testServer) CloseNotification(id uint32) *dbus.Error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, err := os.OpenFile(s.out, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644); err == nil {
		fmt.Fprintf(f, "closed=%d\n", id)
		f.Close()
	}
	return nil
}

func (s *testServer) Notify(app string, replaces uint32, icon, title, body string, actions []string, hints map[string]dbus.Variant, timeout int32) (uint32, *dbus.Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var hs []string
	for k, v := range hints {
		hs = append(hs, fmt.Sprintf("%s:%v", k, v.Value()))
	}
	f, err := os.OpenFile(s.out, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err == nil {
		fmt.Fprintf(f, "app=%s replaces=%d icon=%s title=%q body=%q actions=%d hints=%s timeout=%d\n", app, replaces, icon, title, body, len(actions), strings.Join(hs, ","), timeout)
		f.Close()
	}
	s.ids++
	return s.ids, nil
}

// serveTestNotifications serves org.freedesktop.Notifications on the
// bus at addr (testServer) until stop.
func serveTestNotifications(addr, out string, caps []string) (stop func(), err error) {
	c, err := dbus.Connect(addr)
	if err != nil {
		return nil, err
	}
	if err := c.Export(&testServer{out: out, caps: caps}, notifPath, notifName); err != nil {
		c.Close()
		return nil, err
	}
	r, err := c.RequestName(notifName, dbus.NameFlagDoNotQueue)
	if err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		c.Close()
		return nil, fmt.Errorf("name not taken: %v %v", r, err)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			c.ReleaseName(notifName)
			c.Close()
		})
	}, nil
}
