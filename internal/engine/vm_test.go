package engine

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// vmHome points the cache and runtime dirs at a temp dir.
func vmHome(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", filepath.Join(d, "cache"))
	t.Setenv("XDG_RUNTIME_DIR", sockDir(t))
	return d
}

func testUp() UpOptions {
	return UpOptions{
		Name: "web-vm", Hostname: "web", User: "max", CPUs: 4, MemMiB: 4096, DiskGiB: 30,
		Network: NetInternet, Balloon: true, Labels: map[string]string{ProjectLabel: "/src/web"},
		Volumes: []string{"/src/web:/work", "/h/web:/home/max"},
		Disk:    VMBaseFiles{Dir: "/c/bases/abc"},
	}
}

func TestNewVMState(t *testing.T) {
	s, err := newVMState(testUp())
	if err != nil {
		t.Fatal(err)
	}
	if s.User != "max" || s.Base != "abc" || s.CPUs != 4 || s.MemMiB != 4096 || s.DiskGiB != 30 || s.Network != NetInternet {
		t.Errorf("state %+v", s)
	}
	if want := []vmMount{{Host: "/src/web", Guest: "/work"}, {Host: "/h/web", Guest: "/home/max"}}; !reflect.DeepEqual(s.Mounts, want) {
		t.Errorf("mounts %v", s.Mounts)
	}
	for k, v := range map[string]string{ProjectLabel: "/src/web", SettingLabel("cpus"): "4", SettingLabel("memory"): "4096",
		SettingLabel("disk"): "30", SettingLabel("nested"): "false", SettingLabel("balloon"): "true", SettingLabel("network"): NetInternet, SettingLabel("persist"): "true"} {
		if s.Labels[k] != v {
			t.Errorf("label %s = %q, want %q", k, s.Labels[k], v)
		}
	}
	for _, v := range []string{"rel:/work", "/a:work", "/a", "/a:/b,c", "/a:/.vmchamp", "/a:/.vmchamp/x"} {
		o := testUp()
		o.Volumes = []string{v}
		if _, err := newVMState(o); err == nil {
			t.Errorf("volume %q taken", v)
		}
	}
	o := testUp()
	o.User = ""
	if _, err := newVMState(o); err == nil {
		t.Error("no user taken")
	}
	o = testUp()
	o.Network, o.CPUs, o.MemMiB, o.DiskGiB = "", 0, 0, 0
	if s, _ := newVMState(o); s.Network != NetInternet || s.CPUs < 1 || s.MemMiB < 64 || s.DiskGiB != vmDefaultDiskGiB {
		t.Errorf("defaults %+v", s)
	}
}

