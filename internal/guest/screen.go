package guest

// The desktop on a vm's own screen (vmchamp on macOS: libkrun's
// virtio-gpu, which vmchamp-gpuview shows on the host): Xorg on the KMS
// device instead of Xvnc, the same IceWM session, the same display :20.
// The feature desktop installs the unit ScreenUnitFile and the polkit
// rule on vm machines; vmchamp-desktop start starts the unit
// vmchamp-desktop-screen@USER, a logind session of the user on tty7, so
// Xorg runs as the user (rootless, with the devices from logind).

import "strconv"

// ScreenUnitFile is the unit template the feature desktop installs.
const ScreenUnitFile = "/etc/systemd/system/vmchamp-desktop-screen@.service"

// ScreenUnit is the unit of user's desktop on the machine's screen.
func ScreenUnit(user string) string { return "vmchamp-desktop-screen@" + user + ".service" }

// screenReadyName is the file in the user's runtime dir the session makes
// once Xorg takes the user's programs.
const screenReadyName = "vmchamp-desktop.ready"

// screenStartWait is how long start waits for Xorg, in seconds.
const screenStartWait = 30

// screenSession is the session on the machine's screen, run by the unit
// as sh -c with the argument DIR (the user's runtime dir): Xorg on tty7
// (-keeptty: logind's session gives it the DRM and input devices), the
// cookie and xhost rule of desktopSession, IceWM, an xterm in /work. The
// guest's screen follows the viewer's window: the host changes the
// display's size (a display change event), the kernel says so in the
// connector's modes, and xrandr --auto takes the new preferred mode.
var screenSession = `set -u
dir=$1
auth=$dir/` + DesktopAuthName + `
ready=$dir/` + screenReadyName + `
rm -f "$ready"
rm -f "$auth"
(umask 077 && : > "$auth") || exit 1
xauth -q -f "$auth" add :` + strconv.Itoa(DesktopDisplay) + ` MIT-MAGIC-COOKIE-1 "$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')" || exit 1
export XAUTHORITY="$auth"
# -noreset: Xorg forgets xhost's rule and xrdb's resources whenever its
# last client goes (the first xhost would).
Xorg :` + strconv.Itoa(DesktopDisplay) + ` vt7 -keeptty -novtswitch -noreset -nolisten tcp -auth "$auth" -s 0 -dpms \
  -logfile "$dir/vmchamp-desktop-xorg.log" &
x=$!
# Xorg sits in the logind session's scope, which a stop of the unit leaves
# running: the session takes it along when it ends.
trap 'kill $x 2>/dev/null' EXIT
trap 'exit 0' HUP INT TERM
export DISPLAY=:` + strconv.Itoa(DesktopDisplay) + `
# Until Xorg takes clients (its first start loads its modules).
i=0
until xset q >/dev/null 2>&1; do
  kill -0 $x 2>/dev/null && [ $i -lt 300 ] || exit 1
  sleep 0.1; i=$((i+1))
done
xhost "+si:localuser:$(id -un)" >/dev/null
printf "%s\n" "` + desktopResources + `" | xrdb -nocpp -merge
: > "$ready"
export ICEWM_PRIVCFG="$dir/icewm"
(while kill -0 $x 2>/dev/null; do icewm-session; sleep 1; done) &
(cd /work 2>/dev/null || cd; exec xterm -geometry 70x28+30+30) &
# The screen follows the size the host gives the display.
last=
while kill -0 $x 2>/dev/null; do
  m=$(cat /sys/class/drm/card*-*/modes 2>/dev/null | head -1)
  if [ -n "$m" ] && [ "$m" != "$last" ]; then
    last=$m
    for o in $(xrandr 2>/dev/null | awk '$2 == "connected" {print $1}'); do xrandr --output "$o" --auto; done
  fi
  sleep 1
done
wait $x
`
