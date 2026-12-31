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
	"github.com/wubbl0rz/VmChamp/internal/hostproc"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The vm backend: a VM (hypervisor) booting the distro's own kernel. A machine
// is its dir in VMMachinesDir; while it runs, its runtime dir holds the pids and
// sockets of the VM and its helpers, and of netd (with a NIC).
// All run detached in their own session so the machine outlives the vmchamp
// that started it; netd is a child process per boot for the same reason.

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

// vmCmdlineBase is every vm boot's kernel command line before the vmchamp.* parameters.
var vmCmdlineBase = cmdlineBaseOf(hostGuest)

// cmdlineBaseOf is vmCmdlineBase of a vm of the guest architecture g. With
// quiet alone systemd says nothing when a unit holds a boot or the shutdown
// up; show_status=auto does (stopJobs).
func cmdlineBaseOf(g guestArch) string {
	return "root=/dev/vda rw " + g.cmdline + " quiet systemd.show_status=auto net.ifnames=0 systemd.ssh_auto=0"
}

// vmMachineCmdline adds plan.VMRootFlags; it is read at every boot, so older
// machines pick it up at their next start.
var vmMachineCmdline = machineCmdline("")

// machineCmdline is vmMachineCmdline of a vm of the GOARCH arch ("" the host's).
func machineCmdline(arch string) string {
	return cmdlineBaseOf(guestOf(arch)) + " rootflags=" + plan.VMRootFlags
}

// vmRootSerial is the root disk's virtio serial.
const vmRootSerial = "vmchamp-root"

// vmLoginTimeout bounds a boot until a login works.
const vmLoginTimeout = 120 * time.Second

// vmStopTimeout is how long Stop waits for the guest to power off.
const vmStopTimeout = 60 * time.Second

// vmFailedBootStop is how long a failed boot's guest gets to power off.
const vmFailedBootStop = 10 * time.Second

// vmDefaultDiskGiB is used when UpOptions.DiskGiB is 0.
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
	USB      bool              `json:"usb,omitempty"`         // an xHCI for the setting devices (VMSpec.USB)
	GPU      string            `json:"gpu,omitempty"`         // the setting gpu (VMSpec.GPU)
	GPUMem   int               `json:"gpu_mem_mib,omitempty"` // the setting gpu_memory, 0 the default (GPUMemMiB)
	Network  string            `json:"network"`
	// Arch is the machine's GOARCH if it is emulated (UpOptions.Arch), ""
	// the host's.
	Arch    string    `json:"arch,omitempty"`
	Mounts  []vmMount `json:"mounts,omitempty"`
	SSHPort int       `json:"ssh_port,omitempty"` // netd's forward to its port 22
	DenyLog string    `json:"deny_log,omitempty"` // netd's refusals
	Rules   string    `json:"rules,omitempty"`    // netd's rules in network filtered
	// Subnet is netd's guest network, kept across boots unless it clashes with a
	// host network (guestNetwork).
	Subnet string `json:"subnet,omitempty"`
	// noFlush makes the root disk ignore flushes for this boot only (a layer's VM, BuildVMLayer).
	noFlush bool
	// kernel and initrd are this boot's (vmBootKernel), "" those the machine
	// was made with.
	kernel, initrd string
}

// vmMount is a host dir mounted in the guest by virtiofs.
type vmMount struct {
	Host     string `json:"host"`
	Guest    string `json:"guest"`
	ReadOnly bool   `json:"ro,omitempty"` // virtiofsd refuses writes
	// Extra: of the setting mounts (UpOptions.Mounts), which a resize
	// replaces (Sizes.Mounts).
	Extra bool `json:"extra,omitempty"`
}

// volume is m as checkVolumes takes it: host:guest[:ro].
func (m vmMount) volume() string {
	v := m.Host + ":" + m.Guest
	if m.ReadOnly {
		v += ":ro"
	}
	return v
}

