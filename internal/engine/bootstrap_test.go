package engine

import (
	"archive/tar"
	"bytes"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"

	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

func TestBuilderRev(t *testing.T) {
	base := currentBuilderInputs()
	rev := base.rev()
	if len(rev) != 12 || rev != BuilderRev() || rev != currentBuilderInputs().rev() {
		t.Fatalf("rev %q, BuilderRev %q", rev, BuilderRev())
	}
	if base.Kernel != builderKernels[runtime.GOARCH] {
		t.Fatal("kernel is not GOARCH's")
	}
	change := map[string]func(*builderInputs){
		"base":     func(in *builderInputs) { in.Base += "x" },
		"kernel":   func(in *builderInputs) { in.Kernel.SHA256 += "x" },
		"url":      func(in *builderInputs) { in.Kernel.URL += "x" },
		"script":   func(in *builderInputs) { in.Script += "\n" },
		"packages": func(in *builderInputs) { in.Packages = append(slices.Clone(in.Packages), "vim") },
		"initrd":   func(in *builderInputs) { in.InitrdModules = in.InitrdModules[1:] },
		"modules":  func(in *builderInputs) { in.Modules = in.Modules[1:] },
		"file":     func(in *builderInputs) { in.Files = slices.Clone(in.Files); in.Files[0].Text += "#" },
		"mode":     func(in *builderInputs) { in.Files = slices.Clone(in.Files); in.Files[0].Mode = 0o700 },
		"path":     func(in *builderInputs) { in.Files = slices.Clone(in.Files); in.Files[0].Path += "x" },
		"files":    func(in *builderInputs) { in.Files = in.Files[1:] },
	}
	seen := map[string]string{rev: "unchanged"}
	for name, f := range change {
		in := currentBuilderInputs()
		f(&in)
		r := in.rev()
		if other, ok := seen[r]; ok {
			t.Errorf("%s: rev %s, as %s", name, r, other)
		}
		seen[r] = name
	}
	// The shared units are in it.
	var texts string
	for _, f := range base.Files {
		texts += f.Text
	}
	for _, u := range [][]string{plan.VMBootUnit, plan.VMGrowfsUnit, plan.VMBootScript(builderUser)} {
		if !strings.Contains(texts, strings.Join(u, "\n")) {
			t.Errorf("not in the files: %q", u[0:2])
		}
	}
}

func TestBuilderNoArm64Yet(t *testing.T) {
	if p := builderKernels["arm64"]; p.URL != "" || p.SHA256 != "" {
		t.Fatal("arm64 is pinned: drop this test")
	}
	if p := builderKernels["amd64"]; len(p.SHA256) != 64 || !strings.HasPrefix(p.URL, "https://snapshot.debian.org/") {
		t.Fatalf("amd64 pin %+v", p)
	}
}

// fakeRootfs is an image with what docker export leaves too.
func fakeRootfs(t *testing.T) func() (io.ReadCloser, error) {
	t.Helper()
	reg := func(n, data string) tarEntry {
		return tarEntry{h: tar.Header{Name: n, Typeflag: tar.TypeReg, Mode: 0o644}, data: data}
	}
	l := layer(t, []tarEntry{
		{h: tar.Header{Name: "dev/", Typeflag: tar.TypeDir, Mode: 0o755}},
		reg("dev/console", ""), reg(".dockerenv", ""),
		{h: tar.Header{Name: "bin/", Typeflag: tar.TypeDir, Mode: 0o755}},
		{h: tar.Header{Name: "bin/sh", Typeflag: tar.TypeReg, Mode: 0o755, Uid: 0}, data: "SH"},
		{h: tar.Header{Name: "usr/bin/su", Typeflag: tar.TypeReg, Mode: 0o4755}, data: "SU"},
		{h: tar.Header{Name: "etc/passwd", Typeflag: tar.TypeReg, Mode: 0o644}, data: "root:x:0:0::/root:/bin/sh\n"},
	})
	img, err := mutate.AppendLayers(empty.Image, l)
	if err != nil {
		t.Fatal(err)
	}
	return func() (io.ReadCloser, error) { return Flatten(img), nil }
}

func TestBootstrapInitramfs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	deb := writeDeb(t, "data.tar", kernelTar(t, true))
	k, err := ExtractKernel(deb, dir, []string{"virtio_pci", "virtio_net", "virtio_blk", "ext4"})
	if err != nil {
		t.Fatal(err)
	}
	mods, err := debModules(deb, k)
	if err != nil {
		t.Fatal(err)
	}
	initBin := filepath.Join(dir, "vmchamp")
	os.WriteFile(initBin, []byte("ELF"), 0o755)
	var b bytes.Buffer
	if err := writeBootstrapInitramfs(&b, fakeRootfs(t), k.Version, mods, deb, initBin); err != nil {
		t.Fatal(err)
	}
	got := map[string]cpioEntry{}
	var names []string
	for _, e := range readCpio(t, b.Bytes()) {
		if _, dup := got[e.name]; dup {
			t.Errorf("%s twice", e.name)
		}
		got[e.name] = e
		names = append(names, e.name)
	}
	file := func(name string, mode uint32, data string) {
		t.Helper()
		e, ok := got[name]
		switch {
		case !ok:
			t.Errorf("no %s", name)
		case e.mode != cpioIFREG|mode:
			t.Errorf("%s: mode %o, want %o", name, e.mode, cpioIFREG|mode)
		case data != "" && e.data != data:
			t.Errorf("%s: %q, want %q", name, e.data, data)
		}
	}
	if _, ok := got[".dockerenv"]; ok {
		t.Error(".dockerenv kept")
	}
	if c := got["dev/console"]; c.mode != cpioIFCHR|0o600 || c.rmaj != 5 || c.rmin != 1 {
		t.Errorf("dev/console %+v", c)
	}
	file("bin/sh", 0o755, "SH")
	file("usr/bin/su", 0o4755, "SU")
	debData, _ := os.ReadFile(deb.Name())
	file("kernel.deb", 0o644, string(debData))
	file("kernel.version", 0o644, "6.1-cloud\n")
	file("bootstrap.sh", 0o755, bootstrapScript)
	file("init", 0o755, "ELF")
	// deps first, as the .deb has them (compressed); virtio_pci and ext4 are builtin
	file("lib/vmchamp-modules/order", 0o644, "/lib/vmchamp-modules/failover.ko.xz\n/lib/vmchamp-modules/net_failover.ko.xz\n"+
		"/lib/vmchamp-modules/virtio_net.ko.xz\n/lib/vmchamp-modules/virtio_blk.ko.xz\n")
	for _, m := range []string{"failover", "net_failover", "virtio_net", "virtio_blk"} {
		e := got["lib/vmchamp-modules/"+m+".ko.xz"]
		if !strings.HasPrefix(e.data, "\xfd7zXZ") {
			t.Errorf("%s: not the .deb's .ko.xz", m)
		}
	}
	file("vmchamp-root/usr/local/sbin/vmchamp-mkdisk", 0o755, mkdiskScript)
	file("vmchamp-root/etc/sudoers.d/vmchamp", 0o440, "")
	file("vmchamp-root/etc/ssh/sshd_config.d/00-vmchamp.conf", 0o644, sshdConfig)
	file("vmchamp-root"+plan.VMBootPath, 0o755, "")
	file("vmchamp-root/etc/systemd/system/vmchamp-boot.service", 0o644, strings.Join(plan.VMBootUnit, "\n")+"\n")
	if names[len(names)-1] != "init" {
		t.Errorf("last entry %s", names[len(names)-1])
	}
}

