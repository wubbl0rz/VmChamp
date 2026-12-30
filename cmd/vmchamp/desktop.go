package main

// vmchamp start --desktop: the desktop of a machine with the feature
// desktop (vmchamp-desktop in the machine, guest.Desktop) in a VNC
// viewer on the host. Unix sockets end to end, no TCP port anywhere:
// Xvnc on a 0600 socket in the machine, ssh -L from a 0600 socket of
// the host's (in a 0700 dir), the viewer on that socket. The viewer
// runs in a helper of its own (internal desktop-view, its own session),
// so start can exec ssh: closing the window keeps the shell and the
// other way round; the desktop keeps running in the machine until the
// machine stops (or vmchamp-desktop stop).

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/hostproc"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// startDesktop (--desktop): open the machine's desktop in a viewer too.
// startNoViewer (--no-viewer): with --desktop, only the forward, held
// until Ctrl+C, no viewer and no ssh session.
var startDesktop, startNoViewer bool

// desktopFeature is the feature that gives a machine its desktop.
const desktopFeature = engine.DesktopFeature

// desktopViewerArgs are the viewer's arguments for the desktop at sock,
// title the window's (the machine's name). Ours (own, vmchamp-gpuview
// --vnc): the host's text goes in only on a paste key (Ctrl+V, Shift+
// Insert) and what the machine copies sets the host's clipboard, never
// its PRIMARY (what a middle click pastes); with clipboard=no (clipOff)
// neither, as with vm machines and vmchamp-copy. A vncviewer: the same
// for PRIMARY, with clipOff the machine does not set the host's
// clipboard. No security type but None either way: a machine cannot make
// the viewer ask the user for a password. macOS has no PRIMARY, and its
// vncviewer ends at once on an option it does not know.
func desktopViewerArgs(own, clipOff bool, title, sock string) []string {
	if own {
		args := []string{"--vnc", sock, "--title", title}
		if clipOff {
			args = append(args, "--no-clipboard")
		}
		return args
	}
	args := []string{"-SecurityTypes=None"}
	if runtime.GOOS != "darwin" {
		args = append(args, "-SendPrimary=0", "-SetPrimary=0")
	}
	if clipOff {
		args = append(args, "-AcceptClipboard=0")
	}
	return append(args, sock)
}

// desktopClipOff tells whether p's settings say clipboard=no; settings
// it cannot read count as no.
func desktopClipOff(p *project.Project) bool {
	path, err := p.SettingsFile()
	if err != nil {
		return true
	}
	return clipOffAt(path)
}

// desktopViewer finds the viewer (engine.ViewerTool) and whether it is
// ours; tests replace it.
var desktopViewer = func() (string, bool, error) {
	path, _, own, err := engine.ViewerTool()
	return path, own, err
}

// checkDesktopFlags refuses --no-viewer without --desktop.
func checkDesktopFlags(cmd string) {
	if startNoViewer && !startDesktop {
		commandError(cmd, "--no-viewer goes with --desktop")
	}
}

// checkDesktop runs before anything starts: the machine's settings have
// the feature desktop, and unless --no-viewer the host has a display and
// a viewer. opt names the machine for the fix (hereOpt).
func checkDesktop(p *project.Project, s *settings.Settings, opt string) error {
	if !startDesktop {
		return nil
	}
	if s.GPU != "" {
		return checkGPUDesktop(p, s, opt)
	}
	if !slices.Contains(s.FeatureNames(), desktopFeature) {
		return fmt.Errorf("%s has no desktop: %s", p.Name, ui.Cyan("vmchamp features add"+opt+" "+desktopFeature))
	}
	if startNoViewer {
		return nil
	}
	if engine.ScreenMachine(s.Backend) {
		// Its desktop is on its own screen (desktopscreen.go). A Linux
		// without Xorg for it falls back to Xvnc, which then wants the
		// VNC viewer.
		_, err := desktopGPUView()
		return err
	}
	if !hostHasDisplay() {
		return fmt.Errorf("no display on this host for the viewer (DISPLAY and WAYLAND_DISPLAY are unset): %s forwards the desktop for a viewer elsewhere",
			ui.Cyan("--desktop --no-viewer"))
	}
	if _, _, err := desktopViewer(); err != nil {
		return err
	}
	return nil
}

