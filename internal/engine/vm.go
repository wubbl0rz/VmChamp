package engine

import (
	"bufio"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"

	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// The vm backend: a QEMU VM booting the distro's own kernel (plan §5). A
// machine is its dir in VMMachinesDir (machine.json, root.raw, vmlinuz,
// initrd, console.log, netd.log); while it runs, its runtime dir
// (vmRuntimeDir) holds the pids and sockets of qemu, the virtiofsds, and
// netd (with a NIC) or the vsock device (without, vsock.go). All run
// detached (own session): the machine outlives the vmchamp that started
// it. netd is a `vmchamp internal netd` child per boot, not in this process for
// that reason; it ends when qemu disconnects. The vsock device is a
// `vmchamp internal vsockd` that runs vhost-device-vsock until qemu ends. Stop
// ends them too.

// VMBackend is the backend of vm machines.
type VMBackend struct{}

func (VMBackend) Name() string { return BackendVM }

// Files of a machine dir and its runtime dir.
const (
	vmStateFile   = "machine.json"
	vmConsoleFile = "console.log"
	vmNetdLog     = "netd.log"
	vmNetSock     = "net.sock"
	vmNetdPid     = "netd.pid"
	vmNetdCtl     = "netd.sock" // netd's control socket (netd.ServeControl)
)

// vmCmdlineBase is the kernel command line of every vm boot, before the
// vmchamp.* parameters.
const vmCmdlineBase = "root=/dev/vda rw console=ttyS0 quiet net.ifnames=0 systemd.ssh_auto=0"

// vmMachineCmdline is vmCmdlineBase of a machine's (and a vm layer's)
// boot: its root mounted with plan.VMRootFlags. Every boot reads it, a
// machine made before gets it at its next start.
const vmMachineCmdline = vmCmdlineBase + " rootflags=" + plan.VMRootFlags

// vmRootSerial is the root disk's virtio serial.
const vmRootSerial = "vmchamp-root"

// vmLoginTimeout bounds a boot until a login works.
const vmLoginTimeout = 120 * time.Second

// vmStopTimeout is how long Stop waits for the guest to power off.
const vmStopTimeout = 60 * time.Second

// vmFailedBootStop is how long a boot that failed waits for its guest
// to power off before qemu quits (vmStopFailedBoot).
const vmFailedBootStop = 10 * time.Second

// vmDefaultDiskGiB is the disk of UpOptions.DiskGiB 0.
const vmDefaultDiskGiB = 100

// vmState is a machine's machine.json.
type vmState struct {
	Name     string            `json:"name"`
	User     string            `json:"user"`
	Hostname string            `json:"hostname,omitempty"`
	Base     string            `json:"base,omitempty"` // the base disk dir it was made of
	Labels   map[string]string `json:"labels"`
	CPUs     int               `json:"cpus"`
	MemMiB   int               `json:"mem_mib"`
	DiskGiB  int               `json:"disk_gib"`
	Nested   bool              `json:"nested"`
	Balloon  bool              `json:"balloon"`
	Network  string            `json:"network"`
	Mounts   []vmMount         `json:"mounts,omitempty"`
	SSHPort  int               `json:"ssh_port,omitempty"` // netd's forward to its port 22
	DenyLog  string            `json:"deny_log,omitempty"` // netd's refusals
	Rules    string            `json:"rules,omitempty"`    // netd's rules in network filtered
	// Subnet is the guest network netd gives it (netd.Network), chosen
	// at each boot with a NIC: kept while it clashes with none of the
	// host's networks (guestNetwork).
	Subnet string `json:"subnet,omitempty"`
	// noFlush: its root disk ignores the guest's flushes (VMDisk.NoFlush),
	// for this boot only: a layer's VM (BuildVMLayer).
	noFlush bool
}

// vmMount is a host dir mounted in the guest by virtiofs.
type vmMount struct {
	Host  string `json:"host"`
	Guest string `json:"guest"`
}

// nic tells whether the machine has a network card (netd).
func (s *vmState) nic() bool { return !IsolatedNetwork(s.Network) }

// net is the guest network of s, the zero Network if it has none (no
// NIC, never booted with one).
func (s *vmState) net() netd.Network {
	if !s.nic() {
		return netd.Network{}
	}
	w, _ := netd.ParseNetwork(s.Subnet)
	return w
}

// VMMachinesDir is <cache>/vmchamp/vm/machines.
func VMMachinesDir() (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "vm", "machines"), nil
}

