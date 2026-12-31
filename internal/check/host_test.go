package check

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/engine"
)

func TestKVMItem(t *testing.T) {
	for _, tc := range []struct {
		name   string
		st     kvmState
		status Status
		hint   string
	}{
		{"ok", kvmState{exists: true, char: true, access: true}, OK, ""},
		{"missing", kvmState{}, Warn, "modprobe"},
		{"missing in a container", kvmState{container: true}, Warn, "--device /dev/kvm"},
		{"container, no access", kvmState{exists: true, char: true, group: "kvm", container: true}, Warn, "usermod -aG kvm"},
		{"stat error", kvmState{err: errors.New("permission denied")}, Warn, "containers"},
		{"not a device", kvmState{exists: true}, Warn, "containers"},
		{"no access", kvmState{exists: true, char: true, group: "kvm"}, Warn, "sudo usermod -aG kvm $USER · then log in again · until then machines can only be containers"},
		{"other group", kvmState{exists: true, char: true, group: "libvirt"}, Warn, "sudo usermod -aG libvirt $USER"},
		{"unknown group", kvmState{exists: true, char: true}, Warn, "usermod -aG kvm"},
		{"member, old session", kvmState{exists: true, char: true, group: "kvm", member: true}, Warn, "log out and in again"},
	} {
		it := kvmItem(tc.st)
		if it.Status != tc.status || !strings.Contains(it.Hint, tc.hint) || (it.Detail == "") != (tc.status == OK) {
			t.Errorf("%s: %+v", tc.name, it)
		}
	}
}

func TestStatKVM(t *testing.T) {
	dir := t.TempDir()
	if st := statKVM(filepath.Join(dir, "kvm")); st.exists || st.err != nil {
		t.Errorf("missing: %+v", st)
	}
	f := filepath.Join(dir, "file")
	os.WriteFile(f, nil, 0o600)
	if st := statKVM(f); !st.exists || st.char || !st.access {
		t.Errorf("regular file: %+v", st)
	}
	if st := statKVM("/dev/null"); !st.exists || !st.char || !st.access {
		t.Errorf("/dev/null: %+v", st)
	}
}

func TestInContainer(t *testing.T) {
	dir := t.TempDir()
	if inContainer(dir) {
		t.Error("empty root: a container")
	}
	os.WriteFile(filepath.Join(dir, ".dockerenv"), nil, 0o644)
	if !inContainer(dir) {
		t.Error(".dockerenv: no container")
	}
	dir = t.TempDir()
	os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	os.WriteFile(filepath.Join(dir, "run", ".containerenv"), nil, 0o644)
	if !inContainer(dir) {
		t.Error("run/.containerenv: no container")
	}
}

func TestNested(t *testing.T) {
	dir := t.TempDir()
	if it := nestedItem(readNested(dir)); it.Status != Info || it.Brief != "" || it.Hint != "" {
		t.Errorf("no module: %+v", it)
	}
	p := filepath.Join(dir, "kvm_amd", "parameters")
	os.MkdirAll(p, 0o755)
	os.WriteFile(filepath.Join(p, "nested"), []byte("0\n"), 0o644)
	if it := nestedItem(readNested(dir)); it.Status != Info || !strings.Contains(it.Detail, "off (kvm_amd)") || it.Hint != "echo 'options kvm_amd nested=1' | sudo tee /etc/modprobe.d/kvm.conf · then reload kvm_amd, for VMs in machines" {
		t.Errorf("off: %+v", it)
	}
	p = filepath.Join(dir, "kvm_intel", "parameters")
	os.MkdirAll(p, 0o755)
	os.WriteFile(filepath.Join(p, "nested"), []byte("Y\n"), 0o644)
	if it := nestedItem(readNested(dir)); it.Brief != "nested" || it.Hint != "" {
		t.Errorf("on: %+v", it)
	}
}

func TestMem(t *testing.T) {
	if it := memItem(0); it.Brief != "" {
		t.Errorf("unknown: %+v", it)
	}
}

// Host runs on this host, with an empty Env, without a Fail it cannot
// explain.
func TestHost(t *testing.T) {
	s := Host(&Env{})
	if s.Title != "host" || len(s.Items) < 3 {
		t.Fatalf("%+v", s)
	}
	for _, it := range s.Items {
		if it.Label == "" || (it.Status == Fail && it.Hint == "" && it.Label != "/dev/kvm") {
			t.Errorf("item %+v", it)
		}
	}
}

