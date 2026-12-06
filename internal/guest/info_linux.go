package guest

import "golang.org/x/sys/unix"

// kvmAccess tells whether the device p is readable and writable by
// whoever asks (vmchamp-info's /dev/kvm); a var for tests.
var kvmAccess = func(p string) bool { return unix.Access(p, unix.R_OK|unix.W_OK) == nil }