// sshMachine runs command in the machine over ssh (vmchamp's entry
// conf, host alias), stdin from in, stdout to out, stderr to ours.
func sshMachine(ctx context.Context, conf, alias, command string, in io.Reader, out io.Writer) error {
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		return err
	}
	c := exec.CommandContext(ctx, ssh, "-F", conf, "-o", "BatchMode=yes", alias, command)
	c.Stdin, c.Stdout, c.Stderr = in, out, os.Stderr
	return c.Run()
}

// startMachineDesktop starts the desktop in the machine (nothing if it
// runs) and returns the path of its VNC socket there.
func startMachineDesktop(ctx context.Context, conf, alias string) (string, error) {
	var out strings.Builder
	cmd := guest.DesktopCommand + " start >&2 && " + guest.DesktopCommand + " socket"
	if err := sshMachine(ctx, conf, alias, cmd, nil, &out); err != nil {
		return "", fmt.Errorf("starting the desktop in %s: %w", alias, err)
	}
	return machineSocket(out.String())
}

// machineSocketRE is what a machine's desktop socket path may be made
// of: no space, colon, $, %, ~ or braces, nothing ssh's -L would expand
// (${VAR}, %u, …) with the host's values and send to the machine.
var machineSocketRE = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)

// machineSocket is the socket path vmchamp-desktop socket printed: one
// absolute path of plain characters, no "..", ending in
// guest.DesktopSocketName; nothing ssh could read as an option or expand.
func machineSocket(out string) (string, error) {
	s := strings.TrimSuffix(out, "\n")
	if !machineSocketRE.MatchString(s) || len(s) > 100 || filepath.Base(s) != guest.DesktopSocketName ||
		slices.Contains(strings.Split(s, "/"), "..") {
		return "", fmt.Errorf("the desktop socket %q of the machine is no path", s)
	}
	return s, nil
}

// desktopUserRunDir is the user's runtime dir without XDG_RUNTIME_DIR
// (engine's: logind's on Linux, short enough for sockets on macOS, where
// the temp dir is long); tests change it.
var desktopUserRunDir = engine.UserRunDir

// desktopSocketDir is the host's dir for desktop forwards: vmchamp/desktop
// in the runtime dir (XDG_RUNTIME_DIR, else desktopUserRunDir), else in the temp
// dir by uid. Every dir from the base down is the user's, not a link, and
// no one else may enter it: made 0700 if missing, refused if another's.
func desktopSocketDir() (string, error) {
	var base string
	var parts []string
	for _, x := range []string{os.Getenv("XDG_RUNTIME_DIR"), desktopUserRunDir()} {
		if !filepath.IsAbs(x) {
			continue
		}
		if fi, err := os.Lstat(x); err == nil && fi.IsDir() && ownedByUser(fi) == nil {
			base = x
			break
		}
	}
	if base == "" {
		base = os.TempDir()
		parts = append(parts, "vmchamp-"+strconv.Itoa(os.Getuid()))
	}
	dir := base
	for _, part := range append(parts, "vmchamp", "desktop") {
		dir = filepath.Join(dir, part)
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		if err := privateDir(dir); err != nil {
			return "", fmt.Errorf("%s: %w", dir, err)
		}
	}
	return dir, nil
}

// privateDir checks that dir is a directory (not a link) of the user's,
// and makes it 0700 if others may enter it.
func privateDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return errors.New("not a directory")
	}
	if err := ownedByUser(fi); err != nil {
		return err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return os.Chmod(dir, 0o700)
	}
	return nil
}

// hostDesktopSocket is a new socket path for name's forward: one per
// forward, so two viewers of one machine do not clash.
func hostDesktopSocket(name string) (string, error) {
	dir, err := desktopSocketDir()
	if err != nil {
		return "", err
	}
	return desktopSocketIn(dir, name, os.Getpid())
}

// maxSocketPath is the longest path a Unix socket can have: sun_path but
// its NUL (macOS 103, Linux 107).
const maxSocketPath = len(syscall.RawSockaddrUnix{}.Path) - 1

// desktopSocketIn is NAME-PID.sock in dir, with the end of name cut off
// where the path is too long for a socket (macOS's temp dir is long
// itself); the pid alone makes it unique.
func desktopSocketIn(dir, name string, pid int) (string, error) {
	end := "-" + strconv.Itoa(pid) + ".sock"
	room := maxSocketPath - len(dir) - len("/") - len(end)
	if room < 1 {
		return "", fmt.Errorf("the desktop socket dir %s is too long for unix sockets; set XDG_RUNTIME_DIR to a shorter one", dir)
	}
	if len(name) > room {
		name = name[:room]
	}
	return filepath.Join(dir, name+end), nil
}

