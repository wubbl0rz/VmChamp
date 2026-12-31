package engine

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Confine is `vmchamp internal confine`: it confines this process as p says,
// then execs bin with args (args[0] is argv[0]). Returns only on error. After it:
//
//   - no_new_privs: no setuid exe gives more;
//   - Landlock (5.13+): rw only in p.RW, read only p.RO, run/read only bin,
//     /dev/null and the library dirs; ABI 4+: no TCP bind/connect; ABI 6+:
//     no abstract unix sockets, no signals outside;
//   - seccomp: AF_UNIX sockets only, no namespaces, no ptrace, mount, bpf,
//     io_uring, keyring, modules etc. (confineDenied);
//   - p.NoConnect, also seccomp: no connect() at all and only stream unix
//     sockets (a datagram sendto() reaches any path, e.g. journald; audit
//     VV-2). Landlock (up to ABI 6) cannot restrict connect()/sendto() on
//     path unix sockets, so without this the process reaches every socket of
//     the user (QEMU's QMP, ssh agent, D-Bus). QemuConfine has no NoConnect
//     yet: a GPU machine's QEMU still reaches them;
//   - p.Inet (netd, NetdConfine) instead: IPv4, IPv6 and rtnetlink sockets
//     only, connect() allowed, no TCP bind (ABI 4+). No unix socket can be
//     made, so none can be connected; those it needs it inherits listening.
//
// Without Landlock it warns on stderr and goes on, unless p.NeedLandlock.
// vhost-device-vsock (VsockdConfine) and virtiofsd with
// virtiofsd_sandbox=confine (VirtiofsdConfine) run so: a guest that took them
// over gets only the device's own runtime dir, no pidfiles, no QMP socket.
func Confine(p ConfineProfile, bin string, args []string) error {
	// no_new_privs, Landlock and seccomp are per thread: exec on this one.
	runtime.LockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("confine: no_new_privs: %w", err)
	}
	if err := landlock(p, bin); errors.Is(err, errNoLandlock) && !p.NeedLandlock {
		fmt.Fprintf(os.Stderr, "confine: %v: %s can open any file of this user\n", err, bin)
	} else if err != nil {
		return fmt.Errorf("confine: %w", err)
	}
	if err := seccompDeny(p); err != nil {
		return fmt.Errorf("confine: seccomp: %w", err)
	}
	return fmt.Errorf("confine: exec %s: %w", bin, unix.Exec(bin, args, os.Environ()))
}

var errNoLandlock = errors.New("no Landlock in this kernel")

// landlockLibDirs are read (and the loader run) by a dynamic bin.
var landlockLibDirs = []string{"/lib", "/lib64", "/usr/lib", "/usr/lib64", "/etc/ld.so.cache"}

// landlock restricts this thread (and what it execs) to p.RW, reading p.RO,
// bin and landlockLibDirs.
func landlock(p ConfineProfile, bin string) error {
	abi, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		if e == unix.ENOSYS || e == unix.EOPNOTSUPP {
			return errNoLandlock
		}
		return fmt.Errorf("landlock: %w", e)
	}
	// The file rights each ABI knows.
	fs := uint64(1<<13 - 1) // ABI 1: EXECUTE … MAKE_SYM
	if abi >= 2 {
		fs |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		fs |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	if abi >= 5 {
		fs |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}
	attr := unix.LandlockRulesetAttr{Handled_access_fs: fs}
	if abi >= 4 {
		attr.Handled_access_net = unix.LANDLOCK_ACCESS_NET_BIND_TCP
		if !p.Inet {
			attr.Handled_access_net |= unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
		}
	}
	if abi >= 6 {
		attr.Scoped = unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET | unix.LANDLOCK_SCOPE_SIGNAL
	}
	// Older kernels accept unknown fields if zero.
	fd, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if e != 0 {
		return fmt.Errorf("landlock: ruleset: %w", e)
	}
	defer unix.Close(int(fd))
	const fileRights uint64 = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE
	read := fileRights | unix.LANDLOCK_ACCESS_FS_READ_DIR
	allow := func(path string, access uint64, must bool) error {
		pfd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			if !must {
				return nil
			}
			return fmt.Errorf("landlock: %s: %w", path, err)
		}
		defer unix.Close(pfd)
		var st unix.Stat_t
		if err := unix.Fstat(pfd, &st); err != nil {
			return fmt.Errorf("landlock: %s: %w", path, err)
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			// A file takes only the rights of a file.
			access &= fileRights | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
		}
		rule := unix.LandlockPathBeneathAttr{Allowed_access: access & fs, Parent_fd: int32(pfd)}
		if _, _, e := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, unix.LANDLOCK_RULE_PATH_BENEATH,
			uintptr(unsafe.Pointer(&rule)), 0, 0, 0); e != 0 {
			return fmt.Errorf("landlock: %s: %w", path, e)
		}
		return nil
	}
	for _, d := range p.RW {
		if err := allow(d, fs&^unix.LANDLOCK_ACCESS_FS_EXECUTE, true); err != nil {
			return err
		}
	}
	for _, d := range p.RO {
		if err := allow(d, unix.LANDLOCK_ACCESS_FS_READ_FILE|unix.LANDLOCK_ACCESS_FS_READ_DIR, true); err != nil {
			return err
		}
	}
	if err := allow(bin, fileRights, true); err != nil {
		return err
	}
	if err := allow("/dev/null", unix.LANDLOCK_ACCESS_FS_READ_FILE|unix.LANDLOCK_ACCESS_FS_WRITE_FILE, false); err != nil {
		return err
	}
	for _, d := range landlockLibDirs {
		if err := allow(d, read, false); err != nil {
			return err
		}
	}
	if _, _, e := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0); e != 0 {
		return fmt.Errorf("landlock: restrict: %w", e)
	}
	return nil
}

