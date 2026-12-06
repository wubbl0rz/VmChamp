package engine

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Confine is `vmchamp internal confine`: it confines this process as p says and
// then execs bin with args (args[0] is bin's argv[0]). What runs after
// it:
//
//   - has no_new_privs: no setuid exe gives it more;
//   - with Landlock (Linux 5.13 and later), opens files only in the dirs
//     p.RW (anything there), reads only p.RO, and runs or reads only bin,
//     /dev/null and the system's library dirs (for a dynamic bin); from
//     Landlock ABI 4 it binds or connects no TCP port, from ABI 6 it
//     reaches no abstract unix socket and signals no process outside;
//   - by seccomp, makes sockets of AF_UNIX only, makes no namespace, and
//     has no ptrace, mount, bpf, io_uring, keyring, module and other
//     calls a confined service has no use for (confineDenied);
//   - with p.NoConnect, by seccomp too, connects no socket at all and
//     makes no unix socket but a stream one (no datagram socket: its
//     sendto() reaches a path without a connect, journald's or any of
//     the user's; audit VV-2). Landlock (up to ABI 6) has no right for
//     connect() or sendto() on a unix socket of a path: without it, the
//     process reaches every unix socket of this user wherever it is
//     (QEMU's QMP, an ssh agent, D-Bus).
//
// Without Landlock the file limit is missing: Confine says so on stderr
// and goes on, unless p.NeedLandlock (then it fails). vhost-device-vsock
// runs so (vsockd, VsockdConfine), as it serves the guest: a guest that
// took it over gets no more than the device's own dir in the machine's
// runtime dir, not the pidfiles, and no other socket (QEMU's QMP); so
// does virtiofsd with virtiofsd_sandbox=confine (VirtiofsdConfine). It
// returns only on an error.
func Confine(p ConfineProfile, bin string, args []string) error {
	// no_new_privs, Landlock and the seccomp filter are the thread's;
	// the exec happens on the same thread.
	runtime.LockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("confine: no_new_privs: %w", err)
	}
	if err := landlock(p.RW, p.RO, bin); errors.Is(err, errNoLandlock) && !p.NeedLandlock {
		fmt.Fprintf(os.Stderr, "confine: %v: %s can open any file of this user\n", err, bin)
	} else if err != nil {
		return fmt.Errorf("confine: %w", err)
	}
	if err := seccompDeny(p.NoConnect); err != nil {
		return fmt.Errorf("confine: seccomp: %w", err)
	}
	return fmt.Errorf("confine: exec %s: %w", bin, unix.Exec(bin, args, os.Environ()))
}

var errNoLandlock = errors.New("no Landlock in this kernel")

// landlockLibDirs are read (and run, the loader) by a dynamic bin.
var landlockLibDirs = []string{"/lib", "/lib64", "/usr/lib", "/usr/lib64", "/etc/ld.so.cache"}

// landlock restricts this thread (and what it execs) to rw, reading ro,
// bin and landlockLibDirs.
func landlock(rw, ro []string, bin string) error {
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
		attr.Handled_access_net = unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
	}
	if abi >= 6 {
		attr.Scoped = unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET | unix.LANDLOCK_SCOPE_SIGNAL
	}
	// A kernel takes fields it does not know if they are zero.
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
	for _, d := range rw {
		if err := allow(d, fs&^unix.LANDLOCK_ACCESS_FS_EXECUTE, true); err != nil {
			return err
		}
	}
	for _, d := range ro {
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
	sockType  = 0xf // SOCK_TYPE_MASK: socket's type without SOCK_CLOEXEC, SOCK_NONBLOCK
)

// seccompFilter is Confine's filter: another arch is killed; x32 calls,
// confineDenied and clone with cloneNamespaces fail with EPERM, clone3
// with ENOSYS (libc then uses clone), socket of other than AF_UNIX with
// EAFNOSUPPORT, with noConnect connect and a unix socket of another type
// than SOCK_STREAM with EPERM; the rest is allowed.
func seccompFilter(arch uint32, noConnect bool) []unix.SockFilter {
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
	if noConnect {
		add(bpfJeq, unix.SYS_CONNECT, "eperm", "")
	}
	add(bpfJeq, unix.SYS_SOCKET, "socket", "")
	add(bpfJeq, unix.SYS_CLONE, "clone", "")
	add(bpfJeq, unix.SYS_CLONE3, "enosys", "")
	add(bpfRet, unix.SECCOMP_RET_ALLOW, "", "")
	label("socket")
	add(bpfLdAbs, seccompA0, "", "")
	if noConnect {
		add(bpfJeq, unix.AF_UNIX, "", "eafnosupport")
		add(bpfLdAbs, seccompA1, "", "")
		add(bpfAnd, sockType, "", "")
		add(bpfJeq, unix.SOCK_STREAM, "allow", "eperm")
	} else {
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
func seccompDeny(noConnect bool) error {
	arch, err := seccompArch()
	if err != nil {
		return err
	}
	f := seccompFilter(arch, noConnect)
	prog := unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]}
	return unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER, uintptr(unsafe.Pointer(&prog)), 0, 0)
}
