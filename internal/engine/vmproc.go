package engine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// sunPathMax is sockaddr_un's sun_path size, the NUL included.
const sunPathMax = 108

// sockNameMax is room for the longest socket name in a runtime dir
// (fs-<tag>.sock, qmp.sock, net.sock, vsock/vsock-vu.sock, console.sock).
const sockNameMax = 24

// helperExes maps a pidfile's name (up to the first '-' or '.') to the
// exe base names its process may have; others are never killed.
var helperExes = map[string][]string{
	"qemu":      {qemuBin},
	"virtiofsd": {"virtiofsd"},
	"vsockd":    {vsockdName},
}

// selfHelpers maps the pidfile names of vmchamp's own helpers to their
// subcommand. Those are told by their argv, not their exe's name: the
// vmchamp that started one may have another file name than this one
// (a build of its own, a renamed or replaced binary).
var selfHelpers = map[string]string{
	"vsockwatch": "vsockd",
	"netd":       "netd",
	"consoled":   "consoled",
}

// supervisors are helpers that start another again when it ends:
// killHelpers ends them first.
var supervisors = []string{"vsockwatch"}

// selfIs tells whether pid is a vmchamp helper of this user running
// internal command sub for the runtime dir dir: its argv is `vmchamp
// internal sub …` and one of sub's arguments is dir or a path in it. A
// reused pid is not (its argv has no private 0700 dir of this user's
// machine), nor a zombie (no argv).
func selfIs(pid int, sub, dir string) bool {
	proc := "/proc/" + strconv.Itoa(pid)
	var st unix.Stat_t
	if unix.Stat(proc, &st) != nil || int(st.Uid) != os.Getuid() {
		return false
	}
	b, err := procCmdline(pid)
	if err != nil {
		return false
	}
	s, args := internalSub(strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"))
	if s != sub {
		return false
	}
	dir = filepath.Clean(dir)
	return slices.ContainsFunc(args, func(a string) bool {
		return a == dir || strings.HasPrefix(a, dir+"/")
	})
}

// cmdlineWait bounds how long procCmdline waits for the argv of a
// process in execve.
const cmdlineWait = time.Second

// procCmdline is /proc/<pid>/cmdline, once the process is past execve.
// Right after cmd.Start it may not be: the child may still show the
// argv of the process that forked it (with PF_FORKNOEXEC set), even
// though its close-on-exec fds (whose close ends cmd.Start) are closed
// already; then for a while it has none, until the kernel sets up the
// new argv. So for a live user process in either state it waits (up to
// cmdlineWait); a zombie or kernel thread has no argv for good.
func procCmdline(pid int) ([]byte, error) {
	proc := "/proc/" + strconv.Itoa(pid)
	end := time.Now().Add(cmdlineWait)
	for wait := 100 * time.Microsecond; ; wait = min(2*wait, 10*time.Millisecond) {
		// stat first: once it shows the exec done, cmdline is the new one.
		st, err := os.ReadFile(proc + "/stat")
		if err != nil {
			return nil, err
		}
		b, err := os.ReadFile(proc + "/cmdline")
		if err != nil || time.Now().After(end) {
			return b, err
		}
		live, forked := procState(string(st))
		if !live || len(b) > 0 && !forked {
			return b, nil
		}
		time.Sleep(wait)
	}
}

// procState reads a /proc/<pid>/stat line: live tells whether it is of
// a process that has or will have an argv (neither dead nor a zombie nor
// a kernel thread), forked whether it has not called execve yet since
// its fork (PF_FORKNOEXEC).
func procState(stat string) (live, forked bool) {
	i := strings.LastIndexByte(stat, ')')
	if i < 0 {
		return false, false
	}
	// f[0] is field 3 (state), f[6] field 9 (flags).
	f := strings.Fields(stat[i+1:])
	if len(f) < 7 || strings.ContainsAny(f[0], "ZXx") {
		return false, false
	}
	flags, err := strconv.ParseUint(f[6], 10, 64)
	const pfForkNoExec, pfKthread = 0x40, 0x00200000
	if err != nil || flags&pfKthread != 0 {
		return false, false
	}
	return true, flags&pfForkNoExec != 0
}

// helperIs tells whether pid is the helper of pidfile name in the
// runtime dir dir.
func helperIs(pid int, name, dir string) bool {
	if sub, ok := selfHelpers[name]; ok {
		return selfIs(pid, sub, dir)
	}
	exes, ok := helperExes[name]
	return ok && exeIs(pid, exes)
}

// vmRuntimeDir is the 0700 dir for name's pids and sockets:
// $XDG_RUNTIME_DIR/vmchamp/<sha256(name)[:12]>, else
// /tmp/vmchamp-<uid>/<...>. It makes the dir.
func vmRuntimeDir(name string) (string, error) {
	return runDirMake(vmRuntimePath(name))
}

// PortsDir is the 0700 dir of the registry of the ports netd forwards
// into machines (netd.Ports), the same for all machines of the user,
// whatever their $XDG_RUNTIME_DIR or $TMPDIR (a CI run, another session
// setup): /run/user/<uid>/vmchamp/ports if logind made the user's dir,
// else /tmp/vmchamp-<uid>/ports. It makes the dir.
func PortsDir() (string, error) {
	base := userBase()
	if err := ownDir(base); err != nil {
		return "", err
	}
	dir := filepath.Join(base, "ports")
	return dir, ownDir(dir)
}

// PortsDirs are both places of PortsDir, made or not: netd looks into
// each (a machine started while logind's dir was not there claims in
// the other).
func PortsDirs() []string {
	var dirs []string
	for _, b := range portsBases() {
		dirs = append(dirs, filepath.Join(b, "ports"))
	}
	return dirs
}

// portsBases are the parents of PortsDir: logind's, then /tmp's.
func portsBases() []string {
	return []string{filepath.Join(userRunDir(), "vmchamp"), filepath.Join(portsTmp, "vmchamp-"+strconv.Itoa(os.Getuid()))}
}

// userBase is the parent of PortsDir, made or not: the user's dir of
// vmchamp whatever $XDG_RUNTIME_DIR or $TMPDIR say, logind's if it is
// there, else /tmp's. What every vmchamp of the user must find, also one
// started from another session setup, lives there: the ports registry
// and the runtime dirs of the containers' netds (containerRunPath).
func userBase() string {
	bases := portsBases()
	if userRunOK() {
		return bases[0]
	}
	return bases[1]
}

// userRunOK tells whether logind's dir of the user is there, a dir of
// the user's.
func userRunOK() bool {
	var st unix.Stat_t
	x := userRunDir()
	return unix.Stat(x, &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR && int(st.Uid) == os.Getuid()
}

// userRunDir is logind's runtime dir of the user (tests change it, or
// other packages' tests with TestUserRunEnv).
var userRunDir = func() string {
	if d := os.Getenv(TestUserRunEnv); d != "" {
		return d
	}
	return "/run/user/" + strconv.Itoa(os.Getuid())
}

// TestUserRunEnv (only for tests) is a dir that stands for logind's
// runtime dir of the user (userBase): the tests of other packages keep
// their containers' runtime dirs and ports registry out of the real
// one, which every vmchamp of the user shares.
const TestUserRunEnv = "VMCHAMP_TEST_USER_RUN"

// portsTmp is where PortsDir goes without logind's dir: /tmp, not
// $TMPDIR (tests change it).
var portsTmp = "/tmp"

// vmRuntimePath is vmRuntimeDir's dir and its parent, made or not.
func vmRuntimePath(name string) (base, dir string) {
	// Without $XDG_RUNTIME_DIR (cron, su, a service) the user's
	// /run/user/<uid> if logind made it: the pidfiles of the machines
	// started from a session are there, else they would seem stopped.
	for _, x := range []string{os.Getenv("XDG_RUNTIME_DIR"), userRunDir()} {
		if !filepath.IsAbs(x) {
			continue
		}
		var st unix.Stat_t
		if unix.Stat(x, &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR && int(st.Uid) == os.Getuid() {
			base = filepath.Join(x, "vmchamp")
			break
		}
	}
	if base == "" {
		base = filepath.Join(os.TempDir(), "vmchamp-"+strconv.Itoa(os.Getuid()))
	}
	return base, runDirIn(base, name)
}

// runDirIn is the runtime dir of name in base.
func runDirIn(base, name string) string {
	sum := sha256.Sum256([]byte(name))
	return filepath.Join(base, hex.EncodeToString(sum[:])[:12])
}

// runDirMake makes the runtime dir dir in base (both 0700, checked).
func runDirMake(base, dir string) (string, error) {
	if err := ownDir(base); err != nil {
		return "", err
	}
	if len(dir)+1+sockNameMax >= sunPathMax {
		return "", fmt.Errorf("runtime dir %s: too long for unix sockets", dir)
	}
	return dir, ownDir(dir)
}

// runDirRead is dir in base for a look only: it makes nothing. A dir not
// there is fine, it holds no pidfile; one there must pass ownDir's check.
func runDirRead(base, dir string) (string, error) {
	for _, d := range []string{base, dir} {
		if err := privateDir(d); errors.Is(err, os.ErrNotExist) {
			break
		} else if err != nil {
			return "", err
		}
	}
	return dir, nil
}

// vmRuntimeDirRead is vmRuntimeDir for a look only (status, ls): it
// makes nothing. A dir not there is fine, it holds no pidfile; one there
// must pass ownDir's check.
func vmRuntimeDirRead(name string) (string, error) {
	return runDirRead(vmRuntimePath(name))
}

// ownDir makes dir 0700 if missing and checks it is a real dir of ours
// that nobody else can write.
func ownDir(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return privateDir(dir)
}

// privateDir checks dir is a real dir of ours that nobody else can write.
func privateDir(dir string) error {
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || int(st.Uid) != os.Getuid() || st.Mode&0o077 != 0 {
		return fmt.Errorf("runtime dir %s: not a private dir of this user (want mode 0700)", dir)
	}
	return nil
}

// readPid reads a pidfile.
func readPid(path string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid < 1 {
		return 0, fmt.Errorf("pidfile %s: bad pid", path)
	}
	return pid, nil
}

// exeIs tells whether pid runs one of exes (base names); a reused pid or
// a zombie does not.
func exeIs(pid int, exes []string) bool {
	proc := "/proc/" + strconv.Itoa(pid)
	p, err := os.Readlink(proc + "/exe")
	if err != nil {
		// exe is not for us under another gid (sg docker, newgrp): the
		// kernel's ptrace check. Its argv[0] is, of a process of ours;
		// a zombie has none.
		var st unix.Stat_t
		if unix.Stat(proc, &st) != nil || int(st.Uid) != os.Getuid() {
			return false
		}
		b, err := procCmdline(pid)
		if err != nil || len(b) == 0 {
			return false
		}
		p, _, _ = strings.Cut(string(b), "\x00")
	}
	b := filepath.Base(strings.TrimSuffix(p, " (deleted)"))
	for _, e := range exes {
		if b == e {
			return true
		}
	}
	return false
}

// helperPid is the live process of pidfile path, checked by helperIs.
func helperPid(path string) (int, bool) {
	pid, err := readPid(path)
	if err != nil || !helperIs(pid, helperName(path), filepath.Dir(path)) {
		return 0, false
	}
	return pid, true
}

// vmAlive is the pid of the machine's qemu, if it runs.
func vmAlive(runtimeDir string) (int, bool) {
	return helperPid(filepath.Join(runtimeDir, qemuPidFile))
}

// vmProc is a process to wait for, by pidfd: no pid reuse races.
type vmProc struct {
	pid int
	fd  int
}

// kill ends p: SIGTERM, then SIGKILL after grace.
func (p *vmProc) kill(grace time.Duration) {
	p.signal(unix.SIGTERM)
	if !p.wait(grace) {
		p.signal(unix.SIGKILL)
		p.wait(5 * time.Second)
	}
}

// killHelpers ends every helper with a pidfile in dir (exe-checked) and
// removes the pidfiles, supervisors first. It returns the pids it ended.
func killHelpers(dir string, only ...string) []int {
	files, _ := filepath.Glob(filepath.Join(dir, "*.pid"))
	var pids []int
	for _, f := range helperOrder(files) {
		n := helperName(f)
		if len(only) > 0 && !slices.Contains(only, n) {
			continue
		}
		if pid, ok := helperPid(f); ok {
			if p, ok := openProc(pid, n, dir); ok {
				p.kill(2 * time.Second)
				p.close()
				pids = append(pids, pid)
			}
		}
		os.Remove(f)
	}
	return pids
}

// helperName is the helper of a pidfile: its name up to the first '-'
// or '.'.
func helperName(pidfile string) string {
	n := filepath.Base(pidfile)
	return n[:strings.IndexAny(n, "-.")]
}

// helperOrder is pidfiles, those of supervisors first.
func helperOrder(pidfiles []string) []string {
	rank := func(f string) int {
		if slices.Contains(supervisors, helperName(f)) {
			return 0
		}
		return 1
	}
	return slices.SortedStableFunc(slices.Values(pidfiles), func(a, b string) int { return cmp.Compare(rank(a), rank(b)) })
}

// vmCleanup ends all helpers of a runtime dir and removes it.
func vmCleanup(runtimeDir string) []int {
	pids := killHelpers(runtimeDir)
	os.RemoveAll(runtimeDir)
	return pids
}

// vmStart boots spec: ends a stale qemu, virtiofsd and vsock device of
// its runtime dir, starts one virtiofsd per share and the vsock device
// (spec.Vsock: vmchamp internal vsockd), the console's vmchamp internal consoled
// (spec.ConsoleCap), then qemu, all detached (own session),
// and returns qemu's pid once its pidfile and QMP socket are there. The
// forwarder (spec.NetSocket) is the caller's and must already listen. A
// running machine is an error.
func vmStart(ctx context.Context, spec VMSpec) (int, error) {
	if err := checkSpec(spec); err != nil {
		return 0, err
	}
	dir := spec.RuntimeDir
	if pid, ok := vmAlive(dir); ok {
		return 0, fmt.Errorf("vm %s: already running (pid %d)", spec.Name, pid)
	}
	if err := ownDir(dir); err != nil {
		return 0, err
	}
	killHelpers(dir, "qemu", "virtiofsd", "vsockwatch", "vsockd", "consoled")
	for _, f := range []string{qmpSockFile, statsQMPFile, qemuErrFile} {
		os.Remove(filepath.Join(dir, f))
	}
	if spec.NetSocket != "" {
		if fi, err := os.Stat(spec.NetSocket); err != nil || fi.Mode()&os.ModeSocket == 0 {
			return 0, fmt.Errorf("vm %s: no network socket %s", spec.Name, spec.NetSocket)
		}
	}
	ok := false
	defer func() {
		if !ok {
			killHelpers(dir, "qemu", "virtiofsd", "vsockwatch", "vsockd", "consoled")
		}
	}()
	for _, sh := range spec.Shares {
		if err := startVirtiofsd(ctx, dir, sh, spec.shareSocket(sh)); err != nil {
			return 0, fmt.Errorf("vm %s: share %s: %w", spec.Name, sh.Dir, err)
		}
	}
	if spec.Vsock {
		if err := startVsockd(ctx, dir); err != nil {
			return 0, fmt.Errorf("vm %s: %w", spec.Name, err)
		}
	}
	if spec.ConsoleCap {
		if err := startConsoled(ctx, dir, spec.ConsoleLog); err != nil {
			return 0, fmt.Errorf("vm %s: %w", spec.Name, err)
		}
	}
	pid, err := startQemu(ctx, spec)
	if err != nil {
		return 0, fmt.Errorf("vm %s: %w", spec.Name, err)
	}
	ok = true
	return pid, nil
}

// startVirtiofsd starts a detached virtiofsd of share sh on socket and
// waits for the socket. Its pidfile is virtiofsd-<tag>.pid.
func startVirtiofsd(ctx context.Context, dir string, sh VMShare, socket string) error {
	tag := sh.Tag
	os.Remove(socket)
	log, err := os.OpenFile(filepath.Join(dir, "virtiofsd-"+tag+".log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	_, bin, _, _, err := VMTools()
	if err != nil {
		return fmt.Errorf("virtiofsd: %w", err)
	}
	if confined() {
		return startVirtiofsdConfined(ctx, dir, sh, socket, bin, log)
	}
	var pinned *os.File
	if sh.Pin {
		// Held until virtiofsd serves it: see pinnedShare.
		if pinned, err = fsutil.OpenDirNoFollow(sh.Dir); err != nil {
			return pinError(err)
		}
		defer pinned.Close()
	}
	cmd := exec.Command(bin, virtiofsdArgs(sh, socket)...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	pidfile := filepath.Join(dir, "virtiofsd-"+tag+".pid")
	if err := os.WriteFile(pidfile, []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return err
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }() // reaps it while we live
	if err := waitFor(ctx, 5*time.Second, exited, func() bool { return isSocket(socket) }); err != nil {
		return fmt.Errorf("virtiofsd: %w%s", err, logTail(log.Name()))
	}
	if pinned != nil {
		pid := cmd.Process.Pid
		if err := waitFor(ctx, pinWait, exited, func() bool { return sandboxRootIs(pid, pinned) }); err != nil {
			cmd.Process.Kill()
			return fmt.Errorf("virtiofsd does not serve the directory checked (%v): a part of %s changed while it started; refused", err, sh.Dir)
		}
	}
	return nil
}

// pinWait is how long startVirtiofsd waits for virtiofsd's sandbox in
// a pinned share's dir; a var for tests.
var pinWait = 5 * time.Second

// confineExe is the vmchamp binary that serves `confine`: this one; a
// var for tests.
var confineExe = os.Executable

// virtiofsdWaiting is what virtiofsd logs once it waits for QEMU.
const virtiofsdWaiting = "Waiting for vhost-user socket connection"

// startVirtiofsdConfined is startVirtiofsd with virtiofsd_sandbox=confine:
// virtiofsd without a sandbox of its own, under `vmchamp internal confine`
// (VirtiofsdConfine). vmchamp opens the shared dir (a pinned one without
// following a symlink, OpenDirNoFollow) and listens on socket; virtiofsd
// gets both as fds, serves that very dir (/proc/self/fd/N, which it
// opens again at every FUSE_INIT: the fd it holds) and may open files
// only below it. It waits until virtiofsd says it waits for QEMU.
func startVirtiofsdConfined(ctx context.Context, dir string, sh VMShare, socket, bin string, log *os.File) error {
	exe, err := confineExe()
	if err != nil {
		return err
	}
	var d *os.File
	if sh.Pin {
		if d, err = fsutil.OpenDirNoFollow(sh.Dir); err != nil {
			return pinError(err)
		}
	} else if d, err = os.Open(sh.Dir); err != nil {
		return err
	}
	defer d.Close()
	if fi, err := d.Stat(); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s: not a directory", sh.Dir)
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return fmt.Errorf("virtiofsd: %w", err)
	}
	ln.SetUnlinkOnClose(false) // virtiofsd serves it
	lf, err := ln.File()
	ln.Close()
	if err != nil {
		return fmt.Errorf("virtiofsd: %w", err)
	}
	defer lf.Close()
	cmd := exec.Command(exe, virtiofsdConfineArgs(sh, bin)...)
	cmd.ExtraFiles = []*os.File{lf, d} // confinedSockFd, confinedDirFd
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	pidfile := filepath.Join(dir, "virtiofsd-"+sh.Tag+".pid")
	if err := os.WriteFile(pidfile, []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return err
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }() // reaps it while we live
	waiting := func() bool {
		b, _ := os.ReadFile(log.Name())
		return strings.Contains(string(b), virtiofsdWaiting)
	}
	if err := waitFor(ctx, 5*time.Second, exited, waiting); err != nil {
		cmd.Process.Kill()
		return fmt.Errorf("virtiofsd (confined): %w%s", err, logTail(log.Name()))
	}
	return nil
}

// pinError is a pinned share's refusal (OpenDirNoFollow).
//
// Why a share is opened and checked so (VMShare.Pin): a
// machine's mounts are recorded as real paths (the user's symlinks
// resolved once, when it was made). At each boot the path is opened
// part by part without following a symlink (fsutil.OpenDirNoFollow), so
// a part some other process swapped for a link since is refused. The
// dir fd itself cannot go to virtiofsd: its namespace sandbox clones the
// shared dir's mount (open_tree) in a mount namespace of its own, which
// refuses a mount of another namespace (EINVAL), and its /proc/self/fd
// is gone there. So virtiofsd gets the path, and once its sandbox is up,
// its root (/proc/<child>/root, after its pivot_root into the dir) must
// be the inode held open: check and mount saw the same dir. qemu starts
// only after that, so the guest never sees another.
func pinError(err error) error {
	if errors.Is(err, fsutil.ErrSymlinkOnPath) {
		return fmt.Errorf("%w: refused; a symlink there now leads elsewhere than when the machine was made. Put the directory back, or make the machine anew (vmchamp rm, then vmchamp start)", err)
	}
	return err
}

// startQemu starts a detached qemu and waits for its pidfile and QMP
// socket.
func startQemu(ctx context.Context, spec VMSpec) (int, error) {
	dir := spec.RuntimeDir
	bin, _, data, _, err := VMTools()
	if err != nil {
		return 0, fmt.Errorf("qemu: %w", err)
	}
	args := qemuArgs(spec, hostCPUVendor())
	if data != "" {
		args = append([]string{"-L", data}, args...)
	}
	errf, err := os.Create(filepath.Join(dir, qemuErrFile))
	if err != nil {
		return 0, err
	}
	defer errf.Close()
	cmd := exec.Command(bin, args...)
	cmd.Stdout, cmd.Stderr = errf, errf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("qemu: %w", err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }() // reaps it while we live
	ready := func() bool {
		pid, ok := vmAlive(dir)
		return ok && pid == cmd.Process.Pid && isSocket(filepath.Join(dir, qmpSockFile))
	}
	if err := waitFor(ctx, 10*time.Second, exited, ready); err != nil {
		cmd.Process.Kill()
		return 0, fmt.Errorf("qemu: %w%s", err, logTail(errf.Name()))
	}
	return cmd.Process.Pid, nil
}

// waitFor polls cond until it holds, exited closes, or d passes. The
// helpers give no readiness signal but the file they create.
func waitFor(ctx context.Context, d time.Duration, exited <-chan struct{}, cond func() bool) error {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	end := time.After(d)
	for !cond() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-exited:
			if cond() {
				return nil
			}
			return errors.New("exited")
		case <-end:
			return errors.New("timed out")
		case <-t.C:
		}
	}
	return nil
}

func isSocket(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode()&os.ModeSocket != 0
}

// logTail is the end of a log file, as ": ..." or "".
func logTail(path string) string {
	b, _ := os.ReadFile(path)
	s := strings.TrimSpace(string(b))
	if len(s) > 1000 {
		s = s[len(s)-1000:]
	}
	if s == "" {
		return ""
	}
	return ": " + s
}

// vmStop shuts the machine down: QMP system_powerdown (every 5 s) and up
// to timeout for the guest, then quit, SIGTERM, SIGKILL. Then it ends the helpers
// and removes the runtime dir.
func vmStop(ctx context.Context, runtimeDir string, timeout time.Duration) error {
	defer vmCleanup(runtimeDir)
	pid, ok := vmAlive(runtimeDir)
	if !ok {
		return nil
	}
	p, ok := openProc(pid, "qemu", runtimeDir)
	if !ok {
		return nil
	}
	defer p.close()
	qmpCall := func(f func(*qmpClient, context.Context) error) error {
		c, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		q, err := dialQMP(c, filepath.Join(runtimeDir, qmpSockFile))
		if err != nil {
			return err
		}
		defer q.Close()
		return f(q, c)
	}
	// A press before the guest's logind is up gets lost: press again.
	pressed := false
	for end := time.Now().Add(timeout); time.Until(end) > 0; {
		if qmpCall((*qmpClient).SystemPowerdown) != nil {
			// QMP gone: qemu may just have ended, powered off.
			if pressed && p.wait(time.Second) {
				return nil
			}
			break
		}
		pressed = true
		if p.wait(min(5*time.Second, time.Until(end))) {
			return nil
		}
	}
	if qmpCall((*qmpClient).Quit) == nil && p.wait(5*time.Second) {
		return nil
	}
	p.kill(5 * time.Second)
	if !p.wait(0) {
		return fmt.Errorf("qemu %d does not end", pid)
	}
	return nil
}
