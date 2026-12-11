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
// installs Xvnc, Openbox, xterm, xsetroot, xrdb and the DejaVu fonts
// (the same look on every distro, whatever else it has), unless they are
// there (the wallpaper is vmchamp's own: guest.Wallpaper). On
// AlmaLinux 10 (no X server, no Openbox, not even in EPEL) it fails
// saying so.
const DesktopInstall = `set -eu
have() { command -v "$1" >/dev/null 2>&1; }
if have Xvnc && have openbox && have xterm && have xsetroot && have xrdb &&
  [ "$(fc-list 2>/dev/null | grep -c -e DejaVuSans.ttf -e DejaVuSansMono.ttf)" = 2 ]; then
  exit 0
fi
. /etc/os-release
echo "desktop: installing Xvnc, Openbox and xterm" >&2
case " ${ID:-} ${ID_LIKE:-} " in
*" debian "*|*" ubuntu "*)
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y -qq --no-install-recommends tigervnc-standalone-server openbox xterm x11-xserver-utils fonts-dejavu-core >/dev/null
  ;;
*" fedora "*)
  if [ "$ID" = fedora ]; then
    dnf install -y -q tigervnc-x11-server openbox xterm xsetroot xrdb dejavu-sans-mono-fonts dejavu-sans-fonts >/dev/null
  else
    case ${VERSION_ID:-} in
    8*|9*) ;;
    *) echo "desktop: ${PRETTY_NAME:-this distro} has no X server and no Openbox (not even in EPEL): take AlmaLinux 9 or another distro" >&2; exit 3 ;;
    esac
    dnf install -y -q epel-release >/dev/null
    dnf install -y -q tigervnc-server openbox xterm xorg-x11-server-utils dejavu-sans-mono-fonts dejavu-sans-fonts >/dev/null
  fi
  ;;
*" arch "*)
  # Arch upgrades as a whole (as vmchamp's feature install does).
  pacman -Syu --needed --noconfirm -q tigervnc openbox xterm xorg-xsetroot xorg-xrdb ttf-dejavu >/dev/null
  ;;
*)
  echo "desktop: no packages known for ${PRETTY_NAME:-this distro}" >&2; exit 3 ;;
esac
`

// DesktopBackground is the screen's color without a wallpaper (and until
// it is drawn).
const DesktopBackground = "#0d1117"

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

// desktopMenu is Openbox's right-click menu: a terminal in /work and
// reloading Openbox, nothing of the distro's (its default menu has
// entries a dev machine lacks, Debian's a part that needs the menu
// package). No Exit: the session starts Openbox again anyway. No single
// quotes (it is in a single-quoted sh -c).
const desktopMenu = `<?xml version="1.0" encoding="UTF-8"?>
<openbox_menu xmlns="http://openbox.org/3.4/menu">
  <menu id="root-menu" label="vmchamp">
    <item label="Terminal">
      <action name="Execute"><command>sh -c "cd /work 2&gt;/dev/null || cd; exec xterm"</command></action>
    </item>
    <separator />
    <item label="Reload Openbox">
      <action name="Reconfigure" />
    </item>
  </menu>
</openbox_menu>`

// desktopTheme goes after the distro's Openbox theme (later lines win):
// more room around the menu's items and window titles. No double quotes
// (it goes into a double-quoted shell word).
const desktopTheme = `padding.width: 6
padding.height: 4
menu.separator.padding.height: 4`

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
  # A viewer connects: a terminal, should none be open (closed, ended).
  if ! grep -qx xterm /proc/[0-9]*/comm 2>/dev/null; then
    (cd /work 2>/dev/null || cd
     DISPLAY=:` + strconv.Itoa(DesktopDisplay) + ` setsid xterm -geometry 80x30+40+40 </dev/null >>"$log" 2>&1 &)
  fi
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
  # vmchamp draws the wallpaper itself (no tool of the distro needed) and
  # fits it anew whenever the viewer resizes the screen.
  [ -z "$wall" ] || ` + GuestBin + ` internal guest wallpaper "$wall" &
  # Openbox with a menu of its own (desktopMenu): the rc.xml of the
  # distro (keys, mouse), copied into the runtime dir with only that
  # menu in it, and its theme with more room (desktopTheme), found
  # through XDG_DATA_DIRS; nothing in the home. Started again should it
  # end (a crash, or Exit) while the desktop runs.
  d=${pidf%/*}
  cat > "$d/openbox-menu.xml" <<"EOF"
` + desktopMenu + `
EOF
  rc=
  if [ -f /etc/xdg/openbox/rc.xml ]; then
    rc=$d/openbox-rc.xml
    t=$(sed -n "/<theme>/,/<\/theme>/s|.*<name>\(.*\)</name>.*|\1|p" /etc/xdg/openbox/rc.xml | head -1)
    tn=$t
    if [ -n "$t" ] && [ -f "/usr/share/themes/$t/openbox-3/themerc" ]; then
      rm -rf "$d/share/themes/vmchamp"
      mkdir -p "$d/share/themes/vmchamp"
      cp -r "/usr/share/themes/$t/openbox-3" "$d/share/themes/vmchamp/"
      printf "%s\n" "` + desktopTheme + `" >> "$d/share/themes/vmchamp/openbox-3/themerc"
      tn=vmchamp
    fi
    sed -e "/<file>.*<\/file>/d" \
      -e "s|^\([[:space:]]*\)<menu>[[:space:]]*$|&\n\1  <file>$d/openbox-menu.xml</file>|" \
      -e "s|<name>$t</name>|<name>$tn</name>|" \
      /etc/xdg/openbox/rc.xml > "$rc"
  fi
  export XDG_DATA_DIRS="$d/share:${XDG_DATA_DIRS:-/usr/local/share:/usr/share}"
  (while kill -0 $x 2>/dev/null; do openbox ${rc:+--config-file "$rc"}; sleep 1; done) &
  (cd /work 2>/dev/null || cd; exec xterm -geometry 80x30+40+40) &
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