// parseVMMount reads a volume host:guest[:ro] of the vm name.
func parseVMMount(name, v string) (vmMount, error) {
	host, guest, ok := strings.Cut(v, ":")
	ro := false
	if g, found := strings.CutSuffix(guest, ":ro"); found {
		guest, ro = g, true
	}
	if !ok || !filepath.IsAbs(host) || !strings.HasPrefix(guest, "/") || strings.ContainsAny(guest, ":, ") {
		return vmMount{}, fmt.Errorf("vm %s: volume %q: want /host:/guest[:ro]", name, v)
	}
	if guest == plan.GuestBinDir || strings.HasPrefix(guest, plan.GuestBinDir+"/") {
		return vmMount{}, fmt.Errorf("vm %s: volume %q: %s belongs to vmchamp", name, v, plan.GuestBinDir)
	}
	return vmMount{Host: host, Guest: guest, ReadOnly: ro}, nil
}

// setExtraMounts replaces s's mounts of the setting (Extra) by vols.
func (s *vmState) setExtraMounts(vols []string) error {
	var ms []vmMount
	for _, m := range s.Mounts {
		if !m.Extra {
			ms = append(ms, m)
		}
	}
	for _, v := range vols {
		m, err := parseVMMount(s.Name, v)
		if err != nil {
			return err
		}
		m.Extra = true
		ms = append(ms, m)
	}
	s.Mounts = ms
	return nil
}

// nic tells whether the machine has a network card (netd).
func (s *vmState) nic() bool { return !IsolatedNetwork(s.Network) }

// net is s's guest network, zero without a NIC or before its first boot with one.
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

// loadVMState returns nil for a dir without state.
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

func (s *vmState) save(dir string) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFile(filepath.Join(dir, vmStateFile), append(b, '\n'), 0o600)
}

// vmRunState is "stopped", "running" (also when the hypervisor does not answer), or its status (paused, …).
func vmRunState(ctx context.Context, run string) string {
	if _, ok := vmAlive(run); !ok {
		return "stopped"
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	st, err := hyper.status(ctx, run)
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

// vmMachine returns nil if there is no machine name.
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
	m.VsockDown = m.Vsock && m.Running() && !hyper.vsockUp(run)
	if m.Running() {
		m.FullShares = s.fullShares(run)
	}
	if s.nic() && m.Running() {
		if _, ok := helperPid(filepath.Join(run, vmNetdPid)); !ok {
			// Its ssh port is free: someone else may listen there by now.
			m.NetdDown, m.PortMappings = true, nil
			m.NetdLost = !hyper.netReturns(run)
		}
	}
	return &m, s, nil
}

// VMMachines skips machines whose state cannot be read, and those of
// another setup (one that shares this one's cache dir).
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
		if err == nil && m != nil && OwnSetup(m.Labels) {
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
		Nested: o.Nested, Balloon: o.Balloon, USB: o.USB, GPU: o.GPU, GPUMem: o.GPUMemMiB, Network: o.Network, DenyLog: o.DenyLog, Rules: o.RulesFile,
	}
	if Emulated(o.Arch) {
		s.Arch = o.Arch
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
		m, err := parseVMMount(o.Name, v)
		if err != nil {
			return nil, err
		}
		s.Mounts = append(s.Mounts, m)
	}
	if err := s.setExtraMounts(o.Mounts); err != nil {
		return nil, err
	}
	return s, nil
}

// Up copies o.Disk into a new machine dir and boots it, returning once a login
// works. A failed boot keeps the machine, stopped; one interrupted by ctx
// (Ctrl+C) on its first boot is removed so the next start makes it anew.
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

// removeUnbooted removes the dir of a machine whose first boot was
// interrupted, unless its vm still runs.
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

// Boot starts the stopped machine m, with a kernel taken from it if one waits
// (vmBootKernel).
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
	run, err := vmRuntimeDirRead(s.Name)
	if err != nil {
		return err
	}
	st := vmRunState(ctx, run)
	if st == "shutdown" && vmGone(run, vmShutdownWait) {
		// The guest powered off a moment ago and qemu has ended by now.
		st = "stopped"
	}
	if st != "stopped" && st != "running" {
		return vmResume(ctx, s.Name, run, st)
	}
	return vmBootKernel(ctx, log, dir, s)
}

