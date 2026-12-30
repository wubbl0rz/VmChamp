package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/hostproc"
	"github.com/wubbl0rz/VmChamp/internal/krun"
	"github.com/wubbl0rz/VmChamp/internal/usb"
	"github.com/wubbl0rz/VmChamp/internal/usbip"
)

var hostHypervisor hypervisor = krunHV{}

// VMsHere: this system has a vm backend, whether or not this host can run it.
const VMsHere = true

// NoVMs says in a few words why a host that runs no vms does not.
const NoVMs = "no usable Hypervisor.framework or vm helper"

// VMsHint is how a host gets vms, "" if it cannot.
const VMsHint = "use a vmchamp with the vm helper built in, on Apple Silicon"

// krunHV is libkrun on Hypervisor.framework: a vmchamp-krun per vm
// (kruntool.go, internal/krun), which vmchamp gives a krun.Spec and talks to
// on its control socket. The vm's shares and its vsock device are in that
// process; only netd and consoled are beside it.
type krunHV struct{}

// Files of a vm in its runtime dir.
const (
	krunPidFile = "krun.pid"
	krunErrFile = "krun.err"
	krunCtlSock = "krun.sock"
)

// krunVsockSock is the socket of the guest's vsock port port.
func krunVsockSock(port uint32) string { return "vsock-" + strconv.Itoa(int(port)) + ".sock" }

// vsockSSHPort is the only port of a guest reached over vsock.
const vsockSSHPort = 22

func (krunHV) name() string      { return "libkrun" }
func (krunHV) pidFile() string   { return krunPidFile }
func (krunHV) errFile() string   { return krunErrFile }
func (krunHV) helpers() []string { return []string{"krun", "consoled"} }
func (krunHV) leftovers() []string {
	return []string{krunErrFile, krunCtlSock, krunVsockSock(vsockSSHPort), usbipSock, displaySock}
}

