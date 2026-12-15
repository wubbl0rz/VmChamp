package engine

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// The machine's own limits are locked; what systemd writes at its root
// is not.
func TestCgroupLocked(t *testing.T) {
	for name, want := range map[string]bool{
		"memory.max": true, "memory.high": true, "memory.swap.max": true, "cpu.max": true, "pids.max": true,
		"cpu.weight": true, "io.max": true, "cpuset.cpus": true, "cgroup.max.descendants": true, "cgroup.max.depth": true,
		"cgroup.procs": false, "cgroup.subtree_control": false, "cgroup.threads": false, "cgroup.kill": false,
		"memory.pressure": false, "memory.reclaim": false,
	} {
		if got := cgroupLocked(name, 0o644); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if cgroupLocked("memory.current", 0o444) || cgroupLocked("memory.max", os.ModeDir|0o755) {
		t.Error("a read-only file or a dir locked")
	}
}

// Limits are locked while the tree is read-only, and a failed lock leaves it read-only:
// the machine's PID 1 already runs, so the limits must never be writable.
func TestOpenCgroupLocksFirst(t *testing.T) {
	var steps []string
	err := openCgroup(func() error { steps = append(steps, "lock"); return nil },
		func() error { steps = append(steps, "writable"); return nil })
	if err != nil || strings.Join(steps, " ") != "lock writable" {
		t.Errorf("steps %v, %v; want lock, then writable", steps, err)
	}
	steps = nil
	err = openCgroup(func() error { steps = append(steps, "lock"); return errors.New("EPERM") },
		func() error { steps = append(steps, "writable"); return nil })
	if err == nil || strings.Join(steps, " ") != "lock" {
		t.Errorf("failed lock: steps %v, %v; want the tree left read-only", steps, err)
	}
}

// The real mounts, in a user and mount namespace of their own (unshare):
// on a read-only tree, lockCgroupLimits binds the limits read-only; the
// tree made writable after, they stay read-only, the free files do not.
func TestOpenCgroupMounts(t *testing.T) {
	if dir := os.Getenv("VMCHAMP_TEST_CGROUP_DIR"); dir != "" {
		openCgroupChild(dir)
		return
	}
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		t.Skip("no unshare")
	}
	dir := t.TempDir()
	for _, f := range []string{"memory.max", "cgroup.procs"} {
		os.WriteFile(filepath.Join(dir, f), []byte("1\n"), 0o644)
	}
	if out, err := exec.Command(unshare, "-Urm", "true").CombinedOutput(); err != nil {
		t.Skipf("no user namespaces: %v %s", err, out)
	}
	cmd := exec.Command(unshare, "-Urm", os.Args[0], "-test.run=^TestOpenCgroupMounts$")
	cmd.Env = append(os.Environ(), "VMCHAMP_TEST_CGROUP_DIR="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "memory.max read-only, cgroup.procs writable") {
		t.Errorf("%v\n%s", err, out)
	}
}