// vmDir is the machine dir of name.
func vmDir(name string) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return "", fmt.Errorf("bad machine name %q", name)
	}
	dir, err := VMMachinesDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// loadVMState reads dir's state; a dir without one is nil.
func loadVMState(dir string) (*vmState, error) {
	b, err := os.ReadFile(filepath.Join(dir, vmStateFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s vmState
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, vmStateFile), err)
	}
	return &s, nil
}

// save writes s to dir, atomically.
func (s *vmState) save(dir string) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFile(filepath.Join(dir, vmStateFile), append(b, '\n'), 0o600)
}

// vmRunState is the state of the machine with runtime dir run: running
// (qemu runs and QMP says so, or does not answer), stopped, or what QMP
// says else (paused, …).
func vmRunState(ctx context.Context, run string) string {
	if _, ok := vmAlive(run); !ok {
		return "stopped"
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	q, err := dialQMP(ctx, filepath.Join(run, qmpSockFile))
	if err != nil {
		return "running"
	}
	defer q.Close()
	st, err := q.QueryStatus(ctx)
	if err != nil || st == "" {
		return "running"
	}
	return st
}

// machine is s as a Machine in state.
func (s *vmState) machine(state string) Machine {
	m := Machine{Name: s.Name, State: state, Image: s.Base, Labels: s.Labels, Backend: BackendVM, Vsock: !s.nic(), Net: s.net()}
	if s.SSHPort != 0 {
		m.PortMappings = []PortMapping{{Guest: 22, Host: s.SSHPort, Protocol: "tcp"}}
	}
	return m
}

// vmMachine reads the machine name, nil if there is none.
func vmMachine(ctx context.Context, name string) (*Machine, *vmState, error) {
	dir, err := vmDir(name)
	if err != nil {
		return nil, nil, err
	}
	s, err := loadVMState(dir)
	if s == nil || err != nil {
		return nil, nil, err
	}
	run, err := vmRuntimeDirRead(name)
	if err != nil {
		return nil, nil, err
	}
	m := s.machine(vmRunState(ctx, run))
	m.VsockDown = m.Vsock && m.Running() && !vsockUp(run)
	return &m, s, nil
}

// VMMachines are the vm machines. One whose state cannot be read is left
// out; no dir yet is none.
func VMMachines(ctx context.Context) ([]Machine, error) {
	dir, err := VMMachinesDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ms []Machine
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		m, _, err := vmMachine(ctx, e.Name())
		if err == nil && m != nil {
			ms = append(ms, *m)
		}
	}
	return ms, nil
}

func (VMBackend) VM(ctx context.Context, log io.Writer, name string) (*Machine, error) {
	m, _, err := vmMachine(ctx, name)
	return m, err
}

// newVMState is the state of a new machine of o.
func newVMState(o UpOptions) (*vmState, error) {
	if o.User == "" {
		return nil, fmt.Errorf("vm %s: no login user", o.Name)
	}
	o.Network = cmp.Or(o.Network, NetInternet)
	s := &vmState{
		Name: o.Name, User: o.User, Hostname: o.Hostname, Base: filepath.Base(o.Disk.Dir),
		Labels: vmLabels(o), CPUs: o.CPUs, MemMiB: o.MemMiB, DiskGiB: o.DiskGiB,
		Nested: o.Nested, Balloon: o.Balloon, Network: o.Network, DenyLog: o.DenyLog, Rules: o.RulesFile,
	}
	if s.CPUs == 0 {
		s.CPUs = 2
	}
	if s.MemMiB == 0 {
		s.MemMiB = 2048
	}
	if s.DiskGiB == 0 {
		s.DiskGiB = vmDefaultDiskGiB
	}
	for _, v := range o.Volumes {
		host, guest, ok := strings.Cut(v, ":")
		if !ok || !filepath.IsAbs(host) || !strings.HasPrefix(guest, "/") || strings.ContainsAny(guest, ":, ") {
			return nil, fmt.Errorf("vm %s: volume %q: want /host:/guest", o.Name, v)
		}
		if guest == plan.GuestBinDir || strings.HasPrefix(guest, plan.GuestBinDir+"/") {
			return nil, fmt.Errorf("vm %s: volume %q: %s is vmchamp's", o.Name, v, plan.GuestBinDir)
		}
		s.Mounts = append(s.Mounts, vmMount{Host: host, Guest: guest})
	}
	return s, nil
}

