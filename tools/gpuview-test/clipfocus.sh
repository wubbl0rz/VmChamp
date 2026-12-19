#!/bin/sh
# Live check of the clipboard focus guard (manual, not in go test):
#   tools/gpuview-test/clipfocus.sh VIEWER
# Xvfb :97 (needs Xvfb, xdotool, python3 with tkinter), fakevnc.py sends
# cut text "clip-N" every 0.5 s. Expect: 2 and 4 show a new clip-N,
# 3 shows the same text before and after and the drop count growing.
set -u
V=$(realpath "$1")
T=$(dirname "$(realpath "$0")")
C=$(mktemp -d "${TMPDIR:-/tmp}/clipfocus.XXXXXX")
export DISPLAY=:97
Xvfb :97 -screen 0 1280x1024x24 -nolisten tcp >/dev/null 2>&1 </dev/null & X=$!
sleep 1
python3 -I $T/fakevnc.py $C/vnc.sock </dev/null & F=$!
python3 -I -c 'import tkinter; r=tkinter.Tk(); r.title("other"); r.geometry("200x100+1000+800"); r.mainloop()' </dev/null & O=$!
sleep 1
clip() { python3 -I -c 'import tkinter
r=tkinter.Tk(); r.withdraw()
try: print(r.clipboard_get())
except Exception: print("<empty>")' </dev/null; }
xdotool mousemove 1270 1010
SDL_VIDEO_DRIVER=x11 VMCHAMP_GPUVIEW_DEBUG=1 $V --vnc $C/vnc.sock --title cliptest </dev/null >$C/viewer.log 2>&1 & G=$!
sleep 3
W=$(xdotool search --name '^cliptest ' | head -1) # the title goes on: " · vmchamp · Ctrl+Alt+F: fullscreen"
OW=$(xdotool search --name '^other$' | head -1)
echo "viewer window $W other $OW"
echo "1 no focus: clip=$(clip) drops=$(grep -c dropped $C/viewer.log)"
xdotool windowfocus --sync $W; sleep 1.5
echo "2 focused: clip=$(clip)"
xdotool windowfocus --sync $OW; sleep 0.3
A=$(clip); D=$(grep -c dropped $C/viewer.log); sleep 2
echo "3 unfocused: clip before=$A after=$(clip) drops $D -> $(grep -c dropped $C/viewer.log)"
xdotool windowfocus --sync $W; sleep 1.2
echo "4 refocused: clip=$(clip)"
kill $G $O $F $X 2>/dev/null; wait 2>/dev/null
grep -v dropped $C/viewer.log | head -5
rm -rf "$C"
