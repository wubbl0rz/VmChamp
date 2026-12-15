package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// ContainerBoot (`vmchamp internal container-boot`) runs privileged before
// systemd: cgroup tree writable except the limits, binds nosuid,nodev, a
// tmpfs on /tmp where the distro has tmp.mount (systemd cannot without
// CAP_SYS_ADMIN), then bootReady. Only syscalls: it runs nothing of the
// machine's and avoids following symlinks.
func ContainerBoot(binds []string) error {
	return containerBoot("/", binds)
}

// containerBoot mounts only when root is "/" (tests use another root).
func containerBoot(root string, binds []string) error {
	mounts := root == "/"
	if mounts {
		// MS_BIND changes only this mount's flag; a superblock remount
		// would reconfigure the host's cgroup2 options.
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
		cgroupHandOver("/sys/fs/cgroup")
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

// mountFlags are st's flags a bind remount must keep (nosuid, nodev, noexec, atime), not ro.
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

// openCgroup locks the limits while the tree is still read-only, then makes
// it writable. The other order would leave the limits writable meanwhile,
// while PID 1 (the image's sh, replaceable by root inside) already runs. A
// bind mount needs no write access, and the later remount does not touch
// the locked files' mounts. If locking fails the tree stays read-only.
func openCgroup(lock, writable func() error) error {
	if err := lock(); err != nil {
		return err
	}
	return writable()
}

// ContainerHandOver (`vmchamp internal container-boot --cgroup`) is
// cgroupHandOver where the engine starts systemd itself (Podman): the
// first process start runs in the machine, before the tap client and any
// login. systemd may be anywhere in its start: moved into init.scope
// before it looks, it takes the parent as its root; after, the scope is
// its own.
func ContainerHandOver() error {
	cgroupHandOver("/sys/fs/cgroup")
	return nil
}

// cgroupInitScope is where systemd puts itself; started in it, it takes
// the parent as its root (manager_setup_cgroup chops the suffix off).
const cgroupInitScope = "init.scope"

// cgroupWrite writes s into a cgroup file (tests replace it).
var cgroupWrite = func(path, s string) error {
	return os.WriteFile(path, []byte(s), 0)
}

// cgroupHandOver moves every process of the machine's root cgroup (PID 1,
// this one) into init.scope and turns pids and memory on for the cgroups
// below, before systemd runs. An engine's exec joins the root cgroup as
// long as no controller is on there, and systemd moves the root's
// processes out only once, at its start: a process that arrives after
// that sits in the root, and the kernel then refuses systemd every
// controller (EBUSY, no processes in a cgroup that hands controllers
// down) for as long as it lives; the tap client lives as long as the
// machine. No unit has a limit then, and rootless Podman runs nothing
// ("crun: controller pids is not available"). With a controller on, the
// engine cannot put a process into the root and takes PID 1's cgroup.
// Best effort: left undone, the machine boots as before.
func cgroupHandOver(dir string) {
	scope := filepath.Join(dir, cgroupInitScope)
	if err := os.Mkdir(scope, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return
	}
	has, _ := os.ReadFile(filepath.Join(dir, "cgroup.controllers"))
	var on []string
	for _, c := range []string{"pids", "memory"} {
		if slices.Contains(strings.Fields(string(has)), c) {
			on = append(on, "+"+c)
		}
	}
	// Again while a process arrived meanwhile (an exec, a child of PID 1).
	for range 100 {
		procs, err := os.ReadFile(filepath.Join(dir, "cgroup.procs"))
		if err != nil {
			return
		}
		for _, pid := range strings.Fields(string(procs)) {
			cgroupWrite(filepath.Join(scope, "cgroup.procs"), pid) // gone meanwhile: fine
		}
		busy := false
		for _, c := range on {
			if err := cgroupWrite(filepath.Join(dir, "cgroup.subtree_control"), c); errors.Is(err, unix.EBUSY) {
				busy = true
			}
		}
		if !busy {
			return
		}
	}
}

// cgroupTypeErr: systemd needs a domain cgroup. A dockerd without delegated
// cgroup2 controllers (e.g. nested in a container) gives threaded ones,
// where systemd exits at once without a message.
func cgroupTypeErr(typ string) error {
	switch t := strings.TrimSpace(typ); t {
	case "domain", "":
		return nil
	default:
		return fmt.Errorf("the machine cgroup is %q, systemd needs a domain cgroup: %s", t, cgroupHint)
	}
}

// cgroupFree stay writable in the machine's root cgroup: systemd writes
// them and they concern only the machine.
var cgroupFree = []string{
	"cgroup.procs", "cgroup.threads", "cgroup.subtree_control", "cgroup.type",
	"cgroup.freeze", "cgroup.kill", "cgroup.pressure", "memory.reclaim",
}

// cgroupLocked: every writable file but cgroupFree and *.pressure (PSI
// triggers) is locked: limits, weights, cpusets.
func cgroupLocked(name string, mode os.FileMode) bool {
	return mode.IsRegular() && mode.Perm()&0o222 != 0 && !slices.Contains(cgroupFree, name) && !strings.HasSuffix(name, ".pressure")
}

// lockCgroupLimits bind-mounts each cgroupLocked file in dir read-only onto
// itself. Without nsdelegate on the host's cgroup2, root inside could
// otherwise raise the engine's CPU/memory limits; without CAP_SYS_ADMIN it
// cannot unmount the binds. Child cgroups are untouched.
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

// bindReadOnly bind mounts path read-only onto itself, following no symlink.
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

// remountNosuid adds nosuid,nodev to the host bind mount at dir (a mount
// root, reached without symlinks), so setuid files or device nodes left in
// /work or the home by root of any machine grant nothing.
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

// tmpSize is /tmp's size= from memory.max (tmpBytes), 25% without a limit.
func tmpSize(memMax string) string {
	n, err := strconv.ParseInt(strings.TrimSpace(memMax), 10, 64)
	if err != nil || n <= 0 {
		return "size=25%"
	}
	return "size=" + strconv.FormatInt(tmpBytes(n, 0)>>10, 10) + "k"
}

// mountTmp does systemd's tmp.mount on /tmp itself (no symlink), size-bound as it is memory.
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
