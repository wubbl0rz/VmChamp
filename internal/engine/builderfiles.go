package engine

import (
	"io/fs"
	"path"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// The builder's root disk: what bootstrapScript installs and the files it
// copies in. All of it goes into BuilderRev.

// builderUser logs in to the builder over ssh, in groups docker and sudo.
const builderUser = "vmchamp"

// builderPackages are installed from Debian stable (security updates
// included): the pins are the inputs, not the outputs.
var builderPackages = []string{
	"systemd", "systemd-sysv", "systemd-resolved", "udev", "dbus", "openssh-server", "sudo", "ca-certificates",
	"docker.io", "docker-cli", "containerd", "e2fsprogs", "initramfs-tools", "zstd", "kmod", "iproute2", "tar",
	// setfiles, for vmchamp-mkdisk: labels an SELinux distro's disk.
	"policycoreutils",
}

// builderInitrdModules go into the builder's own initrd (MODULES=list).
var builderInitrdModules = []string{
	"virtio_pci", "virtio_blk", "virtio_net", "virtio_console", "ext4", "virtiofs", "vsock", "vmw_vsock_virtio_transport",
}

// The builder's data disk (by its virtio serial), formatted on first boot.
const (
	builderDataSerial = "vmchamp-data"
	builderDataDir    = "/var/lib/vmchamp-builder"
)

// builderStage is where the initramfs keeps builderFiles until the
// packages are in; bootstrapScript then copies it over /.
const builderStage = "/vmchamp-root"

// builderFile is a file of the builder's root.
type builderFile struct {
	Path string
	Mode fs.FileMode
	Text string
}

func lines(ls ...string) string { return strings.Join(ls, "\n") + "\n" }

// mkdiskPath is vmchamp-mkdisk in the builder: SIZE EXT4OPTS OUTDIR
// RESOLVED, as root, the rootfs tar on stdin; OUTDIR gets root.raw,
// vmlinuz and initrd. RESOLVED 1 makes resolv.conf resolved's stub.
const mkdiskPath = "/usr/local/sbin/vmchamp-mkdisk"

// mkdiskScript makes a vm machine's disk from the rootfs tar on stdin
// (plan §10.3), as root: vmchamp-mkdisk SIZE EXT4OPTS OUTDIR RESOLVED.
// OUTDIR gets root.raw, vmlinuz and initrd; RESOLVED=1 makes resolv.conf
// resolved's stub, else a file naming netd's DNS. EXT4OPTS are split on
// spaces, as "-O ^orphan_file,^metadata_csum_seed". The work dir is on
// the data disk (VMCHAMP_MKDISK_TMP: elsewhere, for the tests).
var mkdiskScript = lines(
	`#!/bin/sh`,
	`# vmchamp-mkdisk SIZE EXT4OPTS OUTDIR RESOLVED < rootfs.tar`,
	`set -eu`,
	`[ $# -eq 4 ] || { echo "usage: vmchamp-mkdisk SIZE EXT4OPTS OUTDIR RESOLVED < rootfs.tar" >&2; exit 2; }`,
	`size=$1 opts=$2 out=$3 resolved=$4`,
	`tmp=$(mktemp -d "${VMCHAMP_MKDISK_TMP:-`+builderDataDir+`}/mkdisk.XXXXXX")`,
	`trap 'rm -rf "$tmp"' EXIT`,
	`r=$tmp/root`,
	`mkdir "$r"`,
	`tar -xpf - --xattrs --xattrs-include='*' --numeric-owner -C "$r"`,
	`rm -f "$r/.dockerenv" "$r/etc/hostname" "$r/etc/resolv.conf"`,
	`mkdir -p "$r/etc"`,
	`rm -f "$r/etc/machine-id"`,
	`: > "$r/etc/machine-id"`,
	`chmod 444 "$r/etc/machine-id"`,
	`if [ "$resolved" = 1 ]; then ln -s ../run/systemd/resolve/stub-resolv.conf "$r/etc/resolv.conf"; else echo "nameserver `+netd.Default.Gateway().String()+`" > "$r/etc/resolv.conf"; fi`,
	`printf '127.0.0.1\tlocalhost\n::1\tlocalhost ip6-localhost ip6-loopback\n' > "$r/etc/hosts"`,
	`mkdir -p "$out"`,
	`cp "$r`+plan.VMKernel+`" "$out/vmlinuz"`,
	`cp "$r`+plan.VMInitrd+`" "$out/initrd"`,
	`# SELinux: an image's layers carry no labels; the root gets its policy's`,
	`# (mkfs -d keeps the xattrs). setfiles may warn that its libselinux cannot`,
	`# read the image's compiled file_contexts.bin and reads the text instead:`,
	`# its output only if it fails.`,
	`se=$(sed -n 's/^SELINUX=//p' "$r/etc/selinux/config" 2>/dev/null | tail -n 1)`,
	`st=$(sed -n 's/^SELINUXTYPE=//p' "$r/etc/selinux/config" 2>/dev/null | tail -n 1)`,
	`fc=$r/etc/selinux/$st/contexts/files/file_contexts`,
	`if [ -n "$se" ] && [ "$se" != disabled ] && [ -n "$st" ] && [ -f "$fc" ]; then`,
	`  setfiles -r "$r" "$fc" "$r" > "$tmp/setfiles.log" 2>&1 || { cat "$tmp/setfiles.log" >&2; exit 1; }`,
	`fi`,
	`set -f`,
	`# resize: room to grow online to 1 TiB (4 KiB blocks)`,
	`mkfs.ext4 -q -F -L root -E resize=268435456 $opts -d "$r" "$tmp/root.raw" "$size"`,
	`set +f`,
	`cp --sparse=always "$tmp/root.raw" "$out/root.raw.part"`,
	`mv "$out/root.raw.part" "$out/root.raw"`,
)

// sshdConfig sorts first in sshd_config.d: the first value counts. In a
// VM all connections come from netd's one address, so no
// PerSourcePenalties; the host key is vmchamp-boot's.
var sshdConfig = lines(
	"PasswordAuthentication no",
	"KbdInteractiveAuthentication no",
	"PermitRootLogin no",
	"AllowUsers "+builderUser,
	"AuthorizedKeysFile /etc/ssh/authorized_keys/%u",
	"HostKey /etc/ssh/ssh_host_ed25519_key",
	"AllowTcpForwarding local",
	"AllowStreamLocalForwarding local",
	"UseDNS no",
	"PerSourcePenalties no",
)

// builderDataUnit formats the data disk if blkid finds nothing on it.
var builderDataUnit = lines(
	"[Unit]",
	"Description=vmchamp: format the builder's data disk if blank",
	"DefaultDependencies=no",
	`BindsTo=dev-disk-by\x2did-virtio\x2d`+strings.ReplaceAll(builderDataSerial, "-", `\x2d`)+`.device`,
	`After=dev-disk-by\x2did-virtio\x2d`+strings.ReplaceAll(builderDataSerial, "-", `\x2d`)+`.device`,
	// Before its fsck too: one that opens the disk meanwhile fails mkfs.
	`Before=var-lib-vmchamp\x2dbuilder.mount systemd-fsck@dev-disk-by\x2did-virtio\x2d`+strings.ReplaceAll(builderDataSerial, "-", `\x2d`)+`.service`,
	"[Service]",
	"Type=oneshot",
	"RemainAfterExit=yes",
	"ExecStart=/bin/sh -c 'blkid /dev/disk/by-id/virtio-"+builderDataSerial+" || mkfs.ext4 -q -L vmchamp-data /dev/disk/by-id/virtio-"+builderDataSerial+"'",
)

// builderFiles are the builder's own files, staged under builderStage.
func builderFiles() []builderFile {
	return []builderFile{
		{mkdiskPath, 0o755, mkdiskScript},
		{plan.VMBootPath, 0o755, lines(plan.VMBootScript(builderUser)...)},
		{"/etc/systemd/system/vmchamp-boot.service", 0o644, lines(plan.VMBootUnit...)},
		{"/etc/systemd/system/vmchamp-growfs.service", 0o644, lines(plan.VMGrowfsUnit...)},
		{"/etc/systemd/system/vmchamp-builder-data.service", 0o644, builderDataUnit},
		{"/etc/systemd/system/docker.service.d/vmchamp.conf", 0o644, lines("[Unit]", "RequiresMountsFor="+builderDataDir)},
		{"/etc/systemd/network/10-vmchamp.network", 0o644, lines("[Match]", "Driver=virtio_net", "[Network]", "DHCP=ipv4")},
		{"/etc/ssh/sshd_config.d/00-vmchamp.conf", 0o644, sshdConfig},
		{"/etc/docker/daemon.json", 0o644, `{"data-root": "` + builderDataDir + `/docker"}` + "\n"},
		{"/etc/fstab", 0o644, lines(
			"LABEL=builder / ext4 errors=remount-ro 0 1",
			"/dev/disk/by-id/virtio-"+builderDataSerial+" "+builderDataDir+" ext4 defaults,x-systemd.requires=vmchamp-builder-data.service 0 2")},
		{"/etc/sudoers.d/vmchamp", 0o440, builderUser + " ALL=(ALL) NOPASSWD:ALL\n"},
		{"/etc/hostname", 0o644, "vmchamp-builder\n"},
		{"/etc/hosts", 0o644, lines("127.0.0.1\tlocalhost", "127.0.1.1\tvmchamp-builder", "::1\tlocalhost ip6-localhost ip6-loopback")},
	}
}

// The bootstrap's own files in the initramfs, besides the rootfs.
const (
	bootstrapKernelDeb = "/kernel.deb"
	bootstrapKernelVer = "/kernel.version"
)

// bootstrapScript runs in the initramfs as initScript: no systemd, no root
// disk. It installs builderPackages and the kernel .deb, copies
// builderStage over /, configures the builder, copies / to the disk with
// serial vmchamp-root and writes the builder's kernel and initrd as a tar
// to the one with serial vmchamp-out.
var bootstrapScript = lines(
	`#!/bin/sh`,
	`set -eu`,
	`export DEBIAN_FRONTEND=noninteractive`,
	`T0=$(date +%s)`,
	`ts() { echo "[bootstrap $(( $(date +%s) - T0 ))s] $*"; }`,
	`# The disks by virtio serial: the names depend on the probe order.`,
	`disk() { for d in /sys/block/vd*; do [ "$(cat "$d/serial" 2>/dev/null)" = "$1" ] && { echo "/dev/${d##*/}"; return 0; }; done; echo "no disk with serial $1" >&2; return 1; }`,
	`ROOT=$(disk vmchamp-root)`,
	`OUT=$(disk vmchamp-out)`,
	`V=$(cat `+bootstrapKernelVer+`)`,
	`ts "root $ROOT, out $OUT, kernel $V"`,
	`# No daemon may start: there is no systemd, sysvinit scripts would run.`,
	`printf '#!/bin/sh\nexit 101\n' > /usr/sbin/policy-rc.d`,
	`chmod 755 /usr/sbin/policy-rc.d`,
	`cp /etc/resolv.conf /run/resolv.conf`,
	`apt-get -q update`,
	`apt-get -q -y install --no-install-recommends `+strings.Join(builderPackages, " "),
	`ts "packages installed"`,
	`# systemd-resolved's postinst made resolv.conf its stub; resolved does not run here.`,
	`rm -f /etc/resolv.conf`,
	`cp /run/resolv.conf /etc/resolv.conf`,
	`sed -i 's/^MODULES=.*/MODULES=list/' /etc/initramfs-tools/initramfs.conf`,
	`printf '%s\n' `+strings.Join(builderInitrdModules, " ")+` > /etc/initramfs-tools/modules`,
	`# After its deps (kmod, initramfs-tools): apt would download it again.`,
	`dpkg -i `+bootstrapKernelDeb,
	`[ -s "/boot/vmlinuz-$V" ] && [ -s "/boot/initrd.img-$V" ]`,
	`ts "kernel and initrd made"`,
	`cp -a `+builderStage+`/. /`,
	`rm -rf `+builderStage,
	`useradd -m -s /bin/bash -G docker,sudo `+builderUser,
	`# Key logins only: "*" is no password, but not locked as "!".`,
	`sed -i 's/^`+builderUser+`:![^:]*:/`+builderUser+`:*:/' /etc/shadow`,
	`systemctl enable systemd-networkd systemd-resolved ssh docker containerd vmchamp-boot vmchamp-growfs`,
	`systemctl set-default multi-user.target`,
	`systemctl mask apt-daily.timer apt-daily-upgrade.timer e2scrub_all.timer e2scrub_reap.service fstrim.timer`,
	`# The config checked with throwaway host keys where it names them (sshd -t`,
	`# says nothing unless it is wrong); then none: the package's would be every`,
	`# builder's, vmchamp-boot makes one.`,
	`rm -f /etc/ssh/ssh_host_*`,
	`ssh-keygen -A`,
	`mkdir -p /run/sshd`,
	`sshd -t`,
	`rm -f /etc/ssh/ssh_host_*`,
	`apt-get clean`,
	`rm -rf /var/lib/apt/lists/*`,
	`ts "configured; $(du -sxm / | cut -f1) MB"`,
	`mkfs.ext4 -q -F -L builder "$ROOT"`,
	`mkdir -p /mnt`,
	`mount "$ROOT" /mnt`,
	`cp -ax / /mnt`,
	`rm -rf /mnt/init /mnt`+initScript+` /mnt`+bootstrapKernelDeb+` /mnt`+bootstrapKernelVer+` /mnt`+path.Dir(initModuleOrder)+` /mnt/usr/sbin/policy-rc.d`,
	`mkdir -p /mnt/proc /mnt/sys /mnt/dev /mnt/run /mnt/tmp /mnt/mnt`,
	`chmod 1777 /mnt/tmp`,
	`rm -f /mnt/etc/resolv.conf`,
	`ln -s ../run/systemd/resolve/stub-resolv.conf /mnt/etc/resolv.conf`,
	`: > /mnt/etc/machine-id`,
	`rm -f /mnt/var/lib/dbus/machine-id`,
	`find /mnt/etc /mnt/var -xdev \( -name '*.dpkg-old' -o -name '*.dpkg-dist' -o -name '*.dpkg-new' -o -name '*.dpkg-bak' -o -name '*-old' \) -type f -delete`,
	`ts "root written: $(df -m /mnt | awk 'NR==2{print $3}') MB"`,
	`tar -cf "$OUT" -C /mnt/boot "vmlinuz-$V" "initrd.img-$V"`,
	`umount /mnt`,
	`sync`,
	`ts done`,
)
