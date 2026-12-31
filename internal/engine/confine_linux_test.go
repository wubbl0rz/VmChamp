package engine

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestConfineHelper is the confined process of the tests below, this
// test binary run again with VMCHAMP_CONFINE_TEST set.
func TestConfineHelper(t *testing.T) {
	switch os.Getenv("VMCHAMP_CONFINE_TEST") {
	case "":
		t.Skip("run by the other confine tests")
	case "cli":
		// `vmchamp internal confine` as ConfineProfile.Flags writes it, after
		// "-- confine": confineCLI (a confined virtiofsd's start).
		i := slices.Index(os.Args, "confine")
		var p ConfineProfile
		a := os.Args[i+1:]
		for len(a) > 0 && a[0] != "--" {
			switch a[0] {
			case "--no-connect":
				p.NoConnect = true
			case "--need-landlock":
				p.NeedLandlock = true
			case "--rw":
				p.RW, a = append(p.RW, a[1]), a[1:]
			case "--ro":
				p.RO, a = append(p.RO, a[1]), a[1:]
			}
			a = a[1:]
		}
		fmt.Fprintln(os.Stderr, Confine(p, a[1], a[1:]))
		os.Exit(3)
	case "exec":
		// VMCHAMP_CONFINE_RW, then bin and its args after "--".
		i := slices.Index(os.Args, "--")
		err := Confine(ConfineProfile{RW: []string{os.Getenv("VMCHAMP_CONFINE_RW")}}, os.Args[i+1], os.Args[i+1:])
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	case "vsockd":
		// Confined as vsockd confines vhost-device-vsock for the runtime
		// dir VMCHAMP_CONFINE_RW; this binary again, as "cage".
		run := os.Getenv("VMCHAMP_CONFINE_RW")
		os.Setenv("VMCHAMP_CONFINE_TEST", "cage")
		self, _ := os.Executable()
		err := Confine(VsockdConfine(run), self, []string{self, "-test.run=^TestConfineHelper$"})
		fmt.Println(err)
		os.Exit(3)
	case "cage":
		run := os.Getenv("VMCHAMP_CONFINE_RW")
		for _, p := range []string{"qmp.sock", "qmp-stats.sock", "vsock/vsock.sock"} {
			c, err := net.Dial("unix", filepath.Join(run, p))
			if err == nil {
				c.Close()
			}
			fmt.Printf("connect %s: %v\n", p, unwrapOp(err))
		}
		for _, p := range []string{"qemu.pid", "vsock/new"} {
			f, err := os.OpenFile(filepath.Join(run, p), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
			if err == nil {
				f.Close()
			}
			fmt.Printf("write %s: %v\n", p, unwrapOp(err))
		}
		// VV-2: no unix datagram (or seqpacket) socket, whose sendto
		// reaches a path without a connect (journald's, the user's).
		for _, ty := range []struct {
			name string
			ty   int
		}{{"dgram", unix.SOCK_DGRAM}, {"seqpacket", unix.SOCK_SEQPACKET}} {
			fd, err := unix.Socket(unix.AF_UNIX, ty.ty|unix.SOCK_CLOEXEC, 0)
			if err == nil {
				err = unix.Sendto(fd, []byte("cage"), 0, &unix.SockaddrUnix{Name: filepath.Join(run, "dgram.sock")})
				unix.Close(fd)
			}
			fmt.Printf("%s dgram.sock: %v\n", ty.name, err)
		}
		// vhost-device-vsock makes its sockets in its dir only.
		for _, p := range []string{"vsock/l.sock", "l.sock"} {
			ln, err := net.Listen("unix", filepath.Join(run, p))
			if err == nil {
				ln.Close()
			}
			fmt.Printf("listen %s: %v\n", p, unwrapOp(err))
		}
		os.Exit(0)
	case "qemu":
		// Confined as a GPU machine's qemu (QemuConfine), then this
		// binary again as "qemucage". VMCHAMP_CONFINE_RW: run:dir:backing:data:home:node.
		f := strings.Split(os.Getenv("VMCHAMP_CONFINE_RW"), ":")
		os.Setenv("VMCHAMP_CONFINE_TEST", "qemucage")
		self, _ := os.Executable()
		spec := VMSpec{RuntimeDir: f[0], Kernel: filepath.Join(f[1], "kernel"), Initrd: filepath.Join(f[1], "initrd"),
			Disks: []VMDisk{{Path: filepath.Join(f[1], "root.qcow2")}}, ConsoleCap: true, GPUNode: f[5]}
		err := Confine(QemuConfine(spec, []string{f[2]}, f[3]), self, []string{self, "-test.run=^TestConfineHelper$"})
		fmt.Println(err)
		os.Exit(3)
	case "qemucage":
		f := strings.Split(os.Getenv("VMCHAMP_CONFINE_RW"), ":")
		run, dir, backing, data, home, node := f[0], f[1], f[2], f[3], f[4], f[5]
		for _, p := range []string{backing, filepath.Join(data, "rom"), filepath.Join(dir, "kernel"), filepath.Join(home, "secret"), "/etc/passwd"} {
			b, err := os.ReadFile(p)
			fmt.Printf("read %s: %d %v\n", filepath.Base(p), len(b), unwrapOp(err))
		}
		for _, p := range []string{filepath.Join(run, "qemu.pid"), filepath.Join(dir, "root.qcow2"), filepath.Join(dir, "machine.json"), filepath.Join(dir, "made"), filepath.Join(dir, "kernel"), node, filepath.Join(filepath.Dir(node), "renderD129"), backing, filepath.Join(home, "new")} {
			f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE, 0o600)
			if err == nil {
				f.Close()
			}
			fmt.Printf("write %s: %v\n", filepath.Base(p), unwrapOp(err))
		}
		ln, err := net.Listen("unix", filepath.Join(dir, "l.sock"))
		if err == nil {
			ln.Close()
		}
		fmt.Printf("listen l.sock: %v\n", unwrapOp(err))
		os.Exit(0)
	case "netd":
		// Confined as netd's caged half (NetdConfine) with its files in
		// VMCHAMP_CONFINE_RW/files; this binary again, as "netdcage".
		os.Setenv("VMCHAMP_CONFINE_TEST", "netdcage")
		self, _ := os.Executable()
		err := Confine(NetdConfine(filepath.Join(os.Getenv("VMCHAMP_CONFINE_RW"), "files")), self, []string{self, "-test.run=^TestConfineHelper$"})
		fmt.Println(err)
		os.Exit(3)
	case "netdcage":
		dir := os.Getenv("VMCHAMP_CONFINE_RW")
		if err := NoExec(); err != nil {
			fmt.Println(err)
			os.Exit(3)
		}
		for _, p := range []string{"files/rules", ".ssh/id"} {
			_, err := os.ReadFile(filepath.Join(dir, p))
			fmt.Printf("read %s: %v\n", p, unwrapOp(err))
		}
		_, err := os.ReadFile("/etc/resolv.conf")
		fmt.Printf("read resolv.conf: %v\n", unwrapOp(err))
		_, err = os.ReadFile(fmt.Sprintf("/proc/%d/environ", os.Getppid()))
		fmt.Printf("read the parent's environ: %v\n", unwrapOp(err))
		for _, p := range []string{"files/new", "files/rules", "new"} {
			f, err := os.OpenFile(filepath.Join(dir, p), os.O_WRONLY|os.O_CREATE, 0o600)
			if err == nil {
				f.Close()
			}
			fmt.Printf("write %s: %v\n", p, unwrapOp(err))
		}
		_, err = net.Dial("unix", filepath.Join(dir, "agent.sock"))
		fmt.Printf("connect agent.sock: %v\n", unwrapOp(err))
		_, err = unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
		fmt.Printf("socketpair: %v\n", err)
		_, err = unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_KOBJECT_UEVENT)
		fmt.Printf("uevent: %v\n", err)
		// The inherited listener cannot connect either.
		err = unix.Connect(3, &unix.SockaddrUnix{Name: filepath.Join(dir, "agent.sock")})
		fmt.Printf("connect on a listener: %v\n", err)
		fmt.Printf("exec: %v\n", unix.Exec("/proc/self/exe", []string{"x"}, nil))
		fmt.Printf("exec in a child: %v\n", unwrapOp(exec.Command(os.Args[0]).Run()))
		fmt.Printf("kill the parent: %v\n", unix.Kill(os.Getppid(), 0))
		key := filepath.Join(dir, ".ssh/id")
		fmt.Printf("chmod: %v\n", unwrapOp(os.Chmod(key, 0o666)))
		fmt.Printf("chmod its dir: %v\n", unwrapOp(os.Chmod(filepath.Dir(key), 0o777)))
		fmt.Printf("setxattr: %v\n", unix.Setxattr(key, "user.x", []byte("y"), 0))
		fmt.Printf("utimes: %v\n", unwrapOp(os.Chtimes(key, time.Unix(1, 0), time.Unix(1, 0))))
		// A process that would not end with this one (no flags: a fork).
		pid, _, e := unix.RawSyscall(unix.SYS_CLONE, uintptr(unix.SIGCHLD), 0, 0)
		if pid == 0 && e == 0 {
			unix.RawSyscall(unix.SYS_EXIT_GROUP, 0, 0, 0)
		}
		fmt.Printf("fork: %v\n", errnoErr(e))
		_, _, e = unix.RawSyscall6(unix.SYS_PRLIMIT64, uintptr(os.Getppid()), unix.RLIMIT_CORE, 0, 0, 0, 0)
		fmt.Printf("prlimit of the parent: %v\n", errnoErr(e))
		_, _, e = unix.RawSyscall(unix.SYS_TGKILL, uintptr(os.Getppid()), uintptr(os.Getppid()), 0)
		fmt.Printf("tgkill the parent: %v\n", errnoErr(e))
		c, err := net.Dial("tcp", os.Getenv("VMCHAMP_CONFINE_TCP"))
		if err == nil {
			c.Close()
		}
		fmt.Printf("tcp: %v\n", err)
		u, err := net.Dial("udp", os.Getenv("VMCHAMP_CONFINE_TCP"))
		if err == nil {
			u.Close()
		}
		fmt.Printf("udp: %v\n", err)
		as, err := net.InterfaceAddrs()
		fmt.Printf("interfaces: %v %v\n", len(as) > 0, err)
		os.Exit(0)
	case "seccomp":
		runtime.LockOSThread()
		if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
			fmt.Println("nnp:", err)
			os.Exit(3)
		}
		if err := seccompDeny(ConfineProfile{}); err != nil {
			fmt.Println("seccomp:", err)
			os.Exit(3)
		}
		try := func(name string, err error) { fmt.Printf("%s: %v\n", name, err) }
		fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
		try("unix", err)
		unix.Close(fd)
		_, err = unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
		try("inet", err)
		_, err = unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM, 0)
		try("vsock", err)
		try("unshare", unix.Unshare(unix.CLONE_NEWUSER))
		_, _, e := unix.RawSyscall(unix.SYS_CLONE, unix.CLONE_NEWUSER|uintptr(unix.SIGCHLD), 0, 0)
		try("clone", errnoErr(e))
		_, _, e = unix.RawSyscall(unix.SYS_PTRACE, unix.PTRACE_TRACEME, 0, 0)
		try("ptrace", errnoErr(e))
		_, _, e = unix.RawSyscall(unix.SYS_IO_URING_SETUP, 1, 0, 0)
		try("io_uring", errnoErr(e))
		os.Exit(0)
	}
}