// Up copies o.Disk into a new machine dir, records the machine and boots
// it; it returns once a login works. A machine that does not
// boot stays, stopped; one whose first boot ctx ended (Ctrl+C) is
// removed: it was never made, and the next start makes it anew.
func (VMBackend) Up(ctx context.Context, log io.Writer, o UpOptions) error {
	s, err := newVMState(o)
	if err != nil {
		return err
	}
	if err := NetworkOK(BackendVM, s.Network); err != nil {
		return err
	}
	if !o.Disk.complete() {
		return fmt.Errorf("vm %s: the base disk %s is incomplete", o.Name, o.Disk.Dir)
	}
	dir, err := vmDir(o.Name)
	if err != nil {
		return err
	}
	if old, err := loadVMState(dir); err != nil || old != nil {
		return cmpErr(err, fmt.Errorf("vm %s: there is a machine of that name", o.Name))
	}
	os.RemoveAll(dir) // a make that failed
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	if err := CopyVMDisk(o.Disk, dir, s.DiskGiB); err != nil {
		os.RemoveAll(dir)
		return fmt.Errorf("vm %s: %w", o.Name, err)
	}
	if err := setVMHostKey(dir, s); err != nil {
		os.RemoveAll(dir)
		return fmt.Errorf("vm %s: its ssh host key: %w", o.Name, err)
	}
	if err := s.save(dir); err != nil {
		os.RemoveAll(dir)
		return err
	}
	if err := vmBoot(ctx, dir, s); err != nil {
		if ctx.Err() != nil {
			removeUnbooted(dir, s.Name)
		}
		return err
	}
	return nil
}

// removeUnbooted removes the machine dir dir of the machine name whose
// first boot was stopped, unless its qemu still runs.
func removeUnbooted(dir, name string) {
	run, err := vmRuntimeDir(name)
	if err != nil {
		return
	}
	if _, alive := vmAlive(run); alive {
		return
	}
	os.RemoveAll(dir)
}

// Boot starts the stopped machine m on a fresh ssh port (with a NIC) or
// with its vsock device (without).
func (VMBackend) Boot(ctx context.Context, log io.Writer, m *Machine) error {
	dir, err := vmDir(m.Name)
	if err != nil {
		return err
	}
	s, err := loadVMState(dir)
	if err != nil {
		return err
	}
	if s == nil {
		return fmt.Errorf("vm %s: there is no such machine", m.Name)
	}
	return vmBoot(ctx, dir, s)
}

// vmBoot boots the machine of state s in dir: netd (with a NIC) with
// its ssh forward on a fresh port, the virtiofsds, the vsock device
// (without), qemu; then waits for a login. A boot that fails stops what
// it started.
func vmBoot(ctx context.Context, dir string, s *vmState) error {
	if err := NetworkOK(BackendVM, s.Network); err != nil {
		return err
	}
	run, err := vmRuntimeDir(s.Name)
	if err != nil {
		return err
	}
	if pid, ok := vmAlive(run); ok {
		return fmt.Errorf("vm %s: already running (pid %d)", s.Name, pid)
	}
	killHelpers(run)
	var vols []string
	for _, m := range s.Mounts {
		vols = append(vols, m.Host)
	}
	if err := checkVolumes(vols); err != nil {
		return fmt.Errorf("vm %s: %w", s.Name, err)
	}
	s.SSHPort = 0
	var sshSock *os.File // netd's ssh forward, bound here (netd.BindLoopback)
	if s.nic() {
		f, port, err := netd.BindLoopback()
		if err != nil {
			return fmt.Errorf("vm %s: its ssh port: %w", s.Name, err)
		}
		defer f.Close() // netd has its own once it runs
		sshSock = f
		s.SSHPort = port
		s.Subnet = guestNetwork(s.net()).String()
	}
	if err := s.save(dir); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	_, pub, err := runcfg.EnsureKey(home)
	if err != nil {
		return err
	}
	rootKey, rootPub, err := RootKey()
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			vmStopFailedBoot(ctx, run)
		}
	}()
	if s.nic() {
		if err := startNetdSock(ctx, run, netdArgs(s, dir, run), filepath.Join(run, vmNetSock), []*os.File{sshSock}); err != nil {
			return fmt.Errorf("vm %s: netd: %w", s.Name, err)
		}
	}
	guestBin, err := ensureGuestBin(ctx, run)
	if err != nil {
		return fmt.Errorf("vm %s: %w", s.Name, err)
	}
	if err := writeHostKeyDisk(dir, run); err != nil {
		return fmt.Errorf("vm %s: %w", s.Name, err)
	}
	spec, err := vmSpecOf(s, dir, run, pub, rootPub, guestBin)
	if err != nil {
		return err
	}
	pid, err := vmStart(ctx, spec)
	if err != nil {
		return err
	}
	t := vmTarget(s, rootKey)
	defer t.Close()
	if err := waitLogin(ctx, s.Name, pid, t, vmLoginTimeout, run, filepath.Join(dir, vmConsoleFile)); err != nil {
		return err
	}
	ok = true
	return nil
}

