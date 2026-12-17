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

// gpuViewerArgs are the viewer's arguments: the display socket's fd and
// the window title (the machine's name).
func gpuViewerArgs(title string) []string {
	return []string{"--fd", strconv.Itoa(gpuViewerFd), "--title", title}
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
	if err := sshMachine(ctx, conf, alias, guest.PlasmaCommand+" start", nil, io.Discard); err != nil {
		return fmt.Errorf("starting the desktop in %s: %w", alias, err)
	}
	return nil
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
	c := exec.Command(viewer, gpuViewerArgs(p.Name)...)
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