// vmItems: OK where all is there; each lack a Warn with a hint, only on
// vm; else all Info.
func TestVMItems(t *testing.T) {
	good := engine.VMHost{QEMU: "/c/qemu-system-x86_64", QEMUVersion: "10.0.13", Virtiofsd: "/c/virtiofsd", Source: engine.SourceEmbedded, Accel: true, Vsock: true, Ping: true, Static: true}
	for _, it := range vmItems(good, true) {
		quiet := it.Label == "ping_group_range" || it.Label == "vmchamp binary" // shown only when wrong
		if it.Status != OK || (it.Brief == "") != quiet {
			t.Errorf("good: %+v", it)
		}
	}
	emb := good
	emb.QEMUData = t.TempDir()
	if it := vmItems(emb, true)[0]; it.Status != OK || it.Brief != "qemu 10.0.13" {
		t.Errorf("embedded: %+v", it)
	}
	// A developer's (VMCHAMP_QEMU): no version.
	env := good
	env.QEMUVersion, env.Source = "", engine.SourceEnv
	if it := vmItems(env, true)[0]; it.Status != OK || it.Brief != "qemu (env)" {
		t.Errorf("env: %+v", it)
	}
	// The bundle not extracted yet: its data dir is not there, its
	// versions are its VERSIONS'.
	pending := emb
	pending.QEMUData, pending.DataBundled, pending.VirtiofsdVersion = filepath.Join(t.TempDir(), "none"), true, "1.15.0"
	if is := vmItems(pending, true); is[0].Status != OK || is[1].Brief != "virtiofsd 1.15.0" {
		t.Errorf("not extracted: %+v %+v", is[0], is[1])
	}
	broken := good
	broken.ToolsErr = errors.New("vm assets: boom")
	running := 0
	defer func(f func() int) { runningVMs = f }(runningVMs)
	runningVMs = func() int { return running }
	if it := vmItems(broken, true)[0]; it.Status != Warn || it.Detail != "vm assets: boom" || it.Hint != "vmchamp self repair" {
		t.Errorf("tools error: %+v", it)
	}
	// With machines running from it, stop them first.
	running = 2
	if it := vmItems(broken, true)[0]; it.Hint != "vmchamp stop, then vmchamp self repair · 2 vm machines run from them" {
		t.Errorf("tools error, machines running: %+v", it)
	}
	var bad engine.VMHost
	for _, it := range vmItems(bad, true) {
		want := Warn
		if it.Label == "ping_group_range" {
			want = Info // F4: see TestPingNotWarned
		}
		if it.Status != want || it.Detail == "" || it.Hint == "" {
			t.Errorf("bad: %+v", it)
		}
	}
	// Never the host's QEMU: a vmchamp without the bundle says so.
	if is := vmItems(bad, true); !strings.Contains(is[0].Detail, "none built in") || !strings.Contains(is[1].Hint, "install a vmchamp release · it has QEMU and virtiofsd built in") {
		t.Errorf("no bundle: %+v %+v", is[0], is[1])
	}
	for _, it := range vmItems(bad, false) {
		if it.Status != Info || it.Hint == "" {
			t.Errorf("bad, not vm: %+v", it)
		}
	}
	is := vmItems(bad, true)
	if is[2].Label != "vhost-device-vsock" || !strings.Contains(is[2].Detail, "network closed needs it") || is[2].Hint != "install a vmchamp release · it has it built in" || !strings.Contains(is[3].Detail, "EACCES") {
		t.Errorf("vsock, ping: %+v %+v", is[2], is[3])
	}
	// vhost-device-vsock: its version and where it comes from.
	vs := emb
	vs.VsockdVersion, vs.VsockdSource = "main@ff9c679", engine.SourceEmbedded
	if it := vmItems(vs, true)[2]; it.Status != OK || it.Brief != "vhost-device-vsock main@ff9c679" {
		t.Errorf("vsock: %+v", it)
	}
	vs.VsockdVersion, vs.VsockdSource = "", engine.SourceEnv
	if it := vmItems(vs, true)[2]; it.Brief != "vhost-device-vsock, env" {
		t.Errorf("vsock from env: %+v", it)
	}
}

