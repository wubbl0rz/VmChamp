package main

// vmchamp start --desktop on a GPU machine (setting gpu): the machine's
// own screen, a virtio-gpu with the host's GPU behind it, in vmchamp's
// viewer (vmchamp-gpuview). No VNC and no ssh forward: QEMU's D-Bus
// display hands the viewer the guest's frames as dmabufs over a socket
// pair vmchamp gives both ends of (engine.GPUAttach); keyboard and mouse
// go back the same way. Closing the window ends the viewer only; the
// machine and its desktop keep running, and the next start --desktop
// attaches again.

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// gpuDesktopFeature gives a GPU machine its desktop on its own screen.
const gpuDesktopFeature = guest.PlasmaFeature

// gpuViewerFd is the display socket's fd in the viewer (its first ExtraFile).
const gpuViewerFd = 3

// gpuViewer finds vmchamp-gpuview (engine.GPUViewTool); tests replace it.
var gpuViewer = func() (string, error) {
	path, _, err := engine.GPUViewTool()
	return path, err
}

// gpuViewerArgs are the viewer's arguments: the display socket's fd, the
// window title (the machine's name) and paste, the command that puts its
// stdin into the machine's clipboard (one --paste per word; none: the
// viewer pastes nothing from the host).
func gpuViewerArgs(title string, paste, copy []string) []string {
	args := []string{"--fd", strconv.Itoa(gpuViewerFd), "--title", title}
	for _, a := range paste {
		args = append(args, "--paste", a)
	}
	for _, a := range copy {
		args = append(args, "--copy", a)
	}
	return args
}

// gpuCopyCommand is the viewer's copy command for p (internal
// gpu-copy), none with clipboard=no: the machine's copies, as frames
// (guest.WriteCopyFrame) on its stdout.
func gpuCopyCommand(p *project.Project, conf, alias string) []string {
	cmd := gpuPasteCommand(p, conf, alias)
	if cmd == nil {
		return nil
	}
	cmd[2] = "gpu-copy"
	return cmd
}

// gpuCopyRetry: how long internal gpu-copy waits before it asks again
// when the machine's watch ended (the session restarts, the machine
// stops): from the first to the last, doubling.
var gpuCopyRetry = [2]time.Duration{2 * time.Second, 30 * time.Second}

// gpuCopySSH runs the watch in the machine (sshMachine), gpuCopyStdout
// gets the frames; tests replace both.
var (
	gpuCopySSH              = sshMachine
	gpuCopyStdout io.Writer = os.Stdout
)

// gpuCopyParentGone tells whether the viewer that started internal
// gpu-copy ended (its parent changed); tests replace it.
var gpuCopyParentGone = func(ppid int) bool { return os.Getppid() != ppid }

