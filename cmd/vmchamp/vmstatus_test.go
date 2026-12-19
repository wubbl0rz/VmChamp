package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// vmMachine makes a vm state dir with an empty overlay of sizeGiB on a
// small base, and a console log.
func vmMachine(t *testing.T, name string, sizeGiB int, console string) {
	t.Helper()
	dir, err := vmMachineDir(name)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(t.TempDir(), "root.raw")
	if err := os.WriteFile(base, make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := engine.CopyVMDisk(engine.VMBaseFiles{Root: base, Format: engine.FormatRaw, Kernel: base, Initrd: base}, dir, sizeGiB); err != nil {
		t.Fatal(err)
	}
	if console != "" {
		writeLog(t, filepath.Join(dir, "console.log"), console)
	}
}

// Disk use is the overlay's own blocks of its virtual size; a root.raw
// is no disk.
func TestVMDiskUse(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	ms := []engine.Machine{{Name: "app-0123abcd", Backend: engine.BackendVM}}
	if got := machineDisks(context.Background(), ms); len(got) != 0 {
		t.Errorf("disk use without a disk: %v", got)
	}
	dir, _ := vmMachineDir("app-0123abcd")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "root.raw"), make([]byte, 4096), 0o644)
	if got := machineDisks(context.Background(), ms); len(got) != 0 {
		t.Errorf("disk use of a root.raw: %v", got)
	}
	os.Remove(filepath.Join(dir, "root.raw"))
	vmMachine(t, "app-0123abcd", 30, "")
	if d, ok := machineDisks(context.Background(), ms)["app-0123abcd"]; !ok || d.Size != 30<<30 || d.Used > 1<<20 {
		t.Errorf("overlay disk use %+v, %v", d, ok)
	}
}

// status --verbose shows the console tail of a vm that stopped without a
// power-off, not of one that powered off or runs.
func TestCrashTail(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	crash := "[    1.0] Booting\n[   42.0] Kernel panic - not syncing: Attempted to kill init!\n"
	vmMachine(t, "crash-0123abcd", 8, crash)
	vmMachine(t, "clean-0123abcd", 8, "[  9.0] systemd-shutdown[1]: Powering off.\n[  9.1] reboot: Power down\n")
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
		{Name: "crash-0123abcd", State: "stopped", Backend: engine.BackendContainer},
		{Name: "none-0123abcd", State: "stopped", Backend: engine.BackendVM},
	} {
		if tail := crashTail(m); tail != nil {
			t.Errorf("%s %s %s: %q", m.Name, m.State, m.Backend, tail)
		}
	}
}