func TestVMSpecOf(t *testing.T) {
	s, _ := newVMState(testUp())
	s.SSHPort = 2222
	spec, err := vmSpecOf(s, "/m", "/r", "ssh-ed25519 AAAA max\n", "ssh-ed25519 RRRR root\n", "/c/guestbin/ab")
	if err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString([]byte("ssh-ed25519 AAAA max"))
	rootKey := base64.StdEncoding.EncodeToString([]byte("ssh-ed25519 RRRR root"))
	if want := vmCmdlineBase + " rootflags=discard " + plan.CmdlineHost + "=web " + plan.CmdlineKey + "=" + key + " " + plan.CmdlineMounts + "=vmchamp:/.vmchamp,vol0:/work,vol1:/home/max " + plan.CmdlineNet + "=internet " + plan.CmdlineReclaim + " " + plan.CmdlineRootKey + "=" + rootKey + wantShareFiles(); spec.Cmdline != want {
		t.Errorf("cmdline\n%s\nwant\n%s", spec.Cmdline, want)
	}
	want := VMSpec{
		Name: "web-vm", CPUs: 4, MemMiB: 4096, Kernel: "/m/vmlinuz", Initrd: "/m/initrd", Cmdline: spec.Cmdline,
		Disks:      []VMDisk{{Path: "/m/root.qcow2", Format: FormatQcow2, Serial: vmRootSerial}, {Path: "/r/hostkey.img", ReadOnly: true, Serial: plan.HostKeySerial}},
		NetSocket:  "/r/net.sock",
		Shares:     []VMShare{{Tag: "vmchamp", Dir: "/c/guestbin/ab", ReadOnly: true}, {Tag: "vol0", Dir: "/src/web", Pin: true}, {Tag: "vol1", Dir: "/h/web", Pin: true}},
		RuntimeDir: "/r", ConsoleLog: "/m/console.log", ConsoleCap: true, Balloon: true,
	}
	if !reflect.DeepEqual(spec, want) {
		t.Errorf("spec\n%+v\nwant\n%+v", spec, want)
	}
	if err := checkSpec(spec); err != nil {
		t.Error(err)
	}
	args := strings.Join(qemuArgs(spec, "GenuineIntel"), " ")
	for _, w := range []string{"-cpu host,vmx=off", "-netdev stream,id=net0,server=off,addr.type=unix,addr.path=/r/net.sock,reconnect-ms=500", "tag=vol1",
		"-chardev socket,id=fs0,path=/r/fs-vmchamp.sock -device vhost-user-fs-pci,chardev=fs0,tag=vmchamp",
		"-device virtio-balloon-pci,id=balloon0,free-page-reporting=on,deflate-on-oom=on,guest-stats-polling-interval=5",
		"-qmp unix:/r/qmp.sock,server=on,wait=off -qmp unix:/r/qmp-stats.sock,server=on,wait=off"} {
		if !strings.Contains(args, w) {
			t.Errorf("qemu args lack %q: %s", w, args)
		}
	}
	if spec.Vsock || strings.Contains(args, "vsock") {
		t.Error("vsock with a NIC")
	}

	// closed: no NIC, vsock; nested keeps vmx.
	s.Network, s.SSHPort, s.Nested, s.Mounts, s.Hostname, s.Balloon = NetClosed, 0, true, nil, "", false
	spec, err = vmSpecOf(s, "/m", "/r", "k", "r", "")
	if err != nil {
		t.Fatal(err)
	}
	if spec.NetSocket != "" || !spec.Vsock || len(spec.Shares) != 0 || strings.Contains(spec.Cmdline, plan.CmdlineMounts) || strings.Contains(spec.Cmdline, plan.CmdlineHost) || strings.Contains(spec.Cmdline, plan.CmdlineReclaim) || spec.Balloon || !strings.Contains(spec.Cmdline, " "+plan.CmdlineNet+"=closed") {
		t.Errorf("closed spec %+v", spec)
	}
	args = strings.Join(qemuArgs(spec, "GenuineIntel"), " ")
	if !strings.Contains(args, "-chardev socket,id=vsock,path=/r/vsock/vsock-vu.sock,reconnect-ms=100 -device vhost-user-vsock-pci,chardev=vsock") || strings.Contains(args, "netdev") || !strings.Contains(args, "-cpu host ") || strings.Contains(args, "balloon") {
		t.Errorf("closed args %s", args)
	}

	s.Hostname = strings.Repeat("h", 2100)
	if _, err := vmSpecOf(s, "/m", "/r", "k", "r", ""); err == nil {
		t.Error("cmdline over the limit taken")
	}
}

