package plan

// The desktop proof of concept (vmchamp internal desktop): a TigerVNC
// Xvnc with IceWM and an xterm in the machine, which the host reaches
// through an ssh forward to the machine's localhost. Research and
// measurements: docs/notes/desktop-research.md, "VNC (2026-12-11)".
// Not a feature yet: the scripts install and start what they need when
// run, nothing goes into the image or the user's home.

import "strconv"

// DesktopDisplay is the X display of the desktop's Xvnc, DesktopPort the
// port its VNC server listens on in the machine (on localhost only).
// Not 5900 + display: the host keeps 5900-5909 (bridge.KeptPorts), the
// forward picks a host port of its own anyway.
const (
	DesktopDisplay = 20
	DesktopPort    = 5920
)

// DesktopInstall is the script root runs in the machine (sh -s): it
// installs Xvnc, IceWM, xterm, xrdb and the DejaVu fonts (the same look
// on every distro, whatever else it has), unless they are there. On
// AlmaLinux 10 (no X server, no IceWM, not even in EPEL) it fails saying
// so.
const DesktopInstall = `set -eu
have() { command -v "$1" >/dev/null 2>&1; }
if have Xvnc && have icewm-session && have icewmbg && have xterm && have xrdb &&
  [ "$(fc-list 2>/dev/null | grep -c -e DejaVuSans.ttf -e DejaVuSansMono.ttf)" = 2 ]; then
  exit 0
fi
. /etc/os-release
echo "desktop: installing Xvnc, IceWM and xterm" >&2
case " ${ID:-} ${ID_LIKE:-} " in
*" debian "*|*" ubuntu "*)
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y -qq --no-install-recommends tigervnc-standalone-server icewm xterm x11-xserver-utils fonts-dejavu-core >/dev/null
  ;;
*" fedora "*)
  if [ "$ID" = fedora ]; then
    dnf install -y -q tigervnc-x11-server icewm xterm xrdb dejavu-sans-mono-fonts dejavu-sans-fonts >/dev/null
  else
    case ${VERSION_ID:-} in
    8*|9*) ;;
    *) echo "desktop: ${PRETTY_NAME:-this distro} has no X server and no IceWM (not even in EPEL): take AlmaLinux 9 or another distro" >&2; exit 3 ;;
    esac
    dnf install -y -q epel-release >/dev/null
    dnf install -y -q tigervnc-server icewm xterm xorg-x11-server-utils dejavu-sans-mono-fonts dejavu-sans-fonts >/dev/null
  fi
  ;;
*" arch "*)
  # Arch upgrades as a whole (as vmchamp's feature install does).
  pacman -Syu --needed --noconfirm -q tigervnc icewm xterm xorg-xrdb ttf-dejavu >/dev/null
  ;;
*)
  echo "desktop: no packages known for ${PRETTY_NAME:-this distro}" >&2; exit 3 ;;
esac
`

// desktopResources are the X resources the session merges (xrdb): a
// dark xterm in the wallpaper's tones, the cursor in vmchamp's gold
// (ui.LogoStops), a readable font. Lines of "name: value", without
// double quotes (they go into a double-quoted shell word).
const desktopResources = `XTerm*faceName: DejaVu Sans Mono
XTerm*faceSize: 11
XTerm*background: #161b22
XTerm*foreground: #c9d1d9
XTerm*cursorColor: #fcd23c
XTerm*selectToClipboard: true
XTerm*saveLines: 10000`