// vmStopFailedBoot stops what a boot in the runtime dir run started,
// after the boot (or a throwaway VM's work after it) failed. Its guest gets vmFailedBootStop to power off; but not after
// ctx ended (Ctrl+C): qemu quits at once, without the power button a
// guest in its boot does not answer anyway, so that vmchamp does not
// hang for seconds after a Ctrl+C.
func vmStopFailedBoot(ctx context.Context, run string) {
	timeout := vmFailedBootStop
	if ctx.Err() != nil {
		timeout = 0
	}
	vmStop(context.Background(), run, timeout)
}

// vmSpecOf is the boot of s, in machine dir dir and runtime dir run, the
// public keys of the user (pub) and root (rootPub) on the command line; guestBin ("" none) is the dir of
// the guest binary (ensureGuestBin), shared read-only, mounted first.
func vmSpecOf(s *vmState, dir, run, pub, rootPub, guestBin string) (VMSpec, error) {
	kv := map[string]string{
		plan.CmdlineKey:     base64.StdEncoding.EncodeToString([]byte(strings.TrimSpace(pub))),
		plan.CmdlineRootKey: base64.StdEncoding.EncodeToString([]byte(strings.TrimSpace(rootPub))),
		plan.CmdlineNet:     cmp.Or(s.Network, NetInternet),
	}
	if s.Hostname != "" {
		kv[plan.CmdlineHost] = s.Hostname
	}
	root := machineRoot(dir)
	root.NoFlush = s.noFlush
	spec := VMSpec{
		Name: s.Name, CPUs: s.CPUs, MemMiB: s.MemMiB, Nested: s.Nested,
		Kernel: filepath.Join(dir, vmKernelFile), Initrd: filepath.Join(dir, vmInitrdFile),
		// The ssh host key vmchamp pins (writeHostKeyDisk), for
		// vmchamp-boot.
		Disks:      []VMDisk{root, hostKeyDisk(run)},
		RuntimeDir: run,
		ConsoleLog: filepath.Join(dir, vmConsoleFile),
		ConsoleCap: true,
		Balloon:    s.Balloon,
	}
	if s.Balloon {
		kv[plan.CmdlineReclaim] = ""
	}
	var mounts []string
	if guestBin != "" {
		spec.Shares = append(spec.Shares, VMShare{Tag: plan.GuestBinTag, Dir: guestBin, ReadOnly: true})
		mounts = append(mounts, plan.GuestBinTag+":"+plan.GuestBinDir)
	}
	for i, m := range s.Mounts {
		tag := "vol" + strconv.Itoa(i)
		spec.Shares = append(spec.Shares, VMShare{Tag: tag, Dir: m.Host, Pin: true})
		mounts = append(mounts, tag+":"+m.Guest)
	}
	if len(mounts) > 0 {
		kv[plan.CmdlineMounts] = strings.Join(mounts, ",")
	}
	if s.nic() {
		spec.NetSocket = filepath.Join(run, vmNetSock)
	} else {
		spec.Vsock = true
	}
	cmdline, err := KernelCmdline(vmMachineCmdline, kv)
	if err != nil {
		return VMSpec{}, fmt.Errorf("vm %s: %w", s.Name, err)
	}
	spec.Cmdline = cmdline
	return spec, nil
}

