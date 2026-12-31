package plan

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/openshift/imagebuilder"

	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

func TestVMBase(t *testing.T) {
	p := &project.Project{Dir: "/p", Name: "p", User: "max", UID: 1000, GID: 1000}
	for _, d := range slices.Concat(Distros, MoreDistros) {
		cdf, chash := BaseDockerfile(p, d, Host{}, false)
		df, hash := BaseDockerfile(p, d, Host{}, true)
		if hash == chash {
			t.Errorf("%s: VM base has the container's hash", d.Name)
		}
		if strings.Contains(cdf, BaseKindLabel) {
			t.Errorf("%s: %s on the container base", d.Name, BaseKindLabel)
		}
		// The container's steps first: the layer cache is shared.
		prefix, _, _ := strings.Cut(cdf, "LABEL ")
		if !strings.HasPrefix(df, prefix) {
			t.Errorf("%s: VM base does not start with the container's steps", d.Name)
		}
		vm := strings.TrimPrefix(df, prefix)
		for _, want := range []string{
			"RUN set -e; echo '::vmchamp::step kernel'; ",
			"> /etc/systemd/system/vmchamp-boot.service",
			"> /etc/systemd/system/vmchamp-mounts.service",
			"> /etc/systemd/system/vmchamp-growfs.service",
			"systemctl enable vmchamp-boot.service vmchamp-mounts.service vmchamp-growfs.service vmchamp-ssh-vsock.socket vmchamp-reclaimd.service vmchamp-inoded.service",
			"> /etc/systemd/system/vmchamp-reclaimd.service",
			"> /etc/systemd/system/vmchamp-inoded.service",
			"> /etc/systemd/system/vmchamp-hostname.service.d/vm.conf",
			"mkdir -p /opt/vmchamp /.vmchamp;",
			"systemctl unmask getty.target systemd-remount-fs.service dev-hugepages.mount sys-fs-fuse-connections.mount;",
			"sed -i '1i HostKey /etc/ssh/ssh_host_ed25519_key' /etc/ssh/sshd_config",
			"systemctl set-default multi-user.target;",
			// nested: /dev/kvm (root:kvm 0660) without sudo.
			"; getent group kvm >/dev/null || groupadd -r kvm; usermod -aG kvm 'max'\n",
			// PerSourcePenalties off where supported; config checked with throwaway host keys.
			"; ssh-keygen -A; mkdir -p /run/sshd; if /usr/sbin/sshd -t -f /dev/null -h /etc/ssh/ssh_host_ed25519_key -o PerSourcePenalties=no 2>/dev/null; then sed -i '1i PerSourcePenalties no' /etc/ssh/sshd_config; fi; /usr/sbin/sshd -t; rm -f /etc/ssh/ssh_host_*;",
			// Started as a container, the base skips the VM's units.
			"'ConditionVirtualization=!vm' > /etc/systemd/system/vmchamp-host-keys.service.d/vm.conf",
			"LABEL " + BaseUserLabel + "=max:1000:1000 " + BaseDistroLabel + "=" + d.Name + " " + BaseKindLabel + "=vm " + BaseVariantLabel + "=" + BaseVariant(Host{}) + " " + HashLabel + "=" + hash + "\n",
		} {
			if !strings.Contains(vm, want) {
				t.Errorf("%s: missing %q in:\n%s", d.Name, want, vm)
			}
		}
		if !strings.Contains(vm, "> /etc/systemd/system/vmchamp-ssh-vsock.socket") {
			t.Errorf("%s: no vsock units", d.Name)
		}
		kernel := strings.Split(vm, "\n")[0]
		switch {
		case strings.Contains(kernel, "initramfs-tools"):
			if !strings.Contains(kernel, "MODULES=list") || strings.Contains(kernel, "apt-mark hold") {
				t.Errorf("%s: initramfs-tools step: %s", d.Name, kernel)
			}
		case strings.Contains(kernel, "dracut"):
			plugin := strings.Index(kernel, kernelInstallPlugin)
			held := strings.Contains(kernel, "excludepkgs=kernel,")
			if plugin < 0 || plugin > strings.Index(kernel, " install ") || held != d.KernelHeld || held != (d.Name == "alma8") {
				t.Errorf("%s: dracut step: %s", d.Name, kernel)
			}
		case strings.Contains(kernel, "mkinitcpio"):
			pkg := map[string]string{"arch": "linux", "cachyos": "linux-cachyos"}[d.Name]
			if pkg == "" || !strings.Contains(kernel, " -Syu --needed "+pkg+" mkinitcpio ") || strings.Contains(kernel, "IgnorePkg") {
				t.Errorf("%s: mkinitcpio step: %s", d.Name, kernel)
			}
		default:
			t.Errorf("%s: no initramfs tool: %s", d.Name, kernel)
		}
		net := map[string]bool{
			"networkd":       strings.Contains(vm, "systemctl enable systemd-networkd.service systemd-resolved.service"),
			"NetworkManager": strings.Contains(vm, "systemctl enable NetworkManager.service"),
		}
		wantNet := "networkd"
		if strings.HasPrefix(d.Name, "alma") {
			wantNet = "NetworkManager"
		}
		for n, on := range net {
			if on != (n == wantNet) {
				t.Errorf("%s: network %s: %v", d.Name, n, on)
			}
		}
		if _, err := imagebuilder.ParseDockerfile(strings.NewReader(df)); err != nil {
			t.Errorf("%s: does not parse: %v", d.Name, err)
		}
	}
}

