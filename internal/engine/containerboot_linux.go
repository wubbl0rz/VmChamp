package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// ContainerBoot is `vmchamp internal container-boot [dir...]`, bootMounts: run
// privileged in a machine on Docker before its systemd starts, it makes
// the machine's cgroup tree writable for systemd (but its own limits:
// lockCgroupLimits), remounts the bind mounts at binds (/work, the home)
// nosuid,nodev (remountNosuid), mounts a tmpfs on /tmp where the distro
// has tmp.mount (systemd cannot without CAP_SYS_ADMIN), and writes
// bootReady, which containerInit waits for. Only syscalls: it runs
// nothing of the machine's and follows no symlink it does not have to.
func ContainerBoot(binds []string) error {
	return containerBoot("/", binds)
}

// containerBoot is ContainerBoot in the root root; the mounts only for
// "/" (tests).
func containerBoot(root string, binds []string) error {
	mounts := root == "/"
	if mounts {
		// Only the mount's own read-only flag (MS_BIND): a remount of
		// the superblock would reconfigure the host's cgroup2 options.
		var st unix.Statfs_t
		if err := unix.Statfs("/sys/fs/cgroup", &st); err != nil {
			return fmt.Errorf("/sys/fs/cgroup: %w", err)
		}
		if st.Type != unix.CGROUP2_SUPER_MAGIC {
			return fmt.Errorf("/sys/fs/cgroup is no cgroup2 (type %#x)", st.Type)
		}
		if b, err := os.ReadFile("/sys/fs/cgroup/cgroup.type"); err == nil {
			if err := cgroupTypeErr(string(b)); err != nil {
				return err
			}
		}
		flags := unix.MS_REMOUNT | unix.MS_BIND | mountFlags(&st)
		err := openCgroup(func() error { return lockCgroupLimits("/sys/fs/cgroup") }, func() error {
			if err := unix.Mount("", "/sys/fs/cgroup", "", flags, ""); err != nil {
				return fmt.Errorf("making /sys/fs/cgroup writable: %w", err)
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, b := range binds {
			if err := remountNosuid(b); err != nil {
				return err
			}
		}
		if _, err := os.Stat("/usr/lib/systemd/system/local-fs.target.wants/tmp.mount"); err == nil {
			if err := mountTmp(); err != nil {
				return err
			}
		}
	}
	fd, err := unix.Open(filepath.Join(root, bootReady), unix.O_WRONLY|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o644)
	if err != nil {
		return fmt.Errorf("%s: %w", bootReady, err)
	}
	return unix.Close(fd)
}

// mountFlags are the flags of the mount st is of that a bind remount
// keeps (nosuid, nodev, noexec, atime), but read-only.
func mountFlags(st *unix.Statfs_t) uintptr {
	var flags uintptr
	for _, f := range []struct{ st, ms int64 }{
		{unix.ST_NOSUID, unix.MS_NOSUID}, {unix.ST_NODEV, unix.MS_NODEV}, {unix.ST_NOEXEC, unix.MS_NOEXEC},
		{unix.ST_RELATIME, unix.MS_RELATIME}, {unix.ST_NOATIME, unix.MS_NOATIME}, {unix.ST_NODIRATIME, unix.MS_NODIRATIME},
	} {
		if int64(st.Flags)&f.st != 0 {
			flags |= uintptr(f.ms)
		}
	}
	return flags
}

// openCgroup makes the machine's cgroup tree writable for systemd but
// its limits: lock first (lockCgroupLimits), while Docker still has the
// whole tree read-only, then writable remounts it. The other way round,
// the limits would be writable in between, and the machine runs meanwhile:
// containerInit, its PID 1, is the image's sh, which root in the machine
// may have replaced. Locking happens on the read-only tree: a bind mount
// needs no write access, and making the tree writable later changes
// only its own mount, not the locked files' mounts on it. If locking
// fails, the tree stays read-only (and systemd does not start).
func openCgroup(lock, writable func() error) error {
	if err := lock(); err != nil {
		return err
	}
	return writable()
}

// cgroupTypeErr tells why systemd cannot boot in a machine whose own
// cgroup (its namespace's root) is of type typ (cgroup.type): it needs a
// domain cgroup, for the domain cgroups of its slices and services. A
// threaded one is what a dockerd gets whose cgroup2 controllers are not
// delegated to it (a dockerd in a container that leaves its processes in
// the namespace's root): it can enable only the threaded controllers, and
// systemd exits at once, saying nothing.
func cgroupTypeErr(typ string) error {
	switch t := strings.TrimSpace(typ); t {
	case "domain", "":
		return nil
	default:
		return fmt.Errorf("the machine's cgroup is %q, systemd needs a domain cgroup: %s", t, cgroupHint)
	}
}

// cgroupFree are the writable files of the machine's own cgroup (its
// cgroup namespace's root) that stay writable: what systemd as its init
// writes there, and what only concerns the machine itself.
var cgroupFree = []string{
	"cgroup.procs", "cgroup.threads", "cgroup.subtree_control", "cgroup.type",
	"cgroup.freeze", "cgroup.kill", "cgroup.pressure", "memory.reclaim",
}

// cgroupLocked tells whether the file name of the machine's own cgroup
// is to be read-only: its limits (memory.max, cpu.max, pids.max, ...,
// cgroup.max.descendants), weights, cpusets, everything writable but
// cgroupFree and the pressure files (PSI triggers).
func cgroupLocked(name string, mode os.FileMode) bool {
	return mode.IsRegular() && mode.Perm()&0o222 != 0 && !slices.Contains(cgroupFree, name) && !strings.HasSuffix(name, ".pressure")
}

// lockCgroupLimits makes cgroupLocked files in dir, the machine's own
// cgroup as its cgroup namespace shows it, read-only: one bind mount of
// each onto itself. The engine set the machine's limits there (CPUs,
// memory); root in the machine could raise them where the host's cgroup2
// is mounted without nsdelegate (else the kernel refuses such writes
// from inside a cgroup namespace). Without CAP_SYS_ADMIN it cannot
// unmount them. The cgroups below (systemd's slices) stay as they are.
func lockCgroupLimits(dir string) error {
	es, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range es {
		fi, err := e.Info()
		if err != nil || !cgroupLocked(e.Name(), fi.Mode()) {
			continue
		}
		if err := bindReadOnly(filepath.Join(dir, e.Name())); err != nil {
			return fmt.Errorf("making %s read-only: %w", e.Name(), err)
		}
	}
	return nil
}

// bindReadOnly bind mounts the file path read-only onto itself, through
// no symlink.
func bindReadOnly(path string) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	p := "/proc/self/fd/" + strconv.Itoa(fd)
	if err := unix.Mount(p, p, "", unix.MS_BIND, ""); err != nil {
		return err
	}
	return unix.Mount("", path, "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "")
}

// remountNosuid remounts the mount at dir, a bind mount of the host's,
// nosuid and nodev, its other flags as they are: a setuid file or a
// device node in /work or the home, which root of this machine or of
// another one left there, raises nothing in the machine. dir is reached
// through no symlink and must be a mount's root.
func remountNosuid(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return fmt.Errorf("%q: not an absolute path", dir)
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, dir, &unix.OpenHow{
		Flags: unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	defer unix.Close(fd)
	var sx unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_BASIC_STATS, &sx); err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	if sx.Attributes_mask&unix.STATX_ATTR_MOUNT_ROOT != 0 && sx.Attributes&unix.STATX_ATTR_MOUNT_ROOT == 0 {
		return fmt.Errorf("%s is no mount", dir)
	}
	var st unix.Statfs_t
	if err := unix.Fstatfs(fd, &st); err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	flags := unix.MS_REMOUNT | unix.MS_BIND | unix.MS_NOSUID | unix.MS_NODEV | mountFlags(&st)
	if int64(st.Flags)&unix.ST_RDONLY != 0 {
		flags |= unix.MS_RDONLY
	}
	if err := unix.Mount("", "/proc/self/fd/"+strconv.Itoa(fd), "", flags, ""); err != nil {
		return fmt.Errorf("making %s nosuid,nodev: %w", dir, err)
	}
	return nil
}

// tmpSize is the size= option of a machine's /tmp, of memMax, its
// cgroup's memory.max: a quarter of the limit, at least 256 MiB; a
// quarter of the host's memory without one (tmpBytes).
func tmpSize(memMax string) string {
	n, err := strconv.ParseInt(strings.TrimSpace(memMax), 10, 64)
	if err != nil || n <= 0 {
		return "size=25%"
	}
	return "size=" + strconv.FormatInt(tmpBytes(n, 0)>>10, 10) + "k"
}

// mountTmp mounts systemd's tmp.mount on /tmp: on the dir itself, never
// where a symlink there points; its size bound (tmpSize), as it is
// memory.
func mountTmp() error {
	fd, err := unix.Open("/tmp", unix.O_PATH|unix.O_NOFOLLOW|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("/tmp: %w", err)
	}
	defer unix.Close(fd)
	memMax, _ := os.ReadFile("/sys/fs/cgroup/memory.max")
	err = unix.Mount("tmpfs", "/proc/self/fd/"+strconv.Itoa(fd), "tmpfs",
		unix.MS_NOSUID|unix.MS_NODEV|unix.MS_STRICTATIME, "mode=1777,"+tmpSize(string(memMax))+",nr_inodes=1m")
	if err != nil {
		return fmt.Errorf("mounting a tmpfs on /tmp: %w", err)
	}
	return nil
}