func TestNetdArgs(t *testing.T) {
	s := &vmState{Network: NetInternet, SSHPort: 2222}
	want := []string{"internal", "netd", "--socket", "/r/net.sock", "--network", "10.0.2.0/24", "--mode", "internet", "--forward-fd", "3@127.0.0.1:2222=10.0.2.15:22", "--log", "/m/netd.log", "--control", "/r/netd.sock"}
	if got := netdArgs(s, "/m", "/r", s.Network); !reflect.DeepEqual(got, want) {
		t.Errorf("internet, no subnet yet: %q", got)
	}
	s.Subnet = "10.0.3.0/24"
	want = []string{"internal", "netd", "--socket", "/r/net.sock", "--network", "10.0.3.0/24", "--mode", "internet", "--forward-fd", "3@127.0.0.1:2222=10.0.3.15:22", "--log", "/m/netd.log", "--control", "/r/netd.sock"}
	if got := netdArgs(s, "/m", "/r", s.Network); !reflect.DeepEqual(got, want) {
		t.Errorf("internet on 10.0.3.0/24: %q", got)
	}
	if m := s.machine("running"); m.Net.String() != "10.0.3.0/24" {
		t.Errorf("machine's network %v", m.Net)
	}
	s.Network = NetAll
	if got := netdArgs(s, "/m", "/r", s.Network); got[7] != "all" {
		t.Errorf("all: %q", got)
	}
	s.DenyLog = "/c/p.bridge.log"
	if got := netdArgs(s, "/m", "/r", s.Network); !reflect.DeepEqual(got[len(want):], []string{"--deny-log", "/c/p.bridge.log"}) {
		t.Errorf("deny log: %q", got)
	}
	// The rules in every mode, for a switch to filtered (netd reads
	// them as they change, and only in filtered).
	s.Rules = "/c/p.rules"
	if got := netdArgs(s, "/m", "/r", s.Network); !reflect.DeepEqual(got[len(want):], []string{"--deny-log", "/c/p.bridge.log", "--rules", "/c/p.rules"}) {
		t.Errorf("all without --rules: %q", got)
	}
	s.Network = NetFiltered
	if got := netdArgs(s, "/m", "/r", s.Network); got[7] != "filtered" || !reflect.DeepEqual(got[len(want):], []string{"--deny-log", "/c/p.bridge.log", "--rules", "/c/p.rules"}) {
		t.Errorf("filtered: %q", got)
	}
	if !s.nic() || s.machine("running").Vsock {
		t.Error("filtered without a NIC")
	}
}

func TestVMStateAndMachines(t *testing.T) {
	vmHome(t)
	ctx := context.Background()
	if ms, err := VMMachines(ctx); err != nil || ms != nil {
		t.Fatalf("no dir: %v, %v", ms, err)
	}
	s, _ := newVMState(testUp())
	s.SSHPort = 2222
	dir, err := vmDir(s.Name)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(dir, 0o700)
	if err := s.save(dir); err != nil {
		t.Fatal(err)
	}
	back, err := loadVMState(dir)
	if err != nil || !reflect.DeepEqual(back, s) {
		t.Fatalf("round trip %+v, %v", back, err)
	}
	// A closed one, a dir without state, a broken state: only the two.
	c := *s
	c.Name, c.Network, c.SSHPort = "shut", NetClosed, 0
	c.Labels = map[string]string{SettingLabel("network"): NetClosed}
	cdir, _ := vmDir(c.Name)
	os.MkdirAll(cdir, 0o700)
	c.save(cdir)
	empty, _ := vmDir("empty")
	os.MkdirAll(empty, 0o700)
	bad, _ := vmDir("bad")
	os.MkdirAll(bad, 0o700)
	os.WriteFile(filepath.Join(bad, vmStateFile), []byte("{"), 0o600)

	ms, err := VMMachines(ctx)
	if err != nil || len(ms) != 2 {
		t.Fatalf("machines %+v, %v", ms, err)
	}
	m := ms[1]
	if m.Name != "web-vm" || m.State != "stopped" || m.Backend != BackendVM || m.SSHPort() != 2222 || m.Vsock || m.Image != "abc" || m.Labels[ProjectLabel] != "/src/web" {
		t.Errorf("web %+v", m)
	}
	if routeOf(&m) != sshTCP {
		t.Error("web: not ssh over tcp")
	}
	m = ms[0]
	if m.Name != "shut" || m.SSHPort() != 0 || !m.Vsock || m.VsockDown || routeOf(&m) != sshVsock || !m.Isolated() {
		t.Errorf("shut %+v", m)
	}

	b := VMBackend{}
	if got, err := b.VM(ctx, io.Discard, "web-vm"); err != nil || got == nil || got.Name != "web-vm" {
		t.Errorf("VM: %+v, %v", got, err)
	}
	if got, err := b.VM(ctx, io.Discard, "none"); err != nil || got != nil {
		t.Errorf("VM none: %+v, %v", got, err)
	}
	if _, err := b.VM(ctx, io.Discard, "../x"); err == nil {
		t.Error("a path as name")
	}
	if err := b.Exec(ctx, io.Discard, "web-vm", ExecOptions{Command: []string{"true"}}); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Errorf("Exec stopped: %v", err)
	}

	// Up refuses a name taken.
	o := testUp()
	if err := b.Up(ctx, io.Discard, o); err == nil || !strings.Contains(err.Error(), "incomplete") && !strings.Contains(err.Error(), "machine of that name") {
		t.Errorf("Up taken: %v", err)
	}

	if err := b.Down(ctx, io.Discard, "web-vm"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("dir left: %v", err)
	}
	if err := b.Down(ctx, io.Discard, "web-vm"); err != nil {
		t.Errorf("Down missing: %v", err)
	}
}

