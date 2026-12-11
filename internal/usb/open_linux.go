package usb

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// usbDevMajor is the major number of /dev/bus/usb's nodes (usb_device).
const usbDevMajor = 189

// Usable tells whether this user may open d read-write (its owner, a
// group or an ACL), as QEMU and a container need.
func Usable(d Device) bool { return unix.Access(d.Node(), unix.R_OK|unix.W_OK) == nil }

// Open opens d's node read-write, for a machine. It must be d's very
// node: a character device of usb_device whose minor is d's bus and
// address (the kernel's (bus-1)*128 + addr-1), so a link or another node
// put there is refused.
func Open(d Device) (*os.File, error) {
	fd, err := unix.Open(d.Node(), unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, fmt.Errorf("%s (%s): %w", d.Title(), d.Node(), err)
	}
	f := os.NewFile(uintptr(fd), d.Node())
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		f.Close()
		return nil, err
	}
	want := uint32((d.Bus-1)*128 + d.Addr - 1)
	if st.Mode&unix.S_IFMT != unix.S_IFCHR || unix.Major(st.Rdev) != usbDevMajor || unix.Minor(st.Rdev) != want {
		f.Close()
		return nil, fmt.Errorf("%s is not the node of USB device %d-%d", d.Node(), d.Bus, d.Addr)
	}
	return f, nil
}