// confineDenied are the calls Confine's seccomp filter fails with EPERM.
var confineDenied = []uintptr{
	unix.SYS_PTRACE, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV, unix.SYS_PIDFD_GETFD,
	unix.SYS_BPF, unix.SYS_PERF_EVENT_OPEN, unix.SYS_USERFAULTFD,
	unix.SYS_KEYCTL, unix.SYS_ADD_KEY, unix.SYS_REQUEST_KEY,
	unix.SYS_MOUNT, unix.SYS_UMOUNT2, unix.SYS_PIVOT_ROOT, unix.SYS_CHROOT,
	unix.SYS_FSOPEN, unix.SYS_FSCONFIG, unix.SYS_FSMOUNT, unix.SYS_FSPICK,
	unix.SYS_OPEN_TREE, unix.SYS_MOVE_MOUNT, unix.SYS_MOUNT_SETATTR,
	unix.SYS_UNSHARE, unix.SYS_SETNS,
	unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER,
	unix.SYS_KEXEC_LOAD, unix.SYS_KEXEC_FILE_LOAD, unix.SYS_INIT_MODULE, unix.SYS_FINIT_MODULE,
	unix.SYS_DELETE_MODULE, unix.SYS_REBOOT, unix.SYS_SWAPON, unix.SYS_SWAPOFF, unix.SYS_ACCT,
	unix.SYS_OPEN_BY_HANDLE_AT, unix.SYS_NAME_TO_HANDLE_AT, unix.SYS_PERSONALITY,
	unix.SYS_QUOTACTL, unix.SYS_SYSLOG, unix.SYS_SETTIMEOFDAY, unix.SYS_CLOCK_SETTIME,
	unix.SYS_CLOCK_ADJTIME, unix.SYS_ADJTIMEX, unix.SYS_SETHOSTNAME, unix.SYS_SETDOMAINNAME,
	unix.SYS_VHANGUP, unix.SYS_EXECVEAT,
}

// cloneNamespaces are clone's flags that make a namespace.
const cloneNamespaces = unix.CLONE_NEWNS | unix.CLONE_NEWCGROUP | unix.CLONE_NEWUTS | unix.CLONE_NEWIPC |
	unix.CLONE_NEWUSER | unix.CLONE_NEWPID | unix.CLONE_NEWNET

// seccompArch is the AUDIT_ARCH of this build.
func seccompArch() (uint32, error) {
	switch runtime.GOARCH {
	case "amd64":
		return unix.AUDIT_ARCH_X86_64, nil
	case "arm64":
		return unix.AUDIT_ARCH_AARCH64, nil
	}
	return 0, fmt.Errorf("no filter for %s", runtime.GOARCH)
}

