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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// gpuDesktopFeatures give a GPU machine its desktop on its own screen:
// one of them (they install the same unit with another session).
var gpuDesktopFeatures = []string{guest.PlasmaFeature, guest.LabwcFeature}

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
func gpuViewerArgs(title string, paste []string) []string {
	args := []string{"--fd", strconv.Itoa(gpuViewerFd), "--title", title}
	for _, a := range paste {
		args = append(args, "--paste", a)
	}
	return args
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
	var have []string
	for _, f := range gpuDesktopFeatures {
		if slices.Contains(s.FeatureNames(), f) {
			have = append(have, f)
		}
	}
	switch len(have) {
	case 0:
		return fmt.Errorf("%s has no desktop for its GPU: %s (or %s)", p.Name, ui.Cyan("vmchamp features add"+opt+" "+gpuDesktopFeatures[0]), gpuDesktopFeatures[1])
	case 2:
		return fmt.Errorf("%s has two desktops for its GPU (%s): take one, %s", p.Name, strings.Join(have, " and "), ui.Cyan("vmchamp features rm"+opt+" "+have[1]))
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
	c := exec.Command(viewer, gpuViewerArgs(p.Name, gpuPasteCommand(p, conf, alias))...)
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