// desktopForwardArgs are ssh's arguments for the forward from the host's
// socket to the machine's: sockets only (0600 by StreamLocalBindMask), a
// failed forward ends ssh.
func desktopForwardArgs(conf, alias, hostSock, machineSock string) []string {
	return []string{"-F", conf, "-o", "BatchMode=yes", "-o", "ExitOnForwardFailure=yes",
		"-o", "StreamLocalBindMask=0177", "-o", "StreamLocalBindUnlink=yes",
		"-N", "-L", hostSock + ":" + machineSock, alias}
}

// desktopForward is a running ssh forward; done gets its end once.
type desktopForward struct {
	cmd  *exec.Cmd
	sock string
	done chan error
}

// startForward forwards hostSock to machineSock and waits (10 s at most)
// until the socket is there.
func startForward(ctx context.Context, conf, alias, hostSock, machineSock string, stderr io.Writer) (*desktopForward, error) {
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		return nil, err
	}
	c := exec.Command(ssh, desktopForwardArgs(conf, alias, hostSock, machineSock)...)
	c.Stderr = stderr
	if err := c.Start(); err != nil {
		return nil, err
	}
	f := &desktopForward{cmd: c, sock: hostSock, done: make(chan error, 1)}
	go func() { f.done <- c.Wait() }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if fi, err := os.Lstat(hostSock); err == nil && fi.Mode().Type() == fs.ModeSocket {
			// ssh's own: not one another user put there.
			if err := ownedByUser(fi); err != nil {
				f.stop()
				return nil, fmt.Errorf("the desktop's socket %s: %w", hostSock, err)
			}
			return f, nil
		}
		select {
		case err := <-f.done:
			f.done <- err
			f.stop()
			return nil, fmt.Errorf("the desktop's forward ended: %v", err)
		case <-ctx.Done():
			f.stop()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			f.stop()
			return nil, errors.New("the desktop's forward did not come up in 10 s")
		}
	}
}

// stop ends the forward and removes its socket.
func (f *desktopForward) stop() {
	_ = f.cmd.Process.Kill()
	err := <-f.done
	f.done <- err
	os.Remove(f.sock)
}

// openDesktop is start --desktop once the machine is ready: the desktop
// in the machine, then the helper with the forward and the viewer (it
// returns once the viewer runs), or with --no-viewer the forward, which
// desktopHold then holds until Ctrl+C.
func openDesktop(ctx context.Context, conf string, p *project.Project) error {
	alias := thisSetup().Alias(p.Name)
	if sock := engine.DisplaySocket(p.VM()); sock != "" {
		on, err := startScreenDesktop(ctx, conf, alias)
		if err != nil {
			return err
		}
		if on {
			return openScreenDesktop(ctx, conf, alias, sock, p)
		}
	}
	machineSock, err := startMachineDesktop(ctx, conf, alias)
	if err != nil {
		return err
	}
	setDesktopLayout(ctx, conf, alias)
	hostSock, err := hostDesktopSocket(p.Name)
	if err != nil {
		return err
	}
	if !startNoViewer {
		return spawnDesktopView(p.Name, conf, alias, hostSock, machineSock, desktopClipOff(p))
	}
	f, err := startForward(ctx, conf, alias, hostSock, machineSock, os.Stderr)
	if err != nil {
		return err
	}
	fmt.Printf("%s  desktop at %s %s %s\n", ui.Bold(p.Name), ui.Cyan(hostSock), ui.Dim("·"),
		ui.Dim("for a VNC viewer (vncviewer "+hostSock+"); Ctrl+C ends the forward"))
	desktopHold = func() error {
		defer f.stop()
		return f.hold(ctx)
	}
	return nil
}

// desktopOpen is openDesktop; tests replace it. desktopHold, set by
// openDesktop with --no-viewer, holds the forward after start.
var (
	desktopOpen = openDesktop
	desktopHold func() error
)

// hold waits until ctx ends (nil) or the forward does (an error).
func (f *desktopForward) hold(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return nil
	case err := <-f.done:
		f.done <- err
		return fmt.Errorf("the desktop's forward ended: %v", err)
	}
}

