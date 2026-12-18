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
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"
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
	if len(args) == 0 {
		return ErrUsage
	}
	var kb Keyboard
	switch args[0] {
	case "-h", "--help", "help":
		return ErrHelp
	case "session":
		return plasmaSessionExec(args[1:])
	case "follow":
		return plasmaFollow()
	case "paste":
		if len(args) != 1 {
			return ErrUsage
		}
		return plasmaPaste(plasmaStdin)
	case "start":
		switch {
		case len(args) == 3 && args[1] == "--keyboard":
			var err error
			if kb, err = ParseKeyboard(args[2]); err != nil {
				return err
			}
		case len(args) != 1:
			return ErrUsage
		}
	case "stop", "status":
		if len(args) != 1 {
			return ErrUsage
		}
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
	if kb.Layout != "" {
		// The session reads it at its start (plasmaSessionExec); an X
		// session takes it now as well (keyboardX).
		if err := writeKeyboard(runtimeDir(), kb); err != nil {
			return err
		}
	}
	if running && plasmaUp() {
		keyboardX(w, kb)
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
	if err := plasmaWait(w, unit, logPath); err != nil {
		return err
	}
	keyboardX(w, kb)
	return nil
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

// plasmaUp tells whether the session on the GPU screen takes
// connections: a Wayland compositor's socket (KWin, labwc, ...) or an X
// display other than the desktop's Xvnc (a socket left by one that died
// does not count).
func plasmaUp() bool { return waylandUp(runtimeDir()) || xDisplay(xSocketDir) != "" }

// waylandUp tells whether a Wayland socket (wayland-N) in dir takes
// connections. KWin takes the first free name, not always wayland-0
// (live test 2026-12-17: wayland-1).
func waylandUp(dir string) bool { return waylandSocket(dir) != "" }

// waylandSocket is the name of the first Wayland socket (wayland-N) in
// dir that takes connections, "" if none.
func waylandSocket(dir string) string {
	socks, _ := filepath.Glob(filepath.Join(dir, plasmaWayland+"[0-9]*"))
	for _, s := range socks {
		if strings.HasSuffix(s, ".lock") {
			continue
		}
		if c, err := net.DialTimeout("unix", s, time.Second); err == nil {
			c.Close()
			return filepath.Base(s)
		}
	}
	return ""
}

// xSocketDir is where X servers put their sockets (a var for tests).
var xSocketDir = "/tmp/.X11-unix"

// xDisplay is the X display (":1") of the lowest X server in dir that
// takes connections, not the desktop feature's Xvnc (DesktopDisplay);
// "" if none.
func xDisplay(dir string) string {
	socks, _ := filepath.Glob(filepath.Join(dir, "X[0-9]*"))
	best := -1
	for _, s := range socks {
		n, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(s), "X"))
		if err != nil || n == DesktopDisplay || (best >= 0 && n >= best) {
			continue
		}
		if c, err := net.DialTimeout("unix", s, time.Second); err == nil {
			c.Close()
			best = n
		}
	}
	if best < 0 {
		return ""
	}
	return ":" + strconv.Itoa(best)
}

// runtimeDir is the user's runtime dir (pam_systemd's).
func runtimeDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d
	}
	return "/run/user/" + strconv.Itoa(os.Getuid())
}

// plasmaSessionExec is the unit's ExecStart, as the user in the new
// logind session: the session's output into PlasmaLogName in the
// runtime dir (0600, new each start), the host's keyboard layout (start
// --keyboard) as XKB_DEFAULT_LAYOUT and _VARIANT (read by libxkbcommon
// in KWin, wlroots and others where the user configured none), then
// exec argv, or plasmaSession without one (a drop-in may run another
// session: ExecStart=... session labwc).
func plasmaSessionExec(argv []string) error {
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
	if kb, ok := readKeyboard(d); ok {
		os.Setenv("XKB_DEFAULT_LAYOUT", kb.Layout)
		if kb.Variant != "" {
			os.Setenv("XKB_DEFAULT_VARIANT", kb.Variant)
		} else {
			os.Unsetenv("XKB_DEFAULT_VARIANT")
		}
	}
	if len(argv) == 1 && argv[0] == labwcSessionArg {
		var err error
		if argv, err = labwcSession(d); err != nil {
			return err
		}
	}
	if len(argv) > 0 {
		startFollow() // KWin (the default) switches modes by itself
	}
	if len(argv) == 0 {
		for _, e := range plasmaEnv {
			k, v, _ := strings.Cut(e, "=")
			if os.Getenv(k) == "" {
				os.Setenv(k, v)
			}
		}
		argv = plasmaSession
		if _, err := os.Stat(argv[0]); err != nil {
			argv = argv[1:]
		}
	}
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	return syscall.Exec(path, argv, os.Environ())
}

