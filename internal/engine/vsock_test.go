package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestVsockdArgs(t *testing.T) {
	got := strings.Join(vsockdArgs("/run/user/1/vmchamp/abc"), " ")
	want := "--vm guest-cid=3,socket=/run/user/1/vmchamp/abc/vsock/vsock-vu.sock,uds-path=/run/user/1/vmchamp/abc/vsock/vsock.sock"
	if got != want {
		t.Errorf("vsockdArgs = %q, want %q", got, want)
	}
}

// TestVsockdConfineProfile: vhost-device-vsock may open its own dir only
// and connects nowhere (VM-F1): not the runtime dir, with QEMU's QMP
// sockets and the pidfiles.
func TestVsockdConfineProfile(t *testing.T) {
	run := "/run/user/1/vmchamp/abc"
	p := VsockdConfine(run)
	if !slices.Equal(p.RW, []string{run + "/vsock"}) || !p.NoConnect {
		t.Errorf("VsockdConfine = %+v", p)
	}
	got := strings.Join(vsockdConfineArgs(run, "/b/vhost-device-vsock"), " ")
	want := "internal confine --no-connect --rw /run/user/1/vmchamp/abc/vsock -- /b/vhost-device-vsock --vm guest-cid=3,socket=/run/user/1/vmchamp/abc/vsock/vsock-vu.sock,uds-path=/run/user/1/vmchamp/abc/vsock/vsock.sock"
	if got != want {
		t.Errorf("vsockdConfineArgs = %q, want %q", got, want)
	}
	// Each of its sockets is in what it may open, nothing of qemu's nor a
	// pidfile is.
	under := func(f string) bool {
		for _, d := range p.RW {
			if f == d || strings.HasPrefix(f, d+"/") {
				return true
			}
		}
		return false
	}
	for _, s := range []string{vsockUserSock, vsockUDSSock} {
		if p := filepath.Join(vsockdDir(run), s); !under(p) {
			t.Errorf("%s: not in its rw dirs", p)
		}
	}
	for _, f := range []string{"qmp.sock", "qmp-stats.sock", "qemu.pid", vsockdPidFile, vsockWatchPid, vsockdLogFile, "virtiofsd-work.pid", "console.sock", "net.sock"} {
		if p := filepath.Join(run, f); under(p) {
			t.Errorf("%s: in its rw dirs", p)
		}
	}
}

// TestVsockdMakeDir: the dir is made private, and one that is not
// private is refused.
func TestVsockdMakeDir(t *testing.T) {
	run := t.TempDir()
	dir, err := vsockdMakeDir(run)
	if err != nil || dir != filepath.Join(run, vsockDir) {
		t.Fatalf("vsockdMakeDir = %q, %v", dir, err)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
		t.Fatalf("%s: %v %v", dir, st.Mode(), err)
	}
	if _, err := vsockdMakeDir(run); err != nil {
		t.Errorf("again: %v", err)
	}
	os.Chmod(dir, 0o755)
	if _, err := vsockdMakeDir(run); err == nil {
		t.Error("a dir of mode 0755 taken")
	}
}

// fakeHybrid serves a hybrid vsock socket in dir as vhost-device-vsock
// does: port 22 has an sshd that sends its banner and echoes, others
// nobody (the connection closes), port 7 is a device that never answers
// and port 8 one that says something else than OK.
func fakeHybrid(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, vsockUDSSock)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				line, err := r.ReadString('\n')
				if err != nil {
					return
				}
				switch line {
				case "CONNECT 22\n":
					// The banner in the same write: DialHybridVsock must
					// leave it for its caller.
					io.WriteString(c, "OK 1073741824\nSSH-2.0-fake\r\n")
					io.Copy(c, r)
				case "CONNECT 7\n":
					time.Sleep(10 * time.Second)
				case "CONNECT 8\n":
					io.WriteString(c, "ERR what\n")
				}
			}()
		}
	}()
	return path
}

