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
// case. So there /nix is a disk of its own, ext4 made in the guest
// (plan.nixDiskSetup): a qcow2 file beside the home, <home>.nix.qcow2, not
// in it: the machine writes its home and could put a link to another file
// of the user's there, which its next boot would open as the disk. Like
// the home it outlives a new machine, and goes with it (rm, move).

//
// A container machine there shares the home from the same file system: its
// /nix is a volume of the engine (nixVolumes), noted in
// <home>.nix.volume beside the home.

// nixDiskSize is the disk's size for the guest; the file grows with use.
const nixDiskSize = 100 << 30

// nixOnDisk tells whether /nix is no share here but a disk (vm) or a
// volume (container); a var for tests.
var nixOnDisk = hostOS == "darwin"

// NixOnDisk tells whether m has the feature nix with /nix on a disk or
// volume of its own.
func NixOnDisk(m *Machine) bool {
	return nixOnDisk && hasFeature(m.Labels, "nix") && (m.Backend == BackendVM || m.Labels[NixVolumeLabel] != "")
}

// nixHome is the home whose store the volume host:guest is, where it must
// not be a share: "" for any other. The path comes from the host alone (the
// machine's as made).
func nixHome(host, guest string) string {
	if !nixOnDisk || path.Clean(guest) != "/nix" || filepath.Base(host) != ".nix" {
		return ""
	}
	return filepath.Dir(host)
}

// nixDiskOf is the disk that takes the place of the share m: false for any
// but the store of a home on a host that needs it.
func nixDiskOf(m vmMount) (VMDisk, bool) {
	home := nixHome(m.Host, m.Guest)
	if home == "" || m.Extra {
		return VMDisk{}, false
	}
	return VMDisk{Path: home + project.NixDiskExt, Format: FormatQcow2, Serial: plan.NixDiskSerial}, true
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