// Classic BPF, as seccomp takes it.
const (
	bpfLdAbs  = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
	bpfJeq    = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
	bpfJge    = unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K
	bpfJset   = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
	bpfAnd    = unix.BPF_ALU | unix.BPF_AND | unix.BPF_K
	bpfRet    = unix.BPF_RET | unix.BPF_K
	seccompNr = 0   // seccomp_data.nr
	seccompAr = 4   // .arch
	seccompA0 = 16  // .args[0], its low 32 bits (little endian)
	seccompA1 = 24  // .args[1], its low 32 bits
	seccompA2 = 32  // .args[2], its low 32 bits
	sockType  = 0xf // SOCK_TYPE_MASK: socket's type without SOCK_CLOEXEC, SOCK_NONBLOCK
)

// seccompFilter is Confine's filter. Another arch is killed; clone3 gets
// ENOSYS, so that libc falls back to clone, whose flags BPF can see. With
// cp.Inet socketpair is denied too: a datagram pair's sendto reaches any
// path.
func seccompFilter(arch uint32, cp ConfineProfile) []unix.SockFilter {
	type ins struct {
		f      unix.SockFilter
		jt, jf string // labels, "" the next
	}
	var p []ins
	labels := map[string]int{}
	add := func(code uint16, k uint32, jt, jf string) {
		p = append(p, ins{unix.SockFilter{Code: code, K: k}, jt, jf})
	}
	label := func(l string) { labels[l] = len(p) }
	add(bpfLdAbs, seccompAr, "", "")
	add(bpfJeq, arch, "arch-ok", "")
	add(bpfRet, unix.SECCOMP_RET_KILL_PROCESS, "", "")
	label("arch-ok")
	add(bpfLdAbs, seccompNr, "", "")
	if arch == unix.AUDIT_ARCH_X86_64 {
		add(bpfJge, 0x40000000, "eperm", "") // __X32_SYSCALL_BIT
	}
	for _, nr := range confineDenied {
		add(bpfJeq, uint32(nr), "eperm", "")
	}
	if cp.NoConnect {
		add(bpfJeq, unix.SYS_CONNECT, "eperm", "")
	}
	if cp.Inet {
		add(bpfJeq, unix.SYS_SOCKETPAIR, "eperm", "")
	}
	add(bpfJeq, unix.SYS_SOCKET, "socket", "")
	add(bpfJeq, unix.SYS_CLONE, "clone", "")
	add(bpfJeq, unix.SYS_CLONE3, "enosys", "")
	add(bpfRet, unix.SECCOMP_RET_ALLOW, "", "")
	label("socket")
	add(bpfLdAbs, seccompA0, "", "")
	switch {
	case cp.Inet:
		add(bpfJeq, unix.AF_INET, "inet", "")
		add(bpfJeq, unix.AF_INET6, "inet", "")
		add(bpfJeq, unix.AF_NETLINK, "", "eperm")
		add(bpfLdAbs, seccompA2, "", "")
		add(bpfJeq, unix.NETLINK_ROUTE, "allow", "eperm")
		label("inet")
		add(bpfLdAbs, seccompA1, "", "")
		add(bpfAnd, sockType, "", "")
		add(bpfJeq, unix.SOCK_STREAM, "allow", "")
		add(bpfJeq, unix.SOCK_DGRAM, "allow", "eperm")
	case cp.NoConnect:
		add(bpfJeq, unix.AF_UNIX, "", "eafnosupport")
		add(bpfLdAbs, seccompA1, "", "")
		add(bpfAnd, sockType, "", "")
		add(bpfJeq, unix.SOCK_STREAM, "allow", "eperm")
	default:
		add(bpfJeq, unix.AF_UNIX, "allow", "eafnosupport")
	}
	label("clone")
	add(bpfLdAbs, seccompA0, "", "")
	add(bpfJset, cloneNamespaces, "eperm", "allow")
	label("allow")
	add(bpfRet, unix.SECCOMP_RET_ALLOW, "", "")
	label("eperm")
	add(bpfRet, unix.SECCOMP_RET_ERRNO|uint32(unix.EPERM), "", "")
	label("enosys")
	add(bpfRet, unix.SECCOMP_RET_ERRNO|uint32(unix.ENOSYS), "", "")
	label("eafnosupport")
	add(bpfRet, unix.SECCOMP_RET_ERRNO|uint32(unix.EAFNOSUPPORT), "", "")
	out := make([]unix.SockFilter, len(p))
	jump := func(pc int, l string) uint8 {
		if l == "" {
			return 0
		}
		d := labels[l] - pc - 1
		if d < 0 || d > 255 {
			panic("seccompFilter: jump to " + l + " out of range")
		}
		return uint8(d)
	}
	for i, in := range p {
		out[i] = in.f
		out[i].Jt, out[i].Jf = jump(i, in.jt), jump(i, in.jf)
	}
	return out
}

