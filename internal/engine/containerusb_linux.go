package engine

import (
	"errors"
	"fmt"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// ContainerUSB is `vmchamp internal container-usb UID:GID [BUS/ADDR...]`,
// run privileged in a container machine (ContainerSyncUSB): it makes
// /dev/bus/usb/BBB/DDD for each device given (major 189, its minor),
// 0600 and owned by UID:GID, and removes every other USB node there. By
// dir fds, never following a link the machine planted.
func ContainerUSB(args []string) error {
	if os.Getenv("container") == "" {
		return errors.New("container-usb: only in a container machine")
	}
	uid, gid, nodes, err := parseUSBNodes(args)
	if err != nil {
		return err
	}
	want := map[[2]int]bool{}
	for _, n := range nodes {
		want[n] = true
	}
	dev, err := unix.Open("/dev", unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(dev)
	bus, err := subDir(dev, "bus")
	if err != nil {
		return err
	}
	defer unix.Close(bus)
	top, err := subDir(bus, "usb")
	if err != nil {
		return err
	}
	defer unix.Close(top)
	// Away with what is not wanted.
	if err := eachEntry(top, func(name string) error {
		b, err := strconv.Atoi(name)
		if err != nil {
			return nil
		}
		d, err := unix.Openat(top, name, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil
		}
		defer unix.Close(d)
		return eachEntry(d, func(n string) error {
			a, err := strconv.Atoi(n)
			var st unix.Stat_t
			if unix.Fstatat(d, n, &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
				return nil
			}
			if err == nil && want[[2]int{b, a}] && isUSBNode(st, b, a) {
				return nil
			}
			if st.Mode&unix.S_IFMT == unix.S_IFDIR {
				return nil
			}
			return unix.Unlinkat(d, n, 0)
		})
	}); err != nil {
		return err
	}
	for _, n := range nodes {
		if err := makeUSBNode(top, n[0], n[1], uid, gid); err != nil {
			return fmt.Errorf("/dev/bus/usb/%03d/%03d: %w", n[0], n[1], err)
		}
	}
	return nil
}

// usbMinor is the minor of USB device bus-addr's node.
func usbMinor(bus, addr int) uint32 { return uint32((bus-1)*128 + addr - 1) }

// isUSBNode tells whether st is bus-addr's node.
func isUSBNode(st unix.Stat_t, bus, addr int) bool {
	return st.Mode&unix.S_IFMT == unix.S_IFCHR && unix.Major(st.Rdev) == 189 && unix.Minor(st.Rdev) == usbMinor(bus, addr)
}

// makeUSBNode makes bus-addr's node in top (/dev/bus/usb), 0600, owned
// by uid:gid.
func makeUSBNode(top, bus, addr, uid, gid int) error {
	d, err := subDir(top, fmt.Sprintf("%03d", bus))
	if err != nil {
		return err
	}
	defer unix.Close(d)
	name := fmt.Sprintf("%03d", addr)
	var st unix.Stat_t
	err = unix.Fstatat(d, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if err == nil && !isUSBNode(st, bus, addr) {
		if err := unix.Unlinkat(d, name, 0); err != nil {
			return err
		}
	}
	if err != nil || !isUSBNode(st, bus, addr) {
		if err := unix.Mknodat(d, name, unix.S_IFCHR|0o600, int(unix.Mkdev(189, usbMinor(bus, addr)))); err != nil {
			return err
		}
	}
	if err := unix.Fchownat(d, name, uid, gid, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	return unix.Fchmodat(d, name, 0o600, 0)
}

// subDir opens dir name in parent, made 0755 if missing; a link there
// is refused (O_NOFOLLOW).
func subDir(parent int, name string) (int, error) {
	if err := unix.Mkdirat(parent, name, 0o755); err != nil && !errors.Is(err, unix.EEXIST) {
		return -1, err
	}
	return unix.Openat(parent, name, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
}

// eachEntry calls f with each name in dir fd.
func eachEntry(fd int, f func(string) error) error {
	d, err := unix.Dup(fd)
	if err != nil {
		return err
	}
	dir := os.NewFile(uintptr(d), "dir")
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, n := range names {
		if err := f(n); err != nil {
			return err
		}
	}
	return nil
}
