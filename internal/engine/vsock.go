package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/hostproc"
)

// vsock reaches a VM without a NIC (network closed). The device is
// rust-vmm's vhost-device-vsock in user space, so the host needs neither
// /dev/vhost-vsock nor AF_VSOCK. Each machine has its own device: every
// guest has CID vmGuestCID and reaches no other guest.
//
// The host side is a unix socket in the machine's 0700 runtime dir
// ("hybrid vsock", as in Firecracker): send "CONNECT <port>\n", read
// "OK <host port>\n", then the stream is the guest's port. Unlike
// AF_VSOCK, where any local user reaches any CID, only this user can
// connect.
//
// RunVsockd restarts vhost-device-vsock if it dies while qemu runs; qemu
// (patched, tools/qemu-static/patches) reconnects within
// vsockReconnectMs and sends the guest a transport reset, so new
// connections work.

// Files of the vsock device in a machine's runtime dir. The sockets are
// in vsockDir, the only dir the confined vhost-device-vsock may open
// (VsockdConfine), keeping the pidfiles out of its reach.
const (
	vsockDir      = "vsock"          // vhost-device-vsock's dir
	vsockUserSock = "vsock-vu.sock"  // in vsockDir: vhost-user, for qemu
	vsockUDSSock  = "vsock.sock"     // in vsockDir: hybrid vsock, for the host
	vsockdPidFile = "vsockd.pid"     // vhost-device-vsock
	vsockWatchPid = "vsockwatch.pid" // vmchamp internal vsockd, which restarts it
	vsockdLogFile = "vsockd.log"     // what both say
)

// vsockdName is the exe of rust-vmm's vhost-device-vsock.
const vsockdName = "vhost-device-vsock"

// VsockdName is vsockdName, for messages.
const VsockdName = vsockdName

// vmGuestCID is the guest CID of every vm machine with vsock.
const vmGuestCID = 3

// vsockReconnectMs is qemu's chardev reconnect-ms to vhost-device-vsock.
const vsockReconnectMs = 100

// vsockdArgs is vhost-device-vsock's argv (without the binary) for the
// runtime dir run.
func vsockdArgs(run string) []string {
	dir := vsockdDir(run)
	return []string{"--vm", "guest-cid=" + strconv.Itoa(vmGuestCID) +
		",socket=" + filepath.Join(dir, vsockUserSock) + ",uds-path=" + filepath.Join(dir, vsockUDSSock)}
}

// vsockdDir is vhost-device-vsock's dir in the runtime dir run.
func vsockdDir(run string) string { return filepath.Join(run, vsockDir) }

// vsockdMakeDir makes vsockdDir(run), private to this user.
func vsockdMakeDir(run string) (string, error) {
	dir := vsockdDir(run)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	return dir, privateDir(dir)
}

// VsockdConfine confines vhost-device-vsock: it may open only its own
// dir (not run, which has the pidfiles) and connect nowhere, as it only
// listens. Landlock cannot keep it from QEMU's QMP sockets; seccomp
// (NoConnect) does. A guest's connect to the host (vsock.sock_<port>,
// never created) gets a RST, as with nobody listening.
func VsockdConfine(run string) ConfineProfile {
	return ConfineProfile{RW: []string{vsockdDir(run)}, NoConnect: true}
}

// vsockdConfineArgs is the vmchamp argv that runs bin confined.
func vsockdConfineArgs(run, bin string) []string {
	a := append([]string{"internal", "confine"}, VsockdConfine(run).Flags()...)
	return append(append(a, "--", bin), vsockdArgs(run)...)
}

// DialHybridVsock connects to the guest's port via the hybrid vsock
// socket uds; an unused port is refused at once.
func DialHybridVsock(ctx context.Context, uds string, port uint32) (net.Conn, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", uds)
	if err != nil {
		return nil, fmt.Errorf("vsock: %w", err)
	}
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	fail := func(err error) (net.Conn, error) {
		c.Close()
		switch {
		case ctx.Err() != nil:
			err = ctx.Err()
		case errors.Is(err, os.ErrDeadlineExceeded):
			// c's deadline may pass before ctx's timer fires.
			err = context.DeadlineExceeded
		}
		return nil, fmt.Errorf("vsock port %d: %w", port, err)
	}
	if _, err := fmt.Fprintf(c, "CONNECT %d\n", port); err != nil {
		return fail(err)
	}
	// Byte by byte: what follows the line is the guest's (sshd's banner).
	var line []byte
	b := make([]byte, 1)
	for {
		if _, err := c.Read(b); err != nil {
			if errors.Is(err, io.EOF) {
				err = errors.New("connection refused") // nobody listens in the guest
			}
			return fail(err)
		}
		if b[0] == '\n' {
			break
		}
		if line = append(line, b[0]); len(line) > 64 {
			return fail(fmt.Errorf("%s said %q…", vsockdName, line))
		}
	}
	if !bytes.HasPrefix(line, []byte("OK ")) {
		return fail(fmt.Errorf("%s said %q", vsockdName, line))
	}
	if !stop() {
		return fail(ctx.Err())
	}
	c.SetDeadline(time.Time{})
	return c, nil
}

