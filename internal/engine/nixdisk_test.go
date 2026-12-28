package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

func onNixDisk(t *testing.T, on bool) {
	t.Helper()
	old := nixOnDisk
	nixOnDisk = on
	t.Cleanup(func() { nixOnDisk = old })
}

// On a Mac the Nix store of a vm's home is a disk beside the home, never
// in it (the machine writes there), and no share; on Linux it stays the
// share. A mount of the user's on /nix is no store.
func TestNixDisk(t *testing.T) {
	home := filepath.Join(t.TempDir(), "web-1234abcd")
	if err := os.MkdirAll(filepath.Join(home, ".nix"), 0o755); err != nil {
		t.Fatal(err)
	}
	o := testUp()
	o.Volumes = []string{home + ":/home/max", home + "/.nix:/nix"}
	o.Mounts = []string{"/h/u/x/.nix:/srv/nix"}
	s, err := newVMState(o)
	if err != nil {
		t.Fatal(err)
	}
	specOf := func() VMSpec {
		t.Helper()
		spec, err := vmSpecOf(s, "/m", "/r", "k", "r", "")
		if err != nil {
			t.Fatal(err)
		}
		return spec
	}

	onNixDisk(t, false)
	linux := specOf()
	if err := s.makeNixDisks(); err != nil {
		t.Fatal(err)
	}
	if len(linux.Disks) != 2 || !strings.Contains(linux.Cmdline, "vol1:/nix,") {
		t.Errorf("Linux: disks %+v, cmdline %s", linux.Disks, linux.Cmdline)
	}
	disk := home + ".nix.qcow2"
	if _, err := os.Lstat(disk); !os.IsNotExist(err) {
		t.Errorf("Linux made %s: %v", disk, err)
	}

	onNixDisk(t, true)
	spec := specOf()
	want := VMDisk{Path: disk, Format: FormatQcow2, Serial: plan.NixDiskSerial}
	// After the root (/dev/vda, which vmchamp-growfs names).
	if len(spec.Disks) != 3 || spec.Disks[0].Serial != vmRootSerial || spec.Disks[2] != want {
		t.Errorf("disks %+v", spec.Disks)
	}
	if strings.Contains(spec.Cmdline, ":/nix") || !strings.Contains(spec.Cmdline, "vol0:/home/max,vol2:/srv/nix") {
		t.Errorf("cmdline %s", spec.Cmdline)
	}
	if slices.ContainsFunc(spec.Shares, func(sh VMShare) bool { return sh.Dir == home+"/.nix" }) {
		t.Errorf("shares %+v", spec.Shares)
	}
	if err := s.makeNixDisks(); err != nil {
		t.Fatal(err)
	}
	if n, err := diskSize(disk, FormatQcow2); err != nil || n != nixDiskSize {
		t.Errorf("the disk: %d, %v", n, err)
	}
	// It stays: the store outlives the machine.
	before, _ := os.ReadFile(disk)
	if err := os.WriteFile(disk, append(before, 'x'), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.makeNixDisks(); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(disk); len(after) != len(before)+1 {
		t.Error("a second start made the disk anew")
	}

	m := &Machine{Backend: BackendVM, Labels: map[string]string{SettingLabel("features"): "build,nix"}}
	if !NixOnDisk(m) {
		t.Error("NixOnDisk: false")
	}
	m.Backend = BackendContainer
	if NixOnDisk(m) {
		t.Error("NixOnDisk of a container")
	}
}