// runGPUCopy is internal gpu-copy SETTINGS CONF ALIAS, which the GPU
// viewer runs while it is open: vmchamp-plasma watch in the machine, each
// copy there (UTF-8 text, at most guest.PlasmaPasteMax bytes) as a frame
// on stdout, for the viewer, which sets the host's clipboard only while
// its window has the focus. Nothing passes with clipboard=no (read again
// for each copy). It asks again when the watch ends, and ends with the
// viewer.
func runGPUCopy(ctx context.Context, args []string) error {
	fl := newFlags("internal gpu-copy")
	parseFlags(fl, args)
	if fl.NArg() != 3 {
		commandError(fl.Name(), "want SETTINGS CONF ALIAS")
	}
	// The viewer ends it with SIGTERM: the ssh ends with it (the context).
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ppid := os.Getppid()
	go func() {
		for ctx.Err() == nil {
			if gpuCopyParentGone(ppid) {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	}()
	wait := gpuCopyRetry[0]
	allow := bridge.CopyLimit()
	for ctx.Err() == nil {
		if _, err := os.Stat(fl.Arg(0)); err != nil || clipOffAt(fl.Arg(0)) {
			return nil
		}
		pr, pw := io.Pipe()
		done := make(chan error, 1)
		go func() {
			err := gpuCopySSH(ctx, fl.Arg(1), fl.Arg(2), guest.PlasmaCommand+" watch", nil, pw)
			pw.CloseWithError(io.EOF)
			done <- err
		}()
		got, err := gpuCopyRelay(bufio.NewReader(pr), gpuCopyStdout, os.Stderr, fl.Arg(0), allow)
		pr.CloseWithError(io.ErrClosedPipe)
		<-done
		if err != nil {
			return err // the viewer is gone
		}
		if got {
			wait = gpuCopyRetry[0]
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(2*wait, gpuCopyRetry[1])
	}
	return nil
}

// gpuCopyRelay passes the machine's frames from r on to w: only text
// vmchamp-copy would take (bridge.CheckText) as often as allow lets it,
// nothing with clipboard=no (settings at path); what it drops it says on
// log. got: a frame came. An error only when w fails (the viewer is
// gone); the machine's side ending or sending garbage ends it without one.
func gpuCopyRelay(r *bufio.Reader, w, log io.Writer, path string, allow func(time.Time) bool) (got bool, err error) {
	for {
		b, err := guest.ReadCopyFrame(r)
		if err != nil {
			return got, nil
		}
		got = true
		if b == nil || clipOffAt(path) {
			continue
		}
		if b, err = bridge.CheckText(b); err != nil {
			fmt.Fprintf(log, "clipboard: a copy in the machine not taken: %v\n", err)
			continue
		}
		if len(b) == 0 {
			continue
		}
		if !allow(time.Now()) {
			fmt.Fprintf(log, "clipboard: a copy in the machine not taken: %v\n", bridge.ErrCopyRate)
			continue
		}
		if err := guest.WriteCopyFrame(w, b); err != nil {
			return got, err
		}
	}
}

// gpuPasteCommand is the viewer's paste command for p (internal
// gpu-paste), none with clipboard=no.
func gpuPasteCommand(p *project.Project, conf, alias string) []string {
	if desktopClipOff(p) {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	path, err := p.SettingsFile()
	if err != nil {
		return nil
	}
	return []string{exe, "internal", "gpu-paste", path, conf, alias}
}

// gpuPasteWait is how long a paste may take to reach the machine.
const gpuPasteWait = 10 * time.Second

// gpuPasteSSH runs the paste in the machine (sshMachine), with the text
// from gpuPasteStdin; tests replace both.
var (
	gpuPasteSSH             = sshMachine
	gpuPasteStdin io.Reader = os.Stdin
)

// runGPUPaste is internal gpu-paste SETTINGS CONF ALIAS, which the GPU
// viewer runs when the user pastes into its window (Ctrl+V, its own
// keys, never in the background): stdin, UTF-8 text of at most
// guest.PlasmaPasteMax bytes, into the machine's clipboard (Plasma's).
// The settings are read again each time: clipboard=no set since the
// viewer started refuses it.
func runGPUPaste(ctx context.Context, args []string) error {
	fl := newFlags("internal gpu-paste")
	parseFlags(fl, args)
	if fl.NArg() != 3 {
		commandError(fl.Name(), "want SETTINGS CONF ALIAS")
	}
	// Settings gone (the machine removed): refused too.
	if _, err := os.Stat(fl.Arg(0)); err != nil {
		return fmt.Errorf("paste: the machine's settings: %w", err)
	}
	if clipOffAt(fl.Arg(0)) {
		return errors.New("paste: the machine's setting clipboard is no")
	}
	b, err := io.ReadAll(io.LimitReader(gpuPasteStdin, guest.PlasmaPasteMax+1))
	if err != nil {
		return err
	}
	if len(b) > guest.PlasmaPasteMax {
		return fmt.Errorf("paste: more than %d bytes", guest.PlasmaPasteMax)
	}
	if !utf8.Valid(b) {
		return errors.New("paste: only UTF-8 text")
	}
	ctx, cancel := context.WithTimeout(ctx, gpuPasteWait)
	defer cancel()
	return gpuPasteSSH(ctx, fl.Arg(1), fl.Arg(2), guest.PlasmaCommand+" paste", bytes.NewReader(b), io.Discard)
}

// checkGPUDesktop is checkDesktop for a GPU machine: the feature that
// runs its desktop, a viewer, no --no-viewer (there is no socket to hand
// on: the frames are dmabufs on this host).
func checkGPUDesktop(p *project.Project, s *settings.Settings, opt string) error {
	if !slices.Contains(s.FeatureNames(), gpuDesktopFeature) {
		return fmt.Errorf("%s has no desktop for its GPU: %s", p.Name, ui.Cyan("vmchamp features add"+opt+" "+gpuDesktopFeature))
	}
	if startNoViewer {
		return errors.New("--no-viewer: a GPU machine's screen goes to vmchamp's own viewer on this host only")
	}
	if !hostHasDisplay() {
		return errors.New("no display on this host for the viewer (DISPLAY and WAYLAND_DISPLAY are unset)")
	}
	_, err := gpuViewer()
	return err
}

// gpuDesktopStart starts Plasma on the GPU machine's screen (vmchamp-plasma
// start as the machine's user: nothing if it runs, else it returns once
// KWin takes connections); tests replace it.
var gpuDesktopStart = func(ctx context.Context, conf, alias string) error {
	if err := sshMachine(ctx, conf, alias, gpuStartCommand(hostKeyboard()), nil, io.Discard); err != nil {
		return fmt.Errorf("starting the desktop in %s: %w", alias, err)
	}
	return nil
}

// gpuStartCommand is what starts the GPU machine's desktop: with the
// host's keyboard layout (ParseKeyboard checked it: no shell syntax).
func gpuStartCommand(kb guest.Keyboard) string {
	if kb.Layout == "" {
		return guest.PlasmaCommand + " start"
	}
	return guest.PlasmaCommand + " start --keyboard " + kb.String()
}

// gpuViewerStartWait is how long a viewer that fails at once may take
// to say so.
const gpuViewerStartWait = 2 * time.Second

// openGPUDesktop is start --desktop of a GPU machine once it is ready:
// its desktop, then a viewer attached to its display, in a session of
// its own (it outlives start and the shell after it).
func openGPUDesktop(ctx context.Context, conf string, p *project.Project) error {
	if err := gpuDesktopStart(ctx, conf, thisSetup().Alias(p.Name)); err != nil {
		return err
	}
	viewer, err := gpuViewer()
	if err != nil {
		return err
	}
	sock, err := engine.GPUAttach(ctx, p.VM())
	if err != nil {
		return err
	}
	defer sock.Close()
	logPath, err := gpuViewerLog(p.Name)
	if err != nil {
		return err
	}
	log, err := openDesktopLog(logPath)
	if err != nil {
		return err
	}
	defer log.Close()
	alias := thisSetup().Alias(p.Name)
	c := exec.Command(viewer, gpuViewerArgs(p.Name, gpuPasteCommand(p, conf, alias), gpuCopyCommand(p, conf, alias))...)
	c.ExtraFiles = []*os.File{sock} // gpuViewerFd
	c.Stdout, c.Stderr = log, log
	c.SysProcAttr = detachedProc()
	if err := c.Start(); err != nil {
		return fmt.Errorf("the desktop's viewer: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("the desktop's viewer: %v%s", err, logTailOf(logPath))
		}
	case <-time.After(gpuViewerStartWait):
		// It runs: its log stays for later failures.
	}
	return nil
}

// gpuDesktopOpen is openGPUDesktop; tests replace it.
var gpuDesktopOpen = openGPUDesktop

// gpuViewerLog is the viewer's log: in the desktop's private dir.
func gpuViewerLog(name string) (string, error) {
	dir, err := desktopSocketDir()
	if err != nil {
		return "", err
	}
	return dir + "/" + name + "-gpu-" + strconv.Itoa(os.Getpid()) + ".log", nil
}

// logTailOf is the last lines of the file at path, after ": ", or "".
func logTailOf(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) > 5 {
		lines = lines[len(lines)-5:]
	}
	if t := strings.TrimSpace(strings.Join(lines, "\n")); t != "" {
		return ": " + t
	}
	return ""
}
