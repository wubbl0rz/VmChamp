package engine

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/krun"
)

// What krun lacks is said before a vm is made, and nothing of it is Linux'.
func TestKrunLack(t *testing.T) {
	ok := VMHost{Krun: "/b/vmchamp-krun", Accel: true, Vsock: true}
	if !ok.OK() {
		t.Error("a host with all is not ok")
	}
	broken := ok
	broken.Krun, broken.ToolsErr = "", errors.New("broken bundle")
	for _, c := range []struct {
		arch     string
		h        VMHost
		linuxBin bool
		want     string
	}{
		{"arm64", ok, true, ""},
		{"amd64", ok, true, "Apple Silicon"},
		{"arm64", VMHost{Krun: "k"}, true, "Hypervisor.framework"},
		{"arm64", broken, true, "broken bundle"},
		{"arm64", VMHost{Accel: true}, true, "build.sh"},
		{"arm64", ok, false, errNoLinuxBin.Error()},
	} {
		if got := krunLack(c.arch, c.h, c.linuxBin); got != c.want && (c.want == "" || !strings.Contains(got, c.want)) {
			t.Errorf("%s %+v: %q", c.arch, c.h, got)
		}
	}
	if strings.Contains(ErrNoMachines.Error(), "kvm") || !strings.Contains(ErrNoMachines.Error(), "Docker Desktop") {
		t.Errorf("ErrNoMachines: %v", ErrNoMachines)
	}
}

// What a VMSpec asks for, the helper is told; its shares by number.
func TestKrunSpec(t *testing.T) {
	dir := t.TempDir()
	in := func(n string) string { return filepath.Join(dir, n) }
	image := make([]byte, 4096)
	copy(image[arm64ImageMagicAt:], arm64ImageMagic)
	os.WriteFile(in("k"), image, 0o600)
	os.WriteFile(in("base"), make([]byte, 1<<20), 0o600)
	os.Mkdir(in("work"), 0o700)
	if err := createQcow2(in("top"), in("base"), FormatRaw, 1<<21); err != nil {
		t.Fatal(err)
	}
	s := VMSpec{Name: "web", CPUs: 2, MemMiB: 512, Nested: true, Kernel: in("k"), Initrd: in("i"), Cmdline: "quiet",
		Disks:  []VMDisk{{Path: in("top"), Format: FormatQcow2, Serial: "root"}, {Path: in("base"), Format: FormatRaw, ReadOnly: true}},
		Shares: []VMShare{{Tag: "vol0", Dir: in("work"), Pin: true}, {Tag: "vmchamp", Dir: dir, ReadOnly: true}},
		Vsock:  true, Balloon: true, NetSocket: "/r/net.sock", RuntimeDir: "/r", ConsoleLog: "/c", ConsoleCap: true}
	k, err := krunSpec(s)
	if err != nil {
		t.Fatal(err)
	}
	if k.CPUs != 2 || k.MemMiB != 512 || !k.Nested || !k.Balloon || k.Net != "/r/net.sock" || k.Kernel != in("k") || k.Initrd != in("i") || k.Cmdline != "quiet" {
		t.Errorf("%+v", k)
	}
	if want := []krun.Disk{{Path: in("top"), Qcow2: true, Serial: "root", Backing: []string{in("base")}}, {Path: in("base"), ReadOnly: true}}; !reflect.DeepEqual(k.Disks, want) {
		t.Errorf("disks %+v", k.Disks)
	}
	if want := []krun.VsockPort{{Port: 22, Socket: "/r/vsock-22.sock"}}; !slices.Equal(k.Vsock, want) {
		t.Errorf("vsock %+v", k.Vsock)
	}
	if k.ConsoleSocket != filepath.Join("/r", consoleSock) || k.ConsoleFile != "" {
		t.Errorf("console %q %q", k.ConsoleSocket, k.ConsoleFile)
	}
	for i, d := range []string{in("work"), dir} {
		a, _ := os.Stat(d)
		b, err := os.Stat(k.Shares[i].Dir)
		if err != nil || !os.SameFile(a, b) || !strings.HasPrefix(k.Shares[i].Dir, "/.vol/") {
			t.Errorf("share %+v: %v", k.Shares[i], err)
		}
	}
	if k.Shares[0].ReadOnly || !k.Shares[1].ReadOnly {
		t.Errorf("shares %+v", k.Shares)
	}

	s.ConsoleCap = false
	if k, err = krunSpec(s); err != nil || k.ConsoleFile != "/c" || k.ConsoleSocket != "" {
		t.Errorf("console %q %q %v", k.ConsoleSocket, k.ConsoleFile, err)
	}
	usb := s
	usb.USB = true
	if _, err := krunSpec(usb); err == nil || !strings.Contains(err.Error(), "USB") {
		t.Errorf("usb: %v", err)
	}
	s.Kernel = in("base")
	if _, err := krunSpec(s); err == nil || !strings.Contains(err.Error(), "not a plain arm64 Image") {
		t.Errorf("kernel: %v", err)
	}
}

