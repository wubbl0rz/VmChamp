package plan

import (
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// NixDiskSerial is the virtio serial of the disk that is /nix in a vm on a
// Mac (engine/nixdisk.go).
const NixDiskSerial = "vmchamp-nix"

// nixDiskScript mounts that disk on /nix for the user $1 and starts the
// feature's vmchamp-nix.service, which boot skipped (/nix was no mount
// point yet). An empty disk gets its ext4 first; one that is not empty but
// has no file system known is left alone. With a new store the home's
// links into an old one (another host's, a removed disk's) go: Nix would
// not install over them.
//
// nodelalloc: the home, with the links into the store, is on the Mac at
// once; the store's files would wait in the guest's memory up to 30 s, and
// after a vm killed meanwhile Nix would know packages that are empty. With
// it their data goes out before the commit that Nix's database syncs.
var nixDiskScript = strings.Join([]string{
	`u=$1 d=`,
	`if mountpoint -q /nix; then exit 0; fi`,
	`for f in /sys/block/vd*/serial; do`,
	`	[ "$(cat "$f" 2>/dev/null)" = ` + NixDiskSerial + ` ] || continue`,
	`	f=${f%/serial}; d=/dev/${f##*/}`,
	`done`,
	`[ -n "$d" ]`,
	`new=`,
	`if ! blkid -p "$d" >/dev/null 2>&1; then`,
	`	[ "$(head -c 1048576 "$d" | tr -d '\000' | wc -c)" -eq 0 ]`,
	`	mkfs.ext4 -q -m 0 -L ` + NixDiskSerial + ` "$d"`,
	`	new=1`,
	`fi`,
	`mkdir -p /nix`,
	`mount -t ext4 -o nosuid,nodev,noatime,discard,nodelalloc "$d" /nix`,
	`if [ -n "$new" ]; then`,
	`	rmdir /nix/lost+found`,
	`	chown "$u:" /nix`,
	`	runuser -u "$u" -- sh -c 'cd && rm -rf .nix-profile .nix-defexpr .local/state/nix'`,
	`fi`,
	`systemctl start vmchamp-nix.service`,
}, "\n")

// nixDiskSetup runs nixDiskScript at a start; the machine starts without
// Nix if it fails.
func nixDiskSetup(user string) string {
	return "sh -ec " + shq.Quote(nixDiskScript) + " sh " + shq.Quote(user) + ` || echo "vmchamp: feature nix: /nix is not ready: systemctl status vmchamp-nix" >&2`
}
