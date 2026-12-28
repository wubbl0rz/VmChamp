package engine

import (
	"os"
	"path"
	"path/filepath"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// The feature nix keeps Nix's store in the home, <home>/.nix mounted on
// /nix (cmd/vmchamp's nixVolume). On a Mac that share cannot hold one for
// a vm: APFS ignores case, and packages as common as ncurses (terminfo's
// e/ and E/) and the kernel's headers have names that differ only in
// case; macOS also refuses to move a read-only folder, which Nix does with
// each build. So there /nix is a disk of its own, ext4 made in the guest
// (plan.nixDiskSetup): a qcow2 file beside the home, <home>.nix.qcow2, not
// in it: the machine writes its home and could put a link to another file
// of the user's there, which its next boot would open as the disk. Like
// the home it outlives a new machine, and goes with it (rm, move).

// nixDiskSize is the disk's size for the guest; the file grows with use.
const nixDiskSize = 100 << 30

// nixOnDisk tells whether a vm's /nix is a disk here; a var for tests.
var nixOnDisk = hostOS == "darwin"

// NixOnDisk tells whether m has the feature nix with /nix on its own disk.
func NixOnDisk(m *Machine) bool {
	return nixOnDisk && m.Backend == BackendVM && hasFeature(m.Labels, "nix")
}

// nixDiskOf is the disk that takes the place of the share m: false for any
// but the store of a home on a host that needs it. The path comes from
// the host's alone (m is the machine's as made).
func nixDiskOf(m vmMount) (VMDisk, bool) {
	if !nixOnDisk || m.Extra || path.Clean(m.Guest) != "/nix" || filepath.Base(m.Host) != ".nix" {
		return VMDisk{}, false
	}
	return VMDisk{Path: filepath.Dir(m.Host) + project.NixDiskExt, Format: FormatQcow2, Serial: plan.NixDiskSerial}, true
}

// nixDisks are s's.
func (s *vmState) nixDisks() []VMDisk {
	var ds []VMDisk
	for _, m := range s.Mounts {
		if d, ok := nixDiskOf(m); ok {
			ds = append(ds, d)
		}
	}
	return ds
}

// makeNixDisks makes s's nix disk, empty, when it is not there.
func (s *vmState) makeNixDisks() error {
	for _, d := range s.nixDisks() {
		if _, err := os.Lstat(d.Path); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := createQcow2(d.Path, "", "", nixDiskSize); err != nil {
			return err
		}
	}
	return nil
}