// Every kernel step makes VMKernel and VMInitrd with VMKernelPath.
func TestKernelSteps(t *testing.T) {
	for _, d := range slices.Concat(Distros, MoreDistros) {
		for _, arch := range Arches {
			k := d.kernel(arch)
			if !strings.Contains(k, VMKernelPath+" --build;") {
				t.Errorf("%s/%s: no %s: %s", d.Name, arch, VMKernelPath, k)
			}
		}
	}
	if !strings.Contains(Debian.kernel("arm64"), " linux-image-arm64 ") || !strings.Contains(Debian.kernel("amd64"), " linux-image-amd64 ") {
		t.Error("Debian's kernel package")
	}
	if strings.Contains(Ubuntu22.kernel("amd64"), "systemd-resolved") || !strings.Contains(Ubuntu.kernel("amd64"), "systemd-resolved") {
		t.Error("Ubuntu's systemd-resolved")
	}
}

// cmdlineScript is lines with /proc/cmdline as a file of cmdline in dir.
func cmdlineScript(t *testing.T, dir, cmdline string, lines []string) string {
	t.Helper()
	f := filepath.Join(dir, "cmdline")
	if err := os.WriteFile(f, []byte(cmdline+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Not this host's SELinux: a test that wants it makes the file.
	return strings.NewReplacer("/proc/cmdline", f, "/sys/fs/selinux/enforce", filepath.Join(dir, "enforce")).Replace(strings.Join(lines, "\n"))
}

func TestMountsScript(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	s := cmdlineScript(t, dir, "root=/dev/vda rw "+CmdlineMounts+"=vmchamp:/.vmchamp,vol0:/work,vol1:/home/max,bad quiet", mountsScript)
	s = strings.NewReplacer("mountpoint -q", "false", "mount -t virtiofs", "echo MOUNT", "mkdir -p", "echo MKDIR").Replace(s)
	out, err := exec.Command("sh", "-c", s).CombinedOutput()
	if err == nil {
		t.Error("a bad mount does not fail")
	}
	want := "MKDIR /.vmchamp\nMOUNT -o ro,nosuid,nodev vmchamp /.vmchamp\nMKDIR /work\nMOUNT -o rw vol0 /work\nMKDIR /home/max\nMOUNT -o rw vol1 /home/max\nvmchamp: bad mount bad\n"
	if got := string(out); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	s = cmdlineScript(t, dir, "root=/dev/vda", mountsScript)
	if out, err := exec.Command("sh", "-c", s).CombinedOutput(); err != nil || len(out) != 0 {
		t.Errorf("no mounts: %v %s", err, out)
	}

	// Under SELinux /work and home get contexts; one the policy refuses is left out.
	enforce := filepath.Join(dir, "enforce")
	if err := os.WriteFile(enforce, []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s = cmdlineScript(t, dir, CmdlineMounts+"=vmchamp:/.vmchamp,vol0:/work,vol1:/home/max,vol2:/data", mountsScript)
	s = strings.NewReplacer("mountpoint -q", "false", "mkdir -p", "true", "/sys/fs/selinux/enforce", enforce).Replace(s)
	fns := `mount() { shift 2; case "$*" in *container_file_t*) echo REFUSED "$@"; return 32 ;; esac; echo MOUNT "$@"; }` + "\n"
	out, err = exec.Command("sh", "-c", fns+s).CombinedOutput()
	if err != nil {
		t.Errorf("selinux mounts: %v", err)
	}
	want = "MOUNT -o ro,nosuid,nodev,context=" + SELinuxGuestBinContext + " vmchamp /.vmchamp\n" +
		"REFUSED -o rw,context=" + SELinuxWorkContext + " vol0 /work\nMOUNT -o rw vol0 /work\n" +
		"MOUNT -o rw,context=" + SELinuxHomeContext + " vol1 /home/max\nMOUNT -o rw vol2 /data\n"
	if got := string(out); got != want {
		t.Errorf("selinux mounts: got:\n%s\nwant:\n%s", got, want)
	}
}

func TestVMBootScript(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample max@host"
	s := cmdlineScript(t, dir, "root=/dev/vda "+CmdlineKey+"="+base64.StdEncoding.EncodeToString([]byte(key))+" "+CmdlineHost+"=my-proj quiet", VMBootScript("max"))
	s = strings.NewReplacer("/etc/", dir+"/etc/", `hostname "$n"`, "true", "command -v ssh-keygen", "false").Replace(s)
	if err := os.MkdirAll(filepath.Join(dir, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-c", s).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s\n%s", err, out, s)
	}
	for f, want := range map[string]string{
		"etc/ssh/authorized_keys/max": key + "\n",
		"etc/hostname":                "my-proj\n",
		"etc/vmchamp/hostname":        "my-proj\n",
		"etc/hosts":                   "127.0.1.1\tmy-proj\n",
	} {
		if b, err := os.ReadFile(filepath.Join(dir, f)); err != nil || string(b) != want {
			t.Errorf("%s: %q %v, want %q", f, b, err, want)
		}
	}
}

// vm-boot remakes an empty host key (a qemu killed early leaves one) and keeps a good one.
func TestVMBootScriptHostKey(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("no ssh-keygen")
	}
	dir := t.TempDir()
	s := cmdlineScript(t, dir, "root=/dev/vda quiet", VMBootScript("max"))
	s = strings.NewReplacer("/etc/", dir+"/etc/", "/sys/block/", dir+"/sys/block/").Replace(s) // no host key disk
	key := filepath.Join(dir, strings.TrimPrefix(hostKey, "/"))
	if err := os.MkdirAll(filepath.Dir(key), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pub := func() string {
		t.Helper()
		if out, err := exec.Command("sh", "-c", s).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		out, err := exec.Command("ssh-keygen", "-y", "-f", key).Output()
		if err != nil {
			t.Fatalf("no good host key after vm-boot: %v", err)
		}
		return string(out)
	}
	first := pub()
	if again := pub(); again != first {
		t.Errorf("vm-boot replaced a good host key")
	}
}

// VM-F3: vm-boot installs vmchamp's host key from the HostKeySerial disk
// (NUL-padded PEM) every boot; without the disk it keeps its own.
func TestVMBootScriptPinnedKey(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("no ssh-keygen")
	}
	dir := t.TempDir()
	s := cmdlineScript(t, dir, "root=/dev/vda quiet", VMBootScript("max"))
	s = strings.NewReplacer("/etc/", dir+"/etc/", "/sys/block/", dir+"/sys/block/", "hk=/dev/", "hk="+dir+"/dev/").Replace(s)
	key := filepath.Join(dir, strings.TrimPrefix(hostKey, "/"))
	for _, d := range []string{filepath.Dir(key), filepath.Join(dir, "sys/block/vda"), filepath.Join(dir, "sys/block/vdb"), filepath.Join(dir, "dev")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "sys/block/vda/serial"), []byte("vmchamp-root"), 0o644)
	os.WriteFile(filepath.Join(dir, "sys/block/vdb/serial"), []byte(HostKeySerial), 0o644)
	keygen := func(f string) string {
		t.Helper()
		os.Remove(f)
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", f).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		pub, _ := os.ReadFile(f + ".pub")
		return strings.Join(strings.Fields(string(pub))[:2], " ")
	}
	pinned := keygen(filepath.Join(dir, "pinned"))
	pem, _ := os.ReadFile(filepath.Join(dir, "pinned"))
	disk := make([]byte, 4096)
	copy(disk, pem)
	os.WriteFile(filepath.Join(dir, "dev/vdb"), disk, 0o600)
	boot := func() string {
		t.Helper()
		if out, err := exec.Command("sh", "-c", s).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		out, err := exec.Command("ssh-keygen", "-y", "-f", key).Output()
		if err != nil {
			t.Fatalf("no good host key after vm-boot: %v", err)
		}
		if fi, err := os.Stat(key); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("host key mode %v", fi)
		}
		return strings.Join(strings.Fields(string(out))[:2], " ")
	}
	if got := boot(); got != pinned {
		t.Fatalf("first boot: %s, want the pinned %s", got, pinned)
	}
	// Changed in the machine since: the next boot puts the pinned one back.
	keygen(key)
	if got := boot(); got != pinned {
		t.Fatalf("after a change: %s, want the pinned %s", got, pinned)
	}
	if pub, _ := os.ReadFile(key + ".pub"); !strings.HasPrefix(string(pub), pinned) {
		t.Errorf("the .pub %q", pub)
	}
	// No such disk: the machine's own key stays.
	os.Remove(filepath.Join(dir, "sys/block/vdb/serial"))
	own := keygen(key)
	if got := boot(); got != own {
		t.Errorf("without the disk: %s, want its own %s", got, own)
	}
}