func TestDebModulesMissing(t *testing.T) {
	t.Parallel()
	deb := writeDeb(t, "data.tar", kernelTar(t, false))
	k, err := ExtractKernel(deb, t.TempDir(), []string{"virtio_blk"})
	if err != nil {
		t.Fatal(err)
	}
	k.Modules = append(k.Modules, Module{Name: "nope", Path: "kernel/nope.ko"})
	if _, err := debModules(deb, k); err == nil || !strings.Contains(err.Error(), "nope.ko") {
		t.Fatalf("err %v", err)
	}
}

func TestBootstrapScript(t *testing.T) {
	t.Parallel()
	s := bootstrapScript
	for _, want := range []string{
		"exit 101\\n' > /usr/sbin/policy-rc.d",
		"apt-get -q -y install --no-install-recommends systemd systemd-sysv systemd-resolved udev dbus openssh-server sudo ca-certificates docker.io docker-cli containerd e2fsprogs initramfs-tools zstd kmod iproute2 tar policycoreutils\n",
		"dpkg -i /kernel.deb",
		"cp -a /vmchamp-root/. /",
		"useradd -m -s /bin/bash -G docker,sudo vmchamp",
		"systemctl enable systemd-networkd systemd-resolved ssh docker containerd vmchamp-boot vmchamp-growfs",
		"systemctl set-default multi-user.target",
		"rm -f /etc/ssh/ssh_host_*\nssh-keygen -A\nmkdir -p /run/sshd\nsshd -t\nrm -f /etc/ssh/ssh_host_*\n",
		"/sys/block/vd*",
		"$(disk vmchamp-root)", "$(disk vmchamp-out)",
		"cp -ax / /mnt",
		"/mnt/usr/sbin/policy-rc.d",
		"ln -s ../run/systemd/resolve/stub-resolv.conf /mnt/etc/resolv.conf",
		": > /mnt/etc/machine-id",
		"rm -f /mnt/var/lib/dbus/machine-id",
		`tar -cf "$OUT" -C /mnt/boot "vmlinuz-$V" "initrd.img-$V"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("bootstrap.sh lacks %q", want)
		}
	}
	// resolv.conf: the plain one back after apt, the stub only in the target
	if i, j := strings.Index(s, "packages installed"), strings.Index(s, "cp /run/resolv.conf /etc/resolv.conf"); j < i {
		t.Error("resolv.conf not restored after apt")
	}
	if strings.Count(s, "stub-resolv.conf") != 1 {
		t.Error("the stub outside the target")
	}
	if strings.Index(s, "dpkg -i") < strings.Index(s, "apt-get -q -y install") {
		t.Error("the kernel before its deps")
	}
	if strings.Index(s, "useradd") < strings.Index(s, "docker.io") {
		t.Error("useradd before group docker exists")
	}
	for name, text := range map[string]string{"bootstrap.sh": bootstrapScript, "vmchamp-mkdisk": mkdiskScript, "vm-boot": lines(plan.VMBootScript(builderUser)...)} {
		out, err := exec.Command("sh", "-n", "-c", text).CombinedOutput()
		if err != nil {
			t.Errorf("%s: sh -n: %v %s", name, err, out)
		}
	}
}

func TestBuilderFiles(t *testing.T) {
	fs := map[string]builderFile{}
	for _, f := range builderFiles() {
		if !strings.HasPrefix(f.Path, "/") || !strings.HasSuffix(f.Text, "\n") {
			t.Errorf("%s: bad path or no final newline", f.Path)
		}
		if _, dup := fs[f.Path]; dup {
			t.Errorf("%s twice", f.Path)
		}
		fs[f.Path] = f
	}
	sshd := fs["/etc/ssh/sshd_config.d/00-vmchamp.conf"].Text
	for _, l := range []string{"PasswordAuthentication no", "KbdInteractiveAuthentication no", "PermitRootLogin no",
		"AllowTcpForwarding local", "AllowStreamLocalForwarding local", "UseDNS no", "PerSourcePenalties no",
		"AllowUsers vmchamp", "AuthorizedKeysFile /etc/ssh/authorized_keys/%u", "HostKey /etc/ssh/ssh_host_ed25519_key"} {
		if !strings.Contains(sshd, l+"\n") {
			t.Errorf("sshd drop-in lacks %q", l)
		}
	}
	// VMBootScript writes the key where sshd looks for it.
	if !strings.Contains(fs[plan.VMBootPath].Text, `/etc/ssh/authorized_keys/$u`) || !strings.Contains(fs[plan.VMBootPath].Text, "u='vmchamp'") {
		t.Error("vm-boot is not for vmchamp's authorized_keys")
	}
	if n := fs["/etc/systemd/network/10-vmchamp.network"].Text; !strings.Contains(n, "[Match]\nDriver=virtio_net\n") {
		t.Errorf("network %q", n)
	}
	data := fs["/etc/systemd/system/vmchamp-builder-data.service"].Text
	for _, l := range []string{`BindsTo=dev-disk-by\x2did-virtio\x2dvmchamp\x2ddata.device`, `Before=var-lib-vmchamp\x2dbuilder.mount`,
		"blkid /dev/disk/by-id/virtio-vmchamp-data || mkfs.ext4"} {
		if !strings.Contains(data, l) {
			t.Errorf("data unit lacks %q", l)
		}
	}
	if !strings.Contains(fs["/etc/fstab"].Text, "/dev/disk/by-id/virtio-vmchamp-data /var/lib/vmchamp-builder ext4 defaults,x-systemd.requires=vmchamp-builder-data.service") {
		t.Error("fstab")
	}
	if fs["/etc/docker/daemon.json"].Text != `{"data-root": "/var/lib/vmchamp-builder/docker"}`+"\n" {
		t.Error("daemon.json")
	}
	if fs["/etc/sudoers.d/vmchamp"].Mode != 0o440 || fs[mkdiskPath].Mode != 0o755 {
		t.Error("modes")
	}
}

// TestMkdisk runs vmchamp-mkdisk with a stub mkfs.ext4 that records its args and tree.
func TestMkdisk(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the builder disk needs GNU tar (--xattrs-include) and mkfs.ext4: Linux host")
	}
	t.Parallel()
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("no tar")
	}
	dir := t.TempDir()
	bin, tmp, out := filepath.Join(dir, "bin"), filepath.Join(dir, "tmp"), filepath.Join(dir, "out", "m1")
	os.MkdirAll(bin, 0o755)
	os.MkdirAll(tmp, 0o755)
	script := filepath.Join(dir, "mkdisk")
	writeExe(t, script, []byte(mkdiskScript))
	// args, then the tree (-d) as "find" lists it, then the image
	writeExe(t, filepath.Join(bin, "mkfs.ext4"), []byte(`#!/bin/sh
echo "$@" > "$MKFS_LOG"
while [ $# -gt 2 ]; do [ "$1" = -d ] && d=$2; shift; done
(cd "$d" && find . | sort; cat etc/resolv.conf etc/hosts; readlink etc/resolv.conf; wc -c < etc/machine-id) >> "$MKFS_LOG"
echo IMAGE > "$1"
`))
	// setfiles records its args (and that /etc/hosts, written by mkdisk,
	// is there to label); SETFILES_FAIL makes it fail.
	setfilesLog := filepath.Join(dir, "setfiles.log")
	writeExe(t, filepath.Join(bin, "setfiles"), []byte(`#!/bin/sh
echo "$@" > "$SETFILES_LOG"
[ -f "$4/etc/hosts" ] && echo hosts >> "$SETFILES_LOG"
[ -z "$SETFILES_FAIL" ] || { echo "warning: file_contexts.bin"; echo SETFILES FAILED >&2; exit 1; }
echo "warning: file_contexts.bin" >&2
`))
	setfilesFail := ""
	rootfs := makeTar(t, []tarEntry{
		{h: tar.Header{Name: ".dockerenv", Typeflag: tar.TypeReg, Mode: 0o755}},
		{h: tar.Header{Name: "etc/", Typeflag: tar.TypeDir, Mode: 0o755}},
		{h: tar.Header{Name: "etc/hostname", Typeflag: tar.TypeReg, Mode: 0o644}, data: "abc123\n"},
		{h: tar.Header{Name: "etc/machine-id", Typeflag: tar.TypeReg, Mode: 0o444}, data: "0123456789abcdef\n"},
		{h: tar.Header{Name: "etc/resolv.conf", Typeflag: tar.TypeReg, Mode: 0o644}, data: "nameserver 8.8.8.8\n"},
		{h: tar.Header{Name: "etc/hosts", Typeflag: tar.TypeReg, Mode: 0o644}, data: "172.17.0.2 abc123\n"},
		{h: tar.Header{Name: "boot/vmchamp/", Typeflag: tar.TypeDir, Mode: 0o755}},
		{h: tar.Header{Name: "boot/vmchamp/vmlinuz", Typeflag: tar.TypeReg, Mode: 0o644}, data: "KERNEL"},
		{h: tar.Header{Name: "boot/vmchamp/initrd", Typeflag: tar.TypeReg, Mode: 0o644}, data: "INITRD"},
	})
	run := func(resolved string, args ...string) (string, error) {
		log := filepath.Join(dir, "mkfs.log")
		os.Remove(log)
		cmd := exec.Command("sh", append([]string{script}, args...)...)
		cmd.Stdin = bytes.NewReader(rootfs)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "VMCHAMP_MKDISK_TMP="+tmp, "MKFS_LOG="+log,
			"SETFILES_LOG="+setfilesLog, "SETFILES_FAIL="+setfilesFail)
		if b, err := cmd.CombinedOutput(); err != nil {
			return string(b), err
		}
		b, _ := os.ReadFile(log)
		return string(b), nil
	}
	if out, err := run("", "8G"); err == nil || !strings.Contains(out, "usage") {
		t.Fatalf("no usage: %v %s", err, out)
	}
	log, err := run("1", "8G", "-O ^orphan_file,^metadata_csum_seed", out, "1")
	if err != nil {
		t.Fatalf("%v: %s", err, log)
	}
	args, tree, _ := strings.Cut(log, "\n")
	if !strings.HasPrefix(args, "-q -F -L root -E resize=268435456 -O ^orphan_file,^metadata_csum_seed -d ") || !strings.HasSuffix(args, "/root.raw 8G") {
		t.Errorf("mkfs args %q", args)
	}
	for _, bad := range []string{"./.dockerenv", "./etc/hostname"} {
		if strings.Contains(tree, bad+"\n") {
			t.Errorf("%s left", bad)
		}
	}
	if !strings.Contains(tree, "127.0.0.1\tlocalhost\n::1\tlocalhost ip6-localhost ip6-loopback\n../run/systemd/resolve/stub-resolv.conf\n0\n") {
		t.Errorf("patched files:\n%s", tree)
	}
	for f, want := range map[string]string{"vmlinuz": "KERNEL", "initrd": "INITRD", "root.raw": "IMAGE\n"} {
		if b, _ := os.ReadFile(filepath.Join(out, f)); string(b) != want {
			t.Errorf("%s: %q", f, b)
		}
	}
	if ents, _ := os.ReadDir(tmp); len(ents) != 0 {
		t.Errorf("work dir left: %v", ents)
	}
	log, err = run("0", "8G", "", out, "0")
	if err != nil {
		t.Fatalf("%v: %s", err, log)
	}
	if !strings.Contains(log, "nameserver 10.0.2.1\n") {
		t.Errorf("no plain resolv.conf:\n%s", log)
	}
	if _, err := os.Stat(setfilesLog); err == nil {
		t.Error("setfiles ran on a root without SELinux")
	}

	// An SELinux root is labeled by its policy's file_contexts, after
	// mkdisk's own files; setfiles' warnings only show when it fails.
	selinux := func(config string) []byte {
		return makeTar(t, []tarEntry{
			{h: tar.Header{Name: "etc/", Typeflag: tar.TypeDir, Mode: 0o755}},
			{h: tar.Header{Name: "etc/selinux/", Typeflag: tar.TypeDir, Mode: 0o755}},
			{h: tar.Header{Name: "etc/selinux/config", Typeflag: tar.TypeReg, Mode: 0o644}, data: config},
			{h: tar.Header{Name: "etc/selinux/targeted/contexts/files/file_contexts", Typeflag: tar.TypeReg, Mode: 0o644}, data: "/.* system_u:object_r:default_t:s0\n"},
			{h: tar.Header{Name: "boot/vmchamp/vmlinuz", Typeflag: tar.TypeReg, Mode: 0o644}, data: "KERNEL"},
			{h: tar.Header{Name: "boot/vmchamp/initrd", Typeflag: tar.TypeReg, Mode: 0o644}, data: "INITRD"},
		})
	}
	rootfs = selinux("# x\nSELINUX=enforcing\nSELINUXTYPE=targeted\n")
	cmd := exec.Command("sh", script, "8G", "", out, "1")
	cmd.Stdin = bytes.NewReader(rootfs)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "VMCHAMP_MKDISK_TMP="+tmp, "MKFS_LOG="+filepath.Join(dir, "mkfs.log"), "SETFILES_LOG="+setfilesLog)
	if b, err := cmd.CombinedOutput(); err != nil || strings.Contains(string(b), "warning") {
		t.Fatalf("selinux: %v: %s", err, b)
	}
	b, _ := os.ReadFile(setfilesLog)
	f := strings.Fields(string(b))
	if len(f) != 5 || f[0] != "-r" || !strings.HasSuffix(f[1], "/root") || f[2] != f[1]+"/etc/selinux/targeted/contexts/files/file_contexts" || f[3] != f[1] || f[4] != "hosts" {
		t.Errorf("setfiles args: %q", b)
	}
	setfilesFail = "1"
	if log, err := run("1", "8G", "", out, "1"); err == nil || !strings.Contains(log, "SETFILES FAILED") || !strings.Contains(log, "warning") {
		t.Errorf("a failing setfiles: %v %s", err, log)
	}
	setfilesFail = ""
	os.Remove(setfilesLog)
	rootfs = selinux("SELINUX=disabled\nSELINUXTYPE=targeted\n")
	if log, err := run("1", "8G", "", out, "1"); err != nil {
		t.Fatalf("%v: %s", err, log)
	}
	if _, err := os.Stat(setfilesLog); err == nil {
		t.Error("setfiles ran with SELinux disabled")
	}
}

func TestParseInitNet(t *testing.T) {
	n, err := parseInitNet("console=ttyS0 rdinit=/init vmchamp.dns=10.0.2.1 vmchamp.gw=10.0.2.1 vmchamp.ip=10.0.2.15/24 quiet\n")
	if err != nil {
		t.Fatal(err)
	}
	if n.IP.String() != "10.0.2.15/24" || n.GW.String() != "10.0.2.1" || n.DNS.String() != "10.0.2.1" {
		t.Fatalf("%+v", n)
	}
	if n, err := parseInitNet("vmchamp.ip=10.0.2.15/24 vmchamp.gw=10.0.2.1"); err != nil || n.DNS.IsValid() {
		t.Fatalf("no dns: %+v %v", n, err)
	}
	for _, bad := range []string{
		"", "vmchamp.gw=10.0.2.1", "vmchamp.ip=10.0.2.15 vmchamp.gw=10.0.2.1", "vmchamp.ip=10.0.2.15/24",
		"vmchamp.ip=10.0.2.15/24 vmchamp.gw=10.0.3.1", "vmchamp.ip=10.0.2.15/24 vmchamp.gw=x",
		"vmchamp.ip=10.0.2.15/24 vmchamp.gw=10.0.2.1 vmchamp.dns=::1", "vmchamp.ip=fd00::2/64 vmchamp.gw=fd00::1",
	} {
		if _, err := parseInitNet(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	// The bootstrap's own cmdline parses.
	c, err := bootstrapCmdline(netd.Network{Subnet: netip.MustParsePrefix("10.0.3.0/24")})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := parseInitNet(c); err != nil || n.IP.String() != "10.0.3.15/24" || n.GW.String() != "10.0.3.1" || n.DNS.String() != "10.0.3.1" || !strings.Contains(c, "rdinit=/init") {
		t.Fatalf("%q: %+v %v", c, n, err)
	}
}

func TestIsInit(t *testing.T) {
	if IsInit() {
		t.Fatal("a test is no PID 1")
	}
}

func TestBootstrapRC(t *testing.T) {
	for in, want := range map[string]int{
		"[init 31.32s] VMCHAMP-BOOTSTRAP-RC=0\r\n[ 33.3] reboot: Power down\n": 0,
		"VMCHAMP-BOOTSTRAP-RC=1\nVMCHAMP-BOOTSTRAP-RC=100":                     100,
		// The poweroff's kernel messages in the middle of the line.
		"[bootstrap 154s] done\r\n[init 155.01s] VMCHAMP-BOOTST[  155.031234] reboot: Power down\r\nRAP-RC=0\r\n":                                            0,
		"[init 9.10s] VMCHAMP-BOOTSTRAP-RC=1[    9.120001] ACPI: PM: Preparing to enter system sleep state S5\r\n[    9.130002] reboot: Power down\r\n7\r\n": 17,
	} {
		if rc, ok := bootstrapRC([]byte(in)); !ok || rc != want {
			t.Errorf("%q: %d %v", in, rc, ok)
		}
	}
	for _, in := range []string{"", "kernel panic\n", "VMCHAMP-BOOTSTRAP-RC=\n"} {
		if _, ok := bootstrapRC([]byte(in)); ok {
			t.Errorf("%q: ok", in)
		}
	}
}

// The rc at the out disk's end counts, whatever the console lost; without
// one (zeros: the init did not get to it), the console's.
func TestBootstrapResult(t *testing.T) {
	dir := t.TempDir()
	lost := []byte("[init 155.01s] VMCHAMP-BOOTSTR[  155.031234] reboot: Power down\r\n")
	disk := func(rec []byte) string {
		p := filepath.Join(dir, "out.raw")
		b := make([]byte, 1<<20)
		copy(b, "a tar of the kernel and initrd")
		copy(b[len(b)-bootstrapRCSize:], rec)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, c := range []struct {
		rec     []byte
		console []byte
		rc      int
		ok      bool
	}{
		{bootstrapRCRecord(0), lost, 0, true},
		{bootstrapRCRecord(3), []byte("VMCHAMP-BOOTSTRAP-RC=0\n"), 3, true},
		{nil, []byte("VMCHAMP-BOOTSTRAP-RC=5\n"), 5, true},
		{nil, lost, 0, false},
		{[]byte("VMCHAMP-BOOTSTRAP-RC=x\n"), lost, 0, false},
		{[]byte("VMCHAMP-BOOTSTRAP-RC=1"), lost, 0, false}, // no newline: cut
	} {
		if rc, ok := bootstrapResult(disk(c.rec), c.console); rc != c.rc || ok != c.ok {
			t.Errorf("%q, %q: %d %v, want %d %v", c.rec, c.console, rc, ok, c.rc, c.ok)
		}
	}
	if rc, ok := bootstrapResult(filepath.Join(dir, "none"), []byte("VMCHAMP-BOOTSTRAP-RC=2\n")); rc != 2 || !ok {
		t.Errorf("no out disk: %d %v", rc, ok)
	}
	if rc, ok := parseBootstrapRCRecord(bootstrapRCRecord(127)); rc != 127 || !ok || len(bootstrapRCRecord(127)) != bootstrapRCSize {
		t.Errorf("record of 127: %d %v", rc, ok)
	}
}

func TestExtractBoot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tb := makeTar(t, []tarEntry{
		{h: tar.Header{Name: "vmlinuz-6.1", Typeflag: tar.TypeReg, Mode: 0o644}, data: "K"},
		{h: tar.Header{Name: "initrd.img-6.1", Typeflag: tar.TypeReg, Mode: 0o644}, data: "I"},
	})
	out := filepath.Join(dir, "out.raw")
	os.WriteFile(out, append(tb, make([]byte, 1<<16)...), 0o644)
	if err := extractBoot(out, "6.1", dir); err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]string{"vmlinuz": "K", "initrd": "I"} {
		if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != want {
			t.Errorf("%s: %q", f, b)
		}
	}
	if err := extractBoot(out, "6.2", dir); err == nil || !strings.Contains(err.Error(), "no initrd.img-6.2, vmlinuz-6.2") {
		t.Errorf("err %v", err)
	}
	os.WriteFile(out, make([]byte, 1<<16), 0o644) // the script failed before tar
	if err := extractBoot(out, "6.1", dir); err == nil {
		t.Error("zeros: no error")
	}
}

func TestConsoleTail(t *testing.T) {
	p := filepath.Join(t.TempDir(), "console.log")
	tail := &consoleTail{path: p}
	var log bytes.Buffer
	tail.progress(&log) // no file yet
	os.WriteFile(p, []byte("[ 1.0] kernel\n[bootstrap 0s] root /dev/vda\r\n[bootstrap 3"), 0o644)
	tail.progress(&log)
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("0s] packages installed\nnoise\n")
	f.Close()
	tail.progress(&log)
	if got := log.String(); got != "bootstrap VM: root /dev/vda\nbootstrap VM: packages installed\n" {
		t.Fatalf("%q", got)
	}
}

func TestInitBinaryStatic(t *testing.T) {
	p, err := initBinary()
	if err != nil {
		// go test may link the test binary dynamically (cgo); on another
		// OS than Linux it has no linux build inside (build.sh embeds one).
		if !strings.Contains(err.Error(), "CGO_ENABLED=0") && !strings.Contains(err.Error(), "build.sh embeds one") {
			t.Fatal(err)
		}
		t.Log(err)
		return
	}
	if p == "" {
		t.Fatal("no path")
	}
}

func TestPruneBuilderRevs(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"aaaaaaaaaaaa/root.raw", "bbbbbbbbbbbb/root.raw", "cccccccccccc/root.raw", "dddddddddddd.tmp/root.raw", "notarev/x", "data.raw", "netd.log"} {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(p)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, p), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if freed := pruneBuilderRevs(dir, "aaaaaaaaaaaa", "cccccccccccc"); freed <= 0 {
		t.Errorf("freed %d", freed)
	}
	var left []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		left = append(left, e.Name())
	}
	want := []string{"aaaaaaaaaaaa", "cccccccccccc", "data.raw", "netd.log", "notarev"}
	if !slices.Equal(left, want) {
		t.Errorf("left %q, want %q", left, want)
	}
}

// A rev another vmchamp uses (useBuilderRev) stays, its .tmp too; once let go, the next
// prune takes it with its lock. A free rev's lock goes with its image.
func TestPruneBuilderRevsInUse(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"aaaaaaaaaaaa/root.raw", "bbbbbbbbbbbb/root.raw", "bbbbbbbbbbbb.tmp/x", "cccccccccccc/root.raw"} {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(p)), 0o755)
		os.WriteFile(filepath.Join(dir, p), []byte("x"), 0o644)
	}
	release, err := useBuilderRev(dir, "bbbbbbbbbbbb")
	if err != nil {
		t.Fatal(err)
	}
	// A lock left of a run that ended, its image gone.
	os.WriteFile(filepath.Join(dir, "dddddddddddd.lock"), nil, 0o644)
	if freed := pruneBuilderRevs(dir, "aaaaaaaaaaaa", ""); freed <= 0 {
		t.Errorf("freed %d", freed)
	}
	names := func() []string {
		var left []string
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			left = append(left, e.Name())
		}
		return left
	}
	if left, want := names(), []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb", "bbbbbbbbbbbb.lock", "bbbbbbbbbbbb.tmp"}; !slices.Equal(left, want) {
		t.Errorf("in use: left %q, want %q", left, want)
	}
	release()
	pruneBuilderRevs(dir, "aaaaaaaaaaaa", "")
	if left, want := names(), []string{"aaaaaaaaaaaa"}; !slices.Equal(left, want) {
		t.Errorf("let go: left %q, want %q", left, want)
	}
	// One that took the lock as the prune removed it holds the new one.
	release, err = useBuilderRev(dir, "aaaaaaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, ok := tryLockVersion(dir, "aaaaaaaaaaaa"); ok {
		t.Error("a used rev's lock taken")
	}
}

// isHexID is the one test of a rev or a vm assets version's id.
func TestIsHexID(t *testing.T) {
	if !isHexID(BuilderRev()) || !isHexID("0123456789ab") {
		t.Error("a rev not taken")
	}
	for _, s := range []string{"", "0123456789a", "0123456789abc", "0123456789AB", "0123456789ag", "notarev.tmp"} {
		if isHexID(s) {
			t.Errorf("%q taken", s)
		}
	}
}

// The builder is made anew past builderMaxAge, by its built file or,
// without one, its kernel's time; not within builderRetry of a failed try.
func TestBuilderDue(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	stamp := func(t time.Time) []byte { return []byte(t.Format(time.RFC3339) + "\n") }
	img := builderImageIn(t.TempDir(), "aaaaaaaaaaaa")
	d := filepath.Dir(img.Root)
	os.MkdirAll(d, 0o755)
	if _, due := builderDue(img, now); due {
		t.Error("due without a kernel or built file")
	}
	os.WriteFile(img.Kernel, nil, 0o644)
	old := now.Add(-builderMaxAge - time.Hour)
	os.Chtimes(img.Kernel, old, old)
	if built, due := builderDue(img, now); !due || !built.Equal(old) {
		t.Errorf("kernel's time: %v %v", built, due)
	}
	os.WriteFile(filepath.Join(d, builderBuiltFile), stamp(now.Add(-time.Hour)), 0o644)
	if _, due := builderDue(img, now); due {
		t.Error("due an hour after it was built")
	}
	os.WriteFile(filepath.Join(d, builderBuiltFile), stamp(old), 0o644)
	if _, due := builderDue(img, now); !due {
		t.Error("not due past builderMaxAge")
	}
	os.WriteFile(filepath.Join(d, builderTriedFile), stamp(now.Add(-time.Hour)), 0o644)
	if _, due := builderDue(img, now); due {
		t.Error("due an hour after a failed try")
	}
	os.WriteFile(filepath.Join(d, builderTriedFile), stamp(now.Add(-builderRetry-time.Hour)), 0o644)
	if _, due := builderDue(img, now); !due {
		t.Error("not due a day after a failed try")
	}
}