// vmShutdownWait is how long Boot waits for a qemu whose guest has powered
// off to end; vmResumeSettle how long a continued guest gets to stop again
// (a write that fails again does at once); vmWakeWait how long a guest
// that sleeps gets to wake.
var vmShutdownWait, vmResumeSettle, vmWakeWait = 5 * time.Second, 500 * time.Millisecond, 5 * time.Second

// vmGone waits up to wait for the qemu of run to end.
func vmGone(run string, wait time.Duration) bool {
	for end := time.Now().Add(wait); ; time.Sleep(50 * time.Millisecond) {
		if _, alive := vmAlive(run); !alive {
			return true
		}
		if time.Now().After(end) {
			return false
		}
	}
}

// vmResume continues the vm name, whose qemu lives in state st without its
// guest running: cont for a paused one and one QEMU paused after a failed
// disk write (the write is tried again; if it fails again the guest is
// paused again), a wakeup for one that sleeps. Any other state, and a
// guest that does not run after it, is a HaltedError.
func vmResume(ctx context.Context, name, run, st string) error {
	var do func(context.Context, string) error
	wait := vmResumeSettle
	switch st {
	case "paused", "io-error":
		do = hyper.cont
	case "suspended":
		do, wait = hyper.wakeup, vmWakeWait
	default:
		return &HaltedError{Name: name, State: st}
	}
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := do(c, run); err != nil {
		return fmt.Errorf("vm %s: %w", name, err)
	}
	now := st
	for end := time.Now().Add(wait); ; {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(wait, 100*time.Millisecond)):
		}
		now = vmRunState(ctx, run)
		// A continued guest counts as running only after the settle time.
		if !time.Now().Before(end) || (st == "suspended" && now == "running") {
			break
		}
	}
	if now != "running" {
		return &HaltedError{Name: name, State: now}
	}
	return nil
}

// vmBoot starts netd (with a NIC; ssh forward on a fresh port), the
// virtiofsds, vsockd (without a NIC) and qemu, then waits for a login. On
// failure it stops what it started.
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
	// A vm process of another runtime dir (another $XDG_RUNTIME_DIR or
	// $TMPDIR), which vmAlive does not see: before s.save changes its port.
	if err := diskFree(machineRoot(dir).Path); err != nil {
		return fmt.Errorf("vm %s: %w", s.Name, err)
	}
	killHelpers(run)
	clearNetdMode(run)
	var vols []string
	for _, m := range s.Mounts {
		vols = append(vols, m.volume())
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
		if err := startNetdSock(ctx, run, netdArgs(s, dir, run, s.Network), filepath.Join(run, vmNetSock), []*os.File{sshSock}); err != nil {
			return fmt.Errorf("vm %s: netd: %w", s.Name, err)
		}
	}
	guestBin, err := ensureGuestBin(ctx, run, s.Arch)
	if err != nil {
		return fmt.Errorf("vm %s: %w", s.Name, err)
	}
	if err := writeHostKeyDisk(dir, run); err != nil {
		return fmt.Errorf("vm %s: %w", s.Name, err)
	}
	if err := s.makeNixDisks(); err != nil {
		return fmt.Errorf("vm %s: the disk of its Nix store: %w", s.Name, err)
	}
	spec, err := vmSpecOf(s, dir, run, pub, rootPub, guestBin)
	if err != nil {
		return err
	}
	if err := keepConsole(spec.ConsoleLog); err != nil {
		return fmt.Errorf("vm %s: keeping its last console log: %w", s.Name, err)
	}
	pid, err := vmStart(ctx, spec)
	if err != nil {
		return kernelFailure{err}
	}
	t := vmTarget(s, rootKey)
	defer t.Close()
	if err := waitLogin(ctx, s.Name, pid, t, vmLoginTimeout, run, filepath.Join(dir, vmConsoleFile)); err != nil {
		return kernelFailure{err}
	}
	ok = true
	return nil
}

