package bridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

// Desktop shows notices to the user of the host (Config.Notice): on the
// desktop's notification server over D-Bus if there is one, else as OSC
// 777 on the terminal of the user's ssh login used last, else not at
// all. One Desktop per machine: each notice on D-Bus replaces the one
// before, so a flood never stacks up.
type Desktop struct {
	mu   sync.Mutex
	last uint32 // the D-Bus id of the notice shown last, 0: none

	popMu   sync.Mutex
	popOpen bool // a Popup's window is open

	// What the tests change.
	getenv  func(string) string
	connect func(ctx context.Context, addr string) (noticeBus, error)
	proc    string // /proc
	pts     string // /dev/pts
	runUser string // /run/user
	uid     int
	// popupCmd, if set, is the popup's argv (else vmchamp internal
	// popup).
	popupCmd func() []string
}

// NewDesktop is the Desktop of the user vmchamp runs as, in the
// environment vmchamp start ran in.
func NewDesktop() *Desktop {
	return &Desktop{getenv: os.Getenv, connect: dialBus, proc: "/proc", pts: "/dev/pts", runUser: "/run/user", uid: os.Getuid()}
}

// noticeWait bounds a notice on D-Bus: connecting, asking, showing.
var noticeWait = 2 * time.Second

// Notice shows title and body (NoticeTitle's, NoticeText's) and is the
// way it went: NoticeDBus, NoticePty and the pty ("pty /dev/pts/3"), or
// NoticeNone and why.
func (d *Desktop) Notice(title, body string) (way, why string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	busWhy := d.onBus(title, body)
	if busWhy == "" {
		return NoticeDBus, ""
	}
	pty, ptyWhy := d.onPty(title, body)
	if ptyWhy == "" {
		return NoticePty + " " + pty, ""
	}
	return NoticeNone, busWhy + "; " + ptyWhy
}

// The notification server's well-known name and object.
const (
	notifName = "org.freedesktop.Notifications"
	notifPath = "/org/freedesktop/Notifications"
)

// busAddress is the address of the session bus: DBUS_SESSION_BUS_ADDRESS
// (of vmchamp start), else the socket bus in XDG_RUNTIME_DIR or
// /run/user/UID (systemd's user bus); "" for none. Only unix sockets: a
// tcp one could hang the bridge for minutes, and the bus is local.
func (d *Desktop) busAddress() string {
	if a := d.getenv("DBUS_SESSION_BUS_ADDRESS"); a != "" {
		for _, v := range strings.Split(a, ";") {
			if !strings.HasPrefix(v, "unix:") {
				return ""
			}
		}
		return a
	}
	for _, dir := range []string{d.getenv("XDG_RUNTIME_DIR"), filepath.Join(d.runUser, strconv.Itoa(d.uid))} {
		if !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, "bus")
		if fi, err := os.Stat(p); err == nil && fi.Mode().Type() == fs.ModeSocket {
			return "unix:path=" + dbus.EscapeBusAddressValue(p)
		}
	}
	return ""
}

// onBus shows the notice on the desktop's notification server, within
// noticeWait: "" if it did, else why not. It needs a server that owns
// the name, or one that D-Bus can start where there is a display
// (WAYLAND_DISPLAY, DISPLAY): a headless host with only a .service file
// starts nothing. No actions, icons, sounds or hints but urgency normal;
// markup escaped where the server reads it.
func (d *Desktop) onBus(title, body string) string {
	const none = "no notification server on the session bus"
	addr := d.busAddress()
	if addr == "" {
		return "no session bus"
	}
	ctx, cancel := context.WithTimeout(context.Background(), noticeWait)
	defer cancel()
	b, err := d.connect(ctx, addr)
	if err != nil {
		return "the session bus does not answer: " + oneLine(err)
	}
	defer b.Close()
	has, err := b.HasOwner(ctx)
	if err != nil {
		return "the session bus does not answer: " + oneLine(err)
	}
	if !has {
		if d.getenv("WAYLAND_DISPLAY") == "" && d.getenv("DISPLAY") == "" {
			return none
		}
		if act, err := b.Activatable(ctx); err != nil || !act {
			return none
		}
	}
	caps, err := b.Caps(ctx)
	if err != nil {
		return "the notification server does not answer: " + oneLine(err)
	}
	if slices.Contains(caps, "body-markup") {
		// The summary too: the spec says plain text, but servers that
		// read markup in the body may do so there.
		title, body = escapeMarkup(title), escapeMarkup(body)
	}
	id, err := b.Notify(ctx, d.last, title, body)
	if err != nil {
		return "the notification server refused: " + oneLine(err)
	}
	d.last = id
	return ""
}