// ping_group_range not covering the user's groups (stock Ubuntu's "1 0")
// is no warning: only status --verbose shows it, as a hint with the sysctl.
func TestPingNotWarned(t *testing.T) {
	var h engine.VMHost
	h.Static, h.Vsock = true, true
	var ping Item
	for _, it := range vmItems(h, true) {
		if it.Label == "ping_group_range" {
			ping = it
		}
	}
	if ping.Status != Info || !strings.Contains(ping.Hint, "sysctl net.ipv4.ping_group_range='0 2147483647'") {
		t.Fatalf("ping: %+v", ping)
	}
	sec := []Section{{Title: "host", Items: []Item{ping}}}
	var plain, verbose strings.Builder
	if _, warns := Render(&plain, sec, false); warns != 0 || strings.Contains(plain.String(), "ping_group_range") {
		t.Errorf("status warns of ping (%d): %q", warns, plain.String())
	}
	Render(&verbose, sec, true)
	if v := verbose.String(); !strings.Contains(v, "ping_group_range: does not cover your groups") || !strings.Contains(v, "sudo sysctl net.ipv4.ping_group_range") {
		t.Errorf("status --verbose: %q", v)
	}
}

func TestMemItemUnit(t *testing.T) {
	if it := memItem(16 << 30); it.Brief != "16.0 GiB" {
		t.Errorf("memory %q, want 16.0 GiB", it.Brief)
	}
}

// sandboxItem: the namespace sandbox OK where it works; refused by
// AppArmor a Fail with the one-liner; the weaker one (confine) a Warn
// that says why and how back; Info unless the project is on vm.
func TestSandboxItem(t *testing.T) {
	sandboxEnv(t)
	engine.WriteAppArmorProfile()
	ns, conf := config.VirtiofsdNamespace, config.VirtiofsdConfine
	blocked := engine.UsernsCheck{State: engine.UsernsBlocked, Probe: "Error entering sandbox: CleanMount"}
	for _, c := range []struct {
		name   string
		mode   string
		c      engine.UsernsCheck
		ll     bool
		status Status
		want   []string // in Brief, Detail or Hint
	}{
		{"free", ns, engine.UsernsCheck{}, true, OK, []string{"namespace"}},
		{"profile", ns, engine.UsernsCheck{State: engine.UsernsAllowed}, true, OK, []string{"namespace · AppArmor profile"}},
		{"blocked", ns, blocked, true, Fail, []string{"vm machines cannot start", "kernel.apparmor_restrict_unprivileged_userns=1", "CleanMount",
			engine.AppArmorInstallLine(), "vmchamp self config virtiofsd_sandbox=confine", "not recommended"}},
		{"unknown", ns, engine.UsernsCheck{State: engine.UsernsUnknown}, true, Warn, []string{"the first start of a vm machine tells", engine.AppArmorInstallLine()}},
		{"confine, blocked", conf, blocked, true, Warn, []string{"confine, the weaker sandbox · set in vmchamp self config", "AppArmor blocks the namespace sandbox here",
			engine.AppArmorInstallLine(), "vmchamp self config --unset virtiofsd_sandbox"}},
		{"confine, free", conf, engine.UsernsCheck{}, true, Warn, []string{"though the namespace sandbox works here", "--unset virtiofsd_sandbox"}},
		{"confine, profile", conf, engine.UsernsCheck{State: engine.UsernsAllowed}, true, Warn, []string{"though the namespace sandbox works here"}},
		{"confine, no Landlock", conf, blocked, false, Fail, []string{"no Landlock", "--unset virtiofsd_sandbox"}},
	} {
		it := sandboxItem(c.mode, c.c, c.ll, true)
		all := it.Brief + " | " + it.Detail + " | " + it.Hint
		if it.Status != c.status || it.Label != "virtiofsd sandbox" {
			t.Errorf("%s: %+v", c.name, it)
		}
		for _, w := range c.want {
			if !strings.Contains(all, w) {
				t.Errorf("%s: no %q in %q", c.name, w, all)
			}
		}
		if c.status != OK && it.Hint == "" {
			t.Errorf("%s: no hint", c.name)
		}
		if it := sandboxItem(c.mode, c.c, c.ll, false); it.Status != Info {
			t.Errorf("%s, not vm: %+v", c.name, it)
		}
	}
}

// sandboxEnv is a cache of its own and a virtiofsd, so the AppArmor
// profile can be made; it returns the cache.
func sandboxEnv(t *testing.T) string {
	dir := t.TempDir()
	t.Setenv("VMCHAMP_DIR", dir)
	bin := filepath.Join(dir, "virtiofsd")
	os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("VMCHAMP_VIRTIOFSD", bin)
	cache := filepath.Join(dir, "cache")
	os.MkdirAll(cache, 0o700)
	return cache
}