// vmStopFailedBoot stops what a failed boot (or a throwaway VM's failed work)
// started. After Ctrl+C qemu quits at once: a guest mid-boot ignores the
// power button anyway, and vmchamp should not hang.
func vmStopFailedBoot(ctx context.Context, run string) {
	timeout := vmFailedBootStop
	if ctx.Err() != nil {
		timeout = 0
	}
	vmStop(context.Background(), run, timeout)
}

// vmSpecOf is the boot of s, with the user's and root's public keys on the
// command line; guestBin ("" none) is shared read-only and mounted first.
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
		Kernel: cmp.Or(s.kernel, filepath.Join(dir, vmKernelFile)), Initrd: cmp.Or(s.initrd, filepath.Join(dir, vmInitrdFile)),
		// The ssh host key vmchamp pins (writeHostKeyDisk), for vmchamp-boot.
		Disks:      []VMDisk{root, hostKeyDisk(run)},
		RuntimeDir: run,
		ConsoleLog: filepath.Join(dir, vmConsoleFile),
		ConsoleCap: true,
		Balloon:    s.Balloon,
		USB:        s.USB,
		GPU:        s.GPU,
		Display:    vmScreens && hasFeature(s.Labels, DesktopFeature),
		Arch:       s.Arch,
	}
	if s.GPU != "" {
		spec.GPUMemMiB = GPUMemMiB(s.GPUMem)
		node, err := GPURenderNode()
		if err != nil {
			return VMSpec{}, fmt.Errorf("vm %s: %w", s.Name, err)
		}
		spec.GPUNode = node
	}
	if s.Balloon {
		kv[plan.CmdlineReclaim] = ""
	}
	var mounts []string
	if guestBin != "" {
		spec.Shares = append(spec.Shares, VMShare{Tag: plan.GuestBinTag, Dir: guestBin, ReadOnly: true})
		mounts = append(mounts, plan.GuestBinTag+":"+plan.GuestBinDir)
	}
	spec.Disks = append(spec.Disks, s.nixDisks()...)
	for i, m := range s.Mounts {
		if _, ok := nixDiskOf(m); ok {
			continue // plan.nixDiskSetup mounts it
		}
		tag := "vol" + strconv.Itoa(i)
		spec.Shares = append(spec.Shares, VMShare{Tag: tag, Dir: m.Host, Pin: true, ReadOnly: m.ReadOnly})
		mounts = append(mounts, tag+":"+m.Guest)
	}
	if len(mounts) > 0 {
		kv[plan.CmdlineMounts] = strings.Join(mounts, ",")
		if n := shareFiles(); n > 0 {
			kv[plan.CmdlineShareFiles] = strconv.FormatUint(n, 10)
		}
	}
	if s.nic() {
		spec.NetSocket = filepath.Join(run, vmNetSock)
	} else {
		spec.Vsock = true
	}
	cmdline, err := KernelCmdline(machineCmdline(s.Arch), kv)
	if err != nil {
		return VMSpec{}, fmt.Errorf("vm %s: %w", s.Name, err)
	}
	spec.Cmdline = cmdline
	return spec, nil
}

// netdArgs is s's netd argv in network mode, without the binary.
func netdArgs(s *vmState, dir, run, mode string) []string {
	w := s.net().Or()
	args := []string{"internal", "netd",
		"--socket", filepath.Join(run, vmNetSock),
		"--network", w.String(),
		"--mode", netdMode(mode),
		// The socket vmBoot bound, as fd 3: no port someone else could take
		// before netd binds it (audit VM-F3).
		"--forward-fd", "3@" + netd.Forward{Local: "127.0.0.1:" + strconv.Itoa(s.SSHPort), Guest: netip.AddrPortFrom(w.Guest(), 22)}.String(),
		"--log", filepath.Join(dir, vmNetdLog),
		"--control", filepath.Join(run, vmNetdCtl),
	}
	if s.DenyLog != "" {
		args = append(args, "--deny-log", s.DenyLog)
	}
	if s.Rules != "" {
		// Also in other modes, for a later switch to filtered.
		args = append(args, "--rules", s.Rules)
	}
	return args
}

// helperExe is the binary serving `netd` and `consoled`; a var for tests.
var helperExe = os.Executable