func TestExt4Opts(t *testing.T) {
	if got := strings.Join(Debian.Ext4Opts(), " "); got != "-O ^orphan_file,^metadata_csum_seed" {
		t.Errorf("Debian: %s", got)
	}
}

// The VM units do nothing in a container; the network matches only the virtio NIC, not veths.
func TestVMUnitsVMOnly(t *testing.T) {
	for name, u := range map[string][]string{
		"vmchamp-boot": VMBootUnit, "vmchamp-growfs": VMGrowfsUnit,
		"vmchamp-mounts": mountsUnit, "vmchamp-ssh-vsock.socket": vsockSocket,
		"vmchamp-reclaimd": reclaimdUnit, "vmchamp-inoded": inodedUnit,
	} {
		if !slices.Contains(u, "ConditionVirtualization=vm") {
			t.Errorf("%s: not VM only", name)
		}
	}
	if !strings.Contains(strings.Join(networkd, "\n"), "'[Match]' 'Driver=virtio_net'") ||
		!strings.Contains(strings.Join(networkManager, "\n"), "'[match]' 'driver=virtio_net'") {
		t.Error("the network matches more than the virtio NIC")
	}
}

// Guest tool units run after vmchamp-mounts, only if the binary exists. A
// VM skips vmchamp-hostname (vmchamp-boot sets the hostname): it would wait
// for the shares before network-pre.target.
func TestGuestBinUnits(t *testing.T) {
	for name, u := range map[string]struct {
		unit, want []string
	}{
		"vmchamp-reclaimd": {reclaimdUnit, []string{"ConditionKernelCommandLine=vmchamp.reclaim",
			"ConditionPathExists=/sys/fs/cgroup/memory.reclaim", "ExecStart=/.vmchamp/vmchamp internal reclaimd"}},
		"vmchamp-inoded": {inodedUnit, []string{"ConditionKernelCommandLine=vmchamp.sharefiles",
			"ExecStart=/.vmchamp/vmchamp internal inoded"}},
	} {
		// systemd ignores a condition it does not know (it has no
		// ConditionPathIsExecutable).
		for _, want := range append(u.want, "After=vmchamp-mounts.service", "ConditionFileIsExecutable=/.vmchamp/vmchamp") {
			if !slices.Contains(u.unit, want) {
				t.Errorf("%s: no %s", name, want)
			}
		}
	}
	if guest.CmdlineShareFiles != CmdlineShareFiles {
		t.Errorf("guest reads %s, not %s", guest.CmdlineShareFiles, CmdlineShareFiles)
	}
	if got := strings.Join(hostnameDropIn, "\n"); got != "[Unit]\nConditionVirtualization=!vm" {
		t.Errorf("hostname drop-in:\n%s", got)
	}
}