func TestVMUpCopiesAndRefuses(t *testing.T) {
	d := vmHome(t)
	base := vmBaseFiles(filepath.Join(d, "base"))
	os.MkdirAll(base.Dir, 0o755)
	for _, f := range []string{base.Root, base.Kernel, base.Initrd} {
		os.WriteFile(f, []byte("x"), 0o644)
	}
	ctx := context.Background()
	o := testUp()
	o.Disk = base
	o.Network = NetClosed
	if HasVsock() {
		t.Skip("this host has vsock: Up would boot")
	}
	err := VMBackend{}.Up(ctx, io.Discard, o)
	if err == nil || err.Error() != "network closed needs vhost-device-vsock: see vmchamp self status" {
		t.Errorf("closed without vsock: %v", err)
	}
	if dir, _ := vmDir(o.Name); isDir(dir) {
		t.Error("a machine dir without vsock")
	}
	// Taken: a state there already.
	dir, _ := vmDir(o.Name)
	os.MkdirAll(dir, 0o700)
	s, _ := newVMState(testUp())
	s.save(dir)
	o.Network = NetInternet
	if err := (VMBackend{}).Up(ctx, io.Discard, o); err == nil || !strings.Contains(err.Error(), "machine of that name") {
		t.Errorf("taken: %v", err)
	}
}

func TestResizeVMState(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, _ := newVMState(testUp())
	root := filepath.Join(dir, vmOverlayFile)
	if err := createQcow2(root, "", "", 30<<30); err != nil {
		t.Fatal(err)
	}
	yes := true
	if err := resizeVMState(dir, s, Sizes{CPUs: 8, MemMiB: 8192, DiskGiB: 40, Nested: &yes}, map[string]string{SettingLabel("cpus"): "8"}); err != nil {
		t.Fatal(err)
	}
	back, _ := loadVMState(dir)
	if back.CPUs != 8 || back.MemMiB != 8192 || back.DiskGiB != 40 || !back.Nested || back.Labels[SettingLabel("cpus")] != "8" || back.Labels[ProjectLabel] != "/src/web" {
		t.Errorf("resized %+v", back)
	}
	if h, _ := readQcow2(root); h.Size != 40<<30 {
		t.Errorf("root %d bytes", h.Size)
	}
	if err := resizeVMState(dir, back, Sizes{DiskGiB: 10}, nil); err == nil {
		t.Error("disk shrunk")
	}
	if err := resizeVMState(dir, back, Sizes{MemMiB: 1024}, nil); err != nil {
		t.Fatal(err)
	}
	if back, _ = loadVMState(dir); back.MemMiB != 1024 || back.CPUs != 8 || back.DiskGiB != 40 {
		t.Errorf("only memory: %+v", back)
	}
	// The network mode, in place: what the next boot (netd, the NIC or
	// vsock, the command line) takes.
	if err := resizeVMState(dir, back, Sizes{Network: NetAll}, map[string]string{SettingLabel("network"): NetAll}); err != nil {
		t.Fatal(err)
	}
	if back, _ = loadVMState(dir); back.Network != NetAll || back.Labels[SettingLabel("network")] != NetAll || !back.nic() || back.MemMiB != 1024 {
		t.Errorf("network all: %+v", back)
	}
}

// The root disk is the qcow2 overlay only, also when a root.raw lies
// in the dir.
func TestMachineRootOverlayOnly(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, vmRootFile), []byte("disk"), 0o600)
	if d := machineRoot(dir); d.Path != filepath.Join(dir, vmOverlayFile) || d.Format != FormatQcow2 {
		t.Errorf("root %+v", d)
	}
}