// startNetd starts a detached netd with its pidfile in run and waits for its socket.
func startNetd(ctx context.Context, run string, args []string) error {
	return startNetdSock(ctx, run, args, filepath.Join(run, vmNetSock), nil)
}

// startNetdSock passes files to netd as fd 3 on (its --forward-fd sockets).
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
	hostproc.InheritNothing()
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

// waitLogin waits for a login on t, ending early if the vm process (pid)
// exits; errors carry the end of its stderr or of the console log.
func waitLogin(ctx context.Context, name string, pid int, t *SSHTarget, timeout time.Duration, run, console string) error {
	bootCtx, booted := context.WithCancel(ctx)
	defer booted()
	if p, ok := openVM(pid, run); ok {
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
		return fmt.Errorf("%s: %s exited while it booted%s%s", name, hyper.name(), logTail(filepath.Join(run, hyper.errFile())), logTail(console))
	}
	return lateLogin{fmt.Errorf("%s: %w%s", name, err, logTail(console))}
}

// lateLogin: the vm runs, but no login came in time.
type lateLogin struct{ error }

func (e lateLogin) Unwrap() error { return e.error }

// vmTarget is s's sshd as root with RootKey, via netd's forward or vsock:
// vmchamp never relies on the user's sudo, which a machine may lack.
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

// dialVMVsock connects to the machine's port 22 over its vsock device.
func dialVMVsock(ctx context.Context, name string) (net.Conn, error) {
	run, err := vmRuntimeDirRead(name)
	if err != nil {
		return nil, err
	}
	return hyper.dialVsock(ctx, run, 22)
}

func (VMBackend) Stop(ctx context.Context, log io.Writer, name string) error {
	if err := stopVM(ctx, log, name); err != nil {
		return err
	}
	// Only space: the machine did stop.
	if dir, err := vmDir(name); err == nil {
		// A vm process still ending holds its disk: the next start trims.
		var busy *diskBusyError
		disks := []string{filepath.Join(dir, vmOverlayFile)}
		if s, err := loadVMState(dir); err == nil && s != nil {
			for _, d := range s.nixDisks() {
				disks = append(disks, d.Path)
			}
		}
		for _, d := range disks {
			if err := trimDisk(d); err != nil && !errors.Is(err, os.ErrNotExist) && !errors.As(err, &busy) {
				ui.Sub(log, "giving back the disk's free space: %v", err)
			}
		}
	}
	return nil
}

// stopVM shuts the vm name down cleanly, if it runs, and warns when it had to
// end it.
func stopVM(ctx context.Context, log io.Writer, name string) error {
	run, err := vmRuntimeDir(name)
	if err != nil {
		return err
	}
	dir, err := vmDir(name)
	if err != nil {
		return err
	}
	var ask func(context.Context) error
	if t := stopTarget(dir); t != nil {
		ask = func(ctx context.Context) error { return guestPoweroff(ctx, t) }
	}
	cut, err := vmPowerOff(ctx, run, vmStopTimeout, ask)
	forgetTarget(name)
	if err != nil {
		return err
	}
	if cut {
		ui.WarnTo(log, "%s", cutText(vmStopTimeout, stopJobs(filepath.Join(dir, vmConsoleFile))))
	}
	return nil
}

