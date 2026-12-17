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
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// sunPathMax is sockaddr_un's sun_path size, the NUL included.
const sunPathMax = 108

// sockNameMax fits the longest socket name in a runtime dir (vsock/vsock-vu.sock).
const sockNameMax = 24

// helperExes maps a pidfile's name (up to the first '-' or '.') to the exe
// base names its process may have; anything else is never killed.
var helperExes = map[string][]string{
	"qemu":      {qemuBin},
	"virtiofsd": {"virtiofsd"},
	"vsockd":    {vsockdName},
}

// selfHelpers maps pidfile names of vmchamp's own helpers to their
// subcommand. They are matched by argv, not exe name: the vmchamp that
// started one may be another (renamed, replaced) binary.
var selfHelpers = map[string]string{
	"vsockwatch": "vsockd",
	"netd":       "netd",
	"consoled":   "consoled",
}

// supervisors restart another helper when it ends, so killHelpers ends them first.
var supervisors = []string{"vsockwatch"}

// selfIs tells whether pid is this user's `vmchamp internal sub …` with dir
// (or a path in it) among its arguments. A reused pid fails that (dir is a
// private 0700 dir), and so does a zombie (no argv).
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

// cmdlineWait bounds procCmdline's wait for a process in execve.
const cmdlineWait = time.Second

// procCmdline is /proc/<pid>/cmdline once the process is past execve. Right
// after cmd.Start the child may still show its parent's argv (PF_FORKNOEXEC
// set) and then briefly none, so a live user process is waited for up to
// cmdlineWait; a zombie or kernel thread never gets one.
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

// procState parses a /proc/<pid>/stat line: live means it has or will have an
// argv (not dead, zombie or kernel thread), forked that it has not exec'd since fork.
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

// helperIs tells whether pid is the helper of pidfile name in dir.
func helperIs(pid int, name, dir string) bool {
	if sub, ok := selfHelpers[name]; ok {
		return selfIs(pid, sub, dir)
	}
	exes, ok := helperExes[name]
	return ok && exeIs(pid, exes)
}

// vmRuntimeDir makes and returns the 0700 dir for name's pids and sockets.
func vmRuntimeDir(name string) (string, error) {
	return runDirMake(vmRuntimePath(name))
}

// PortsDir makes the 0700 dir of the ports registry netd forwards
// (netd.Ports), shared by all the user's machines whatever their
// $XDG_RUNTIME_DIR or $TMPDIR.
func PortsDir() (string, error) {
	base := userBase()
	if err := ownDir(base); err != nil {
		return "", err
	}
	dir := filepath.Join(base, "ports")
	return dir, ownDir(dir)
}

// AuthDir makes the 0700 dir of what vmchamp auth keeps only while the
// host is up (the login machine's lock, a renewal that fails, the ssh
// agent's sockets): in the user's runtime dir, so it is gone after a
// reboot. No token of a login is in it: an earlier vmchamp kept a copy of
// Claude Code's access token here (claude-token), which goes when this
// finds it. Each setup has its own (authSub): another setup (VMCHAMP_DIR,
// a test's) never shares the default setup's. What vmchamp auth notes for
// good is no secret and outlives a reboot: project.AuthDir.
func AuthDir() (string, error) {
	base := userBase()
	if err := ownDir(base); err != nil {
		return "", err
	}
	sub, err := authSub()
	if err != nil {
		return "", err
	}
	if sub != "" {
		base = filepath.Join(base, sub)
		if err := ownDir(base); err != nil {
			return "", err
		}
	}
	dir := filepath.Join(base, "auth")
	if err := ownDir(dir); err != nil {
		return "", err
	}
	os.Remove(filepath.Join(dir, oldClaudeToken))
	return dir, nil
}

// oldClaudeToken is the file in AuthDir in which an earlier vmchamp kept a
// copy of Claude Code's access token.
const oldClaudeToken = "claude-token"

