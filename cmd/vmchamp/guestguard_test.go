package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// guestRoot makes guest.Root a temp dir with files (path: content).
func guestRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	old := guest.Root
	guest.Root = root
	t.Cleanup(func() { guest.Root = old })
	for p, c := range files {
		f := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// The in-machine commands of a vm refuse on a host (no
// /etc/vmchamp/machine, a host's kernel command line) before they touch
// anything: reclaimd writes no memory.reclaim, guest hostname no
// /etc/hostname. In a vm they run.
func TestGuestCommandsOnlyInVM(t *testing.T) {
	host := map[string]string{
		"/proc/cmdline":                 "BOOT_IMAGE=/vmlinuz root=UUID=1 ro\n",
		"/sys/fs/cgroup/memory.reclaim": "",
		"/proc/meminfo":                 "MemTotal: 16384000 kB\nCached: 8000000 kB\n",
		"/proc/vmstat":                  "workingset_refault_file 0\n",
		"/proc/pressure/memory":         "some avg10=0.00 avg60=0.00 avg300=0.00 total=0\n",
		"/etc/vmchamp/hostname":         "web\n",
	}
	root := guestRoot(t, host)
	for _, args := range [][]string{{"hostname"}, {"settime", "1764950400000000000"}} {
		err := runGuest(context.Background(), args)
		if !errors.Is(err, guest.ErrNotVM) || !strings.Contains(err.Error(), "guest "+args[0]+" runs only in a vmchamp vm") {
			t.Errorf("guest %s on a host: %v", args[0], err)
		}
	}
	err := runReclaimd(context.Background(), nil)
	if !errors.Is(err, guest.ErrNotVM) || !strings.Contains(err.Error(), "reclaimd runs only in a vmchamp vm") {
		t.Errorf("reclaimd on a host: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "sys/fs/cgroup/memory.reclaim")); len(b) != 0 {
		t.Errorf("memory.reclaim written: %q", b)
	}
	if _, err := os.Stat(filepath.Join(root, "etc/hostname")); err == nil {
		t.Error("/etc/hostname written")
	}

	// A vm's (its InfoFile): reclaimd runs until its context ends.
	vm := map[string]string{"/etc/vmchamp/machine": "name=web\nkind=vm\nkernel=own\n"}
	for k, v := range host {
		vm[k] = v
	}
	guestRoot(t, vm)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runReclaimd(ctx, nil); err != nil {
		t.Errorf("reclaimd in a vm: %v", err)
	}
}