func (VMBackend) Down(ctx context.Context, log io.Writer, name string) error {
	dir, err := vmDir(name)
	if err != nil {
		return err
	}
	if err := stopVM(ctx, log, name); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// Discard is Down of a machine whose disk nobody needs any more: its guest is
// not shut down, it only writes out what it holds for the host's directories
// (guestSync), and the vm ends at once. One that cannot be asked, or does not
// manage it, is stopped as Down does.
func (b VMBackend) Discard(ctx context.Context, log io.Writer, name string) error {
	run, err := vmRuntimeDir(name)
	if err != nil {
		return err
	}
	dir, err := vmDir(name)
	if err != nil {
		return err
	}
	if t := stopTarget(dir); t != nil {
		if _, ok := vmAlive(run); ok && vmRunState(ctx, run) == "running" && guestSync(ctx, t) == nil {
			if _, err := vmPowerOff(ctx, run, 0, nil); err != nil {
				return err
			}
		}
	}
	return b.Down(ctx, log, name)
}

// vmTargets caches Exec's ssh clients per machine.
var vmTargets = struct {
	sync.Mutex
	m map[string]*SSHTarget
}{m: map[string]*SSHTarget{}}

// targetOf returns Exec's client of s, made anew when its route changed.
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

// Exec runs o over ssh as root with the root key, or as o.User via runuser.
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
		// Not restarted here: Exec also serves status's probes, which change nothing.
		return fmt.Errorf("vm %s: its vsock device (%s) does not run: vmchamp start starts it again", name, vsockdName)
	}
	if m.NetdDown {
		return fmt.Errorf("vm %s: its network helper (netd) does not run: %s", name, netdDownFix(m))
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

// vmStatsSample: /proc counts CPU in 10 ms ticks, so 250 ms resolves 2 % of
// a 2-CPU machine; status and ls wait for it.
const vmStatsSample = 250 * time.Millisecond

// clockTicks is the kernel's USER_HZ, which /proc/<pid>/stat counts in.
const clockTicks = 100

// Stats is each machine's vm process' CPU use over vmStatsSample (relative to its CPUs) and RSS.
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
			u0, err := hyper.use(ctx, run, pid)
			if err != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(vmStatsSample):
			}
			u1, err := hyper.use(ctx, run, pid)
			if err != nil {
				return
			}
			u := Usage{UsedBytes: u1.mem}
			if s.Balloon {
				u.Guest, err = hyper.guestMem(ctx, run)
				if errors.Is(err, errAskGuest) {
					u.Guest, _ = askGuestMem(ctx, name)
				}
			}
			if dt := u1.at.Sub(u0.at).Seconds(); dt > 0 && s.CPUs > 0 {
				u.CPUPercent = min(100, (u1.cpu-u0.cpu).Seconds()/dt/float64(s.CPUs)*100)
			}
			mu.Lock()
			out[name] = u
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}

// askGuestWait bounds askGuestMem: ls and status wait for it.
const askGuestWait = time.Second

// askGuestMem is the memory the guest of the vm name uses, from its
// /proc/meminfo.
func askGuestMem(ctx context.Context, name string) (*GuestMem, error) {
	ctx, cancel := context.WithTimeout(ctx, askGuestWait)
	defer cancel()
	var out HeadBuffer // the machine's: may not end
	if err := (VMBackend{}).Exec(ctx, io.Discard, name, ExecOptions{Command: []string{"cat", "/proc/meminfo"}, Stdout: &out, Stderr: io.Discard}); err != nil {
		return nil, err
	}
	return parseMeminfo(out.String())
}

// parseMeminfo counts like QEMU's balloon (guestMem): the cache is all file
// pages.
func parseMeminfo(s string) (*GuestMem, error) {
	kb := map[string]int64{}
	for l := range strings.Lines(s) {
		k, v, _ := strings.Cut(l, ":")
		if n, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 10, 64); err == nil && n >= 0 && n < 1<<40 {
			kb[k] = n
		}
	}
	total, free, cache := kb["MemTotal"], kb["MemFree"], kb["Buffers"]+kb["Cached"]+kb["SwapCached"]
	if total == 0 || free+cache > total {
		return nil, errors.New("bad /proc/meminfo")
	}
	return &GuestMem{UsedBytes: (total - free - cache) << 10, CacheBytes: cache << 10}, nil
}

// procUse is vmUse from /proc.
func procUse(pid int) (vmUse, error) {
	t, c, err := procCPU(pid)
	if err != nil {
		return vmUse{}, err
	}
	rss, err := procRSS(pid)
	return vmUse{at: t, cpu: time.Duration(c) * time.Second / clockTicks, mem: rss}, err
}

// procCPU is pid's utime+stime in clock ticks and when it was read.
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
	// comm may hold spaces, so take the fields after its ")".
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

// Resize applies sz and labels to the stopped machine from its next boot; a
// larger disk grows the image now and vmchamp-growfs grows the fs at boot.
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