// netdArgs is the `vmchamp internal netd` argv (without the binary) of s: its
// network, its mode's policy, the rules s.Rules (filtered's, now or
// after a switch), the ssh forward, the
// log in dir, the refusals to s.DenyLog.
func netdArgs(s *vmState, dir, run string) []string {
	w := s.net().Or()
	args := []string{"internal", "netd",
		"--socket", filepath.Join(run, vmNetSock),
		"--network", w.String(),
		"--mode", netdMode(s.Network),
		// The socket vmBoot bound, fd 3: no port number that someone
		// else could take before netd binds it (audit VM-F3).
		"--forward-fd", "3@" + netd.Forward{Local: "127.0.0.1:" + strconv.Itoa(s.SSHPort), Guest: netip.AddrPortFrom(w.Guest(), 22)}.String(),
		"--log", filepath.Join(dir, vmNetdLog),
		"--control", filepath.Join(run, vmNetdCtl),
	}
	if s.DenyLog != "" {
		args = append(args, "--deny-log", s.DenyLog)
	}
	if s.Rules != "" {
		// Also in another mode: for a switch to filtered (SwitchNetwork).
		args = append(args, "--rules", s.Rules)
	}
	return args
}

// helperExe is the binary that serves `netd` and `consoled`: this one; a
// var for tests.
var helperExe = os.Executable

// startNetd starts a detached `vmchamp internal netd` (args) with its pidfile in
// run, and waits for its socket. Its own output goes to its log.
func startNetd(ctx context.Context, run string, args []string) error {
	return startNetdSock(ctx, run, args, filepath.Join(run, vmNetSock), nil)
}

// startNetdSock is startNetd, waiting for the socket sock; netd inherits
// files as fd 3 on (its --forward-fd sockets).
func startNetdSock(ctx context.Context, run string, args []string, sock string, files []*os.File) error {
	exe, err := helperExe()
	if err != nil {
		return err
	}
	os.Remove(sock)
	logPath := filepath.Join(run, "netd.err")
	lf, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer lf.Close()
	cmd := exec.Command(exe, args...)
	cmd.Stdout, cmd.Stderr = lf, lf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = files
	if err := cmd.Start(); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(run, vmNetdPid), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return err
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }() // reaps it while we live
	if err := waitFor(ctx, 5*time.Second, exited, func() bool { return isSocket(sock) }); err != nil {
		cmd.Process.Kill()
		return fmt.Errorf("%w%s", err, logTail(logPath))
	}
	return nil
}

// waitLogin waits up to timeout for a login on t (SSHWaitLogin), ending
// early when qemu (pid) exits; an error has the end of qemu's stderr (in
// run) or of the console.
func waitLogin(ctx context.Context, name string, pid int, t *SSHTarget, timeout time.Duration, run, console string) error {
	bootCtx, booted := context.WithCancel(ctx)
	defer booted()
	if p, ok := openProc(pid, "qemu", run); ok {
		go func() {
			defer p.close()
			for bootCtx.Err() == nil {
				if p.wait(time.Second) {
					booted()
				}
			}
		}()
	}
	err := SSHWaitLogin(bootCtx, t, timeout)
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case bootCtx.Err() != nil:
		return fmt.Errorf("%s: qemu exited while it booted%s%s", name, logTail(filepath.Join(run, qemuErrFile)), logTail(console))
	}
	return fmt.Errorf("%s: %w%s", name, err, logTail(console))
}

// vmTarget is the sshd of s as root, with the root key key (RootKey):
// netd's forward, or vsock. vmchamp never needs the user's sudo, which
// a machine without it (setting sudo no) has not.
func vmTarget(s *vmState, key string) *SSHTarget {
	t := &SSHTarget{User: "root", KeyFile: key, HostKey: s.Labels[HostKeyLabel], Name: s.Name}
	if port := s.SSHPort; port != 0 {
		t.Dial = func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		}
	} else {
		name := s.Name
		t.Dial = func(ctx context.Context) (net.Conn, error) { return dialVMVsock(ctx, name) }
	}
	return t
}