func TestDialHybridVsock(t *testing.T) {
	t.Parallel()
	uds := fakeHybrid(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := DialHybridVsock(ctx, uds, 22)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	br := bufio.NewReader(c)
	if banner, err := br.ReadString('\n'); err != nil || banner != "SSH-2.0-fake\r\n" {
		t.Fatalf("banner %q, %v", banner, err)
	}
	// No deadline left from the dial: the stream works after ctx.
	cancel()
	io.WriteString(c, "ping\n")
	if echo, err := br.ReadString('\n'); err != nil || echo != "ping\n" {
		t.Errorf("echo %q, %v", echo, err)
	}

	bg := context.Background()
	if _, err := DialHybridVsock(bg, uds, 23); err == nil || !strings.Contains(err.Error(), "vsock port 23: connection refused") {
		t.Errorf("port 23: %v", err)
	}
	if _, err := DialHybridVsock(bg, uds, 8); err == nil || !strings.Contains(err.Error(), `said "ERR what"`) {
		t.Errorf("port 8: %v", err)
	}
	short, cancel2 := context.WithTimeout(bg, 200*time.Millisecond)
	defer cancel2()
	t0 := time.Now()
	if _, err := DialHybridVsock(short, uds, 7); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("port 7: %v", err)
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Errorf("port 7 took %v", d)
	}
	gone, cancel3 := context.WithCancel(bg)
	time.AfterFunc(100*time.Millisecond, cancel3)
	if _, err := DialHybridVsock(gone, uds, 7); !errors.Is(err, context.Canceled) {
		t.Errorf("port 7, canceled: %v", err)
	}
	if _, err := DialHybridVsock(bg, filepath.Join(t.TempDir(), "none.sock"), 22); err == nil || !strings.HasPrefix(err.Error(), "vsock: ") {
		t.Errorf("no socket: %v", err)
	}
}

// TestHelperVsockd is not a test: run by the fake vhost-device-vsock
// script (fakeVsockd), it listens on the two sockets of its --vm
// argument until it is killed.
func TestHelperVsockd(t *testing.T) {
	if os.Getenv("VMCHAMP_FAKE_VSOCKD") != "1" {
		t.Skip("helper process")
	}
	args := flagArgs(os.Args)
	if len(args) != 2 || args[0] != "--vm" {
		fmt.Fprintf(os.Stderr, "fake vsockd: bad args %q\n", args)
		os.Exit(2)
	}
	kv := map[string]string{}
	for f := range strings.SplitSeq(args[1], ",") {
		k, v, _ := strings.Cut(f, "=")
		kv[k] = v
	}
	for _, k := range []string{"socket", "uds-path"} {
		ln, err := net.Listen("unix", kv[k])
		if err != nil {
			fmt.Fprintln(os.Stderr, "fake vsockd:", err)
			os.Exit(1)
		}
		defer ln.Close()
	}
	fmt.Println("fake vsockd: serving")
	select {}
}

// flagArgs are the arguments after "--" in argv.
func flagArgs(argv []string) []string {
	if i := slices.Index(argv, "--"); i >= 0 {
		return argv[i+1:]
	}
	return nil
}

// fakeVsockd is a vhost-device-vsock that serves its sockets until killed
// (TestHelperVsockd), as a script around the test binary.
func fakeVsockd(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fake-vsockd")
	script := "#!/bin/sh\nVMCHAMP_FAKE_VSOCKD=1 exec " + strconv.Quote(os.Args[0]) + " -test.run='^TestHelperVsockd$' -- \"$@\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// syncBuf is a log written from several goroutines.
type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// testSupervisor is a vsockSupervisor of bin in a fresh runtime dir whose
// qemu runs while up; its backoff is 20 to 80 ms.
func testSupervisor(t *testing.T, bin string, up *atomic.Bool) (*vsockSupervisor, *syncBuf) {
	oldMin, oldMax := vsockBackoffMin, vsockBackoffMax
	vsockBackoffMin, vsockBackoffMax = 20*time.Millisecond, 80*time.Millisecond
	t.Cleanup(func() { vsockBackoffMin, vsockBackoffMax = oldMin, oldMax })
	run := t.TempDir()
	log := &syncBuf{}
	return &vsockSupervisor{
		run: run, bin: bin, out: log,
		logf:     func(f string, a ...any) { fmt.Fprintf(log, f+"\n", a...) },
		qemuUp:   up.Load,
		qemuWait: 2 * time.Second,
		poll:     20 * time.Millisecond,
	}, log
}

// childOf waits for the supervisor's vhost-device-vsock other than old
// to serve its sockets, and returns its pid.
func childOf(t *testing.T, v *vsockSupervisor, old int) int {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		pid, err := readPid(filepath.Join(v.run, vsockdPidFile))
		if err == nil && pid != old && isSocket(filepath.Join(vsockdDir(v.run), vsockUserSock)) && isSocket(filepath.Join(vsockdDir(v.run), vsockUDSSock)) {
			return pid
		}
	}
	t.Fatalf("no vhost-device-vsock but %d", old)
	return 0
}

// gone tells whether pid ended (and was reaped).
func gone(pid int) bool { return syscall.Kill(pid, 0) != nil }