// start runs vmchamp-krun detached. It answers on its control socket before
// the vm starts: what fails after that ends it, with the reason in krunErrFile.
func (k krunHV) start(ctx context.Context, s VMSpec) (int, error) {
	// libkrun locks no disk: the vm process gets the locks (lockDisk) as
	// files of its own and holds them until it ends.
	var rw []string
	for _, d := range s.Disks {
		if !d.ReadOnly {
			rw = append(rw, d.Path)
		}
	}
	locks, err := lockDisks(rw)
	if err != nil {
		return 0, err
	}
	defer closeAll(locks)
	bin, err := KrunTool()
	if err != nil {
		return 0, err
	}
	spec, err := krunSpec(s)
	if err != nil {
		return 0, err
	}
	// Stop did, but not if the vm crashed or was powered off inside.
	for _, d := range spec.Disks {
		if d.Qcow2 && !d.ReadOnly {
			k.trimDisk(d.Path)
		}
	}
	in, err := json.Marshal(spec)
	if err != nil {
		return 0, err
	}
	if s.ConsoleCap {
		if err := startConsoled(ctx, s.RuntimeDir, s.ConsoleLog); err != nil {
			return 0, err
		}
	}
	errf, err := os.OpenFile(filepath.Join(s.RuntimeDir, krunErrFile), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	defer errf.Close()
	cmd := exec.Command(bin, krun.CmdRun)
	cmd.Stdin = bytes.NewReader(in)
	cmd.Stdout, cmd.Stderr = errf, errf
	cmd.ExtraFiles = locks // fd 3 on: held, never used
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	hostproc.InheritNothing()
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("%s: %w", krunBin, err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }() // reaps it while we live
	ready := func() bool {
		pid, ok := vmAlive(s.RuntimeDir)
		if !ok || pid != cmd.Process.Pid {
			return false
		}
		_, err := krunDo(ctx, s.RuntimeDir, krun.ReqStatus)
		return err == nil
	}
	if err := waitFor(ctx, 10*time.Second, exited, ready); err != nil {
		cmd.Process.Kill()
		return 0, fmt.Errorf("%s: %w%s", krunBin, err, logTail(errf.Name()))
	}
	return cmd.Process.Pid, nil
}

// krunSpec is s for vmchamp-krun. NoFlush has no counterpart: libkrun
// without flushes loses what it wrote (cmd/vmchamp-krun).
func krunSpec(s VMSpec) (krun.Spec, error) {
	if err := plainKernel(s.Kernel); err != nil {
		return krun.Spec{}, err
	}
	in := func(name string) string { return filepath.Join(s.RuntimeDir, name) }
	k := krun.Spec{
		CPUs: s.CPUs, MemMiB: s.MemMiB, Nested: s.Nested,
		Kernel: s.Kernel, Initrd: s.Initrd, Cmdline: s.Cmdline,
		Net: s.NetSocket, Balloon: s.Balloon,
		PidFile: in(krunPidFile), Control: in(krunCtlSock),
	}
	for _, d := range s.Disks {
		kd := krun.Disk{Path: d.Path, Qcow2: d.Format == FormatQcow2, ReadOnly: d.ReadOnly, Serial: d.Serial}
		if kd.Qcow2 {
			chain, err := DiskChain(d.Path)
			if err != nil {
				return k, fmt.Errorf("disk %s: %w", d.Path, err)
			}
			for _, l := range chain[1:] {
				kd.Backing = append(kd.Backing, l.Path)
			}
		}
		k.Disks = append(k.Disks, kd)
	}
	for _, sh := range s.Shares {
		dir, err := shareByNumber(sh)
		if err != nil {
			return k, err
		}
		k.Shares = append(k.Shares, krun.Share{Tag: sh.Tag, Dir: dir, ReadOnly: sh.ReadOnly})
	}
	if s.Vsock {
		k.Vsock = []krun.VsockPort{{Port: vsockSSHPort, Socket: in(krunVsockSock(vsockSSHPort))}}
	}
	if s.USB {
		// The devices come over USB/IP (usbipsync.go).
		k.Vsock = append(k.Vsock, krun.VsockPort{Port: usbip.VsockPort, Socket: in(usbipSock)})
	}
	if s.Display {
		k.Display = &krun.Display{Socket: in(displaySock), Width: displayW, Height: displayH}
	}
	if s.ConsoleCap {
		k.ConsoleSocket = in(consoleSock)
	} else {
		k.ConsoleFile = s.ConsoleLog
	}
	return k, k.Check()
}

// shareByNumber is sh's directory as /.vol/<device>/<inode>, found without
// following a symlink if it is pinned (VMShare.Pin). It names the directory
// looked at here, whatever is put at its path later: APFS gives an inode
// number out once.
func shareByNumber(sh VMShare) (string, error) {
	open := os.Open
	if sh.Pin {
		open = fsutil.OpenDirNoFollow
	}
	f, err := open(sh.Dir)
	if err != nil {
		return "", pinError(err)
	}
	defer f.Close()
	var st, vol unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return "", &os.PathError{Op: "stat", Path: sh.Dir, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return "", fmt.Errorf("%s: not a directory", sh.Dir)
	}
	p := fmt.Sprintf("/.vol/%d/%d", st.Dev, st.Ino)
	if err := unix.Stat(p, &vol); err != nil || vol.Ino != st.Ino || vol.Dev != st.Dev {
		return "", fmt.Errorf("%s: its file system (a network share, or not one of macOS's own) finds no file by its number, which the shares of a vm need", sh.Dir)
	}
	return p, nil
}

// krunDo asks the vm process of run.
func krunDo(ctx context.Context, run, cmd string) (krun.Stats, error) {
	return krun.Do(ctx, filepath.Join(run, krunCtlSock), cmd)
}

// powerdown needs gpio_keys in the guest's kernel: the machines' have it, the
// builder's does not (guestArch.builderPoweroff).
func (krunHV) powerdown(ctx context.Context, run string) error {
	_, err := krunDo(ctx, run, krun.ReqPowerdown)
	return err
}

func (krunHV) quit(ctx context.Context, run string) error {
	_, err := krunDo(ctx, run, krun.ReqQuit)
	return err
}

func (krunHV) status(ctx context.Context, run string) (string, error) {
	_, err := krunDo(ctx, run, krun.ReqStatus)
	return "running", err
}

// errKrunNoPause: libkrun's guests are never paused or suspended, so status
// never asks for cont or wakeup.
var errKrunNoPause = errors.New("libkrun has no paused or sleeping vm to continue")

func (krunHV) cont(context.Context, string) error   { return errKrunNoPause }
func (krunHV) wakeup(context.Context, string) error { return errKrunNoPause }

func (krunHV) use(ctx context.Context, run string, _ int) (vmUse, error) {
	st, err := krunDo(ctx, run, krun.ReqStats)
	return vmUse{at: time.Now(), cpu: st.CPU, mem: st.MemBytes}, err
}

// guestMem: libkrun's balloon does not say.
func (krunHV) guestMem(context.Context, string) (*GuestMem, error) { return nil, errAskGuest }

// syncUSB: over USB/IP, by the USB helper (usbipsync.go).
func (krunHV) syncUSB(ctx context.Context, name, run string, picks []usb.Match) (USBSync, error) {
	return usbipSyncVM(ctx, name, run, picks)
}

// vsockUp: the device is in the vm process, so it runs while that does.
func (krunHV) vsockUp(string) bool { return true }

// netReturns: libkrun connects to netd once, as the vm starts.
func (krunHV) netReturns(string) bool { return false }

func (krunHV) dropNet(context.Context, string) error { return nil }

func (krunHV) dialVsock(ctx context.Context, run string, port uint32) (net.Conn, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", filepath.Join(run, krunVsockSock(port)))
	if err != nil {
		return nil, fmt.Errorf("vsock: %w", err)
	}
	return c, nil
}

// preflight unpacks the helper and has it look at this Mac, before a build.
func (krunHV) preflight(context.Context) error {
	_, err := krunProbe()
	return err
}

func (krunHV) host() VMHost {
	hvf, _ := HVFSupport()
	path, source, _, err := LookKrunTool()
	h := VMHost{Krun: path, Source: source, Accel: hvf, Vsock: true, Ping: pingAllowed()}
	if err != nil {
		h.Krun = ""
		if !errors.Is(err, errVMToolMissing) {
			h.ToolsErr = err
		}
	}
	return h
}

func (k krunHV) lack() string { return krunLack(runtime.GOARCH, k.host(), HasGuestBinary()) }

func krunLack(arch string, h VMHost, guestBin bool) string {
	switch {
	case arch != "arm64":
		return "vms need a Mac with Apple Silicon: machines are containers here"
	case !h.Accel:
		return "this Mac offers no Hypervisor.framework"
	case h.ToolsErr != nil:
		return h.ToolsErr.Error()
	case h.Krun == "":
		return "this vmchamp has no " + krunBin + " built in (VMASSETS_BUILD=1 ./build.sh builds and embeds it)"
	case !guestBin:
		return errNoGuestBinary(arch).Error()
	}
	return ""
}

// krunCaps: the vsock device needs no tool, USB devices come over USB/IP
// (with the USB helper), and nested only where Hypervisor.framework has it.
func krunCaps(nested bool) Caps {
	c := vmCaps
	if !nested {
		c.Sizes = slices.DeleteFunc(slices.Clone(c.Sizes), func(k string) bool { return k == SizeNested })
	}
	c.ClosedNeeds = ""
	return c
}

// caps asks the helper about nested, if vms run here at all.
func (k krunHV) caps() Caps {
	if k.lack() != "" {
		return krunCaps(false)
	}
	p, err := krunProbe()
	return krunCaps(err == nil && p.Nested)
}

// HVFSupport tells whether this Mac's CPU (or, in a VM, its host) offers
// Hypervisor.framework; err if the kernel does not say.
func HVFSupport() (bool, error) {
	v, err := unix.SysctlUint32("kern.hv_support")
	return v == 1, err
}

// RebootedStopped tells whether the vm name is stopped because it rebooted
// inside: libkrun ends with its guest, where QEMU boots it again. The
// kernel's last words on the console say which end it was. The bridge starts
// the machine again then, as it does for a container.
func (VMBackend) RebootedStopped(ctx context.Context, name string) (bool, error) {
	m, _, err := vmMachine(ctx, name)
	if err != nil || m == nil || m.State != "stopped" {
		return false, err
	}
	dir, err := vmDir(name)
	if err != nil {
		return false, err
	}
	// consoled writes the last lines as the vm ends.
	if run, err := vmRuntimeDirRead(name); err == nil {
		waitFor(ctx, time.Second, nil, func() bool {
			_, ok := helperPid(filepath.Join(run, consoledPid))
			return !ok
		})
	}
	b, err := fileTail(filepath.Join(dir, vmConsoleFile), 1<<10)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return consoleRebooted(b), err
}

// consoleRebooted: the kernel's line at a reboot, printed even with quiet, is
// the console's last but for a blank. A panic, which also resets the vm, has
// none.
func consoleRebooted(b []byte) bool {
	b = bytes.TrimSpace(b)
	last := b[bytes.LastIndexByte(b, '\n')+1:]
	return bytes.Contains(last, []byte("reboot: Restarting system"))
}

// fileTail is the last up to n bytes of a file.
func fileTail(path string, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	off := max(0, fi.Size()-n)
	b := make([]byte, fi.Size()-off)
	m, err := f.ReadAt(b, off)
	if errors.Is(err, io.EOF) { // cut meanwhile
		err = nil
	}
	return b[:m], err
}