// vsockdExe is the binary that serves `vsockd` (a var for tests).
var vsockdExe = os.Executable

// startVsockd starts a detached `vmchamp internal vsockd` for run and
// waits for its sockets.
func startVsockd(ctx context.Context, run string) error {
	t := vmToolsNow()
	if t.vsockd == "" {
		return fmt.Errorf("%s: %w", vsockdName, errVMToolMissing)
	}
	exe, err := vsockdExe()
	if err != nil {
		return err
	}
	dir, err := vsockdMakeDir(run)
	if err != nil {
		return err
	}
	vu, uds := filepath.Join(dir, vsockUserSock), filepath.Join(dir, vsockUDSSock)
	os.Remove(vu)
	os.Remove(uds)
	logPath := filepath.Join(run, vsockdLogFile)
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer lf.Close()
	cmd := exec.Command(exe, "internal", "vsockd", "--run", run, "--bin", t.vsockd)
	cmd.Stdout, cmd.Stderr = lf, lf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	hostproc.InheritNothing()
	if err := cmd.Start(); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(run, vsockWatchPid), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return err
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }() // reaps it while we live
	ready := func() bool {
		_, ok := helperPid(filepath.Join(run, vsockdPidFile))
		return ok && isSocket(vu) && isSocket(uds)
	}
	if err := waitFor(ctx, 5*time.Second, exited, ready); err != nil {
		killHelpers(run, "vsockwatch", "vsockd")
		return fmt.Errorf("%s: %w%s", vsockdName, err, logTail(logPath))
	}
	return nil
}

// vsockUp reports whether both the supervisor and vhost-device-vsock run.
func vsockUp(run string) bool {
	_, watch := helperPid(filepath.Join(run, vsockWatchPid))
	_, dev := helperPid(filepath.Join(run, vsockdPidFile))
	return watch && dev
}