// dialVMVsock connects to port 22 of the machine name over its vsock
// device.
func dialVMVsock(ctx context.Context, name string) (net.Conn, error) {
	run, err := vmRuntimeDirRead(name)
	if err != nil {
		return nil, err
	}
	return DialHybridVsock(ctx, filepath.Join(vsockdDir(run), vsockUDSSock), 22)
}

func (VMBackend) Stop(ctx context.Context, log io.Writer, name string) error {
	run, err := vmRuntimeDir(name)
	if err != nil {
		return err
	}
	forgetTarget(name)
	return vmStop(ctx, run, vmStopTimeout)
}

func (b VMBackend) Down(ctx context.Context, log io.Writer, name string) error {
	dir, err := vmDir(name)
	if err != nil {
		return err
	}
	if err := b.Stop(ctx, log, name); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// vmTargets are the ssh clients of Exec, by machine, reused while they
// last.
var vmTargets = struct {
	sync.Mutex
	m map[string]*SSHTarget
}{m: map[string]*SSHTarget{}}

// targetOf is Exec's client of s, made anew when its route changed.
func targetOf(s *vmState) (*SSHTarget, error) {
	dir, err := project.KeysDir()
	if err != nil {
		return nil, err
	}
	key := runcfg.RootKeyFile(dir)
	id := s.Name + "|" + strconv.Itoa(s.SSHPort)
	vmTargets.Lock()
	defer vmTargets.Unlock()
	if t, ok := vmTargets.m[id]; ok {
		return t, nil
	}
	for k, t := range vmTargets.m {
		if strings.HasPrefix(k, s.Name+"|") {
			t.Close()
			delete(vmTargets.m, k)
		}
	}
	t := vmTarget(s, key)
	vmTargets.m[id] = t
	return t, nil
}

func forgetTarget(name string) {
	vmTargets.Lock()
	defer vmTargets.Unlock()
	for k, t := range vmTargets.m {
		if strings.HasPrefix(k, name+"|") {
			t.Close()
			delete(vmTargets.m, k)
		}
	}
}

// Exec runs o over ssh, logged in as root with the root key (vmTarget):
// as root, or as o.User through runuser.
func (VMBackend) Exec(ctx context.Context, log io.Writer, name string, o ExecOptions) error {
	m, s, err := vmMachine(ctx, name)
	if err != nil {
		return err
	}
	if m == nil {
		return fmt.Errorf("vm %s: there is no such machine", name)
	}
	if !m.Running() {
		return fmt.Errorf("vm %s: not running (%s)", name, m.State)
	}
	if m.VsockDown {
		// Not started again here: Exec also serves status's probes, which
		// change nothing. start does (RestartVsockd).
		return fmt.Errorf("vm %s: its vsock device (%s) does not run: vmchamp start starts it again", name, vsockdName)
	}
	t, err := targetOf(s)
	if err != nil {
		return err
	}
	err = SSHRun(ctx, t, SSHRunOptions{ExecOptions: o})
	if se, ok := errors.AsType[*SSHError](err); ok {
		return fmt.Errorf("vm %s: %w", name, se)
	}
	return err
}

// vmStatsSample is how long Stats measures CPU time: /proc counts it in
// clock ticks (10 ms), so a quarter of a second is 2 % of a 2-CPU
// machine; status and ls wait for it.
const vmStatsSample = 250 * time.Millisecond

// clockTicks is the kernel's USER_HZ, which /proc/<pid>/stat counts in.
const clockTicks = 100

// Stats is the host's view of each machine's qemu: its CPU time over
// vmStatsSample, of the machine's CPUs, and its resident memory.
func (VMBackend) Stats(ctx context.Context, names []string) map[string]Usage {
	out := map[string]Usage{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, name := range names {
		wg.Go(func() {
			_, s, err := vmMachine(ctx, name)
			if err != nil || s == nil {
				return
			}
			run, err := vmRuntimeDirRead(name)
			if err != nil {
				return
			}
			pid, ok := vmAlive(run)
			if !ok {
				return
			}
			t0, c0, err := procCPU(pid)
			if err != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(vmStatsSample):
			}
			t1, c1, err := procCPU(pid)
			if err != nil {
				return
			}
			rss, err := procRSS(pid)
			if err != nil {
				return
			}
			u := Usage{UsedBytes: int64(rss)}
			if s.Balloon {
				u.Guest, _ = vmGuestMem(ctx, run)
			}
			if dt := t1.Sub(t0).Seconds(); dt > 0 && s.CPUs > 0 {
				u.CPUPercent = min(100, float64(c1-c0)/clockTicks/dt/float64(s.CPUs)*100)
			}
			mu.Lock()
			out[name] = u
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}

// procCPU is pid's user and system time in clock ticks, and when.
func procCPU(pid int) (time.Time, uint64, error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	now := time.Now()
	if err != nil {
		return now, 0, err
	}
	n, err := parseProcCPU(string(b))
	return now, n, err
}

// parseProcCPU is utime+stime of a /proc/<pid>/stat line.
func parseProcCPU(s string) (uint64, error) {
	// The comm, in parens, may hold spaces: the fields after its ")".
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, errors.New("bad /proc stat")
	}
	f := strings.Fields(s[i+1:])
	// f[0] is field 3 (state); utime and stime are fields 14 and 15.
	if len(f) < 13 {
		return 0, errors.New("bad /proc stat")
	}
	u, err1 := strconv.ParseUint(f[11], 10, 64)
	st, err2 := strconv.ParseUint(f[12], 10, 64)
	if err := errors.Join(err1, err2); err != nil {
		return 0, err
	}
	return u + st, nil
}

// procRSS is pid's VmRSS in bytes.
func procRSS(pid int) (int64, error) {
	f, err := os.Open("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return parseRSS(f)
}

func parseRSS(r io.Reader) (int64, error) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "VmRSS:"); ok {
			kb, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 10, 64)
			return kb << 10, err
		}
	}
	return 0, errors.New("no VmRSS")
}

