package engine

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"golang.org/x/sys/unix"
)

// ContainerUSB is `vmchamp internal container-usb UID:GID [BUS/ADDR...]`,
// run privileged in a container machine (ContainerSyncUSB): it makes
// /dev/bus/usb/BBB/DDD for each device given (major 189, its minor),
// 0600 and owned by UID:GID, and removes every other USB node in /dev
// (usbSweep). By dir fds, never following a link the machine planted.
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
	// Away with what is not wanted, in all of /dev: a hard link to a
	// node can be anywhere on its tmpfs (and nowhere else: links do not
	// cross file systems, and the machine cannot mount).
	if err := sweepDev(dev, want); err != nil {
		return err
	}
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
	for _, n := range nodes {
		if err := makeUSBNode(top, n[0], n[1], uid, gid); err != nil {
			return fmt.Errorf("/dev/bus/usb/%03d/%03d: %w", n[0], n[1], err)
		}
	}
	return nil
}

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
	fresh := err == nil && isUSBNode(st, bus, addr) && st.Nlink == 1
	if err == nil && !fresh {
		if err := unix.Unlinkat(d, name, 0); err != nil {
			return err
		}
	}
	if !fresh {
		if err := unix.Mknodat(d, name, unix.S_IFCHR|0o600, int(unix.Mkdev(189, usbMinor(bus, addr)))); err != nil {
			return err
		}
	}
	if err := unix.Fchownat(d, name, uid, gid, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	return unix.Fchmodat(d, name, 0o600, 0)
}

// sweepDev removes from dir fd dev (/dev) what usbSweep says. A part
// of /dev it cannot look into (too deep, or a dir it cannot open) does
// not stop it: it sweeps what it found, then fails (the caller stops
// the machine: a node may hide there).
func sweepDev(dev int, want map[[2]int]bool) error {
	var root unix.Stat_t
	if err := unix.Fstat(dev, &root); err != nil {
		return err
	}
	var entries []usbEntry
	walkErr := walkDev(dev, "", root.Dev, 0, &entries)
	for _, p := range usbSweep(entries, want) {
		if err := removeInDev(dev, p); err != nil {
			return errors.Join(walkErr, fmt.Errorf("/dev/%s: %w", p, err))
		}
	}
	return walkErr
}

// maxDevDepth is how deep walkDev goes into /dev.
const maxDevDepth = 64

// walkDev adds what is in dir fd (at rel in /dev) to entries, subdirs
// on the same file system (dev) included. A dir it cannot read, or one
// deeper than maxDevDepth, is an error, but it goes on with the rest.
func walkDev(fd int, rel string, dev uint64, depth int, entries *[]usbEntry) error {
	if depth > maxDevDepth {
		return fmt.Errorf("/dev/%s: more than %d dirs deep", rel, maxDevDepth)
	}
	var errs []error
	err := eachEntry(fd, func(name string) error {
		var st unix.Stat_t
		if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); errors.Is(err, unix.ENOENT) {
			return nil // gone meanwhile
		} else if err != nil {
			errs = append(errs, fmt.Errorf("/dev/%s: %w", path.Join(rel, name), err))
			return nil
		}
		if st.Dev != dev {
			return nil // another mount (pts, shm, mqueue)
		}
		p := path.Join(rel, name)
		mode := st.Mode & unix.S_IFMT
		*entries = append(*entries, usbEntry{Path: p, Dir: mode == unix.S_IFDIR, Char: mode == unix.S_IFCHR,
			Major: unix.Major(st.Rdev), Minor: unix.Minor(st.Rdev), Nlink: uint64(st.Nlink)})
		if mode != unix.S_IFDIR {
			return nil
		}
		d, err := unix.Openat(fd, name, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) {
			return nil
		} else if err != nil {
			errs = append(errs, fmt.Errorf("/dev/%s: %w", p, err))
			return nil
		}
		defer unix.Close(d)
		errs = append(errs, walkDev(d, p, dev, depth+1, entries))
		return nil
	})
	return errors.Join(append(errs, err)...)
}

// removeInDev removes rel (relative to dir fd dev; an empty dir too),
// by dir fds that never follow a link; one gone already is fine.
func removeInDev(dev int, rel string) error {
	parts := strings.Split(rel, "/")
	fd, err := unix.Dup(dev)
	if err != nil {
		return err
	}
	defer func() { unix.Close(fd) }()
	for _, p := range parts[:len(parts)-1] {
		d, err := unix.Openat(fd, p, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) {
			return nil
		} else if err != nil {
			return err
		}
		unix.Close(fd)
		fd = d
	}
	name := parts[len(parts)-1]
	var st unix.Stat_t
	if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); errors.Is(err, unix.ENOENT) {
		return nil
	} else if err != nil {
		return err
	}
	flags := 0
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		flags = unix.AT_REMOVEDIR
	}
	if err := unix.Unlinkat(fd, name, flags); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return nil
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
