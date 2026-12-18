package guest

// The feature desktop-gpu's session (vmchamp-plasma, the guest binary's
// internal guest plasma): KDE Plasma (Wayland) on the GPU screen of a
// vm (setting gpu), not in a VNC server. The feature installs the unit
// template vmchamp-plasma@.service (a logind session of the user on
// seat0, tty1: KWin takes the DRM device and the input devices from
// logind) and a polkit rule that lets each user start and stop their
// own instance. The host runs PlasmaCommand start over ssh as the
// machine user (vmchamp start --desktop); QEMU hands the screen to the
// host's viewer, nothing goes over ssh.

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// PlasmaCommand is vmchamp-plasma, which the feature desktop-gpu installs:
// a script running the guest binary's internal guest plasma. The host
// runs PlasmaCommand + " start" (or " stop", " status") over ssh as the
// machine user: start returns once KWin is up, or fails (exit 1) with
// "error: ..." and the session log's tail on stderr; status exits 3 if
// Plasma does not run.
const PlasmaCommand = "/usr/local/bin/vmchamp-plasma"

// PlasmaFeature is the feature's name.
const PlasmaFeature = "desktop-gpu"

// PlasmaUnitFile is the unit template the feature installs.
const PlasmaUnitFile = "/etc/systemd/system/vmchamp-plasma@.service"

// PlasmaLogName is the session's log in the user's runtime dir.
const PlasmaLogName = "vmchamp-plasma.log"

// plasmaWayland is the prefix of KWin's Wayland socket in the user's
// runtime dir (wayland-N): start waits until one takes connections.
const plasmaWayland = "wayland-"

// plasmaStartWait is how long start waits for KWin.
const plasmaStartWait = 90

// plasmaSession is what the unit's ExecStart (internal guest plasma
// session) runs: startplasma-wayland, with a session bus of its own
// only if the user's manager has none (Arch's way to start Plasma
// without a display manager).
var plasmaSession = []string{"/usr/lib/plasma-dbus-run-session-if-needed", "/usr/bin/startplasma-wayland"}

// plasmaEnv are the session's variables, set unless the unit set them.
var plasmaEnv = []string{"XDG_SESSION_TYPE=wayland", "XDG_SESSION_DESKTOP=KDE", "XDG_CURRENT_DESKTOP=KDE"}

// ErrPlasmaStopped: vmchamp-plasma status found no Plasma (exit 3).
var ErrPlasmaStopped = errors.New("Plasma does not run")

// PlasmaPasteMax is the most bytes paste takes: the host's viewer sends
// no more either.
const PlasmaPasteMax = 1 << 20

// PlasmaUsage is vmchamp-plasma's help.
const PlasmaUsage = `usage: vmchamp-plasma start [--keyboard LAYOUT[:VARIANT]]|stop|status|paste|watch

KDE Plasma (Wayland) on this machine GPU screen (feature desktop-gpu, setting
gpu): a session of yours on seat0, as after a login there. It runs until
it is stopped, you log out in it, or the machine stops; closing the
viewer keeps it.

  start    start it (nothing if it runs); returns once it is up.
           --keyboard: the keyboard layout (the host's, as vmchamp start
           --desktop gives it) for the session's next start
           (XKB_DEFAULT_LAYOUT; an X session takes it at once)
  stop     stop it, and every program on it
  status   say whether it runs (exit 3 if not)
  paste    put stdin (UTF-8 text, at most 1 MiB) into its clipboard
           (wl-copy on Wayland, xclip on X, whichever desktop); the
           host's viewer runs it on a paste key (Ctrl+V)
  watch    print each copy into its clipboard (not the selection) from
           now on, for the host's viewer, which puts it into the host's
           clipboard while its window has the focus

Another session instead of Plasma: a drop-in of the unit with
ExecStart=/.vmchamp/vmchamp internal guest plasma session COMMAND...
(as labwc or sway); it gets the layout and the window size as Plasma does
(wlr-randr or xrandr follow the viewer's window).

The user sees it from the host with: vmchamp start --desktop
Wayland programs started with WAYLAND_DISPLAY set to KWin's socket
(wayland-N in $XDG_RUNTIME_DIR) show up on it.
`

// userRE: names a unit instance takes as they are (no escaping).
var userRE = regexp.MustCompile(`^[a-z_][a-z0-9_.-]*$`)

// PlasmaUnit is the user's instance of the unit template.
func PlasmaUnit(user string) (string, error) {
	if !userRE.MatchString(user) || len(user) > 32 {
		return "", fmt.Errorf("user name %q: Plasma's unit takes only plain names", user)
	}
	return "vmchamp-plasma@" + user + ".service", nil
}

// systemdProps parses systemctl show's KEY=VALUE lines.
func systemdProps(out string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			m[k] = v
		}
	}
	return m
}

// lastLines are the last n lines of b.
func lastLines(b []byte, n int) string {
	ls := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(ls) > n {
		ls = ls[len(ls)-n:]
	}
	return strings.Join(ls, "\n")
}

// plasmaFailText is start's error: why, then the log's tail (or where
// to look if the session wrote none).
func plasmaFailText(why, logPath string, log []byte, unit string) string {
	s := "Plasma did not start: " + why
	if t := strings.TrimSpace(lastLines(log, 30)); t != "" {
		return s + "; the end of " + logPath + ":\n" + t
	}
	return s + "; no session log: as root, journalctl -b -u " + unit
}

// plasmaStatusText is what status says.
func plasmaStatusText(running bool, logPath string) string {
	if !running {
		return "plasma: not running (vmchamp-plasma start)"
	}
	return "plasma: running on the GPU screen · log " + logPath
}