// Resize sets the sizes of s that are set on the stopped machine name and
// merges labels, from its next boot; a larger disk grows root.raw now
// (vmchamp-growfs grows the fs at boot).
func (VMBackend) Resize(ctx context.Context, log io.Writer, name string, sz Sizes, labels map[string]string) error {
	m, s, err := vmMachine(ctx, name)
	if err != nil {
		return err
	}
	if m == nil {
		return fmt.Errorf("vm %s: there is no such machine", name)
	}
	if m.State != "stopped" {
		return fmt.Errorf("vm %s: resize needs it stopped, it is %s", name, m.State)
	}
	dir, err := vmDir(name)
	if err != nil {
		return err
	}
	return resizeVMState(dir, s, sz, labels)
}

// vmNetworkOK is NetworkOK of a vm, for tests.
var vmNetworkOK = func(network string) error { return NetworkOK(BackendVM, network) }

// machineRoot is the root disk of the machine in dir: its qcow2 overlay
// (CopyVMDisk), or the raw disk of a machine of an older vmchamp (which
// start offers to replace: MachineRev).
func machineRoot(dir string) VMDisk {
	d := VMDisk{Path: filepath.Join(dir, vmOverlayFile), Format: FormatQcow2, Serial: vmRootSerial}
	if !exists(d.Path) && exists(filepath.Join(dir, vmRootFile)) {
		d.Path, d.Format = filepath.Join(dir, vmRootFile), FormatRaw
	}
	return d
}

// setDiskSize gives the disk d the virtual size size: a raw file's
// length, a qcow2 image's header (growQcow2; shrink only right after it
// grew, nothing written since).
func setDiskSize(d VMDisk, size int64, shrink bool) error {
	if d.Format != FormatQcow2 {
		return os.Truncate(d.Path, size)
	}
	if shrink {
		return qcow2SetSize(d.Path, size)
	}
	return growQcow2(d.Path, size)
}