// openCgroupChild is TestOpenCgroupMounts in the namespaces: dir mounted
// read-only as Docker mounts the tree, then openCgroup as containerBoot.
func openCgroupChild(dir string) {
	fail := func(f string, a ...any) { fmt.Printf(f+"\n", a...); os.Exit(1) }
	if err := unix.Mount(dir, dir, "", unix.MS_BIND, ""); err != nil {
		fail("bind: %v", err)
	}
	// The flags the mount has stay (in a user namespace they are locked).
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		fail("statfs: %v", err)
	}
	flags := unix.MS_REMOUNT | unix.MS_BIND | mountFlags(&st)
	if err := unix.Mount("", dir, "", flags|unix.MS_RDONLY, ""); err != nil {
		fail("read-only: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte("2\n"), 0o644); !errors.Is(err, unix.EROFS) {
		fail("not read-only: %v", err)
	}
	err := openCgroup(func() error { return lockCgroupLimits(dir) }, func() error {
		return unix.Mount("", dir, "", flags, "")
	})
	if err != nil {
		fail("openCgroup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "memory.max"), []byte("max\n"), 0o644); !errors.Is(err, unix.EROFS) {
		fail("memory.max writable: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte("2\n"), 0o644); err != nil {
		fail("cgroup.procs: %v", err)
	}
	fmt.Println("memory.max read-only, cgroup.procs writable")
	os.Exit(0)
}

// systemd boots only in a domain cgroup: a threaded one (a dockerd in a
// container without delegated controllers) fails with the hint.
func TestCgroupTypeErr(t *testing.T) {
	for _, typ := range []string{"domain\n", ""} {
		if err := cgroupTypeErr(typ); err != nil {
			t.Errorf("%q: %v", typ, err)
		}
	}
	for _, typ := range []string{"threaded\n", "domain threaded\n", "domain invalid\n"} {
		err := cgroupTypeErr(typ)
		if err == nil || !strings.Contains(err.Error(), strings.TrimSpace(typ)) || !strings.Contains(err.Error(), "subtree_control") {
			t.Errorf("%q: %v", typ, err)
		}
	}
}

// Outside "/" containerBoot only writes the mark, through no symlink.
func TestContainerBootMark(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "run"), 0o755)
	if err := containerBoot(root, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, bootReady)); err != nil {
		t.Fatal(err)
	}
	evil := t.TempDir()
	os.Remove(filepath.Join(root, bootReady))
	os.Symlink(filepath.Join(evil, "x"), filepath.Join(root, bootReady))
	if err := containerBoot(root, nil); err == nil {
		t.Error("followed a symlink")
	}
	if _, err := os.Lstat(filepath.Join(evil, "x")); err == nil {
		t.Error("wrote through a symlink")
	}
}

// remountNosuid, for real, in a user and mount namespace of its own
// (unshare): a bind mount of a dir becomes nosuid,nodev and stays
// writable; a read-only one stays read-only; a dir that is no mount, a
// symlink on the way and a relative path are refused.
func TestRemountNosuid(t *testing.T) {
	if dir := os.Getenv("VMCHAMP_TEST_NOSUID_DIR"); dir != "" {
		remountNosuidChild(dir)
		return
	}
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		t.Skip("no unshare")
	}
	if out, err := exec.Command(unshare, "-Urm", "true").CombinedOutput(); err != nil {
		t.Skipf("no user namespaces: %v %s", err, out)
	}
	dir := t.TempDir()
	for _, d := range []string{"rw", "ro", "plain", "real"} {
		os.Mkdir(filepath.Join(dir, d), 0o755)
	}
	os.Symlink("real", filepath.Join(dir, "link"))
	cmd := exec.Command(unshare, "-Urm", os.Args[0], "-test.run=^TestRemountNosuid$")
	cmd.Env = append(os.Environ(), "VMCHAMP_TEST_NOSUID_DIR="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "nosuid,nodev; ro stays; refused: plain, link, relative") {
		t.Errorf("%v\n%s", err, out)
	}
}

// remountNosuidChild is TestRemountNosuid in the namespaces.
func remountNosuidChild(dir string) {
	fail := func(f string, a ...any) { fmt.Printf(f+"\n", a...); os.Exit(1) }
	rw, ro := filepath.Join(dir, "rw"), filepath.Join(dir, "ro")
	for _, d := range []string{rw, ro, filepath.Join(dir, "real")} {
		if err := unix.Mount(d, d, "", unix.MS_BIND, ""); err != nil {
			fail("bind %s: %v", d, err)
		}
	}
	var st unix.Statfs_t
	if err := unix.Statfs(ro, &st); err != nil {
		fail("statfs: %v", err)
	}
	// The flags the mount has stay (in a user namespace they are locked).
	if err := unix.Mount("", ro, "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY|mountFlags(&st), ""); err != nil {
		fail("read-only: %v", err)
	}
	flags := func(d string) int64 {
		var st unix.Statfs_t
		if err := unix.Statfs(d, &st); err != nil {
			fail("statfs %s: %v", d, err)
		}
		return int64(st.Flags)
	}
	for _, d := range []string{rw, ro} {
		if err := remountNosuid(d); err != nil {
			fail("remountNosuid %s: %v", d, err)
		}
		if f := flags(d); f&unix.ST_NOSUID == 0 || f&unix.ST_NODEV == 0 {
			fail("%s: flags %#x", d, f)
		}
	}
	if flags(rw)&unix.ST_RDONLY != 0 || os.WriteFile(filepath.Join(rw, "f"), nil, 0o644) != nil {
		fail("rw made read-only")
	}
	if flags(ro)&unix.ST_RDONLY == 0 {
		fail("ro made writable")
	}
	real := flags(filepath.Join(dir, "real"))
	for _, d := range []string{filepath.Join(dir, "plain"), filepath.Join(dir, "link"), "rel/dir"} {
		if err := remountNosuid(d); err == nil {
			fail("remountNosuid %s: no error", d)
		}
	}
	if flags(filepath.Join(dir, "real")) != real {
		fail("through the link")
	}
	fmt.Println("nosuid,nodev; ro stays; refused: plain, link, relative")
	os.Exit(0)
}