// What ignores SIGTERM in a vm is killed by the machine's own systemd before
// vmchamp stop gives up and kills the machine (after 60 s, engine's
// vmStopTimeout); a container has the engine's own rules.
func TestStopTimeouts(t *testing.T) {
	p := &project.Project{Dir: "/p", Name: "p", User: "champ", UID: 1000, GID: 1000}
	for _, d := range slices.Concat(Distros, MoreDistros) {
		for _, vm := range []bool{false, true} {
			df, _ := BaseDockerfile(p, d, Host{Timezone: "Europe/Berlin", Locale: "de_DE.UTF-8"}, vm)
			for _, l := range stopTimeouts {
				if strings.Contains(df, l) != vm {
					t.Errorf("%s (vm %v): %q there: %v", d.Name, vm, l, !vm)
				}
			}
		}
	}
	sec := func(l string) int {
		m := regexp.MustCompile(`StopSec=(\d+)s'`).FindStringSubmatch(l)
		if m == nil {
			t.Fatalf("no time in %q", l)
		}
		n, _ := strconv.Atoi(m[1])
		return n
	}
	system, userUnit, userManager, session := sec(stopTimeouts[0]), sec(stopTimeouts[1]), sec(stopTimeouts[2]), sec(stopTimeouts[3])
	if userUnit >= userManager || max(system, session+userManager) > 50 {
		t.Errorf("services %d, user units %d, user manager %d, sessions %d", system, userUnit, userManager, session)
	}
}
