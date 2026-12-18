package guest

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func listen(t *testing.T, path string) {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
}

// The paste tool goes by what the session is: Wayland (any compositor)
// before X; X never on the desktop feature's Xvnc; none: an error.
func TestPasteTool(t *testing.T) {
	rt, xd, home := t.TempDir(), t.TempDir(), t.TempDir()
	if _, _, err := pasteTool(rt, xd, home); err == nil {
		t.Fatal("no session: no error")
	}
	listen(t, filepath.Join(xd, "X20")) // the desktop's Xvnc
	if _, _, err := pasteTool(rt, xd, home); err == nil {
		t.Fatal("only Xvnc: no error")
	}
	listen(t, filepath.Join(xd, "X1"))
	os.WriteFile(filepath.Join(home, ".Xauthority"), nil, 0o600)
	argv, env, err := pasteTool(rt, xd, home)
	if err != nil || argv[0] != "xclip" || !slices.Contains(env, "DISPLAY=:1") || !slices.Contains(env, "XAUTHORITY="+filepath.Join(home, ".Xauthority")) {
		t.Fatalf("X: %v %v %v", argv, env, err)
	}
	listen(t, filepath.Join(rt, "wayland-1"))
	argv, env, err = pasteTool(rt, xd, home)
	if err != nil || argv[0] != "wl-copy" || !slices.Contains(env, "WAYLAND_DISPLAY=wayland-1") || !slices.Contains(env, "XDG_RUNTIME_DIR="+rt) {
		t.Fatalf("Wayland: %v %v %v", argv, env, err)
	}
}

// The lowest live X display but Xvnc's; a dead socket does not count.
func TestXDisplay(t *testing.T) {
	xd := t.TempDir()
	dead, _ := net.Listen("unix", filepath.Join(xd, "X0"))
	dead.(*net.UnixListener).SetUnlinkOnClose(false)
	dead.Close()
	listen(t, filepath.Join(xd, "X20"))
	if d := xDisplay(xd); d != "" {
		t.Fatalf("got %q", d)
	}
	listen(t, filepath.Join(xd, "X3"))
	listen(t, filepath.Join(xd, "X1"))
	if d := xDisplay(xd); d != ":1" {
		t.Fatalf("got %q", d)
	}
}

func TestKeyboard(t *testing.T) {
	for in, want := range map[string]Keyboard{"de": {"de", ""}, "de:nodeadkeys": {"de", "nodeadkeys"}, "us:alt-intl": {"us", "alt-intl"}} {
		kb, err := ParseKeyboard(in)
		if err != nil || kb != want || kb.String() != in {
			t.Errorf("%q: %+v %v", in, kb, err)
		}
	}
	for _, in := range []string{"", "DE", "de;rm", "de:x y", "d", "de:$(id)"} {
		if _, err := ParseKeyboard(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
	d := t.TempDir()
	if _, ok := readKeyboard(d); ok {
		t.Fatal("read without a file")
	}
	if err := writeKeyboard(d, Keyboard{"de", "nodeadkeys"}); err != nil {
		t.Fatal(err)
	}
	if kb, ok := readKeyboard(d); !ok || kb != (Keyboard{"de", "nodeadkeys"}) {
		t.Fatalf("%+v %v", kb, ok)
	}
}

func TestDRMChange(t *testing.T) {
	ev := []byte("change@/devices/pci0000:00/0000:00:01.0/virtio0/drm/card0\x00ACTION=change\x00SUBSYSTEM=drm\x00HOTPLUG=1\x00")
	if !drmChange(ev) {
		t.Fatal("hotplug not seen")
	}
	if drmChange([]byte("add@/x\x00ACTION=add\x00SUBSYSTEM=drm\x00")) || drmChange([]byte("change@/x\x00ACTION=change\x00SUBSYSTEM=input\x00")) {
		t.Fatal("other events seen")
	}
}

func TestConnectedOutputs(t *testing.T) {
	d := t.TempDir()
	for name, st := range map[string]string{"card0-Virtual-1": "connected", "card0-Virtual-2": "disconnected"} {
		os.MkdirAll(filepath.Join(d, name), 0o755)
		os.WriteFile(filepath.Join(d, name, "status"), []byte(st+"\n"), 0o644)
	}
	os.MkdirAll(filepath.Join(d, "renderD128"), 0o755)
	if got := connectedOutputs(d); !slices.Equal(got, []string{"Virtual-1"}) {
		t.Fatalf("got %v", got)
	}
	os.WriteFile(filepath.Join(d, "card0-Virtual-1", "modes"), []byte("1280x720\n5120x2160\n"), 0o644)
	if m := preferredMode(d, "Virtual-1"); m != "1280x720" {
		t.Fatalf("preferred %q", m)
	}
	if m := preferredMode(d, "Virtual-2"); m != "" {
		t.Fatalf("no modes: %q", m)
	}
}

func TestDTDRefresh(t *testing.T) {
	// QEMU's EDID of a 1280x720 window on a 60 Hz monitor (the first
	// detailed timing at byte 54)
	b := make([]byte, 128)
	copy(b[54:], []byte{0x27, 0x1e, 0x00, 0xc0, 0x51, 0xd0, 0x19, 0x20})
	if got := dtdRefresh(b, "1280x720"); got != "@59.960" {
		t.Errorf("1280x720: %q", got)
	}
	if got := dtdRefresh(b, "1920x1080"); got != "" {
		t.Errorf("another mode: %q", got)
	}
	if got := dtdRefresh(b[:60], "1280x720"); got != "" {
		t.Errorf("short: %q", got)
	}
	// 1920x1080 at 240 Hz: the clock does not fit a DTD, QEMU writes no
	// DTD for it but a DisplayID extension (edid-generate.c's timings:
	// blank 35 % of x, 3.5 % of y; clock = Hz*1000 * htotal * vtotal / 1e7)
	l := make([]byte, 384)
	d := l[256:]
	d[0], d[1], d[2], d[3], d[5], d[7] = 0x70, 0x13, 23, 0x03, 0x03, 0x14
	clk := 240000 * (1920 + 672) * (1080 + 37) / 10000000
	d[8], d[9], d[10] = byte(clk), byte(clk>>8), byte(clk>>16)
	put := func(i, v int) { d[i], d[i+1] = byte(v), byte(v>>8) }
	put(12, 1920-1)
	put(14, 672-1)
	put(20, 1080-1)
	put(22, 37-1)
	if got := dtdRefresh(l, "1920x1080"); got != "@239.999" && got != "@240.000" {
		t.Errorf("DisplayID 1920x1080@240: %q", got)
	}
}

func TestPlasmaWallpaper(t *testing.T) {
	d := filepath.Join(t.TempDir(), "CachyOS-North")
	if err := PlasmaWallpaper(d); err != nil {
		t.Fatal(err)
	}
	m, err := os.ReadFile(filepath.Join(d, "metadata.json"))
	if err != nil || !strings.Contains(string(m), `"Id": "CachyOS-North"`) {
		t.Errorf("metadata.json: %s %v", m, err)
	}
	imgs, _ := filepath.Glob(filepath.Join(d, "contents", "images", "*x*.jpg"))
	if len(imgs) != 1 {
		t.Fatalf("images: %v", imgs)
	}
	if b, _ := os.ReadFile(imgs[0]); !bytes.Equal(b, desktopWallpaper) {
		t.Error("not the embedded wallpaper")
	}
}