// resizeVMState applies sz and labels to s in dir. It checks all first:
// a disk only grows, also past its size if that is larger than s says
// (an earlier resize grew it, then failed); if saving s fails, the disk
// goes back to its size (the machine is stopped, its fs did not grow).
func resizeVMState(dir string, s *vmState, sz Sizes, labels map[string]string) error {
	if sz.Network != "" {
		if err := vmNetworkOK(sz.Network); err != nil {
			return err
		}
	}
	root := machineRoot(dir)
	grownFrom := int64(-1) // the disk's size before it grew
	if sz.DiskGiB != 0 {
		size, err := diskSize(root.Path, root.Format)
		if err != nil {
			return err
		}
		cur := max(int64(s.DiskGiB)<<30, size)
		if want := int64(sz.DiskGiB) << 30; want < cur {
			return fmt.Errorf("vm %s: a disk only grows (%d → %d GiB)", s.Name, (cur+1<<30-1)>>30, sz.DiskGiB)
		} else if want > size {
			if err := setDiskSize(root, want, false); err != nil {
				return err
			}
			grownFrom = size
		}
		s.DiskGiB = sz.DiskGiB
	}
	if sz.CPUs != 0 {
		s.CPUs = sz.CPUs
	}
	if sz.MemMiB != 0 {
		s.MemMiB = sz.MemMiB
	}
	if sz.Nested != nil {
		s.Nested = *sz.Nested
	}
	if sz.Balloon != nil {
		s.Balloon = *sz.Balloon
	}
	if sz.Network != "" {
		s.Network = sz.Network
	}
	if s.Labels == nil {
		s.Labels = map[string]string{}
	}
	for k, v := range labels {
		s.Labels[k] = v
	}
	if err := s.save(dir); err != nil {
		if grownFrom >= 0 {
			setDiskSize(root, grownFrom, true)
		}
		return err
	}
	return nil
}

// RootKey is the host user's root key pair (project.KeysDir,
// runcfg.EnsureRootKey), made on first use: ssh root.NAME.vmchamp logs in with
// it, and so does vmchamp itself into a vm (vmTarget).
func RootKey() (priv, pub string, err error) {
	dir, err := project.KeysDir()
	if err != nil {
		return "", "", err
	}
	return runcfg.EnsureRootKey(dir)
}

// netdControl of a vm: its runtime dir's, unless it is on vsock.
func (VMBackend) netdControl(_ context.Context, m *Machine) (string, error) {
	if m.Vsock {
		return "", nil
	}
	run, err := vmRuntimeDirRead(m.Name)
	if err != nil {
		return "", err
	}
	return filepath.Join(run, vmNetdCtl), nil
}

// recordNetwork of a vm: its state, its next boot's.
func (VMBackend) recordNetwork(ctx context.Context, m *Machine, mode string) error {
	_, s, err := vmMachine(ctx, m.Name)
	if err != nil {
		return err
	}
	if s == nil {
		return fmt.Errorf("vm %s: there is no such machine", m.Name)
	}
	dir, err := vmDir(m.Name)
	if err != nil {
		return err
	}
	s.Network = mode
	if s.Labels == nil {
		s.Labels = map[string]string{}
	}
	s.Labels[SettingLabel("network")] = mode
	return s.save(dir)
}

// Machines: VMMachines.
func (VMBackend) Machines(ctx context.Context) ([]Machine, error) { return VMMachines(ctx) }

// Preflight is start's and setup's check, before a build: VirtiofsdReady.
func (VMBackend) Preflight(ctx context.Context) error { return VirtiofsdReady(ctx) }

// paths of a vm machine: its machine dir and console, base disk,
// runtime dir and guest binary dir.
func (VMBackend) paths(m *Machine, _ string) MachinePaths {
	var p MachinePaths
	dir, err := vmDir(m.Name)
	if err != nil {
		return p
	}
	p.Dir = dir
	p.Console = filepath.Join(dir, vmConsoleFile)
	// A vm machine's Image is the base disk dir's name (vmState.Base).
	if b := m.Image; b != "" && b != "." && b != ".." && !strings.ContainsAny(b, "/\x00") {
		if bases, err := VMBasesDir(); err == nil {
			p.Base = filepath.Join(bases, b)
		}
	}
	p.Run, _ = vmRuntimeDirRead(m.Name)
	if p.Run != "" {
		if b, err := os.ReadFile(filepath.Join(p.Run, guestBinRef)); err == nil {
			p.GuestBin = strings.TrimSpace(string(b))
		}
	}
	return p
}