// authSub is "" for the default setup, else its subdir name, the one its
// ssh entries have (setup-<12 hex digits of its config dir's hash>: the
// long form, not the 4-digit alias ID, so two setups never share it).
func authSub() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	cfg, err := project.ConfigDir()
	if err != nil {
		return "", err
	}
	return authSubOf(home, cfg), nil
}

// authSubOf is authSub for home and the config dir cfg.
func authSubOf(home, cfg string) string {
	s := runcfg.SetupOf(home, cfg)
	if !s.Own {
		return ""
	}
	return filepath.Base(s.Dir)
}

// PortsDirs are both possible PortsDir places: netd checks each, as a machine
// started without logind's dir claims in /tmp's.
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

// userBase is the user's vmchamp dir independent of $XDG_RUNTIME_DIR and
// $TMPDIR (logind's if present, else /tmp's), for what every vmchamp of the
// user must find: the ports registry and container netds' runtime dirs.
func userBase() string {
	bases := portsBases()
	if userRunOK() {
		return bases[0]
	}
	return bases[1]
}

// userRunOK tells whether logind's dir of the user exists and is theirs.
func userRunOK() bool {
	var st unix.Stat_t
	x := userRunDir()
	return unix.Stat(x, &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR && int(st.Uid) == os.Getuid()
}

// userRunDir is logind's runtime dir of the user; tests override it.
var userRunDir = func() string {
	if d := os.Getenv(TestUserRunEnv); d != "" {
		return d
	}
	return "/run/user/" + strconv.Itoa(os.Getuid())
}

// TestUserRunEnv (tests only) replaces logind's runtime dir so other
// packages' tests keep out of the registry every vmchamp of the user shares.
const TestUserRunEnv = "VMCHAMP_TEST_USER_RUN"

// portsTmp is /tmp, not $TMPDIR (tests change it).
var portsTmp = "/tmp"

// vmRuntimePath is vmRuntimeDir's dir and its parent, made or not.
func vmRuntimePath(name string) (base, dir string) {
	// Without $XDG_RUNTIME_DIR (cron, su, a service) use logind's dir if there:
	// else machines started from a session would look stopped.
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

// builderRunName is the runtime dir's key (vmRuntimeDir's name) of name,
// a VM that belongs to the cache dir, not to a setup: the builder and its
// bootstrap, whose disks and locks are in the cache dir. The default cache
// dir's is name; another's carries the cache dir's ID, so two cache dirs
// with one $XDG_RUNTIME_DIR (VMCHAMP_DIR only) never take each other's
// running builder for their own.
func builderRunName(name string) string { return BuilderRunName(name, project.CacheID()) }

// BuilderRunName is builderRunName for the cache dir with the ID cacheID
// (project.CacheHash).
func BuilderRunName(name, cacheID string) string {
	if cacheID == "" {
		return name
	}
	return name + "@" + cacheID
}

// RuntimeDirEnv is the $XDG_RUNTIME_DIR this run's vm machines have their
// runtime dirs in, when that is not logind's dir of the user: what a
// vmchamp started from another environment (ssh's ProxyCommand in an
// editor) needs to find them. "" when the variable is not used or names
// logind's dir, which every vmchamp finds without it.
func RuntimeDirEnv() string {
	x := os.Getenv("XDG_RUNTIME_DIR")
	if !filepath.IsAbs(x) || filepath.Clean(x) == filepath.Clean(userRunDir()) {
		return ""
	}
	if base, _ := vmRuntimePath(""); base != filepath.Join(x, "vmchamp") {
		return "" // not a dir of the user's: not used
	}
	return x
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

// runDirRead creates nothing: a missing dir is fine (no pidfiles), an existing one must be private.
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

// vmRuntimeDirRead is vmRuntimeDir without creating anything (status, ls).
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

// exeIs tells whether pid runs one of exes (base names); not a reused pid or zombie.
func exeIs(pid int, exes []string) bool {
	proc := "/proc/" + strconv.Itoa(pid)
	p, err := os.Readlink(proc + "/exe")
	if err != nil {
		// /proc/<pid>/exe is denied under another gid (sg docker, newgrp) by the
		// kernel's ptrace check; argv[0] of our own process is readable.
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

// vmAlive returns the machine's qemu pid if it runs.
func vmAlive(runtimeDir string) (int, bool) {
	return helperPid(filepath.Join(runtimeDir, qemuPidFile))
}

// vmProc waits by pidfd, so there are no pid reuse races.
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

// killHelpers ends every exe-checked helper with a pidfile in dir,
// supervisors first, removes the pidfiles and returns the ended pids.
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

// helperName is a pidfile's name up to the first '-' or '.'.
func helperName(pidfile string) string {
	n := filepath.Base(pidfile)
	return n[:strings.IndexAny(n, "-.")]
}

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

// vmStart ends stale helpers in the runtime dir, starts virtiofsd per share,
// vsockd and consoled as needed, then qemu, all detached, and returns qemu's
// pid once its pidfile and QMP socket exist. The caller's forwarder
// (spec.NetSocket) must already listen. A running machine is an error.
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
	for _, f := range []string{qmpSockFile, statsQMPFile, usbQMPFile, displayQMPFile, qemuErrFile} {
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

// startVirtiofsd starts a detached virtiofsd for sh and waits for its socket.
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

// pinWait bounds the wait for virtiofsd's sandbox in a pinned share; a var for tests.
var pinWait = 5 * time.Second

// confineExe is the binary serving `confine`; a var for tests.
var confineExe = os.Executable

// virtiofsdWaiting is what virtiofsd logs once it waits for QEMU.
const virtiofsdWaiting = "Waiting for vhost-user socket connection"

// startVirtiofsdConfined runs virtiofsd without its own sandbox under
// `vmchamp internal confine` (virtiofsd_sandbox=confine). vmchamp opens the
// shared dir (pinned: without following symlinks) and the socket and passes
// both as fds; virtiofsd serves /proc/self/fd/N, reopened at each FUSE_INIT,
// and may open files only below it.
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

// pinError explains a pinned share's refusal (OpenDirNoFollow).
// Mounts are recorded as real paths when the machine is made; each boot opens
// them without following symlinks, refusing a part swapped for a link since.
// The dir fd cannot go to virtiofsd: its namespace sandbox clones the mount
// (open_tree) into its own mount namespace, which refuses a foreign mount
// (EINVAL), and /proc/self/fd is gone there. So virtiofsd gets the path, and
// its root after pivot_root must be the inode held open before qemu starts.
func pinError(err error) error {
	if errors.Is(err, fsutil.ErrSymlinkOnPath) {
		return fmt.Errorf("%w: refused; a symlink there now leads elsewhere than when the machine was made. Put the directory back, or make the machine anew (vmchamp rm, then vmchamp start)", err)
	}
	return err
}

// startQemu starts a detached qemu and waits for its pidfile and QMP socket.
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
	if spec.GPU != "" {
		if cmd, err = gpuQemuCmd(spec, bin, data, args); err != nil {
			return 0, fmt.Errorf("qemu: %w", err)
		}
		defer func() {
			for _, f := range cmd.ExtraFiles {
				f.Close()
			}
		}()
	}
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

// waitFor polls cond until it holds, exited closes or d passes: the helpers
// signal readiness only by the file they create.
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

// vmStop powers the guest down via QMP (repeated every 5 s) up to timeout
// (not at all a guest that does not run), then quit, SIGTERM, SIGKILL; then ends the helpers and removes the runtime dir.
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
	// A guest that does not run (QEMU paused it after a failed disk write,
	// it is paused, it crashed) cannot answer the power button: no grace
	// time for it. One that sleeps is woken for it.
	var st string
	qmpCall(func(q *qmpClient, c context.Context) (err error) { st, err = q.QueryStatus(c); return })
	switch st {
	case "", "running":
	case "suspended":
		qmpCall((*qmpClient).SystemWakeup)
	default:
		timeout = 0
	}
	// A press before the guest's logind is up gets lost, so press again.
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