// viewerGrace is how long the viewer must run on goos to count as running:
// on macOS a second, as for a vm machine's screen (desktopscreen.go): a
// window needs the user's GUI session, which a start over ssh lacks, and
// macOS has no DISPLAY to check first (hostHasDisplay). Elsewhere none:
// the desktop opens at once, a later end is in the log.
func viewerGrace(goos string) time.Duration {
	if goos == "darwin" {
		return time.Second
	}
	return 0
}

// startViewer starts v and returns once it has run for grace, or has ended
// well before (its window closed at once); done gets its end. One that
// failed before is an error with the end of logPath, which v writes to.
func startViewer(v *exec.Cmd, logPath string, grace time.Duration) (done chan error, err error) {
	name := filepath.Base(v.Path)
	hostproc.InheritNothing()
	if err := v.Start(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	done = make(chan error, 1)
	go func() { done <- v.Wait() }()
	if grace <= 0 {
		return done, nil
	}
	select {
	case err := <-done:
		if err != nil {
			return nil, fmt.Errorf("%s ended at once: %w%s", name, err, logTail(logPath))
		}
		done <- nil
	case <-time.After(grace):
	}
	return done, nil
}

// logTail is the last lines of the log at path, each on a line of its own
// and indented, without control characters; "" if there are none.
func logTail(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var lines []string
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsPrint(r) {
				return r
			}
			return -1
		}, line))
		if line != "" {
			lines = append(lines, "\n  "+line)
		}
	}
	return strings.Join(lines[max(0, len(lines)-5):], "")
}

// desktopReady is what the helper writes on its stdout once the viewer
// runs; anything else is the error that stopped it.
const desktopReady = "ready"

// spawnDesktopView starts internal desktop-view in a session of its own
// and waits until it says the viewer runs (or why not).
func spawnDesktopView(name, conf, alias, hostSock, machineSock string, clipOff bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	logPath := strings.TrimSuffix(hostSock, ".sock") + ".log"
	log, err := openDesktopLog(logPath)
	if err != nil {
		w.Close()
		return err
	}
	defer log.Close()
	c := exec.Command(exe, "internal", "desktop-view", "--no-clipboard="+strconv.FormatBool(clipOff), "--title="+name, conf, alias, hostSock, machineSock)
	c.Stdout, c.Stderr = w, log
	c.SysProcAttr = detachedProc()
	hostproc.InheritNothing()
	err = c.Start()
	w.Close()
	if err != nil {
		return err
	}
	_ = c.Process.Release()
	// The helper closes its end once the viewer runs, or ends.
	_ = r.SetReadDeadline(time.Now().Add(30 * time.Second))
	got, _ := io.ReadAll(bufio.NewReader(r))
	if msg := strings.TrimSpace(string(got)); msg != desktopReady {
		if msg == "" {
			msg = "it said nothing (" + logPath + ")"
		}
		return fmt.Errorf("the desktop's viewer: %s", msg)
	}
	return nil
}

// openDesktopLog makes the helper's log anew: never through a link, never
// one already there (one left by an earlier pid is removed first).
func openDesktopLog(path string) (*os.File, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
}

// runDesktopView is internal desktop-view [--no-clipboard] [--title NAME]
// CONF ALIAS HOSTSOCK MACHINESOCK: the forward and the viewer on its
// socket, until the viewer ends; --no-clipboard: clipboard=no
// (desktopViewerArgs); --title: the window's.
func runDesktopView(ctx context.Context, args []string) error {
	fl := newFlags("internal desktop-view")
	noClip := fl.Bool("no-clipboard", false, "clipboard=no: no text between host and machine")
	title := fl.String("title", "vmchamp", "the window's title")
	parseFlags(fl, args)
	if fl.NArg() != 4 {
		commandError(fl.Name(), "want CONF ALIAS HOSTSOCK MACHINESOCK")
	}
	conf, alias, hostSock, machineSock := fl.Arg(0), fl.Arg(1), fl.Arg(2), fl.Arg(3)
	report := func(msg string) {
		fmt.Fprintln(os.Stdout, msg)
		os.Stdout.Close()
	}
	viewer, own, err := desktopViewer()
	if err != nil {
		report(err.Error())
		return err
	}
	f, err := startForward(ctx, conf, alias, hostSock, machineSock, os.Stderr)
	if err != nil {
		report(err.Error())
		return err
	}
	defer f.stop()
	v := exec.Command(viewer, desktopViewerArgs(own, *noClip, *title, hostSock)...)
	v.Stdout, v.Stderr = os.Stderr, os.Stderr
	logPath := strings.TrimSuffix(hostSock, ".sock") + ".log"
	done, err := startViewer(v, logPath, viewerGrace(runtime.GOOS))
	if err != nil {
		report(err.Error())
		return err
	}
	report(desktopReady)
	err = <-done
	if ctx.Err() == nil && err != nil {
		return fmt.Errorf("the viewer: %w", err)
	}
	// All went well: its log (spawnDesktopView's) is not needed.
	os.Remove(logPath)
	return nil
}

