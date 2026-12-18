#!/bin/sh
# Live check of drawing without GL on Wayland (wlshm.c; manual, not in go test):
#   tools/gpuview-test/wlshm.sh VIEWER
# weston headless (pixman) in a runtime dir of its own, fakevnc.py as the
# desktop. Expect "drawing: soft, wl_shm", frames painted, no warning,
# and the viewer still running (no protocol error).
set -u
V=$(realpath "$1")
T=$(dirname "$(realpath "$0")")
C=$(mktemp -d "${TMPDIR:-/tmp}/wlshm.XXXXXX")
chmod 700 $C
export XDG_RUNTIME_DIR=$C WAYLAND_DISPLAY=w
weston --backend=headless --renderer=pixman --width=640 --height=480 --idle-time=0 --socket=w </dev/null >$C/weston.log 2>&1 & W=$!
sleep 2
python3 -I $T/fakevnc.py $C/vnc.sock </dev/null & F=$!
for i in 1 2 3 4 5 6 7 8 9 10; do [ -S $C/vnc.sock ] && break; sleep 0.3; done
VMCHAMP_GPUVIEW_RENDER=soft VMCHAMP_GPUVIEW_STATS=1 $V --vnc $C/vnc.sock --title wlshm </dev/null >$C/viewer.log 2>&1 & G=$!
sleep 3
ok=1
grep -q '^drawing: soft, wl_shm' $C/viewer.log || { echo "FAIL: not drawn with wl_shm"; ok=0; }
grep -q 'painted [1-9]' $C/viewer.log || { echo "FAIL: nothing painted"; ok=0; }
grep -q -i 'warning\|error' $C/viewer.log && { echo "FAIL: warnings"; ok=0; }
kill -0 $G 2>/dev/null || { echo "FAIL: the viewer ended"; ok=0; }
kill $G $F $W 2>/dev/null; wait 2>/dev/null
[ $ok = 1 ] && echo "ok: drawn with wl_shm" || cat $C/viewer.log
rm -rf "$C"
[ $ok = 1 ]
