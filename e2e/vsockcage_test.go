//go:build vmlive

package e2e

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"golang.org/x/sys/unix"
)

// cageEnv set, this test binary is cageProbe (vsockCage): its value is
// the machine's runtime dir. cageDgramEnv is the path of a unix
// datagram socket the test listens on.
const (
	cageEnv      = "VMCHAMP_E2E_VSOCK_CAGE"
	cageDgramEnv = "VMCHAMP_E2E_VSOCK_CAGE_DGRAM"
)

// cageFiles are the files of a machine's runtime dir cageProbe tries.
var (
	cageSockets  = []string{"qmp.sock", "qmp-stats.sock", "vsock/vsock.sock"}
	cagePidfiles = []string{"qemu.pid", "vsockd.pid", "vsockwatch.pid"}
)

// cageProbe tries, from inside vsockd's confinement, what a guest that
// took over vhost-device-vsock would: connect to QEMU's QMP sockets
// (no command is sent), write the pidfiles (append, nothing written) and
// send a unix datagram to a path (VV-2). It prints one line per try.
func cageProbe(run string) int {
	bare := func(err error) error {
		for u := errors.Unwrap(err); u != nil; u = errors.Unwrap(err) {
			err = u
		}
		return err
	}
	for _, s := range cageSockets {
		c, err := net.Dial("unix", filepath.Join(run, s))
		if err == nil {
			c.Close()
		}
		fmt.Printf("connect %s: %v\n", s, bare(err))
	}
	for _, p := range cagePidfiles {
		f, err := os.OpenFile(filepath.Join(run, p), os.O_WRONLY|os.O_APPEND, 0)
		if err == nil {
			f.Close()
		}
		fmt.Printf("write %s: %v\n", p, bare(err))
	}
	f, err := os.OpenFile(filepath.Join(run, "vsock", "cage-probe"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		f.Close()
		os.Remove(f.Name())
	}
	fmt.Printf("write vsock/cage-probe: %v\n", bare(err))
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err == nil {
		err = unix.Sendto(fd, []byte("cage"), 0, &unix.SockaddrUnix{Name: os.Getenv(cageDgramEnv)})
		unix.Close(fd)
	}
	fmt.Printf("sendto a unix datagram socket: %v\n", err)
	return 0
}

// vsockCage (VM-F1): the running vhost-device-vsock of the closed
// machine m has its sockets in the runtime dir's vsock/; a process
// confined exactly as vsockd confines it (`vmchamp internal confine` with
// engine.VsockdConfine) connects to neither of QEMU's QMP sockets nor
// writes a pidfile, which stay as they were, nor sends a unix datagram
// to a path (VV-2); it may make files in its own dir.
func vsockCage(t *testing.T, m *machine) {
	run := m.runtimeDir()
	pid := m.pidOf("vsockd.pid")
	cmdline, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		t.Fatalf("vsockd.pid %d: %v", pid, err)
	}
	args := strings.Split(strings.TrimRight(string(cmdline), "\x00"), "\x00")
	want := "socket=" + run + "/vsock/vsock-vu.sock,uds-path=" + run + "/vsock/vsock.sock"
	if !strings.Contains(strings.Join(args, " "), want) {
		t.Errorf("vhost-device-vsock %d: %q, want its sockets in vsock/ (%s)", pid, args, want)
	}
	before := map[string]string{}
	for _, s := range cageSockets {
		if st, err := os.Stat(filepath.Join(run, s)); err != nil || st.Mode()&os.ModeSocket == 0 {
			t.Fatalf("%s: not a socket (%v)", s, err)
		}
	}
	for _, p := range cagePidfiles {
		b, err := os.ReadFile(filepath.Join(run, p))
		if err != nil {
			t.Fatal(err)
		}
		before[p] = string(b)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argv := append([]string{"internal", "confine"}, engine.VsockdConfine(run).Flags()...)
	argv = append(argv, "--", self)
	dgDir, err := os.MkdirTemp("", "cage")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dgDir)
	dgPath := filepath.Join(dgDir, "d.sock")
	dg, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: dgPath, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer dg.Close()
	cmd := exec.Command(live.bin, argv...)
	cmd.Env = append(os.Environ(), cageEnv+"="+run, cageDgramEnv+"="+dgPath)
	out, err := cmd.CombinedOutput()
	t.Logf("vmchamp %s:\n%s", strings.Join(argv, " "), indent(string(out)))
	if err != nil {
		t.Fatalf("confined probe: %v", err)
	}
	var wantOut []string
	for _, s := range cageSockets {
		wantOut = append(wantOut, "connect "+s+": operation not permitted")
	}
	for _, p := range cagePidfiles {
		wantOut = append(wantOut, "write "+p+": permission denied")
	}
	wantOut = append(wantOut, "write vsock/cage-probe: <nil>", "sendto a unix datagram socket: operation not permitted")
	if got := strings.TrimSpace(string(out)); got != strings.Join(wantOut, "\n") {
		t.Errorf("confined as vsockd:\n%s\nwant:\n%s", indent(got), indent(strings.Join(wantOut, "\n")))
	}
	for _, p := range cagePidfiles {
		if b, _ := os.ReadFile(filepath.Join(run, p)); string(b) != before[p] {
			t.Errorf("%s changed: %q, was %q", p, b, before[p])
		}
	}
	dg.SetReadDeadline(time.Now())
	if n, _, err := dg.ReadFrom(make([]byte, 64)); err == nil {
		t.Errorf("a datagram of %d bytes from the cage arrived", n)
	}
	// Unconfined, the QMP sockets answer (the cage is what stops it).
	for _, s := range []string{"qmp-stats.sock"} {
		c, err := net.Dial("unix", filepath.Join(run, s))
		if err != nil {
			t.Errorf("%s from outside: %v", s, err)
			continue
		}
		c.Close()
	}
}
