package engine

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/hostproc"
)

// qemu is the hypervisor of Linux: QEMU with KVM, a virtiofsd per share and
// vhost-device-vsock. Its argv is in vmargs.go, its control socket's
// protocol in qmp.go.
type qemu struct{}

func (qemu) name() string    { return "qemu" }
func (qemu) pidFile() string { return qemuPidFile }
func (qemu) errFile() string { return qemuErrFile }

func (qemu) helpers() []string {
	return []string{"qemu", "virtiofsd", "vsockwatch", "vsockd", "consoled"}
}

func (qemu) leftovers() []string {
	return []string{qmpSockFile, statsQMPFile, usbQMPFile, displayQMPFile, qemuErrFile}
}

// start starts virtiofsd per share, vsockd and consoled as needed, then qemu.
func (qemu) start(ctx context.Context, spec VMSpec) (int, error) {
	dir := spec.RuntimeDir
	for _, sh := range spec.Shares {
		if err := startVirtiofsd(ctx, dir, sh, spec.shareSocket(sh)); err != nil {
			return 0, fmt.Errorf("share %s: %w", sh.Dir, err)
		}
	}
	if spec.Vsock {
		if err := startVsockd(ctx, dir); err != nil {
			return 0, err
		}
	}
	if spec.ConsoleCap {
		if err := startConsoled(ctx, dir, spec.ConsoleLog); err != nil {
			return 0, err
		}
	}
	return startQemu(ctx, spec)
}

// startQemu starts a detached qemu and waits for its pidfile and QMP socket.
func startQemu(ctx context.Context, spec VMSpec) (int, error) {
	dir := spec.RuntimeDir
	bin, _, data, _, err := VMTools()
	if err != nil {
		return 0, fmt.Errorf("qemu: %w", err)
	}
	if Emulated(spec.Arch) {
		// The emulator needs no ROMs: direct kernel boot, no option ROMs.
		t := emulatorToolsFor(os.Getenv, false)
		if t.err != nil {
			return 0, fmt.Errorf("qemu: %w", t.err)
		}
		bin, data = t.qemu, ""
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
	}
	cmd.Stdout, cmd.Stderr = errf, errf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	hostproc.InheritNothing()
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

// qmpDo runs f on run's main QMP socket.
func qmpDo(ctx context.Context, run string, f func(*qmpClient, context.Context) error) error {
	q, err := dialQMP(ctx, filepath.Join(run, qmpSockFile))
	if err != nil {
		return err
	}
	defer q.Close()
	return f(q, ctx)
}

func (qemu) powerdown(ctx context.Context, run string) error {
	return qmpDo(ctx, run, (*qmpClient).SystemPowerdown)
}

func (qemu) quit(ctx context.Context, run string) error {
	return qmpDo(ctx, run, (*qmpClient).Quit)
}

func (qemu) status(ctx context.Context, run string) (st string, err error) {
	err = qmpDo(ctx, run, func(q *qmpClient, ctx context.Context) error {
		st, err = q.QueryStatus(ctx)
		if st == "save-vm" {
			st = "running" // dropNet: it goes on by itself
		}
		return err
	})
	return st, err
}

func (qemu) cont(ctx context.Context, run string) error {
	return qmpDo(ctx, run, (*qmpClient).Cont)
}

func (qemu) wakeup(ctx context.Context, run string) error {
	return qmpDo(ctx, run, (*qmpClient).SystemWakeup)
}

func (qemu) use(_ context.Context, _ string, pid int) (vmUse, error) { return procUse(pid) }

func (qemu) vsockUp(run string) bool { return vsockUp(run) }

// netReturns: a qemu an older vmchamp started runs on without reconnect-ms.
func (qemu) netReturns(run string) bool {
	pid, ok := vmAlive(run)
	if !ok {
		return false
	}
	b, err := hostproc.Cmdline(pid)
	return err == nil && netReturnsArgs(hostproc.Args(b))
}

// dropNet: a frame QEMU could not send whole stays first in the NIC's queue
// when the connection ends, and nothing sends it on the next one: the guest
// sends no more. Only a stop of the guest empties the queue (net/net.c,
// net_vm_change_state_handler). It is QEMU's own stop and go on around a dump
// (here of one page, to /dev/null), one command: after the commands stop and
// cont the guest stays paused if vmchamp ends between them.
func (qemu) dropNet(ctx context.Context, run string) error {
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer null.Close()
	ctx, cancel := context.WithTimeout(ctx, dropNetWait)
	defer cancel()
	return qmpDo(ctx, run, func(q *qmpClient, ctx context.Context) error { return q.PauseOnce(ctx, null) })
}

// dropNetWait: the stop flushes the disks first.
const dropNetWait = 30 * time.Second

// netReturnsArgs tells whether the qemu argv has a NIC that reconnects.
func netReturnsArgs(argv []string) bool {
	i := slices.Index(argv, "-netdev")
	return i >= 0 && i+1 < len(argv) && strings.Contains(argv[i+1], netReconnect)
}

func (qemu) dialVsock(ctx context.Context, run string, port uint32) (net.Conn, error) {
	return DialHybridVsock(ctx, filepath.Join(vsockdDir(run), vsockUDSSock), port)
}

func (qemu) lack() string { return noVMsReason(kvmLack("/dev/kvm"), vmReady, DetectVMHost) }

// preflight: virtiofsd's sandbox may be refused here.
func (qemu) preflight(ctx context.Context) error { return VirtiofsdReady(ctx) }

func (qemu) caps() Caps { return vmCaps }
