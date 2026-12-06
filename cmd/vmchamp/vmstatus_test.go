package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// vmMachine makes the state dir of the vm machine name with a sparse
// root.raw of size, data bytes of it written, and console as its log.
func vmMachine(t *testing.T, name string, size int64, data int, console string) {
	t.Helper()
	dir, err := vmMachineDir(name)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(dir, 0o755)
	f, err := os.Create(filepath.Join(dir, "root.raw"))
	if err != nil {
		t.Fatal(err)
	}
	f.Truncate(size)
	f.WriteAt([]byte(strings.Repeat("x", data)), 0)
	f.Close()
	if console != "" {
		writeLog(t, filepath.Join(dir, "console.log"), console)
	}
}

// Disk use is the blocks of the sparse root.raw, of its size.
func TestVMDiskUse(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if _, _, ok := vmDiskUse("app-0123abcd"); ok {
		t.Error("disk use without a disk")
	}
	if n := vmLsNote("app-0123abcd"); n != " · vm" {
		t.Errorf("ls without a disk: %q", n)
	}
	vmMachine(t, "app-0123abcd", 20<<30, 1<<20, "")
	used, size, ok := vmDiskUse("app-0123abcd")
	if !ok || size != 20<<30 || used < 1<<20 || used > 2<<20 {
		t.Errorf("disk use %d of %d, %v", used, size, ok)
	}
	if n := ui.Plain(vmLsNote("app-0123abcd")); !strings.HasPrefix(n, " · vm · disk 1.0 MiB of 20.0 GiB") {
		t.Errorf("ls: %q", n)
	}
	// An overlay: its own blocks, of its virtual size.
	dir, _ := vmMachineDir("app-0123abcd")
	if err := engine.CopyVMDisk(engine.VMBaseFiles{Root: filepath.Join(dir, "root.raw"), Format: engine.FormatRaw,
		Kernel: filepath.Join(dir, "root.raw"), Initrd: filepath.Join(dir, "root.raw")}, filepath.Join(dir, "o"), 30); err != nil {
		t.Fatal(err)
	}
	os.Rename(filepath.Join(dir, "o", "root.qcow2"), filepath.Join(dir, "root.qcow2"))
	if used, size, ok := vmDiskUse("app-0123abcd"); !ok || size != 30<<30 || used > 1<<20 {
		t.Errorf("overlay disk use %d of %d, %v", used, size, ok)
	}
}

// A stopped vm machine whose console does not end in a power-off shows
// its end in status --verbose; one that powered off, or runs, does not.
func TestCrashTail(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	crash := "[    1.0] Booting\n[   42.0] Kernel panic - not syncing: Attempted to kill init!\n"
	vmMachine(t, "crash-0123abcd", 8<<30, 4096, crash)
	vmMachine(t, "clean-0123abcd", 8<<30, 4096, "[  9.0] systemd-shutdown[1]: Powering off.\n[  9.1] reboot: Power down\n")
	m := &engine.Machine{Name: "crash-0123abcd", State: "stopped", Backend: engine.BackendVM}
	if tail := crashTail(m); len(tail) != 2 || !strings.Contains(tail[1], "Kernel panic") {
		t.Errorf("crash: %q", tail)
	}
	var out strings.Builder
	vmStatusLines(&out, m)
	if s := out.String(); !strings.Contains(s, "\nconsole\n") || !strings.Contains(s, "vmchamp logs --console") || !strings.Contains(s, "\n    [   42.0] Kernel panic") {
		t.Errorf("status verbose:\n%s", s)
	}
	for _, m := range []*engine.Machine{
		{Name: "clean-0123abcd", State: "stopped", Backend: engine.BackendVM},
		{Name: "crash-0123abcd", State: "running", Backend: engine.BackendVM},
		{Name: "crash-0123abcd", State: "stopped", Backend: engine.BackendDocker},
		{Name: "none-0123abcd", State: "stopped", Backend: engine.BackendVM},
	} {
		if tail := crashTail(m); tail != nil {
			t.Errorf("%s %s %s: %q", m.Name, m.State, m.Backend, tail)
		}
	}
}
