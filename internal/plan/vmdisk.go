package plan

import "slices"

// Resolved tells whether d's VM resolves through systemd-resolved: its
// disk's resolv.conf is then the stub's symlink.
func (d *Distro) Resolved() bool { return slices.Equal(d.guestNet, networkd) }