// plasmaStdin is what paste reads (a seam for tests).
var plasmaStdin io.Reader = os.Stdin

// plasmaClipboard sets the session's clipboard (a seam for tests).
var plasmaClipboard = sessionClipboardSet

// plasmaPaste is vmchamp-plasma paste: stdin, valid UTF-8 of at most
// PlasmaPasteMax bytes, into the clipboard of the session on the GPU
// screen, whichever desktop it is (sessionClipboardSet).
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

// pasteTool is the program that sets the clipboard of the session on
// the GPU screen, with its environment: wl-copy for a Wayland session
// (a live wayland-N in the runtime dir: KWin, labwc, sway, ...), else
// xclip for an X session (the lowest X display but the desktop's Xvnc).
// By what the session is, not by which desktop.
func pasteTool(runtime, xdir, home string) (argv, env []string, err error) {
	if s := waylandSocket(runtime); s != "" {
		return []string{"wl-copy"}, []string{"XDG_RUNTIME_DIR=" + runtime, "WAYLAND_DISPLAY=" + s}, nil
	}
	if d := xDisplay(xdir); d != "" {
		env = []string{"DISPLAY=" + d}
		if a := filepath.Join(home, ".Xauthority"); home != "" {
			if _, err := os.Stat(a); err == nil {
				env = append(env, "XAUTHORITY="+a)
			}
		}
		return []string{"xclip", "-selection", "clipboard", "-i"}, env, nil
	}
	return nil, nil, errors.New("paste: no desktop session on the GPU screen (no Wayland socket in " + runtime + ", no X display)")
}

// pastePackage names the package that has a paste tool.
var pastePackage = map[string]string{"wl-copy": "wl-clipboard", "xclip": "xclip"}

// sessionClipboardSet puts text into the clipboard of the session on the
// GPU screen (pasteTool). The tool goes on in the background serving the
// text (wl-copy and xclip fork), in a session of its own so the ssh
// connection's end does not take it; its output goes to a file, not a
// pipe this process would wait on.
func sessionClipboardSet(text string) error {
	home, _ := os.UserHomeDir()
	argv, env, err := pasteTool(runtimeDir(), xSocketDir, home)
	if err != nil {
		return err
	}
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return fmt.Errorf("paste: %s is not installed (package %s)", argv[0], pastePackage[argv[0]])
	}
	log, err := os.CreateTemp(runtimeDir(), "vmchamp-paste-*.log")
	if err != nil {
		return fmt.Errorf("paste: %w", err)
	}
	defer os.Remove(log.Name())
	defer log.Close()
	c := exec.Command(path, argv[1:]...)
	c.Env = append(os.Environ(), env...)
	c.Stdin = strings.NewReader(text)
	c.Stdout, c.Stderr = log, log
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Run(); err != nil {
		b, _ := os.ReadFile(log.Name())
		return fmt.Errorf("paste: %s: %v: %s", argv[0], err, strings.TrimSpace(string(b)))
	}
	return nil
}