// A pinned share takes no symlink on the way; none is a file.
func TestShareByNumber(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	os.Mkdir(real, 0o700)
	link := filepath.Join(dir, "link")
	os.Symlink(real, link)
	file := filepath.Join(dir, "file")
	os.WriteFile(file, nil, 0o600)
	if _, err := shareByNumber(VMShare{Dir: link, Pin: true}); err == nil {
		t.Error("pinned: a symlink taken")
	}
	a, err := shareByNumber(VMShare{Dir: link})
	b, err2 := shareByNumber(VMShare{Dir: real})
	if err != nil || err2 != nil || a != b {
		t.Errorf("%s %v, %s %v", a, err, b, err2)
	}
	for _, p := range []string{file, filepath.Join(dir, "none")} {
		if got, err := shareByNumber(VMShare{Dir: p}); err == nil {
			t.Errorf("%s: %s", p, got)
		}
	}
	// What is put at the path later is not the share.
	os.Rename(real, real+"2")
	os.Mkdir(real, 0o700)
	if c, err := shareByNumber(VMShare{Dir: real}); err != nil || c == b {
		t.Errorf("another dir has the same number: %s %v", c, err)
	}
}

// Only a reboot's last line is one; the kernel prints it even with quiet.
func TestConsoleRebooted(t *testing.T) {
	for in, want := range map[string]bool{
		"": false,
		"login: \r\n[   32.562225] reboot: Restarting system\r\n":                               true,
		"login: \x1b[6n[   32.562225] reboot: Restarting system\r\n\r\n":                        true,
		"[    4.4] reboot: Power down\r\n":                                                      false,
		"[    4.4] reboot: Restarting system\r\n[    0.0] Booting Linux\r\n":                    false,
		"[    2.6] Kernel panic - not syncing: sysrq\r\n[    3.6] Rebooting in 1 seconds..\r\n": false,
	} {
		if got := consoleRebooted([]byte(in)); got != want {
			t.Errorf("%q: %v", in, got)
		}
	}
	f := filepath.Join(t.TempDir(), "c")
	os.WriteFile(f, []byte("0123456789"), 0o600)
	for n, want := range map[int64]string{4: "6789", 10: "0123456789", 99: "0123456789"} {
		if b, err := fileTail(f, n); err != nil || string(b) != want {
			t.Errorf("tail %d: %q %v", n, b, err)
		}
	}
}

// macOS cleans /tmp and $TMPDIR of files of three days: the runtime dir is
// in neither, unless the home's path is too long for a socket's.
func TestOSUserRunDir(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "h") // t.TempDir's path is too long already
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	dir := osUserRunDir()
	if dir != filepath.Join(home, "Library/Caches/vmchamp/run") {
		t.Errorf("dir %s", dir)
	}
	osMakeUserRunDir(filepath.Join(home, "other"))
	if es, _ := os.ReadDir(home); len(es) != 0 {
		t.Errorf("made %v", es) // looking makes nothing, nor does another dir
	}
	osMakeUserRunDir(dir)
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("not made: %v %v", fi, err)
	}
	long := filepath.Join(home, strings.Repeat("x", 60))
	t.Setenv("HOME", long)
	osMakeUserRunDir(osUserRunDir())
	if _, err := os.Stat(osUserRunDir()); !os.IsNotExist(err) {
		t.Errorf("made though too long: %v", err)
	}
}

func TestKrunCaps(t *testing.T) {
	swapHyper(t, hostHypervisor)
	c := krunCaps(false)
	if c.USB || CapsOf(BackendVM).USB || c.Sizes.Has(SizeNested) || c.ClosedNeeds != "" {
		t.Errorf("caps %+v", c)
	}
	if _, ok := hyper.(usbPlugger); ok {
		t.Error("krun plugs USB devices")
	}
	if !c.Sizes.Has(SizeMemory) || !c.Sizes.Has(SizeBalloon) || c.Kind != KindVM || !slices.Contains(c.Networks(HasVsock()), NetClosed) {
		t.Errorf("caps lost: %+v", c)
	}
	if n := krunCaps(true); !n.Sizes.Has(SizeNested) || n.USB {
		t.Errorf("caps with nested: %+v", n)
	}
	if !vmCaps.Sizes.Has(SizeNested) {
		t.Error("krun's caps changed QEMU's")
	}
}

func TestStartHintDarwin(t *testing.T) {
	for host, want := range map[string]string{
		"unix:///var/run/docker.sock":                                        "Docker Desktop",
		"unix:///Users/u/.colima/default/docker.sock":                        "colima start",
		"unix:///Users/u/.local/share/containers/podman/machine/podman.sock": "podman machine start",
	} {
		if got := StartHint(Endpoint{Host: host}); !strings.Contains(got, want) || strings.Contains(got, "systemctl") {
			t.Errorf("%s: %q", host, got)
		}
	}
}