// vmNetworkOK is a var for tests.
var vmNetworkOK = func(network string) error { return NetworkOK(BackendVM, network) }

// machineRoot is the machine's qcow2 overlay (CopyVMDisk).
func machineRoot(dir string) VMDisk {
	return VMDisk{Path: filepath.Join(dir, vmOverlayFile), Format: FormatQcow2, Serial: vmRootSerial}
}

// setDiskSize sets d's virtual size; qcow2 shrinks only right after a grow
// with nothing written since. Not while a vm process holds d (lockDisk).
func setDiskSize(d VMDisk, size int64, shrink bool) error {
	f, err := lockDisk(d.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	if shrink {
		return qcow2SetSize(d.Path, size)
	}
	return growQcow2(d.Path, size)
}

// resizeVMState checks everything first. A disk only grows (also past s's
// size if an earlier failed resize grew it); if saving fails the disk goes
// back, which is safe as the machine is stopped and its fs not yet grown.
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
	if sz.USB != nil {
		s.USB = *sz.USB
	}
	if sz.GPU != nil {
		s.GPU = *sz.GPU
	}
	if sz.GPUMem != nil {
		s.GPUMem = *sz.GPUMem
	}
	if sz.Network != "" {
		s.Network = sz.Network
	}
	if sz.Mounts != nil {
		if err := s.setExtraMounts(*sz.Mounts); err != nil {
			if grownFrom >= 0 {
				setDiskSize(root, grownFrom, true)
			}
			return err
		}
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

// RootKey is the host user's root key pair, made on first use: used by ssh
// root.NAME.vmchamp and by vmchamp itself (vmTarget).
func RootKey() (priv, pub string, err error) {
	dir, err := project.KeysDir()
	if err != nil {
		return "", "", err
	}
	return runcfg.EnsureRootKey(dir)
}

// netdControl of a vm is in its runtime dir, unless it is on vsock.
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

// recordNetwork of a vm saves the mode for its next boot.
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

// restartNetd of a vm: its qemu connects to the new netd by itself. The
// guest keeps its address, so the network stays the same even if it clashes
// with one of the host's by now. The ssh forward gets a fresh port, as at a
// boot: the old one may be someone else's.
func (VMBackend) restartNetd(ctx context.Context, m *Machine) error {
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
	run, err := vmRuntimeDirRead(m.Name)
	if err != nil {
		return err
	}
	ended := fmt.Errorf("vm %s: not running", m.Name)
	if _, ok := vmAlive(run); !ok {
		return ended
	}
	if !s.nic() || !hyper.netReturns(run) {
		return fmt.Errorf("vm %s: it takes no new network helper (netd) while it runs", m.Name)
	}
	killHelpers(run, "netd")
	// Told only at the end: most likely the new netd works without it too.
	dropErr := hyper.dropNet(ctx, run)
	sock, port, err := netd.BindLoopback()
	if err != nil {
		return fmt.Errorf("vm %s: its ssh port: %w", m.Name, err)
	}
	defer sock.Close() // netd has its own once it runs
	s.SSHPort = port
	if err := s.save(dir); err != nil {
		return err
	}
	if err := startNetdSock(ctx, run, netdArgs(s, dir, run, netdModeNow(run, s.Network)), filepath.Join(run, vmNetSock), []*os.File{sock}); err != nil {
		return fmt.Errorf("vm %s: netd: %w", m.Name, err)
	}
	if _, ok := vmAlive(run); !ok {
		// It ended meanwhile: nobody will connect to this netd.
		killHelpers(run, "netd")
		return ended
	}
	if dropErr != nil {
		return fmt.Errorf("vm %s: its network helper (netd) runs again, but the guest may not send: %w", m.Name, dropErr)
	}
	return nil
}

// Machines lists VMMachines.
func (VMBackend) Machines(ctx context.Context) ([]Machine, error) { return VMMachines(ctx) }

// Preflight checks the hypervisor before a build.
func (VMBackend) Preflight(ctx context.Context) error { return hyper.preflight(ctx) }

// paths of a vm machine.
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