// keyboardX gives an X session on the GPU screen the keyboard layout kb
// at once (setxkbmap); a Wayland session took it at its start. Failing
// only says so: the keys still go.
func keyboardX(w io.Writer, kb Keyboard) {
	if kb.Layout == "" || waylandUp(runtimeDir()) {
		return
	}
	d := xDisplay(xSocketDir)
	if d == "" {
		return
	}
	args := []string{"-display", d, kb.Layout}
	if kb.Variant != "" {
		args = append(args, "-variant", kb.Variant)
	}
	if out, err := exec.Command("setxkbmap", args...).CombinedOutput(); err != nil {
		fmt.Fprintf(w, "warning: keyboard %s: setxkbmap: %v %s\n", kb, err, strings.TrimSpace(string(out)))
	}
}

// startFollow starts plasmaFollow beside the session (it ends with the
// session's process: Pdeathsig); without it the session runs as well.
func startFollow() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	c := exec.Command(exe, "internal", "guest", "plasma", "follow")
	c.Stdout, c.Stderr = os.Stderr, os.Stderr
	// No Pdeathsig: it fires when the forking OS thread ends, and the
	// exec into the session ends every thread but the exec'ing one (the
	// follower died at random). It ends by itself after the session.
	if c.Start() == nil {
		go c.Wait()
	}
}

// followWait: after a DRM hotplug the compositor probes the connector
// (the kernel's mode list gets the viewer's window size first); the
// follower looks for the new preferred mode this long.
const (
	followWait   = 5 * time.Second
	followSettle = 1500 * time.Millisecond
)

// plasmaFollow is the session's mode follower: the viewer's window size
// reaches the guest as a new preferred mode of the virtio-gpu connector
// (a hotplug). KWin switches to it by itself; wlroots compositors
// (labwc, sway) keep their old mode list and X its mode (only sessions
// of a drop-in run it: startFollow). So on every DRM change event it
// sets the connector's new preferred mode: wlr-randr --custom-mode for
// a Wayland session, xrandr --auto for an X session.
func plasmaFollow() error {
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, syscall.NETLINK_KOBJECT_UEVENT)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	if err := syscall.Bind(fd, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK, Groups: 1}); err != nil {
		return err
	}
	// It ends when the session does (its parent, the helper exec'd into
	// the compositor): every 2 s a look whether it was reparented.
	ppid := os.Getppid()
	tv := syscall.Timeval{Sec: 2}
	if err := syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv); err != nil {
		return err
	}
	// Once at the start, when the session is up: the mode the compositor
	// took at its start may lack the refresh the viewer gave QEMU since
	// (a custom mode without one runs at 60 Hz, and the guest's page
	// flips follow the mode).
	last := map[string]string{}
	for end := time.Now().Add(followStartWait); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if waylandSocket(runtimeDir()) != "" || xDisplay(xSocketDir) != "" {
			time.Sleep(time.Second)
			followMode(last)
			break
		}
	}
	buf := make([]byte, 8192)
	for {
		if os.Getppid() != ppid {
			return nil
		}
		n, _, err := syscall.Recvfrom(fd, buf, 0)
		if err != nil {
			if err == syscall.EINTR || err == syscall.EAGAIN {
				continue
			}
			return err
		}
		if drmChange(buf[:n]) {
			followMode(last)
		}
	}
}

// drmChange tells whether a kernel uevent is a DRM device's change
// (ACTION=change, SUBSYSTEM=drm: a hotplug).
func drmChange(ev []byte) bool {
	var change, drm bool
	for _, f := range bytes.Split(ev, []byte{0}) {
		switch string(f) {
		case "ACTION=change":
			change = true
		case "SUBSYSTEM=drm":
			drm = true
		}
	}
	return change && drm
}

const followStartWait = 15 * time.Second

// drmSysDir is where the connectors are (a var for tests).
var drmSysDir = "/sys/class/drm"

// connectedOutputs are the names of the connected DRM connectors
// ("Virtual-1", as compositors and X name them).
func connectedOutputs(dir string) []string {
	ms, _ := filepath.Glob(filepath.Join(dir, "card[0-9]*-*", "status"))
	var outs []string
	for _, m := range ms {
		b, err := os.ReadFile(m)
		if err != nil || strings.TrimSpace(string(b)) != "connected" {
			continue
		}
		name := filepath.Base(filepath.Dir(m))
		if _, o, ok := strings.Cut(name, "-"); ok {
			outs = append(outs, o)
		}
	}
	return outs
}