// A vhost-device-vsock that is killed while qemu runs starts again, each
// time; when qemu ends, so does it, and the supervisor.
func TestVsockSupervisorRestarts(t *testing.T) {
	var up atomic.Bool
	up.Store(true)
	v, log := testSupervisor(t, fakeVsockd(t), &up)
	done := make(chan error, 1)
	go func() { done <- v.serve(context.Background()) }()

	pid := 0
	for i := range 4 {
		next := childOf(t, v, pid)
		if pid != 0 && !gone(pid) {
			t.Fatalf("round %d: %d still runs", i, pid)
		}
		pid = next
		syscall.Kill(pid, syscall.SIGKILL)
	}
	pid = childOf(t, v, pid)
	up.Store(false)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still serving after qemu ended")
	}
	if !gone(pid) {
		t.Errorf("vhost-device-vsock %d outlived qemu", pid)
	}
	if _, err := os.Stat(filepath.Join(v.run, vsockdPidFile)); !os.IsNotExist(err) {
		t.Errorf("pidfile left: %v", err)
	}
	l := log.String()
	if strings.Count(l, "vhost-device-vsock started again") != 4 || !strings.Contains(l, "qemu ended") {
		t.Errorf("log:\n%s", l)
	}
}

// Stopped (SIGTERM, ctx), the supervisor ends its vhost-device-vsock.
func TestVsockSupervisorStop(t *testing.T) {
	var up atomic.Bool
	up.Store(true)
	v, log := testSupervisor(t, fakeVsockd(t), &up)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- v.serve(ctx) }()
	pid := childOf(t, v, 0)
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("still serving after stop")
	}
	if !gone(pid) || !strings.Contains(log.String(), "stopped") {
		t.Errorf("%d gone %v, log:\n%s", pid, gone(pid), log)
	}
}

// qemu that never comes: the supervisor gives up after qemuWait.
func TestVsockSupervisorNoQemu(t *testing.T) {
	var up atomic.Bool
	v, log := testSupervisor(t, fakeVsockd(t), &up)
	v.qemuWait = 100 * time.Millisecond
	t0 := time.Now()
	if err := v.serve(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d > 5*time.Second || !strings.Contains(log.String(), "qemu did not start") {
		t.Errorf("after %v, log:\n%s", d, log)
	}
}

// A vhost-device-vsock that ends at once is started again, slower each
// time.
func TestVsockSupervisorBackoff(t *testing.T) {
	falseBin, err := exec.LookPath("false")
	if err != nil {
		t.Skip("no false")
	}
	var up atomic.Bool
	up.Store(true)
	v, log := testSupervisor(t, falseBin, &up)
	done := make(chan error, 1)
	go func() { done <- v.serve(context.Background()) }()
	time.Sleep(400 * time.Millisecond)
	up.Store(false)
	<-done
	// 0, 20, 40, 80, 80, … ms apart: about 7 runs in 400 ms, not
	// hundreds.
	n := strings.Count(log.String(), "vhost-device-vsock ended")
	if n < 3 || n > 12 {
		t.Errorf("%d runs in 400 ms, log:\n%s", n, log)
	}
}

// A missing binary is logged and tried again, without a busy loop.
func TestVsockSupervisorNoBinary(t *testing.T) {
	var up atomic.Bool
	up.Store(true)
	v, log := testSupervisor(t, filepath.Join(t.TempDir(), "none"), &up)
	done := make(chan error, 1)
	go func() { done <- v.serve(context.Background()) }()
	time.Sleep(200 * time.Millisecond)
	up.Store(false)
	<-done
	if n := strings.Count(log.String(), "starting "); n < 2 || n > 10 {
		t.Errorf("%d starts, log:\n%s", n, log)
	}
}

func TestHelperOrder(t *testing.T) {
	files := []string{"/r/netd.pid", "/r/qemu.pid", "/r/virtiofsd-vol0.pid", "/r/vsockd.pid", "/r/vsockwatch.pid"}
	got := helperOrder(files)
	want := []string{"/r/vsockwatch.pid", "/r/netd.pid", "/r/qemu.pid", "/r/virtiofsd-vol0.pid", "/r/vsockd.pid"}
	if !slices.Equal(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
}

// Without its supervisor, a machine's vsock device counts as down even if
// vhost-device-vsock still runs.
func TestVsockUp(t *testing.T) {
	t.Parallel()
	run := t.TempDir()
	if vsockUp(run) {
		t.Fatal("up without pidfiles")
	}
	fakeHelper(t, run, vsockdName, vsockdPidFile)
	if vsockUp(run) {
		t.Error("up without vmchamp internal vsockd")
	}
	fakeSelf(t, run, "vmchamp", vsockWatchPid, "internal", "vsockd", "--run", run)
	if !vsockUp(run) {
		t.Error("down with both")
	}
}