// status is read-only: without the profile in the cache it writes it
// not, but says what does.
func TestSandboxItemWritesNothing(t *testing.T) {
	cache := sandboxEnv(t)
	blocked := engine.UsernsCheck{State: engine.UsernsBlocked}
	for _, c := range []struct {
		mode string
		c    engine.UsernsCheck
		want string
	}{
		{config.VirtiofsdNamespace, blocked, "missing or outdated, " + engine.AppArmorStartWrites},
		{config.VirtiofsdNamespace, engine.UsernsCheck{State: engine.UsernsUnknown}, "missing or outdated, " + engine.AppArmorStartWrites},
		{config.VirtiofsdConfine, blocked, "vmchamp self config --unset virtiofsd_sandbox; then " + engine.AppArmorStartWrites},
		{config.VirtiofsdConfine, engine.UsernsCheck{State: engine.UsernsUnknown}, "--unset virtiofsd_sandbox; then " + engine.AppArmorStartWrites},
	} {
		it := sandboxItem(c.mode, c.c, true, true)
		if !strings.Contains(it.Hint, c.want) || strings.Contains(it.Hint, "sudo cp") {
			t.Errorf("%s %v: %q", c.mode, c.c.State, it.Hint)
		}
	}
	if es, _ := os.ReadDir(cache); len(es) != 0 {
		t.Errorf("status wrote %v", es)
	}
}

// kernelItem: Info from MinKernel on; below it a Fail naming MinKernel.
func TestKernelItem(t *testing.T) {
	for _, r := range []string{"5.15.0-91-generic", "6.12.118+deb13-amd64", "7.0"} {
		if it := kernelItem(r); it.Status != Info || it.Brief != "kernel "+r {
			t.Errorf("%s: %+v", r, it)
		}
	}
	for _, r := range []string{"5.14.21", "5.10.0-28-amd64", "4.19.0"} {
		if it := kernelItem(r); it.Status != Fail || it.Detail != "kernel "+r+": vmchamp needs Linux 5.15 or newer" || it.Hint == "" {
			t.Errorf("%s: %+v", r, it)
		}
	}
	if it := kernelItem(""); it.Status != Info {
		t.Errorf("unknown: %+v", it)
	}
}

// landlockItem names the ABI and what confine lacks below ABI 6.
func TestLandlockItem(t *testing.T) {
	it := landlockItem(4)
	if it.Brief != "ABI 4" || it.Status != Info || !strings.Contains(it.Detail, "ioctl on devices is not limited (ABI 5)") ||
		!strings.Contains(it.Detail, "signals are not limited (ABI 6)") || strings.Contains(it.Detail, "TCP") {
		t.Errorf("ABI 4: %+v", it)
	}
	if it := landlockItem(1); !strings.Contains(it.Detail, "renames and links across dirs are refused (ABI 2)") || !strings.Contains(it.Detail, "TCP bind") {
		t.Errorf("ABI 1: %+v", it)
	}
	if it := landlockItem(6); it.Brief != "ABI 6" || it.Detail != "" {
		t.Errorf("ABI 6: %+v", it)
	}
	if it := landlockItem(7); it.Brief != "ABI 7" || it.Detail != "" {
		t.Errorf("ABI 7: %+v", it)
	}
	if it := landlockItem(0); it.Status != Info || it.Hint != "" || it.Show || !strings.HasPrefix(it.Brief, "off in this kernel · netd") || !strings.Contains(it.Detail, "confine is refused") {
		t.Errorf("none: %+v", it)
	}
}

// viewerItem: always Info; says where the viewer is from, the path when
// it is not the embedded one, and the error with the install hint.
func TestViewerItem(t *testing.T) {
	if it := viewerItem("/c/viewer/ab/vmchamp-gpuview", engine.SourceEmbedded, "SDL 3.4.22", nil); it.Status != Info || it.Brief != "vmchamp-gpuview SDL 3.4.22 (embedded)" || it.Detail != "" {
		t.Errorf("embedded: %+v", it)
	}
	if it := viewerItem("/usr/bin/vncviewer", engine.SourceHost, "", nil); it.Brief != "vncviewer (host)" || it.Detail != "vncviewer (host): /usr/bin/vncviewer" {
		t.Errorf("host: %+v", it)
	}
	it := viewerItem("", "", "", errors.New("no VNC viewer: … apt install tigervnc-viewer"))
	if it.Status != Info || it.Brief != "no vnc viewer" || !strings.Contains(it.Detail, "tigervnc-viewer") {
		t.Errorf("none: %+v", it)
	}
}
