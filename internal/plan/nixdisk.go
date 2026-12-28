package plan

import (
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// NixDiskSerial is the virtio serial of the disk that is /nix in a vm on a
// Mac (engine/nixdisk.go).
const NixDiskSerial = "vmchamp-nix"

// nixDiskScript gets /nix ready for the user $1 with the home $2 and has the
// feature's vmchamp-nix.service set it up. In a vm it mounts the disk, which
// gets its ext4 when it is empty (one with anything else on it is left
// alone); in a container the engine has mounted the volume. A new one is
// root's: it becomes the user's. Boot ran the service too early for both.
//
// Links of the home that lead into another store (another host's, one
// removed, the one of the other backend) go: Nix would not install over them.
//
// nodelalloc: the home, with the links into the store, is on the Mac at
// once; the store's files would wait in the guest's memory up to 30 s, and
// after a vm killed meanwhile Nix would know packages that are empty. With
// it their data goes out before the commit that Nix's database syncs.
var nixDiskScript = strings.Join([]string{
	`u=$1 h=$2 d= new=`,
	`if ! mountpoint -q /nix; then`,
	`	for f in /sys/block/vd*/serial; do`,
	`		[ "$(cat "$f" 2>/dev/null)" = ` + NixDiskSerial + ` ] || continue`,
	`		f=${f%/serial}; d=/dev/${f##*/}`,
	`	done`,
	`	[ -n "$d" ]`,
	`	if ! blkid -p "$d" >/dev/null 2>&1; then`,
	`		[ "$(head -c 1048576 "$d" | tr -d '\000' | wc -c)" -eq 0 ]`,
	`		mkfs.ext4 -q -m 0 -L ` + NixDiskSerial + ` "$d"`,
	`	fi`,
	`	mkdir -p /nix`,
	`	mount -t ext4 -o nosuid,nodev,noatime,discard,nodelalloc "$d" /nix`,
	`	new=1`,
	`fi`,
	`if [ "$(stat -c %U /nix)" != "$u" ]; then`,
	`	if [ -d /nix/lost+found ]; then rmdir /nix/lost+found; fi`,
	`	chown "$u:" /nix`,
	`	new=1`,
	`fi`,
	`if [ -L "$h/.nix-profile" ] && ! runuser -u "$u" -- test -e "$h/.nix-profile"; then`,
	`	runuser -u "$u" -- rm -rf "$h/.nix-profile" "$h/.nix-defexpr" "$h/.local/state/nix" /nix/var/vmchamp-nix /nix/var/vmchamp-devbox`,
	`	new=1`,
	`fi`,
	`if [ -n "$new" ]; then systemctl restart vmchamp-nix.service; fi`,
}, "\n")

// nixDiskSetup runs nixDiskScript at a start; the machine starts without
// Nix if it fails.
func nixDiskSetup(user, home string) string {
	return "sh -ec " + shq.Quote(nixDiskScript) + " sh " + shq.Quote(user) + " " + shq.Quote(home) + ` || echo "vmchamp: feature nix: /nix is not ready: systemctl status vmchamp-nix" >&2`
}