// oneLine is err's text on one line, cut short: for the log.
func oneLine(err error) string {
	return clip(cleanLine(err.Error()), 160)
}

// noticeBus is the session bus as onBus uses it.
type noticeBus interface {
	HasOwner(ctx context.Context) (bool, error)    // the notification server's name has an owner
	Activatable(ctx context.Context) (bool, error) // D-Bus can start one
	Caps(ctx context.Context) ([]string, error)    // its capabilities
	// Notify shows a notice in place of the one of id replaces (0:
	// none) and is its id.
	Notify(ctx context.Context, replaces uint32, title, body string) (uint32, error)
	Close() error
}

// godbus is noticeBus over a connection of godbus.
type godbus struct{ c *dbus.Conn }

// dialBus connects to the bus at addr. The connection ends with ctx:
// an end that does not answer cannot hang the bridge.
func dialBus(ctx context.Context, addr string) (noticeBus, error) {
	c, err := dbus.Connect(addr, dbus.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	return godbus{c}, nil
}

func (g godbus) HasOwner(ctx context.Context) (has bool, err error) {
	err = g.c.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, notifName).Store(&has)
	return has, err
}

func (g godbus) Activatable(ctx context.Context) (bool, error) {
	var names []string
	err := g.c.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.ListActivatableNames", 0).Store(&names)
	return slices.Contains(names, notifName), err
}

func (g godbus) Caps(ctx context.Context) (caps []string, err error) {
	err = g.c.Object(notifName, notifPath).CallWithContext(ctx, notifName+".GetCapabilities", 0).Store(&caps)
	return caps, err
}

func (g godbus) Notify(ctx context.Context, replaces uint32, title, body string) (id uint32, err error) {
	hints := map[string]dbus.Variant{"urgency": dbus.MakeVariant(byte(1))}
	err = g.c.Object(notifName, notifPath).CallWithContext(ctx, notifName+".Notify", 0,
		"vmchamp", replaces, "", title, body, []string{}, hints, int32(-1)).Store(&id)
	return id, err
}

func (g godbus) Close() error { return g.c.Close() }

// onPty writes the notice as OSC 777 to the user's ssh login pty used
// last (loginPty): the outer terminal, below any tmux or herdr on the
// host, which would swallow it from a pane. One write that does not
// block: a stalled ssh drops it. It is the pty, or "" and why not.
func (d *Desktop) onPty(title, body string) (pty, why string) {
	p, dev, why := d.loginPty()
	if p == "" {
		return "", why
	}
	if err := d.writePty(p, dev, osc777(title, body)); err != nil {
		return "", fmt.Sprintf("writing to %s: %s", p, oneLine(err))
	}
	return p, ""
}

// loginPty is the user's ssh login pty on the host that was used last,
// and its device: of the processes that lead a session with a terminal
// and whose parent is sshd (sshd-session from OpenSSH 9.8), the
// pty (a /dev/pts/N of the user's) with the newest access time, which
// input sets (what w shows as IDLE). "" and why if none.
func (d *Desktop) loginPty() (path string, dev uint64, why string) {
	path, dev, _, why = d.loginSession()
	return path, dev, why
}