// seccompDeny installs seccompFilter on this thread (no_new_privs set).
func seccompDeny(p ConfineProfile) error {
	arch, err := seccompArch()
	if err != nil {
		return err
	}
	f := seccompFilter(arch, p)
	prog := unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]}
	return unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER, uintptr(unsafe.Pointer(&prog)), 0, 0)
}

// noExecDenied are the calls NoExec takes from a program that runs already:
// Confine's own filter cannot, its exec comes after it. The signals: Landlock
// below ABI 6 does not limit them. What changes a file's mode, owner, times
// or attributes: Landlock limits none of it, so ~/.ssh could be opened to
// everyone. noExecArchDenied are those only some archs have.
var noExecDenied = append([]uint32{
	unix.SYS_EXECVE, unix.SYS_EXECVEAT,
	unix.SYS_KILL, unix.SYS_TKILL, unix.SYS_PIDFD_SEND_SIGNAL, unix.SYS_RT_SIGQUEUEINFO, unix.SYS_RT_TGSIGQUEUEINFO,
	unix.SYS_FCHMOD, unix.SYS_FCHMODAT, unix.SYS_FCHMODAT2, unix.SYS_FCHOWN, unix.SYS_FCHOWNAT, unix.SYS_UTIMENSAT,
	unix.SYS_SETXATTR, unix.SYS_LSETXATTR, unix.SYS_FSETXATTR, unix.SYS_SETXATTRAT,
	unix.SYS_REMOVEXATTR, unix.SYS_LREMOVEXATTR, unix.SYS_FREMOVEXATTR, unix.SYS_REMOVEXATTRAT, unix.SYS_FILE_SETATTR,
}, noExecArchDenied...)

// noExecFilter is NoExec's filter for the process pid: tgkill only at itself
// (the Go runtime's), prlimit64 only of itself, clone only of threads (a
// forked process would outlive the one its keeper ends).
func noExecFilter(pid uint32) []unix.SockFilter {
	f := []unix.SockFilter{{Code: bpfLdAbs, K: seccompNr}}
	for _, c := range []struct {
		nr   uint32
		test unix.SockFilter // of args[0]; Jt: allowed
	}{
		{unix.SYS_TGKILL, unix.SockFilter{Code: bpfJeq, K: pid, Jt: 1}},
		{unix.SYS_CLONE, unix.SockFilter{Code: bpfJset, K: unix.CLONE_THREAD, Jt: 1}},
		{unix.SYS_PRLIMIT64, unix.SockFilter{Code: bpfJeq, K: 0, Jt: 1}},
	} {
		f = append(f, unix.SockFilter{Code: bpfJeq, K: c.nr, Jf: 4},
			unix.SockFilter{Code: bpfLdAbs, K: seccompA0}, c.test,
			unix.SockFilter{Code: bpfRet, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)},
			unix.SockFilter{Code: bpfRet, K: unix.SECCOMP_RET_ALLOW})
	}
	for i, nr := range noExecDenied {
		f = append(f, unix.SockFilter{Code: bpfJeq, K: nr, Jt: uint8(len(noExecDenied) - i)})
	}
	return append(f, unix.SockFilter{Code: bpfRet, K: unix.SECCOMP_RET_ALLOW},
		unix.SockFilter{Code: bpfRet, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)})
}

// NoExec takes exec, new processes, signals to other processes and changes to
// files' modes from this process, all its threads, for good (a second seccomp
// filter; Confine set no_new_privs).
func NoExec() error {
	f := noExecFilter(uint32(os.Getpid()))
	prog := unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]}
	r, _, e := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&prog)))
	if e != 0 {
		return fmt.Errorf("seccomp: no exec: %w", e)
	}
	if r != 0 {
		return fmt.Errorf("seccomp: no exec: thread %d has another filter", r)
	}
	return nil
}