var modeRE = regexp.MustCompile(`^[0-9]{2,5}x[0-9]{2,5}$`)

// preferredMode is the first mode of connector out ("1280x720"), the
// preferred one; "" if none.
func preferredMode(dir, out string) string {
	ms, _ := filepath.Glob(filepath.Join(dir, "card[0-9]*-"+out, "modes"))
	for _, m := range ms {
		b, err := os.ReadFile(m)
		if err != nil {
			continue
		}
		l, _, _ := strings.Cut(string(b), "\n")
		if l = strings.TrimSpace(l); modeRE.MatchString(l) {
			return l
		}
	}
	return ""
}

// followMode sets each connected output whose preferred mode changed
// from last to it, in the session that runs (Wayland before X). The
// hotplug comes before virtio-gpu's new modes and EDID are read (they
// show up in sysfs a little later, without another event): so it looks
// again every 100 ms until nothing changed for followSettle (at most
// followWait), and takes each new value, the refresh too.
func followMode(last map[string]string) {
	start := time.Now()
	quiet := start
	for {
		for _, o := range connectedOutputs(drmSysDir) {
			m := preferredMode(drmSysDir, o)
			if m == "" {
				continue
			}
			hz := edidRefresh(drmSysDir, o, m)
			if hz == "" && time.Since(start) < followWait-200*time.Millisecond {
				quiet = time.Now() /* the EDID is not the new mode's yet: wait (no mode without its refresh, which would be 60 Hz) */
				continue
			}
			if m += hz; m == last[o] {
				continue
			}
			last[o] = m
			setMode(o, m)
			quiet = time.Now()
		}
		if now := time.Now(); now.Sub(quiet) > followSettle || now.Sub(start) > followWait {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// edidRefresh is "@HZ" ("@59.960") of mode m ("1280x720") from the
// first detailed timing of connector out's EDID, which QEMU writes with
// the host monitor's refresh rate; "" when it is not m. Without it
// wlr-randr's custom mode has no refresh and wlroots paces wrongly.
func edidRefresh(dir, out, m string) string {
	es, _ := filepath.Glob(filepath.Join(dir, "card[0-9]*-"+out, "edid"))
	for _, e := range es {
		if b, err := os.ReadFile(e); err == nil {
			return dtdRefresh(b, m)
		}
	}
	return ""
}

func dtdRefresh(b []byte, m string) string {
	// The detailed timings of the base block, then the DisplayID
	// extension (block 2) that QEMU writes instead when the pixel clock
	// does not fit a DTD (655.35 MHz: 1920x1080 at 240 Hz).
	for off := 54; off+18 <= 126 && off+18 <= len(b); off += 18 {
		d := b[off : off+18]
		clk := int(d[0]) | int(d[1])<<8 // 10 kHz
		if clk == 0 {
			continue // not a timing
		}
		ha := int(d[2]) | int(d[4]>>4)<<8
		hb := int(d[3]) | int(d[4]&0xf)<<8
		va := int(d[5]) | int(d[7]>>4)<<8
		vb := int(d[6]) | int(d[7]&0xf)<<8
		if hz := refreshOf(clk, ha, hb, va, vb, m); hz != "" {
			return hz
		}
	}
	if len(b) >= 384 && b[256] == 0x70 && b[261] == 0x03 {
		d := b[256:]
		le := func(i int) int { return int(d[i]) | int(d[i+1])<<8 }
		clk := int(d[8]) | int(d[9])<<8 | int(d[10])<<16
		return refreshOf(clk, le(12)+1, le(14)+1, le(20)+1, le(22)+1, m)
	}
	return ""
}

// refreshOf is "@HZ" of a timing (clock in 10 kHz, active and blank
// pixels) when its size is m, else "".
func refreshOf(clk, ha, hb, va, vb int, m string) string {
	if clk == 0 || fmt.Sprintf("%dx%d", ha, va) != m {
		return ""
	}
	hz := float64(clk) * 10000 / float64((ha+hb)*(va+vb))
	if hz < 1 || hz > 1000 {
		return ""
	}
	return fmt.Sprintf("@%.3f", hz)
}

// setMode switches output o to mode m ("1280x720", "1280x720@59.960").
func setMode(o, m string) {
	var c *exec.Cmd
	if s := waylandSocket(runtimeDir()); s != "" {
		if strings.Contains(m, "@") {
			m += "Hz"
		}
		c = exec.Command("wlr-randr", "--output", o, "--custom-mode", m)
		c.Env = append(os.Environ(), "WAYLAND_DISPLAY="+s)
	} else if d := xDisplay(xSocketDir); d != "" {
		c = exec.Command("xrandr", "-d", d, "--output", o, "--auto")
	} else {
		return
	}
	out, err := c.CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "vmchamp follow: %s: %v %s\n", c.Args[0], err, strings.TrimSpace(string(out)))
		return
	}
	fmt.Fprintf(os.Stderr, "vmchamp follow: %s %s\n", o, m)
}

// nativeGPU tells whether the virtio-gpu at render node dev has a DRM
// native context (gpu native): context init and the capset DRM (6).
func nativeGPU(dev string) bool {
	f, err := os.OpenFile(dev, os.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	param := func(p uint64) (uint64, bool) {
		var v uint64
		arg := [2]uint64{p, uint64(uintptr(unsafe.Pointer(&v)))}
		_, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), drmIoctlVirtgpuGetparam, uintptr(unsafe.Pointer(&arg)))
		return v, e == 0
	}
	ci, ok := param(virtgpuParamContextInit)
	if !ok || ci == 0 {
		return false
	}
	caps, ok := param(virtgpuParamSupportedCapsetIDs)
	return ok && caps&(1<<virtioGPUCapsetDRM) != 0
}