func errnoErr(e unix.Errno) error {
	if e == 0 {
		return nil
	}
	return e
}

func confineHelper(t *testing.T, mode, rw string, argv ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestConfineHelper$", "--"}, argv...)...)
	cmd.Env = append(os.Environ(), "VMCHAMP_CONFINE_TEST="+mode, "VMCHAMP_CONFINE_RW="+rw)
	return cmd
}

func needLandlock(t *testing.T) {
	if _, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION); e != 0 {
		t.Skipf("no Landlock: %v", e)
	}
}

func TestConfineFiles(t *testing.T) {
	needLandlock(t)
	cat, err := exec.LookPath("cat")
	if err != nil {
		t.Skip(err)
	}
	cat, _ = filepath.EvalSymlinks(cat)
	ok, home := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(ok, "a"), []byte("in the runtime dir\n"), 0o600)
	os.WriteFile(filepath.Join(home, "b"), []byte("secret\n"), 0o600)
	var stdout, stderr bytes.Buffer
	cmd := confineHelper(t, "exec", ok, cat, filepath.Join(ok, "a"), filepath.Join(home, "b"))
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 1 {
		t.Fatalf("want cat's exit 1, got %v; stderr: %s", err, stderr.String())
	}
	if stdout.String() != "in the runtime dir\n" || !strings.Contains(stderr.String(), "Permission denied") {
		t.Fatalf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}
}

