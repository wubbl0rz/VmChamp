package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// A vm machine on macOS shows its desktop on a screen of its own
// (engine.DisplaySocket): vmchamp-gpuview gets the frames from the vm
// process, no ssh forward and no VNC in between. The desktop in the machine
// is then Xorg on that screen (guest/screen.go); a machine whose Linux has
// no Xorg for it keeps Xvnc and the forward.

// screenStarted is what vmchamp-desktop start says when the desktop is on
// the machine's screen.
const screenStarted = "machine's screen"

// desktopGPUView finds vmchamp-gpuview (engine.GPUViewTool); tests replace it.
var desktopGPUView = func() (string, error) {
	path, _, err := engine.GPUViewTool()
	return path, err
}

// startScreenDesktop starts the desktop in the machine and says whether it
// is on the machine's screen.
func startScreenDesktop(ctx context.Context, conf, alias string) (bool, error) {
	var out strings.Builder
	if err := sshMachine(ctx, conf, alias, guest.DesktopCommand+" start", nil, &out); err != nil {
		return false, fmt.Errorf("starting the desktop in %s: %w", alias, err)
	}
	return strings.Contains(out.String(), screenStarted), nil
}

// openScreenDesktop shows the screen at sock in vmchamp-gpuview, started
// in a session of its own; it returns once the viewer runs.
func openScreenDesktop(ctx context.Context, conf, alias, sock string, p *project.Project) error {
	setDesktopLayout(ctx, conf, alias)
	if startNoViewer {
		fmt.Printf("%s  desktop on the machine's screen %s %s\n", ui.Bold(p.Name), ui.Dim("·"),
			ui.Dim("vmchamp-gpuview --krun "+sock))
		return nil
	}
	viewer, err := desktopGPUView()
	if err != nil {
		return err
	}
	dir, err := desktopSocketDir()
	if err != nil {
		return err
	}
	logPath := filepath.Join(dir, p.Name+"-screen.log")
	log, err := openDesktopLog(logPath)
	if err != nil {
		return err
	}
	defer log.Close()
	args := screenViewerArgs(sock, p.Name, desktopClipCommand(p, conf, alias))
	v := exec.Command(viewer, args...)
	v.Stdout, v.Stderr = log, log
	v.SysProcAttr = detachedProc()
	done, err := startViewer(v, logPath, time.Second)
	if err != nil {
		return err
	}
	// It runs on after vmchamp; a window closed at once ends quietly.
	go func() { <-done }()
	return v.Process.Release()
}

// screenViewerArgs are the viewer's arguments: the display socket, the
// window title (the machine's name) and clip, the command that carries
// the clipboard (desktopClipCommand; one --clip per word). Without one
// (clipboard=no) the viewer gets --no-clipboard: nothing goes in or out.
func screenViewerArgs(sock, title string, clip []string) []string {
	args := []string{"--krun", sock, "--title", title}
	if len(clip) == 0 {
		return append(args, "--no-clipboard")
	}
	for _, a := range clip {
		args = append(args, "--clip", a)
	}
	return args
}

// setDesktopLayout gives the machine's desktop (display :20, its screen
// or Xvnc) the host's keyboard layout (macOS only so far): the viewer
// sends keys by position, the guest's layout reads them, the host's as on
// the host. A machine without setxkbmap keeps its own; any other failure
// is a warning.
func setDesktopLayout(ctx context.Context, conf, alias string) {
	l := hostKeyboardLayout()
	if l == "" {
		return
	}
	cmd := "command -v setxkbmap >/dev/null || exit 0; DISPLAY=:" + fmt.Sprint(guest.DesktopDisplay) + " setxkbmap " + l
	if err := sshMachine(ctx, conf, alias, cmd, nil, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "%s the keyboard layout %s: %v\n", ui.Yellow("warning:"), l, err)
	}
}

// xkbLayoutRE is what may go to setxkbmap.
var xkbLayoutRE = regexp.MustCompile(`^[a-z]{2,3}$`)