// loginSession is loginPty with the pid of the session's leader (the
// login shell).
func (d *Desktop) loginSession() (path string, dev uint64, leader string, why string) {
	const none = "no ssh login terminal of yours on the host"
	ents, err := os.ReadDir(d.proc)
	if err != nil {
		return "", 0, "", none + ": " + oneLine(err)
	}
	var best time.Time
	for _, e := range ents {
		pid := e.Name()
		if _, err := strconv.Atoi(pid); err != nil {
			continue
		}
		// Whose the process is does not matter: the pty must be the
		// user's.
		b, err := os.ReadFile(filepath.Join(d.proc, pid, "stat"))
		if err != nil {
			continue
		}
		// pid (comm) state ppid pgrp session tty_nr …; comm may hold
		// anything, ") " too: the last one ends it.
		i := bytes.LastIndex(b, []byte(") "))
		if i < 0 {
			continue
		}
		f := strings.Fields(string(b[i+2:]))
		if len(f) < 5 || f[3] != pid {
			continue
		}
		tty, err := strconv.ParseUint(f[4], 10, 32)
		if err != nil {
			continue
		}
		if _, err := strconv.Atoi(f[1]); err != nil {
			continue
		}
		comm, err := os.ReadFile(filepath.Join(d.proc, f[1], "comm"))
		if c := string(bytes.TrimSuffix(comm, []byte("\n"))); err != nil || c != "sshd" && c != "sshd-session" {
			continue
		}
		// The kernel's new_encode_dev; pty slaves are majors 136 to 143,
		// 256 minors each.
		major, minor := uint32(tty>>8)&0xfff, uint32(tty&0xff)|uint32(tty>>12)&0xfff00
		if major < 136 || major > 143 || minor > 255 {
			continue
		}
		// A container machine's processes are in the host's /proc, may
		// have the user's uid and a pty with the number of a host one:
		// only a leader in vmchamp's own pid and mount namespaces is a
		// login on the host.
		if !d.hostNS(pid) {
			continue
		}
		p := filepath.Join(d.pts, strconv.Itoa(int(major-136)*256+int(minor)))
		rdev := unix.Mkdev(major, minor)
		var pt unix.Stat_t
		if unix.Lstat(p, &pt) != nil || !d.isPty(&pt, rdev) {
			continue
		}
		if at := time.Unix(pt.Atim.Unix()); path == "" || at.After(best) {
			path, dev, leader, best = p, rdev, pid, at
		}
	}
	if path == "" {
		return "", 0, "", none
	}
	return path, dev, leader, ""
}

// hostNS tells whether process pid is in the pid and mount namespaces
// of vmchamp itself; not if either is unreadable.
func (d *Desktop) hostNS(pid string) bool {
	for _, ns := range []string{"pid", "mnt"} {
		own, err := os.Readlink(filepath.Join(d.proc, "self", "ns", ns))
		if err != nil {
			return false
		}
		its, err := os.Readlink(filepath.Join(d.proc, pid, "ns", ns))
		if err != nil || its != own {
			return false
		}
	}
	return true
}

// isPty tells whether st is the pty rdev, a character device of the
// user's. (The device alone decides; no file of the user's but the pty
// has its number.)
func (d *Desktop) isPty(st *unix.Stat_t, rdev uint64) bool {
	return st.Mode&unix.S_IFMT == unix.S_IFCHR && int(st.Uid) == d.uid && uint64(st.Rdev) == rdev
}

// writePty writes seq to the pty at p, device dev, in one write that
// does not block (EAGAIN: dropped), without making it a controlling
// terminal; the file opened must still be that pty of the user's.
func (d *Desktop) writePty(p string, dev uint64, seq string) error {
	fd, err := unix.Open(p, unix.O_WRONLY|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if !d.isPty(&st, dev) {
		return errors.New("not the terminal it was")
	}
	n, err := unix.Write(fd, []byte(seq))
	switch {
	case errors.Is(err, unix.EAGAIN):
		return errors.New("the terminal takes nothing now, dropped")
	case err != nil:
		return err
	case n < len(seq):
		return errors.New("written in part")
	}
	return nil
}
