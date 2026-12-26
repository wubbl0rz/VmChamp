package guest

// The feature desktop's session (vmchamp-desktop, the guest binary's
// internal guest desktop): a TigerVNC Xvnc with IceWM and an xterm,
// run as the machine's user. Xvnc listens on a Unix socket only (mode
// 0600, in the user's runtime dir), never on TCP: the host reaches it
// with an ssh forward from a socket of its own (vmchamp start
// --desktop). Research: docs/notes/desktop-research.md, connect-plan.md.

import (
	"bufio"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// DesktopDisplay is the X display of the desktop's Xvnc.
const DesktopDisplay = 20

// DesktopCommand is vmchamp-desktop, which the feature desktop installs:
// a script running the guest binary's internal guest desktop.
const DesktopCommand = "/usr/local/bin/vmchamp-desktop"

// ErrDesktopStopped: vmchamp-desktop status found no desktop (exit 3).
var ErrDesktopStopped = errors.New("the desktop does not run")

// DesktopSocketName is the name of Xvnc's socket in the desktop's dir.
const DesktopSocketName = "vmchamp-desktop.sock"

// DesktopAuthName is the name of Xvnc's cookie file (-auth) in the
// desktop's dir.
const DesktopAuthName = "vmchamp-desktop.xauth"

// desktopWallpaper is the desktop's background (the mascot in its box,
// docs assets wall-v3, 1920x1080 JPEG): always vmchamp's.
//
//go:embed desktop-wallpaper.jpg
var desktopWallpaper []byte

// DesktopUsage is vmchamp-desktop's help.
var DesktopUsage = strings.ReplaceAll(`usage: vmchamp-desktop start|stop|status|socket

The desktop of this machine (feature desktop): Xvnc with IceWM and a
terminal in /work, on display :@D. It runs until it is stopped
or the machine stops; closing the viewer keeps it.

  start    start it (nothing if it runs)
  stop     stop it, and every program on it
  status   say whether it runs (exit 3 if not)
  socket   print the path of its VNC socket

Programs started with DISPLAY=:@D show up on it. The user sees it from
the host with: vmchamp start --desktop
`, "@D", strconv.Itoa(DesktopDisplay))

// desktopResources are the X resources the session merges (xrdb): a
// dark xterm in the wallpaper's tones, the cursor in vmchamp's gold
// (ui.LogoStops), a readable font; a selection stays the machine's
// (PRIMARY, middle click), Ctrl+Shift+C copies it to the clipboard
// (which reaches the host), Ctrl+Shift+V pastes the clipboard; so do
// Ctrl+Insert and Shift+Insert (xterm's own pastes PRIMARY), which the
// viewer on a Mac sends for Cmd+C and Cmd+V (gpuview/cmdkeys.h). Lines of
// "name: value", without quotes (they go into a double-quoted word of a single-quoted sh -c).
const desktopResources = `XTerm*faceName: DejaVu Sans Mono
XTerm*faceSize: 11
XTerm*background: #161b22
XTerm*foreground: #c9d1d9
XTerm*cursorColor: #fcd23c
XTerm*selectToClipboard: false
XTerm*VT100.translations: #override Ctrl Shift <Key>C: copy-selection(CLIPBOARD) \n Ctrl Shift <Key>V: insert-selection(CLIPBOARD) \n Ctrl <Key>Insert: copy-selection(CLIPBOARD) \n Shift <Key>Insert: insert-selection(CLIPBOARD)
XTerm*saveLines: 10000`

// desktopSession is the session, run detached (setsid) by Desktop's
// start as sh -c with the arguments DIR SOCKET: Xvnc on DesktopDisplay,
// on the Unix socket SOCKET (0600) and on no TCP port (-rfbport -1,
// -nolisten tcp), IceWM with its configuration in DIR (written before,
// IceWM), started again should it end; a terminal in /work whenever a
// viewer connects and none is open. Its pid file and log are in DIR.
// No VNC password: only the user (and root) can open the socket. Only
// the user's programs (and root's) may use the display: Xvnc checks a
// cookie (-auth, DesktopAuthName in DIR, which the session's programs
// get in XAUTHORITY) and lets in the user's uid without it (xhost
// si:localuser, for programs started with DISPLAY=:20 only); other
// users of the machine are refused. -SendPrimary=0: only the clipboard
// (a copy) goes to the viewer, not every selection (PRIMARY).
var desktopSession = `set -u
dir=$1 sock=$2
pidf=$dir/vmchamp-desktop.pid log=$dir/vmchamp-desktop.log
auth=$dir/` + DesktopAuthName + `
rm -f "$auth"
(umask 077 && : > "$auth") || exit 1
xauth -q -f "$auth" add :` + strconv.Itoa(DesktopDisplay) + ` MIT-MAGIC-COOKIE-1 "$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')" || exit 1
export XAUTHORITY="$auth"
# 1600x900: the viewer opens a window that size, not one as big as the
# host's screen (which its window manager maximizes); it resizes the
# screen to its window then.
# SELinux (Fedora 45): sshd-session, which forwards the socket, may not
# connect to an Xvnc in its own domain (xserver_t): Xvnc stays in the
# user's (unconfined_t), as the user's other programs.
rc=
case $(tr -d '\0' 2>/dev/null </proc/self/attr/current) in
*:unconfined_t:*) command -v runcon >/dev/null 2>&1 && rc="runcon -t unconfined_t --" ;;
esac
$rc Xvnc :` + strconv.Itoa(DesktopDisplay) + ` -geometry 1600x900 -depth 24 -rfbport -1 -nolisten tcp \
  -rfbunixpath "$sock" -rfbunixmode 0600 -SecurityTypes None -AlwaysShared -SendPrimary=0 \
  -auth "$auth" -desktop "$(uname -n)" &
x=$!
echo $x > "$pidf"
i=0
while [ ! -S /tmp/.X11-unix/X` + strconv.Itoa(DesktopDisplay) + ` ] && [ $i -lt 100 ]; do sleep 0.1; i=$((i+1)); done
export DISPLAY=:` + strconv.Itoa(DesktopDisplay) + `
xhost "+si:localuser:$(id -un)" >/dev/null
# The xterm theme for every xterm, those of the menu too: in the X
# server's resources, not in a file of the home.
printf "%s\n" "` + desktopResources + `" | xrdb -nocpp -merge
export ICEWM_PRIVCFG="$dir/icewm"
(while kill -0 $x 2>/dev/null; do icewm-session; sleep 1; done) &
# A terminal in /work whenever a viewer connects (Xvnc logs each; older
# ones in lower case) and none is open.
n=0
while kill -0 $x 2>/dev/null; do
  m=$(grep -ci "Connections: accepted" "$log")
  if [ "$m" != "$n" ]; then
    n=$m
    grep -qx xterm /proc/[0-9]*/comm 2>/dev/null ||
      (cd /work 2>/dev/null || cd; exec xterm -geometry 70x28+30+30) &
  fi
  sleep 1
done
`

// desktopTCPPorts are the TCP ports an Xvnc on DesktopDisplay would
// take by default: VNC (5900+n) and X11 (6000+n).
var desktopTCPPorts = []int{5900 + DesktopDisplay, 6000 + DesktopDisplay}

// tcpListens returns the ports of ports that a /proc/net/tcp or tcp6
// table (r) has a listening socket on, on any address.
func tcpListens(r io.Reader, ports []int) []int {
	var found []int
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		// sl local_address rem_address st ...; st 0A is LISTEN.
		if len(f) < 4 || f[3] != "0A" {
			continue
		}
		_, hexPort, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		port, err := strconv.ParseUint(hexPort, 16, 16)
		if err != nil {
			continue
		}
		for _, p := range ports {
			if int(port) == p {
				found = append(found, p)
			}
		}
	}
	return found
}

// desktopStatusText is what status says.
func desktopStatusText(running bool, sock string) string {
	if !running {
		return "desktop: not running (vmchamp-desktop start)"
	}
	return fmt.Sprintf("desktop: running on display :%d, VNC socket %s", DesktopDisplay, sock)
}
