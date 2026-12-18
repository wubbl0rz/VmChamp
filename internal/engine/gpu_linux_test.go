package engine

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestConfineQemu: a GPU machine's qemu (QemuConfine) reads its backing
// files, kernel and ROMs and writes its runtime dir, its root overlay and its
// one render node, nothing else: not machine.json or a new file in the machine
// dir (audit F2), not another node, not the user's files, not a backing file,
// not /etc. Without the confine (VM-F2) qemu, which holds the host's render node, could.
func TestConfineQemu(t *testing.T) {
	needLandlock(t)
	run, dir, base, data, home, dri := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	// The render node stands in as a file; its neighbour is another node.
	node := filepath.Join(dri, "renderD128")
	os.WriteFile(node, nil, 0o600)
	os.WriteFile(filepath.Join(dri, "renderD129"), nil, 0o600)
	backing := filepath.Join(base, "root.raw")
	os.WriteFile(backing, []byte("base"), 0o600)
	os.WriteFile(filepath.Join(data, "rom"), []byte("rom"), 0o600)
	os.WriteFile(filepath.Join(home, "secret"), []byte("secret"), 0o600)
	for _, f := range []string{"kernel", "initrd", "root.qcow2", "machine.json"} {
		os.WriteFile(filepath.Join(dir, f), []byte(f), 0o600)
	}
	var out, errb bytes.Buffer
	cmd := confineHelper(t, "qemu", strings.Join([]string{run, dir, backing, data, home, node}, ":"))
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v: %s%s", err, out.String(), errb.String())
	}
	want := []string{
		"read root.raw: 4 <nil>",
		"read rom: 3 <nil>",
		"read kernel: 6 <nil>",
		"read secret: 0 permission denied",
		"read passwd: 0 permission denied",
		"write qemu.pid: <nil>",
		"write root.qcow2: <nil>",
		"write machine.json: permission denied",
		"write made: permission denied",
		"write kernel: permission denied",
		"listen l.sock: permission denied",
		"write renderD128: <nil>",
		"write renderD129: permission denied",
		"write root.raw: permission denied",
		"write new: permission denied",
	}
	got := out.String()
	for _, w := range want {
		if !strings.Contains(got, w+"\n") {
			t.Errorf("want %q in:\n%s", w, got)
		}
	}
}

func TestGPUNode(t *testing.T) {
	sys := t.TempDir()
	old, oldDev := gpuSysRoot, gpuDevRoot
	t.Cleanup(func() { gpuSysRoot, gpuDevRoot = old, oldDev })
	gpuSysRoot, gpuDevRoot = sys, "/dev/dri"
	if _, err := gpuNode(); err == nil || !strings.Contains(err.Error(), "no GPU render node") {
		t.Fatalf("no node: %v", err)
	}
	if why := NoGPUReason(); why != "this host has no GPU render node (/dev/dri/renderD*)" {
		t.Fatalf("NoGPUReason, no node: %q", why)
	}
	node := func(name, vendor, driver string) {
		d := filepath.Join(sys, name, "device")
		os.MkdirAll(filepath.Join(sys, "drivers", driver), 0o755)
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "vendor"), []byte(vendor+"\n"), 0o644)
		os.Symlink(filepath.Join(sys, "drivers", driver), filepath.Join(d, "driver"))
	}
	node("renderD128", "0x8086", "i915")
	if _, err := gpuNode(); err == nil || !strings.Contains(err.Error(), "renderD128 i915") {
		t.Fatalf("intel only: %v", err)
	}
	if why := NoGPUReason(); why != "no AMD GPU (amdgpu), this host has renderD128 i915" {
		t.Fatalf("NoGPUReason, intel only: %q", why)
	}
	node("renderD129", "0x1002", "amdgpu")
	n, err := gpuNode()
	if err != nil || n.Path != "/dev/dri/renderD129" {
		t.Fatalf("%+v %v", n, err)
	}
	if why := NoGPUReason(); why != "" {
		t.Fatalf("NoGPUReason with amdgpu: %q", why)
	}
}