// virtgpu_drm.h: DRM_IOWR(DRM_COMMAND_BASE + DRM_VIRTGPU_GETPARAM,
// struct drm_virtgpu_getparam {u64 param; u64 value (a pointer)}).
const (
	drmIoctlVirtgpuGetparam        = 0xC0106443
	virtgpuParamContextInit        = 6
	virtgpuParamSupportedCapsetIDs = 7
	virtioGPUCapsetDRM             = 6
)

// labwcSession is the feature labwc's session (session --labwc): its
// configuration (Labwc, the wallpaper beside it) in the runtime dir rt,
// then labwc on it; the user's own ~/.config/labwc instead, if any.
func labwcSession(rt string) ([]string, error) {
	// The pointer drawn into the frame: with a native context GPU (gpu
	// native) labwc's cursor plane does not reach the viewer, the pointer
	// is invisible (user test 2026-12-18, AMD; KWin's does). gpu soft is
	// not told apart (it has a render node too): the frame's pointer for
	// both.
	if os.Getenv("WLR_NO_HARDWARE_CURSORS") == "" {
		os.Setenv("WLR_NO_HARDWARE_CURSORS", "1")
	}
	// Without a native context GPU, GL is llvmpipe in the guest: labwc
	// composes with pixman instead, cheaper and smoother (workvm,
	// 2026-12-18: guest CPU -25 %, more frames). WLR_RENDERER in a unit
	// drop-in wins.
	if os.Getenv("WLR_RENDERER") == "" && !nativeGPU("/dev/dri/renderD128") {
		os.Setenv("WLR_RENDERER", "pixman")
	}
	if home, err := os.UserHomeDir(); err == nil {
		if fi, err := os.Stat(filepath.Join(home, ".config", "labwc")); err == nil && fi.IsDir() {
			return []string{"labwc"}, nil
		}
	}
	dir := filepath.Join(rt, labwcDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	wall := filepath.Join(dir, "wallpaper.jpg")
	if err := os.WriteFile(wall, desktopWallpaper, 0o600); err != nil {
		return nil, err
	}
	if err := Labwc(dir, wall); err != nil {
		return nil, err
	}
	return []string{"labwc", "-C", dir}, nil
}