// /tmp is a quarter of the machine's memory limit, a quarter of the
// host's without one.
func TestTmpSize(t *testing.T) {
	for memMax, want := range map[string]string{
		"8589934592\n": "size=2097152k", "max\n": "size=25%", "": "size=25%", "104857600": "size=262144k",
	} {
		if got := tmpSize(memMax); got != want {
			t.Errorf("tmpSize(%q) = %q, want %q", memMax, got, want)
		}
	}
}

// Before systemd runs, every process of the root cgroup goes into
// init.scope and pids and memory are on below the root; a process that
// arrives meanwhile (EBUSY) is moved too. Without that an exec landing
// in the root after systemd's start kept every controller off ("crun:
// controller pids is not available", podpids 2026-12-15).
func TestCgroupHandOver(t *testing.T) {
	dir := t.TempDir()
	for f, s := range map[string]string{"cgroup.controllers": "cpuset cpu io memory hugetlb pids rdma misc\n", "cgroup.procs": "1\n7\n"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := cgroupWrite
	defer func() { cgroupWrite = old }()
	var moved, on []string
	procs := filepath.Join(dir, "cgroup.procs")
	late := true
	cgroupWrite = func(path, s string) error {
		switch rel, _ := filepath.Rel(dir, path); rel {
		case "init.scope/cgroup.procs":
			moved = append(moved, s)
			b, _ := os.ReadFile(procs)
			os.WriteFile(procs, []byte(strings.ReplaceAll("\n"+string(b), "\n"+s+"\n", "\n")[1:]), 0o644)
		case "cgroup.subtree_control":
			if late {
				// An exec arrived after the first pass.
				late = false
				os.WriteFile(procs, []byte("42\n"), 0o644)
			}
			if b, _ := os.ReadFile(procs); len(b) > 0 {
				return &os.PathError{Op: "write", Path: path, Err: unix.EBUSY}
			}
			on = append(on, s)
		default:
			t.Errorf("wrote %q to %s", s, rel)
		}
		return nil
	}
	cgroupHandOver(dir)
	if fi, err := os.Stat(filepath.Join(dir, "init.scope")); err != nil || !fi.IsDir() {
		t.Errorf("no init.scope: %v", err)
	}
	if got := strings.Join(moved, " "); got != "1 7 42" {
		t.Errorf("moved %q, want 1 7 42", got)
	}
	if got := strings.Join(on, " "); got != "+pids +memory" {
		t.Errorf("turned on %q, want pids and memory", got)
	}
	// An engine that gives no pids or memory: nothing to turn on, no loop.
	dir2 := t.TempDir()
	os.WriteFile(filepath.Join(dir2, "cgroup.controllers"), []byte("cpu\n"), 0o644)
	os.WriteFile(filepath.Join(dir2, "cgroup.procs"), []byte("1\n"), 0o644)
	moved, on = nil, nil
	cgroupWrite = func(path, s string) error {
		if strings.HasSuffix(path, "subtree_control") {
			on = append(on, s)
		}
		return nil
	}
	cgroupHandOver(dir2)
	if len(on) != 0 {
		t.Errorf("turned on %q with neither pids nor memory there", on)
	}
}