func TestConfineStatus(t *testing.T) {
	needLandlock(t)
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip(err)
	}
	sleep, _ = filepath.EvalSymlinks(sleep)
	cmd := confineHelper(t, "exec", t.TempDir(), sleep, "30")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	proc := fmt.Sprintf("/proc/%d/", cmd.Process.Pid)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if exe, _ := os.Readlink(proc + "exe"); exe == sleep {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("no exec of %s: %s", sleep, stderr.String())
		}
	}
	b, err := os.ReadFile(proc + "status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\nNoNewPrivs:\t1\n", "\nSeccomp:\t2\n"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("status has no %q:\n%s", strings.TrimSpace(want), b)
		}
	}
}

// unwrapOp is err without its op and path: the bare errno.
func unwrapOp(err error) error {
	for {
		u := errors.Unwrap(err)
		if u == nil {
			return err
		}
		err = u
	}
}

// TestConfineVsockd (VM-F1): confined as vhost-device-vsock is, a
// process reaches its own sockets, but neither QEMU's QMP sockets nor
// the pidfiles in the runtime dir.
func TestConfineVsockd(t *testing.T) {
	needLandlock(t)
	if _, err := seccompArch(); err != nil {
		t.Skip(err)
	}
	run := t.TempDir()
	if _, err := vsockdMakeDir(run); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"qmp.sock", "qmp-stats.sock", "vsock/vsock.sock"} {
		ln, err := net.Listen("unix", filepath.Join(run, p))
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
	}
	if err := os.WriteFile(filepath.Join(run, "qemu.pid"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dg, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: filepath.Join(run, "dgram.sock"), Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer dg.Close()
	out, err := confineHelper(t, "vsockd", run).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := `connect qmp.sock: operation not permitted
connect qmp-stats.sock: operation not permitted
connect vsock/vsock.sock: operation not permitted
write qemu.pid: permission denied
write vsock/new: <nil>
dgram dgram.sock: operation not permitted
seqpacket dgram.sock: operation not permitted
listen vsock/l.sock: <nil>
listen l.sock: permission denied
`
	if !strings.HasSuffix(string(out), want) {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
	if b, _ := os.ReadFile(filepath.Join(run, "qemu.pid")); string(b) != "1\n" {
		t.Errorf("qemu.pid: %q", b)
	}
	dg.SetReadDeadline(time.Now())
	if n, _, err := dg.ReadFrom(make([]byte, 64)); err == nil {
		t.Errorf("a datagram of %d bytes from the cage arrived", n)
	}
}

// TestConfineNetd (B1): what took over netd's caged half reads its copies of
// the rules and resolv.conf, but no key, starts no program, writes no file,
// reaches no unix socket (ssh agent, D-Bus, the engine's) and no process of
// the user's. The internet it has: it is the machine's network.
func TestConfineNetd(t *testing.T) {
	needLandlock(t)
	if _, err := seccompArch(); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	for _, p := range []string{"files/rules", ".ssh/id"} {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o700)
		writeTestFile(t, filepath.Join(dir, p), "x\n")
	}
	agent, err := net.Listen("unix", filepath.Join(dir, "agent.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	own, err := net.Listen("unix", filepath.Join(dir, "own.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	f, err := own.(*net.UnixListener).File()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	cmd := confineHelper(t, "netd", dir)
	cmd.Env = append(cmd.Env, "VMCHAMP_CONFINE_TCP="+tcp.Addr().String())
	cmd.ExtraFiles = []*os.File{f}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := `read files/rules: <nil>
read .ssh/id: permission denied
read resolv.conf: <nil>
read the parent's environ: permission denied
write files/new: permission denied
write files/rules: permission denied
write new: permission denied
connect agent.sock: operation not permitted
socketpair: operation not permitted
uevent: operation not permitted
connect on a listener: invalid argument
exec: operation not permitted
exec in a child: operation not permitted
kill the parent: operation not permitted
chmod: operation not permitted
chmod its dir: operation not permitted
setxattr: operation not permitted
utimes: operation not permitted
fork: operation not permitted
prlimit of the parent: operation not permitted
tgkill the parent: operation not permitted
tcp: <nil>
udp: <nil>
interfaces: true <nil>
`
	if !strings.HasSuffix(string(out), want) {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestNetdReadFrom(t *testing.T) {
	for real, want := range map[string]string{
		"/run/systemd/resolve/stub-resolv.conf": "/run/systemd/resolve",
		"/run/resolv.conf":                      "/run/resolv.conf",
		"/home/u/resolv.conf":                   "/home/u/resolv.conf",
		"/home/u/dns/resolv.conf":               "/home/u/dns/resolv.conf",
		"/home/resolv.conf":                     "/home/resolv.conf",
		"/mnt/wsl/resolv.conf":                  "/mnt/wsl",
	} {
		if got := readFrom(real, "/home/u"); got != want {
			t.Errorf("%s: %s, want %s", real, got, want)
		}
	}
}

func TestConfineSeccomp(t *testing.T) {
	if _, err := seccompArch(); err != nil {
		t.Skip(err)
	}
	out, err := confineHelper(t, "seccomp", "").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := `unix: <nil>
inet: address family not supported by protocol
vsock: address family not supported by protocol
unshare: operation not permitted
clone: operation not permitted
ptrace: operation not permitted
io_uring: operation not permitted
`
	if !strings.HasSuffix(string(out), want) {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

func TestSeccompFilterJumps(t *testing.T) {
	for i, arch := range []uint32{unix.AUDIT_ARCH_X86_64, unix.AUDIT_ARCH_AARCH64, unix.AUDIT_ARCH_X86_64, unix.AUDIT_ARCH_AARCH64} {
		f := seccompFilter(arch, ConfineProfile{NoConnect: i < 2, Inet: i >= 2})
		last := f[len(f)-1]
		if last.Code != bpfRet {
			t.Fatalf("%x: ends with %+v", arch, last)
		}
		for i, in := range f {
			if in.Code&0x07 == unix.BPF_JMP && (i+1+int(in.Jt) >= len(f) || i+1+int(in.Jf) >= len(f)) {
				t.Fatalf("%x: %d jumps out", arch, i)
			}
		}
	}
}