// DesktopSession is the script the machine's user runs (sh -s -- ACTION
// [WALLPAPER]): start starts the desktop unless it runs (Xvnc on
// DesktopDisplay, IceWM with vmchamp's theme and the wallpaper, a file
// in the machine, covering the screen; a terminal in /work whenever a
// viewer connects and none is open), detached from the ssh that started
// it; stop ends it (Xvnc, and with it every X client). Its files (pid,
// log, IceWM's configuration) are in the user's runtime dir.
// Xvnc listens on localhost only and asks no password: the host reaches
// it through ssh, and in the machine everything is the user's anyway.
var DesktopSession = `set -u
d=${XDG_RUNTIME_DIR:-}
if [ -z "$d" ] || [ ! -w "$d" ]; then
  d=/tmp/vmchamp-desktop-$(id -u)
  mkdir -p -m 700 "$d"
fi
pidf=$d/vmchamp-desktop.pid
log=$d/vmchamp-desktop.log
running() { [ -f "$pidf" ] && kill -0 "$(cat "$pidf")" 2>/dev/null; }
case ${1:-start} in
stop)
  if running; then kill "$(cat "$pidf")"; echo "desktop: stopped"; else echo "desktop: not running"; fi
  rm -f "$pidf"
  exit 0 ;;
start) ;;
*) echo "desktop: start or stop" >&2; exit 2 ;;
esac
if running; then
  echo "desktop: running"
  exit 0
fi
wall=${2:-}
setsid sh -c '
  wall=$1 pidf=$2 log=$3
  # 1600x900: the viewer opens a window that size, not one as big as
  # the screen of the host (which its window manager maximizes); it resizes
  # the screen to its window then.
  Xvnc :` + strconv.Itoa(DesktopDisplay) + ` -geometry 1600x900 -depth 24 -localhost -rfbport ` + strconv.Itoa(DesktopPort) + ` \
    -SecurityTypes None -AlwaysShared -desktop "$(uname -n)" &
  x=$!
  echo $x > "$pidf"
  i=0
  while [ ! -S /tmp/.X11-unix/X` + strconv.Itoa(DesktopDisplay) + ` ] && [ $i -lt 100 ]; do sleep 0.1; i=$((i+1)); done
  export DISPLAY=:` + strconv.Itoa(DesktopDisplay) + `
  # The xterm theme for every xterm, those of the menu too: in the
  # resources of the X server, not in a file of the home.
  printf "%s\n" "` + desktopResources + `" | xrdb -nocpp -merge
  # IceWM with its configuration in the runtime dir (guest.IceWM: the
  # theme, the wallpaper icewmbg draws, keys, menu), nothing in the
  # home; started again should it end (a crash) while the desktop runs.
  export ICEWM_PRIVCFG="${pidf%/*}/icewm"
  ` + GuestBin + ` internal guest icewm "$ICEWM_PRIVCFG" "$wall"
  (while kill -0 $x 2>/dev/null; do icewm-session; sleep 1; done) &
  # A terminal in /work whenever a viewer connects (Xvnc logs each; older
  # ones in lower case) and
  # none is open: at the first connect, and after the last one closed.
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
' desktop "$wall" "$pidf" "$log" </dev/null >"$log" 2>&1 &
i=0
while ! running && [ $i -lt 50 ]; do sleep 0.1; i=$((i+1)); done
# Ready when the VNC port answers (no ss/nc everywhere: /proc/net/tcp,
# port in hex, state 0A = listening).
port=$(printf '%04X' ` + strconv.Itoa(DesktopPort) + `)
i=0
while ! grep -q ":$port [0-9A-F:]* 0A" /proc/net/tcp 2>/dev/null && [ $i -lt 100 ]; do sleep 0.1; i=$((i+1)); done
if ! running; then
  echo "desktop: did not start, its log:" >&2
  cat "$log" >&2
  exit 1
fi
echo "desktop: started"
`

// DesktopWallpaper is where the machine keeps the wallpaper the host
// sends (DesktopSession's WALLPAPER), in its user's runtime dir or /tmp,
// ending in ext (".png", ".jpg": IceWM's image loader goes by it): a
// shell word, expanded in the machine.
func DesktopWallpaper(ext string) string {
	return `"${XDG_RUNTIME_DIR:-/tmp}/vmchamp-desktop-wallpaper-$(id -u)` + ext + `"`
}