// A disk only grows, also when the overlay is larger than the state
// says (a resize whose save failed, and the fs grew at the next boot);
// what fails leaves the overlay as it was.
func TestResizeVMStateNoShrink(t *testing.T) {
	setup := func(t *testing.T, fileGiB int64) (string, *vmState, string) {
		dir := t.TempDir()
		s, _ := newVMState(testUp()) // 30 GiB
		root := filepath.Join(dir, vmOverlayFile)
		if err := createQcow2(root, "", "", fileGiB<<30); err != nil {
			t.Fatal(err)
		}
		if err := s.save(dir); err != nil {
			t.Fatal(err)
		}
		return dir, s, root
	}
	size := func(root string) int64 {
		n, _ := diskSize(root, FormatQcow2)
		return n >> 30
	}

	t.Run("file larger than the state", func(t *testing.T) {
		dir, s, root := setup(t, 50)
		if err := resizeVMState(dir, s, Sizes{DiskGiB: 40}, nil); err == nil || !strings.Contains(err.Error(), "50 → 40") {
			t.Errorf("shrunk: %v", err)
		}
		if size(root) != 50 {
			t.Errorf("root %d GiB", size(root))
		}
		// Growing past it does.
		if err := resizeVMState(dir, s, Sizes{DiskGiB: 60}, nil); err != nil || size(root) != 60 {
			t.Errorf("grow: %v, %d GiB", err, size(root))
		}
	})
	t.Run("save fails", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root writes into a dir of mode 0500")
		}
		dir, s, root := setup(t, 30)
		os.Chmod(dir, 0o500)
		defer os.Chmod(dir, 0o700)
		if err := resizeVMState(dir, s, Sizes{DiskGiB: 40}, nil); err == nil {
			t.Error("no error")
		}
		if size(root) != 30 {
			t.Errorf("root %d GiB after a failed save", size(root))
		}
	})
	t.Run("network not here", func(t *testing.T) {
		dir, s, root := setup(t, 30)
		old := vmNetworkOK
		vmNetworkOK = func(string) error { return errors.New("no vsock") }
		defer func() { vmNetworkOK = old }()
		if err := resizeVMState(dir, s, Sizes{DiskGiB: 40, Network: NetClosed}, nil); err == nil {
			t.Error("no error")
		}
		if size(root) != 30 {
			t.Errorf("root %d GiB after a refused network", size(root))
		}
		if back, _ := loadVMState(dir); back.DiskGiB != 30 || back.Network == NetClosed {
			t.Errorf("state %+v", back)
		}
	})
}

func TestParseProc(t *testing.T) {
	stat := "4242 (qemu system) S 1 4242 4242 0 -1 4194560 5000 0 0 0 1234 567 0 0 20 0 9 0 100 0 0"
	if n, err := parseProcCPU(stat); err != nil || n != 1234+567 {
		t.Errorf("cpu %d, %v", n, err)
	}
	if _, err := parseProcCPU("4242 (q) S 1"); err == nil {
		t.Error("short stat taken")
	}
	rss, err := parseRSS(strings.NewReader("Name:\tqemu\nVmPeak:\t 10 kB\nVmRSS:\t  524288 kB\n"))
	if err != nil || rss != 512<<20 {
		t.Errorf("rss %d, %v", rss, err)
	}
	if _, err := parseRSS(strings.NewReader("Name:\tq\n")); err == nil {
		t.Error("no VmRSS taken")
	}
}

func TestNetworkOK(t *testing.T) {
	for _, b := range Backends {
		for _, n := range []string{NetInternet, NetAll, NetFiltered} {
			if err := NetworkOK(b, n); err != nil {
				t.Errorf("%s %s: %v", b, n, err)
			}
		}
	}
	if err := NetworkOK(BackendVM, NetClosed); (err == nil) != HasVsock() {
		t.Errorf("vm closed (vsock %v): %v", HasVsock(), err)
	}
	if err := NetworkOK(BackendContainer, NetClosed); err != nil {
		t.Errorf("docker closed: %v", err)
	}
	if got := ClosedNeeds(BackendVM, false); got != "closed needs vhost-device-vsock" {
		t.Errorf("ClosedNeeds vm: %q", got)
	}
	if got := ClosedNeeds(BackendVM, true) + ClosedNeeds(BackendContainer, false); got != "" {
		t.Errorf("ClosedNeeds: %q", got)
	}
}
