package plan

// The desktop proof of concept (vmchamp internal desktop): a TigerVNC
// Xvnc with Openbox and an xterm in the machine, which the host reaches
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
// installs Xvnc, Openbox, xterm, a wallpaper setter (feh, where the
// distro has one), xsetroot, xrdb and xev, unless they are there. On
// AlmaLinux 10 (no X server, no Openbox, not even in EPEL) it fails
// saying so.
const DesktopInstall = `set -eu
have() { command -v "$1" >/dev/null 2>&1; }
if have Xvnc && have openbox && have xterm && have xsetroot && have xrdb && have xev; then
  exit 0
fi
. /etc/os-release
echo "desktop: installing Xvnc, Openbox and xterm" >&2
case " ${ID:-} ${ID_LIKE:-} " in
*" debian "*|*" ubuntu "*)
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y -qq --no-install-recommends tigervnc-standalone-server openbox xterm feh x11-xserver-utils x11-utils >/dev/null
  ;;
*" fedora "*)
  if [ "$ID" = fedora ]; then
    dnf install -y -q tigervnc-x11-server openbox xterm feh xsetroot xrdb xev >/dev/null
  else
    case ${VERSION_ID:-} in
    8*|9*) ;;
    *) echo "desktop: ${PRETTY_NAME:-this distro} has no X server and no Openbox (not even in EPEL): take AlmaLinux 9 or another distro" >&2; exit 3 ;;
    esac
    dnf install -y -q epel-release >/dev/null
    dnf install -y -q tigervnc-server openbox xterm xorg-x11-server-utils xorg-x11-utils >/dev/null
  fi
  ;;
*" arch "*)
  # Arch upgrades as a whole (as vmchamp's feature install does).
  pacman -Syu --needed --noconfirm -q tigervnc openbox xterm feh xorg-xsetroot xorg-xrdb xorg-xev >/dev/null
  ;;
*)
  echo "desktop: no packages known for ${PRETTY_NAME:-this distro}" >&2; exit 3 ;;
esac
`

// DesktopBackground is the wallpaper's edge color: the screen's color
// where there is no wallpaper (or no feh to show it).
const DesktopBackground = "#0d1117"

// desktopResources are the X resources the session merges (xrdb): a
// dark xterm in the wallpaper's tones, the cursor in vmchamp's gold
// (ui.LogoStops), a readable font. Lines of "name: value", without
// double quotes (they go into a double-quoted shell word).
const desktopResources = `XTerm*faceName: Monospace
XTerm*faceSize: 11
XTerm*background: #161b22
XTerm*foreground: #c9d1d9
XTerm*cursorColor: #fcd23c
XTerm*selectToClipboard: true
XTerm*saveLines: 10000`

// DesktopSession is the script the machine's user runs (sh -s -- ACTION
// [WALLPAPER]): start starts the desktop unless it runs (Xvnc on
// DesktopDisplay, Openbox, an xterm in /work; the wallpaper, a file in
// the machine, kept fitted to the screen as the viewer resizes it),
// detached from the ssh that started it; stop ends it (Xvnc, and with it
// every X client). Its files (pid, log) are in the user's runtime dir.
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
  wall=$1 pidf=$2
  Xvnc :` + strconv.Itoa(DesktopDisplay) + ` -geometry 1920x1080 -depth 24 -localhost -rfbport ` + strconv.Itoa(DesktopPort) + ` \
    -SecurityTypes None -AlwaysShared -desktop "$(uname -n)" &
  x=$!
  echo $x > "$pidf"
  i=0
  while [ ! -S /tmp/.X11-unix/X` + strconv.Itoa(DesktopDisplay) + ` ] && [ $i -lt 100 ]; do sleep 0.1; i=$((i+1)); done
  export DISPLAY=:` + strconv.Itoa(DesktopDisplay) + `
  xsetroot -solid "` + DesktopBackground + `"
  # The xterm theme for every xterm, those of the menu too: in the
  # resources of the X server, not in a file of the home.
  printf "%s\n" "` + desktopResources + `" | xrdb -nocpp -merge
  if [ -n "$wall" ] && command -v feh >/dev/null 2>&1; then
    bg() { feh --no-fehbg --bg-fill "$wall"; }
    bg
    # Fitted anew whenever the viewer resizes the screen.
    xev -root -event randr | while read -r l; do
      case $l in RRScreenChangeNotify*) bg ;; esac
    done &
  fi
  openbox &
  (cd /work 2>/dev/null || cd; exec xterm -geometry 100x28+60+60) &
  wait $x
' desktop "$wall" "$pidf" </dev/null >"$log" 2>&1 &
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
// sends (DesktopSession's WALLPAPER), in its user's runtime dir or /tmp:
// a shell word, expanded in the machine.
const DesktopWallpaper = `"${XDG_RUNTIME_DIR:-/tmp}/vmchamp-desktop-wallpaper-$(id -u).png"`