// RunVsockd is `vmchamp internal vsockd`: it runs bin for the machine's
// runtime dir run, restarting it while qemu runs (qemu may come up to a
// minute later), and stops when qemu or ctx ends.
func RunVsockd(ctx context.Context, run, bin string, log, out io.Writer) error {
	if err := privateDir(run); err != nil {
		return err
	}
	exe, err := vsockdExe()
	if err != nil {
		return err
	}
	v := &vsockSupervisor{
		run: run, bin: bin, out: out, confine: exe,
		logf: func(f string, a ...any) {
			fmt.Fprintf(log, "%s vsockd: %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(f, a...))
		},
		qemuUp:   func() bool { _, ok := vmAlive(run); return ok },
		qemuWait: time.Minute,
		poll:     250 * time.Millisecond,
	}
	return v.serve(ctx)
}

// vsockSupervisor runs bin while qemuUp (RunVsockd).
type vsockSupervisor struct {
	run, bin string
	// confine, if set, is the vmchamp binary that runs bin confined.
	confine string
	out     io.Writer // bin's stdout and stderr
	logf    func(format string, a ...any)
	qemuUp  func() bool
	// qemuWait is how long qemu may take to come up.
	qemuWait, poll time.Duration
}

// Restart backoff: none, then doubling from vsockBackoffMin to
// vsockBackoffMax while bin keeps dying within vsockQuick.
var vsockBackoffMin, vsockBackoffMax, vsockQuick = 100 * time.Millisecond, 5 * time.Second, 5 * time.Second

func (v *vsockSupervisor) serve(ctx context.Context) error {
	// Pdeathsig is tied to the starting thread; pin it so the child dies
	// with us even on SIGKILL.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer os.Remove(filepath.Join(v.run, vsockdPidFile))
	begin := time.Now()
	seen := false // qemu ran
	// gone says why to stop: ctx, or qemu ended or never came.
	gone := func() string {
		switch up := v.qemuUp(); {
		case ctx.Err() != nil:
			return "stopped"
		case up:
			seen = true
		case seen:
			return "qemu ended"
		case time.Since(begin) > v.qemuWait:
			return "qemu did not start"
		}
		return ""
	}
	var delay time.Duration
	for n := 0; ; n++ {
		if why := v.sleep(ctx, delay, gone); why != "" {
			v.logf("%s", why)
			return nil
		}
		p, started, err := v.start()
		if err != nil {
			v.logf("starting %s: %v", v.bin, err)
		} else {
			if n > 0 {
				v.logf("%s started again (pid %d)", vsockdName, p.cmd.Process.Pid)
			}
			why := v.watch(ctx, p, gone)
			if why != "" {
				p.stop()
				v.logf("%s", why)
				return nil
			}
			v.logf("%s ended: %v", vsockdName, p.err)
		}
		switch {
		case err == nil && time.Since(started) >= vsockQuick:
			delay = 0
		case delay == 0:
			delay = vsockBackoffMin
		default:
			delay = min(2*delay, vsockBackoffMax)
		}
	}
}

// sleep waits d unless gone says why not to go on.
func (v *vsockSupervisor) sleep(ctx context.Context, d time.Duration, gone func() string) string {
	end := time.Now().Add(d)
	for {
		if why := gone(); why != "" {
			return why
		}
		left := time.Until(end)
		if left <= 0 {
			return ""
		}
		select {
		case <-ctx.Done():
		case <-time.After(min(left, v.poll)):
		}
	}
}

// vsockChild is one run of bin.
type vsockChild struct {
	cmd    *exec.Cmd
	exited chan struct{}
	err    error // cmd.Wait's, once exited
}

// start removes old sockets, starts bin and writes its pidfile.
func (v *vsockSupervisor) start() (*vsockChild, time.Time, error) {
	dir, err := vsockdMakeDir(v.run)
	if err != nil {
		return nil, time.Now(), err
	}
	for _, f := range []string{vsockUserSock, vsockUDSSock} {
		os.Remove(filepath.Join(dir, f))
	}
	cmd := exec.Command(v.bin, vsockdArgs(v.run)...)
	if v.confine != "" {
		cmd = exec.Command(v.confine, vsockdConfineArgs(v.run, v.bin)...)
	}
	cmd.Stdout, cmd.Stderr = v.out, v.out
	cmd.SysProcAttr = dieWithParent()
	now := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, now, err
	}
	p := &vsockChild{cmd: cmd, exited: make(chan struct{})}
	go func() { p.err = cmd.Wait(); close(p.exited) }()
	if err := os.WriteFile(filepath.Join(v.run, vsockdPidFile), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		p.stop()
		return nil, now, err
	}
	return p, now, nil
}

// watch waits until p ends ("") or gone says why to stop.
func (v *vsockSupervisor) watch(ctx context.Context, p *vsockChild, gone func() string) string {
	t := time.NewTicker(v.poll)
	defer t.Stop()
	for {
		select {
		case <-p.exited:
			return ""
		case <-ctx.Done():
		case <-t.C:
		}
		if why := gone(); why != "" {
			return why
		}
	}
}

// stop ends p: SIGTERM, then SIGKILL.
func (p *vsockChild) stop() {
	p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.exited:
		return
	case <-time.After(2 * time.Second):
	}
	p.cmd.Process.Kill()
	<-p.exited
}

// RestartVsockd restarts the vsock device of a running machine whose
// supervisor is gone (Machine.VsockDown) and waits up to vsockBackWait
// for its sshd, as qemu reconnects.
func RestartVsockd(ctx context.Context, log io.Writer, name string) error {
	run, err := vmRuntimeDir(name)
	if err != nil {
		return err
	}
	fmt.Fprintf(log, "vm %s: its vsock device (%s) was not running: starting it again\n", name, vsockdName)
	killHelpers(run, "vsockwatch", "vsockd")
	if err := startVsockd(ctx, run); err != nil {
		return fmt.Errorf("vm %s: %w", name, err)
	}
	end := time.Now().Add(vsockBackWait)
	for {
		c, err := dialVMVsock(ctx, name)
		if err == nil {
			c.Close()
			return nil
		}
		if time.Now().After(end) {
			return fmt.Errorf("vm %s: its vsock device was started again, but: %w", name, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// vsockBackWait bounds RestartVsockd's wait for the guest.
const vsockBackWait = 15 * time.Second
