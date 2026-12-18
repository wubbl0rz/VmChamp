#!/bin/sh
# Live check of drawing without GL on Wayland (wlshm.c; manual, not in go test):
#   tools/gpuview-test/wlshm.sh VIEWER
# weston headless (pixman) in a runtime dir of its own, fakevnc.py as the
# desktop. Twice: VMCHAMP_GPUVIEW_RENDER=soft, and chosen by the viewer
# (LIBGL_ALWAYS_SOFTWARE=1: GL is llvmpipe, the viewer leaves GL for
# wl_shm; the "drawing:" line then names llvmpipe after GL was unloaded,
# a segfault before 2026-12-18). Each with VMCHAMP_GPUVIEW_STATS=1 and
# once more with VMCHAMP_GPUVIEW_DEBUG=1. Expect "drawing: soft, wl_shm",
# frames painted, no warning, the viewer still running.
set -u
V=$(realpath "$1")
T=$(dirname "$(realpath "$0")")
C=$(mktemp -d "${TMPDIR:-/tmp}/wlshm.XXXXXX")
chmod 700 $C
export XDG_RUNTIME_DIR=$C WAYLAND_DISPLAY=w
weston --backend=headless --renderer=pixman --width=640 --height=480 --idle-time=0 --socket=w </dev/null >$C/weston.log 2>&1 & W=$!
sleep 2
ok=1
run() { # NAME ENV...
	n=$1
	shift
	rm -f $C/vnc.sock
	python3 -I $T/fakevnc.py $C/vnc.sock </dev/null 2>/dev/null &
	F=$!
	for i in 1 2 3 4 5 6 7 8 9 10; do [ -S $C/vnc.sock ] && break; sleep 0.3; done
	env "$@" $V --vnc $C/vnc.sock --title wlshm </dev/null >$C/$n.log 2>&1 &
	G=$!
	sleep 3
	o=1
	grep -q '^drawing: soft, wl_shm' $C/$n.log || { echo "FAIL $n: not drawn with wl_shm"; o=0; }
	grep -q 'painted [1-9]' $C/$n.log || { echo "FAIL $n: nothing painted"; o=0; }
	grep -q -i 'warning\|error' $C/$n.log && { echo "FAIL $n: warnings"; o=0; }
	kill -0 $G 2>/dev/null || { echo "FAIL $n: the viewer ended"; o=0; }
	kill $G $F 2>/dev/null
	wait $G $F 2>/dev/null
	[ $o = 1 ] && echo "ok $n: drawn with wl_shm" || { cat $C/$n.log; ok=0; }
}
run soft VMCHAMP_GPUVIEW_RENDER=soft VMCHAMP_GPUVIEW_STATS=1
run auto LIBGL_ALWAYS_SOFTWARE=1 VMCHAMP_GPUVIEW_STATS=1
run auto-debug LIBGL_ALWAYS_SOFTWARE=1 VMCHAMP_GPUVIEW_STATS=1 VMCHAMP_GPUVIEW_DEBUG=1
kill $W 2>/dev/null
wait 2>/dev/null
rm -rf "$C"
[ $ok = 1 ]
