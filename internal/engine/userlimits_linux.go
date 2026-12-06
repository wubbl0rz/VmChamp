package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// userLimitsDir holds the per-user limits of the reader's user
// namespace (inotify instances and watches, fanotify, namespaces of
// each kind): what one uid of that namespace may have at once.
const userLimitsDir = "/proc/sys/user"

// hostUserLimits are the per-user limits a machine on the local
// rootless Podman gets (ContainerLimits): half of what this host allows
// the user (userLimitsDir here), "max_NAME=VALUE", sorted; none where
// it cannot read them.
func hostUserLimits() []string {
	return userLimitsOf(userLimitsDir)
}

// userLimitsOf is hostUserLimits from the dir dir.
func userLimitsOf(dir string) []string {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range es {
		if !userLimitName(e.Name()) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		if err != nil || n < 0 {
			continue
		}
		out = append(out, e.Name()+"="+strconv.FormatInt(n/2, 10))
	}
	slices.Sort(out)
	return out
}

// userLimitName tells whether name is a limit of userLimitsDir: max_ and
// a word.
func userLimitName(name string) bool {
	w, ok := strings.CutPrefix(name, "max_")
	return ok && w != "" && strings.Trim(w, "abcdefghijklmnopqrstuvwxyz_") == ""
}

// ContainerLimits is `vmchamp internal container-limits max_NAME=VALUE...`
// (userLimitsCmd): run privileged in a machine on rootless Podman each
// time it starts, before anyone logs in, it lowers the per-user limits
// of the machine's user namespace (userLimitsDir) to the values given
// (hostUserLimits: half the host's). The machine's charges (inotify
// instances, watches, namespaces) also count against the host user who
// owns the namespace, so without them a machine could use up the host
// user's and every inotify_init() of their editors and file watchers
// would fail (audit LC-2). A value is only ever lowered. /proc/sys is
// read-only in the machine: a detached copy of the mount, made writable,
// takes the writes and goes with its fd. Root in the machine can raise
// nothing again: that takes CAP_SYS_RESOURCE and a writable mount (no
// CAP_SYS_ADMIN). Refused in the host's own user namespace: there the
// limits are the host's.
func ContainerLimits(kv []string) error {
	initial, err := initialUserNS()
	if err != nil {
		return err
	}
	if initial {
		return errors.New("container-limits: in the host's user namespace (its limits are the host's)")
	}
	tree, err := unix.OpenTree(unix.AT_FDCWD, userLimitsDir, unix.OPEN_TREE_CLONE|unix.OPEN_TREE_CLOEXEC|unix.AT_SYMLINK_NOFOLLOW)
	if err != nil {
		return fmt.Errorf("a copy of %s: %w", userLimitsDir, err)
	}
	defer unix.Close(tree)
	if err := unix.MountSetattr(tree, "", unix.AT_EMPTY_PATH, &unix.MountAttr{Attr_clr: unix.MOUNT_ATTR_RDONLY}); err != nil {
		return fmt.Errorf("making the copy of %s writable: %w", userLimitsDir, err)
	}
	for _, x := range kv {
		name, v, _ := strings.Cut(x, "=")
		want, err := strconv.ParseInt(v, 10, 64)
		if !userLimitName(name) || err != nil || want < 0 {
			return fmt.Errorf("container-limits: %q: want max_NAME=VALUE", x)
		}
		if err := lowerLimit(tree, name, want); err != nil {
			return fmt.Errorf("%s/%s: %w", userLimitsDir, name, err)
		}
	}
	return nil
}

// lowerLimit writes want to the limit name in the dir dirfd unless it
// is that low already. One this kernel does not have is left out.
func lowerLimit(dirfd int, name string, want int64) error {
	fd, err := unix.Openat(dirfd, name, unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	b := make([]byte, 32)
	n, err := f.Read(b)
	if err != nil {
		return err
	}
	have, err := strconv.ParseInt(strings.TrimSpace(string(b[:n])), 10, 64)
	if err == nil && have <= want {
		return nil
	}
	_, err = f.WriteAt([]byte(strconv.FormatInt(want, 10)+"\n"), 0)
	return err
}

// initialUserNS tells whether this process is in the host's own user
// namespace: its uid map is the whole range onto itself.
func initialUserNS() (bool, error) {
	b, err := os.ReadFile("/proc/self/uid_map")
	if err != nil {
		return false, err
	}
	return isInitialUIDMap(string(b)), nil
}

// isInitialUIDMap tells whether the uid_map m is the initial user
// namespace's.
func isInitialUIDMap(m string) bool {
	return strings.Join(strings.Fields(m), " ") == "0 0 4294967295"
}