// unattendedDesktopOut is the line unattended desktop prints once the
// forward is up. Fields are only ever added, never renamed or removed.
type unattendedDesktopOut struct {
	Machine string `json:"machine"`          // the project's machine name
	Running bool   `json:"running"`          // the desktop runs in the machine
	Socket  string `json:"socket,omitempty"` // the host's VNC socket, while this command runs
	Display string `json:"display"`          // the X display in the machine, for DISPLAY
}

// unattendedDesktop is unattended desktop [-m NAME|DIR] [--stop]: starts
// the desktop in the running machine and holds a forward to it until
// SIGTERM or SIGINT, printing one JSON line once it is up; --stop ends
// the desktop. Never opens a viewer, never asks.
func unattendedDesktop(ctx context.Context, args []string) error {
	fl := newFlags("unattended desktop")
	stop := fl.Bool("stop", false, "stop the machine desktop")
	p, home, err := load(ctx, fl, args)
	if err != nil {
		return err
	}
	conf, err := runningDesktopMachine(ctx, p, home)
	if err != nil {
		return err
	}
	alias := thisSetup().Alias(p.Name)
	out := unattendedDesktopOut{Machine: p.Name, Display: ":" + strconv.Itoa(guest.DesktopDisplay)}
	enc := json.NewEncoder(os.Stdout)
	if *stop {
		if err := sshMachine(ctx, conf, alias, guest.DesktopCommand+" stop >&2", nil, io.Discard); err != nil {
			return fmt.Errorf("stopping the desktop in %s: %w", p.Name, err)
		}
		return enc.Encode(out)
	}
	machineSock, err := startMachineDesktop(ctx, conf, alias)
	if err != nil {
		return err
	}
	hostSock, err := hostDesktopSocket(p.Name)
	if err != nil {
		return err
	}
	f, err := startForward(ctx, conf, alias, hostSock, machineSock, os.Stderr)
	if err != nil {
		return err
	}
	defer f.stop()
	out.Running, out.Socket = true, hostSock
	if err := enc.Encode(out); err != nil {
		return err
	}
	return f.hold(ctx)
}

// unattendedDesktopFeature refuses a machine made without the feature
// desktop (features: its features). The GPU desktop (desktop-gpu) has no
// VNC socket to hand on: it shows only in the viewer of vmchamp.
func unattendedDesktopFeature(name, opt string, features []string) error {
	switch {
	case slices.Contains(features, desktopFeature):
		return nil
	case slices.Contains(features, gpuDesktopFeature):
		return fmt.Errorf("%s has the GPU desktop (feature %s), which shows only in the viewer of vmchamp: vmchamp start%s -d --desktop", name, gpuDesktopFeature, opt)
	}
	return fmt.Errorf("%s has no desktop: vmchamp features add%s %s, then vmchamp start%s -d", name, opt, desktopFeature, opt)
}

// runningDesktopMachine checks that p's machine runs, was made with the
// feature desktop and has its ssh entry, and returns the entry.
func runningDesktopMachine(ctx context.Context, p *project.Project, home string) (string, error) {
	_, _, m, err := statusMachine(ctx, p, nil)
	if err != nil {
		return "", err
	}
	opt := hereOpt(p)
	if m == nil || !m.Running() {
		return "", fmt.Errorf("%s does not run: vmchamp start%s -d", p.Name, opt)
	}
	if err := unattendedDesktopFeature(p.Name, opt, strings.Split(m.Labels[engine.SettingLabel("features")], ",")); err != nil {
		return "", err
	}
	conf := sshConfigPath(home, p.Name)
	if _, err := os.Stat(conf); err != nil {
		return "", fmt.Errorf("%s has no ssh entry: vmchamp start%s -d", p.Name, opt)
	}
	return conf, nil
}
