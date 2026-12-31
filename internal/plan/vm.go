package plan

import (
	"cmp"
	"path"
	"runtime"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// BaseKindLabel marks a VM base with BaseKindVM; a base without it is a container's.
const BaseKindLabel = "vmchamp.base-kind"

const BaseKindVM = "vm"

// VMKernel and VMInitrd are where every Distro.kernel leaves the VM's kernel and initramfs.
const (
	VMKernel = "/boot/vmchamp/vmlinuz"
	VMInitrd = "/boot/vmchamp/initrd"
)

// Kernel command line parameters a VM reads at boot: key and rootkey are
// base64 public key lines, mounts is "tag:path,..." of virtiofs shares,
// net a network mode (engine.NetInternet, ...).
const (
	CmdlineKey     = "vmchamp.key"
	CmdlineRootKey = "vmchamp.rootkey"
	CmdlineHost    = "vmchamp.host"
	CmdlineMounts  = "vmchamp.mounts"
	CmdlineNet     = "vmchamp.net"
)

// CmdlineShareFiles on the kernel command line starts vmchamp-inoded: how
// many files the host may keep open for each virtiofs share.
const CmdlineShareFiles = "vmchamp.sharefiles"

// VMRootFlags is the root's rootflags=: discard frees host disk space right
// away instead of at the weekly fstrim.timer (kept as a backstop).
const VMRootFlags = "discard"

// Ext4Opts are the mkfs.ext4 options of d's VM disk: no features newer than
// older distros' e2fsprogs (orphan_file: 1.47), whose fsck would fail at boot.
func (d *Distro) Ext4Opts() []string { return []string{"-O", "^orphan_file,^metadata_csum_seed"} }

// vmModules go into the initramfs; built-in ones are fine.
var vmModules = []string{
	"virtio_pci", "virtio_mmio", "virtio_blk", "virtio_net", "virtio_console",
	"virtiofs", "vsock", "vmw_vsock_virtio_transport", "ext4",
}

// initramfsTools is the Debian family's kernel step, with only vmModules in the initramfs.
func initramfsTools(image func(arch string) string, net ...string) func(string) string {
	return func(arch string) string {
		pkgs := append([]string{image(arch), "initramfs-tools", "zstd", "kmod", "e2fsprogs"}, net...)
		return strings.Join([]string{
			"mkdir -p /etc/initramfs-tools/conf.d",
			`printf '%s\n' ` + quoteAll(vmModules) + ` > /etc/initramfs-tools/modules`,
			`echo MODULES=list > /etc/initramfs-tools/conf.d/vmchamp`,
			phaseMark("apt update"), aptGet + " update",
			phaseMark("install"), aptGet + " install -y --no-install-recommends " + strings.Join(pkgs, " "),
			vmKernelInstall(initramfsToolsKernel),
			// apt's lists stay (user F55): apt search/install work at once.
			phaseMark("clean up"), aptCleanUp,
		}, "; ")
	}
}

var initramfsToolsKernel = vmKernelTool{
	images: "/boot/vmlinuz-*", version: `v=${f#/boot/vmlinuz-}`,
	ready: []string{
		"# dpkg runs several times in one apt: the last one has it configured.",
		`p=$(dpkg-query -S "$src" 2>/dev/null | head -n 1); p=${p%%:*}`,
		`if [ -n "$p" ] && [ "$(dpkg-query -W -f '${db:Status-Status}' "$p" 2>/dev/null)" != installed ]; then exit 0; fi`,
	},
	initrd: []string{
		"# Usually the package's hook made it already.",
		`[ -s "/boot/initrd.img-$v" ] || update-initramfs -c -k "$v"`,
		`cp "/boot/initrd.img-$v" "$out"`,
	},
}

// dracutConf is dracut's config for the VM.
const dracutConf = `/etc/dracut.conf.d/vmchamp.conf`

// kernelInstallPlugin ends kernel-install (exit 77) before its own plugins
// make an initramfs and boot loader entries nothing here reads.
const kernelInstallPlugin = "/etc/kernel/install.d/00-vmchamp.install"

// dracut is the Fedora/EL kernel step. hold: the machine keeps its kernel
// (Distro.KernelHeld).
func dracut(hold bool, extra ...string) func(string) string {
	pkgs := append([]string{"kernel-core", "dracut", "e2fsprogs", "kmod"}, extra...)
	return func(arch string) string {
		pkgs := pkgs
		if arch == "arm64" {
			// vhci-hcd, which a vm on a Mac gets its USB devices through
			// (USB/IP), is not in kernel-core.
			pkgs = append(slices.Clone(pkgs), "kernel-modules-extra")
		}
		exclude := "linux-firmware*"
		if hold {
			exclude = "kernel,kernel-core,kernel-modules,kernel-modules-core," + exclude
		}
		return strings.Join([]string{
			// See elInstall.
			"ulimit -n 1024",
			"mkdir -p " + path.Dir(dracutConf) + " " + path.Dir(kernelInstallPlugin),
			writeLines(kernelInstallPlugin, []string{"#!/bin/sh", "# vmchamp (installed by vmchamp): " + VMKernelPath + " makes the initramfs", "exit 77"}),
			"chmod 755 " + kernelInstallPlugin,
			phaseMark("install"), "dnf -y --setopt=install_weak_deps=False install " + strings.Join(pkgs, " "),
			phaseMark("initramfs"), vmKernelInstall(dracutKernel),
			// EL8's kernel pulls in linux-firmware (1.7 GB); a VM needs none.
			`fw=$(rpm -qa 'linux-firmware*'); [ -z "$fw" ] || rpm -e --nodeps $fw`,
			// Not kernel-headers: glibc-devel needs it.
			`[ -e /etc/dnf/dnf.conf ] || printf '[main]\n' > /etc/dnf/dnf.conf`,
			`sed -i '/^\[main\]/a excludepkgs=` + exclude + `' /etc/dnf/dnf.conf`,
			phaseMark("clean up"), "dnf clean all",
		}, "; ")
	}
}

var dracutKernel = vmKernelTool{
	images: "/usr/lib/modules/*/vmlinuz", version: moduleVersion,
	ready: []string{
		"# rpm records a package once its files are there: a start may come in the",
		"# middle of an update. (EL8 has no kernel-modules-core.)",
		`rpm -qf "$src" >/dev/null 2>&1 || exit 0`,
		`if rpm -q kernel-modules-core >/dev/null 2>&1 && ! rpm -q --whatprovides kernel-modules-core-uname-r --qf '[%{PROVIDENAME} %{PROVIDEVERSION}\n]' 2>/dev/null | grep -qxF "kernel-modules-core-uname-r $v"; then exit 0; fi`,
	},
	initrd: []string{
		`depmod -a "$v"`,
		"# dracut silently drops all add_drivers after a missing one (EL9 has no",
		"# virtio_mmio).",
		`m=; for i in ` + strings.Join(vmModules, " ") + `; do if modinfo -k "$v" "$i" >/dev/null 2>&1; then m="$m $i"; else say "kernel $v has no $i"; fi; done`,
		`printf '%s\n' 'hostonly="no"' "add_drivers+=\" $m \"" > ` + dracutConf,
		`ulimit -n 1024`,
		`dracut -f "$out" "$v"`,
	},
}

// The mkinitcpio package's hook, turned off by a file of the same name in
// pacman's own hook dir: it would make an image for a boot loader.
const mkinitcpioHook = "/etc/pacman.d/hooks/90-mkinitcpio-install.hook"

// pacmanKernelHook keeps the running kernel's modules (vmKernelTool.keepModules).
var pacmanKernelHook = []string{
	"# vmchamp (installed by vmchamp): keeps the modules of the running kernel",
	"[Trigger]", "Operation = Upgrade", "Operation = Remove", "Type = Path", "Target = usr/lib/modules/*/vmlinuz",
	"", "[Action]", "Description = vmchamp: keep the modules of the running kernel",
	"When = PreTransaction", "Exec = " + VMKernelPath + " --pre",
}

// mkinitcpio is the Arch family's kernel step.
func mkinitcpio(pkg string) func(string) string {
	return func(string) string {
		pacman := "pacman --disable-sandbox --noconfirm"
		return strings.Join([]string{
			"mkdir -p /etc/mkinitcpio.conf.d " + path.Dir(mkinitcpioHook),
			`printf 'MODULES=(%s)\n' ` + shq.Quote(strings.Join(vmModules, " ")) + ` > /etc/mkinitcpio.conf.d/vmchamp.conf`,
			"ln -sf /dev/null " + mkinitcpioHook,
			phaseMark("install"), pacman + " -Syu --needed " + pkg + " mkinitcpio e2fsprogs",
			phaseMark("initramfs"), vmKernelInstall(mkinitcpioKernel),
			writeLines("/etc/pacman.d/hooks/vmchamp-kernel-pre.hook", pacmanKernelHook),
			phaseMark("clean up"), "rm -rf /var/cache/pacman/pkg/*",
		}, "; ")
	}
}

// No autodetect (the build's hardware is not the VM's), no kms (no GPU).
var mkinitcpioKernel = vmKernelTool{
	images: "/usr/lib/modules/*/vmlinuz", version: moduleVersion, keepModules: true,
	initrd: []string{`mkinitcpio -k "$v" -S autodetect,kms -g "$out"`},
}

// The guest networks (Distro.guestNet): DHCP on the virtio NIC only, so
// Docker's veths in the machine stay unmanaged.
var (
	networkd = []string{
		`mkdir -p /etc/systemd/network`,
		`printf '%s\n' '[Match]' 'Driver=virtio_net' '[Network]' 'DHCP=ipv4' > /etc/systemd/network/50-vmchamp.network`,
		// The build's resolv.conf is the engine's, bind-mounted.
		`printf '%s\n' 'L+ /etc/resolv.conf - - - - ../run/systemd/resolve/stub-resolv.conf' > /etc/tmpfiles.d/vmchamp-resolv.conf`,
		// No cache, so a netd rule change applies at once, not after a TTL.
		// zz- sorts after Ubuntu's cache-no-negative.conf; the last one wins.
		`mkdir -p /etc/systemd/resolved.conf.d`,
		`printf '%s\n' '[Resolve]' 'Cache=no' > /etc/systemd/resolved.conf.d/zz-vmchamp.conf`,
		`systemctl enable systemd-networkd.service systemd-resolved.service`,
	}
	networkManager = []string{
		`mkdir -p /etc/NetworkManager/system-connections`,
		`printf '%s\n' '[connection]' 'id=eth0' 'type=ethernet' '[match]' 'driver=virtio_net' '[ipv4]' 'method=auto' '[ipv6]' 'method=ignore' > /etc/NetworkManager/system-connections/eth0.nmconnection`,
		`chmod 600 /etc/NetworkManager/system-connections/eth0.nmconnection`,
		`mkdir -p /etc/NetworkManager/conf.d`,
		`printf '%s\n' '[main]' 'no-auto-default=*' '[keyfile]' 'unmanaged-devices=interface-name:veth*;interface-name:docker*;interface-name:br-*' > /etc/NetworkManager/conf.d/50-vmchamp.conf`,
		`systemctl enable NetworkManager.service`,
	}
)

// hostKey is the VM's only ssh host key.
const hostKey = "/etc/ssh/ssh_host_ed25519_key"

// HostKeySerial is the virtio serial of the read-only disk carrying the ssh
// host key vmchamp made and pins (engine's hostkey.go), PEM padded with NULs.
const HostKeySerial = "vmchamp-hostkey"

// cmdlineArgs sets each {variable, parameter} of vars from the kernel command line.
func cmdlineArgs(vars ...[2]string) []string {
	lines := []string{"set -f", "for a in $(cat /proc/cmdline); do", "  case $a in"}
	for _, v := range vars {
		lines = append(lines, "    "+v[1]+"=*) "+v[0]+"=${a#"+v[1]+"=} ;;")
	}
	return append(lines, "  esac", "done", "set +f")
}

// vmOnly skips a unit when the VM base is started as a container.
const vmOnly = "ConditionVirtualization=vm"

// VMBootPath is where VMBootScript goes, VMBootUnit's ExecStart.
const VMBootPath = "/opt/vmchamp/vm-boot"

// VMBootScript installs, at every boot, the authorized keys of u and root and
// the hostname from the kernel command line, and the pinned host key from the
// HostKeySerial disk. Without a readable key it makes one.
func VMBootScript(u string) []string {
	lines := []string{"#!/bin/sh", "set -e", "umask 022", "u=" + shq.Quote(u), "k= r= n="}
	lines = append(lines, cmdlineArgs([2]string{"k", CmdlineKey}, [2]string{"r", CmdlineRootKey}, [2]string{"n", CmdlineHost})...)
	lines = append(lines,
		`if [ -n "$k" ]; then`,
		`  mkdir -p /etc/ssh/authorized_keys`,
		`  { printf '%s' "$k" | base64 -d; echo; } > "/etc/ssh/authorized_keys/$u.new"`,
		`  mv "/etc/ssh/authorized_keys/$u.new" "/etc/ssh/authorized_keys/$u"`,
		`fi`,
		`if [ -n "$r" ]; then`,
		`  mkdir -p /etc/ssh/authorized_keys`,
		`  { printf '%s' "$r" | base64 -d; echo; } > /etc/ssh/authorized_keys/root.new`,
		`  mv /etc/ssh/authorized_keys/root.new /etc/ssh/authorized_keys/root`,
		`fi`,
		// Only root reads the disk (/dev/vdX: root's, group disk).
		`hk=`,
		`for f in /sys/block/vd*/serial; do`,
		`  [ "$(cat "$f" 2>/dev/null)" = `+HostKeySerial+` ] || continue`,
		`  d=${f%/serial}; hk=/dev/${d##*/}`,
		`done`,
		`if [ -n "$hk" ] && command -v ssh-keygen >/dev/null; then`,
		`  ( umask 077; tr -d '\000' < "$hk" > `+hostKey+`.new ) || true`,
		`  if ssh-keygen -y -f `+hostKey+`.new > `+hostKey+`.pub.new; then`,
		`    if [ "$(cat `+hostKey+`.new)" != "$(cat `+hostKey+` 2>/dev/null)" ]; then`,
		`      mv -f `+hostKey+`.new `+hostKey+` && mv -f `+hostKey+`.pub.new `+hostKey+`.pub`,
		`      if command -v restorecon >/dev/null; then restorecon `+hostKey+` `+hostKey+`.pub || true; fi`,
		`      sync`,
		`    fi`,
		`  else`,
		`    echo "vmchamp-boot: the host key disk $hk holds no key" >&2`,
		`  fi`,
		`  rm -f `+hostKey+`.new `+hostKey+`.pub.new`,
		`fi`,
		// A machine killed soon after first boot (cache=writeback) may keep
		// an empty or cut key; sync so the next such kill keeps this one.
		`if command -v ssh-keygen >/dev/null && ! ssh-keygen -y -f `+hostKey+` >/dev/null 2>&1; then`,
		`  rm -f `+hostKey+` `+hostKey+`.pub`,
		`  ssh-keygen -q -t ed25519 -N '' -f `+hostKey,
		// Under SELinux: sshd_key_t, not the etc_t of the dir.
		`  if command -v restorecon >/dev/null; then restorecon `+hostKey+` `+hostKey+`.pub || true; fi`,
		`  sync`,
		`fi`)
	lines = append(lines,
		`[ -n "$n" ] || exit 0`,
		`mkdir -p `+path.Dir(hostnameFile),
		`printf '%s\n' "$n" > `+hostnameFile)
	return append(lines, setHostname...)
}

// VMBootUnit, vmchamp-boot, runs VMBootScript before sshd and logins.
var VMBootUnit = []string{
	"[Unit]",
	"Description=vmchamp: the key and hostname from the kernel command line",
	vmOnly,
	"DefaultDependencies=no",
	"After=local-fs.target",
	"Before=sysinit.target network-pre.target systemd-user-sessions.service ssh.service sshd.service ssh.socket vmchamp-ssh-vsock.socket",
	"Wants=network-pre.target",
	"[Service]",
	"Type=oneshot",
	"ExecStart=" + VMBootPath,
	"[Install]",
	"WantedBy=sysinit.target",
}

// VMGrowfsUnit, vmchamp-growfs, grows the root to its possibly resized disk.
var VMGrowfsUnit = []string{
	"[Unit]",
	"Description=vmchamp: grow the root file system to its disk",
	vmOnly,
	"DefaultDependencies=no",
	"After=systemd-remount-fs.service",
	"Before=local-fs.target",
	"[Service]",
	"Type=oneshot",
	"ExecStart=/sbin/resize2fs /dev/vda",
	"[Install]",
	"WantedBy=local-fs.target",
}

// selinuxPackages go into an SELinux Distro's VM base; container-selinux
// brings container_file_t (SELinuxWorkContext) and what Docker/Podman need.
var selinuxPackages = []string{"selinux-policy-targeted", "container-selinux"}

// selinuxConfig is the VM base's /etc/selinux/config, whatever the image left there.
var selinuxConfig = []string{
	"# vmchamp: SELinux enforcing, the targeted policy",
	"SELINUX=enforcing",
	"SELINUXTYPE=targeted",
}

// selinuxModule (CIL) adds what the policies lack. Each rule is optional,
// so one naming a type the policy lacks is skipped, not an error.
//   - sshd on vsock (sshd -i on systemd's accepted socket): getattr, read,
//     write for sshd_t and its child sshd_net_t (EL 9).
//   - init_t creating the vsock listener labeled sshd_t (EL 8).
//   - sshd-session (sshd_session_t) signalling a child sshd -i forked
//     before exec, still sshd_t (Fedora).
//   - a policy behind its systemd (rawhide: systemd 263, policy 45.26):
//     networkd, a link to the multicall networkctl (bin_t), runs as
//     unconfined_service_t, so its netlink socket and resolved's hook need
//     rules; labeling it systemd_networkd_exec_t instead fails (fd store
//     memfds denied). logind maps login-counters (init_var_run_t); systemd
//     unlinks in /run/varlink/registry.
var selinuxModule = []string{
	"(optional vmchamp_init_vsock (allow init_t sshd_t (vsock_socket (create bind listen accept getattr setattr getopt setopt read write ioctl shutdown))))",
	"(optional vmchamp_sshd_vsock (allow sshd_t self (vsock_socket (getattr read write))))",
	"(optional vmchamp_sshd_net_vsock (allow sshd_net_t sshd_t (vsock_socket (getattr read write))))",
	"(optional vmchamp_sshd_session_signal (allow sshd_session_t sshd_t (process (signal))))",
	"(optional vmchamp_init_unconfined_netlink (allow init_t unconfined_service_t (netlink_route_socket (create bind getattr setopt getopt read write))))",
	"(optional vmchamp_resolved_hook (allow systemd_resolved_t unconfined_service_t (unix_stream_socket (connectto))))",
	"(optional vmchamp_logind_counters (allow systemd_logind_t init_var_run_t (file (map))))",
	"(optional vmchamp_init_varlink_registry (allow init_t systemd_varlink_registry_t (lnk_file (unlink))))",
}

// SELinux contexts for the shares: sshd may not even search virtiofs_t.
// container_file_t lets containers in the machine mount /work without label=disable.
const (
	SELinuxHomeContext = "system_u:object_r:user_home_t:s0"
	SELinuxWorkContext = "system_u:object_r:container_file_t:s0"
)

// The guest binary: the host's vmchamp on a read-only virtiofs share
// (engine's ensureGuestBin), at the same path as in a container. Units
// running it are conditional on it, so a machine without it still boots.
const (
	GuestBinTag  = "vmchamp"
	GuestBinDir  = "/.vmchamp"
	GuestBinName = "vmchamp"
	GuestBin     = GuestBinDir + "/" + GuestBinName
)

// SELinuxGuestBinContext is bin_t, which systemd's units may run (as unconfined_service_t).
const SELinuxGuestBinContext = "system_u:object_r:bin_t:s0"

// guestBinMountOpts: read-only (virtiofsd refuses writes anyway), no setuid, no devices.
const guestBinMountOpts = "ro,nosuid,nodev"

// guestBinAfter and guestBinCondition go into the [Unit] of units running GuestBin.
const (
	guestBinAfter     = "After=vmchamp-mounts.service"
	guestBinCondition = "ConditionFileIsExecutable=" + GuestBin
)

const mountsPath = "/opt/vmchamp/vm-mounts"

// mountsScript mounts the command line's virtiofs shares, with an SELinux
// context where a policy is loaded; if it refuses one (no such type), without.
var mountsScript = append(append([]string{"#!/bin/sh", "m="},
	cmdlineArgs([2]string{"m", CmdlineMounts})...),
	`[ -n "$m" ] || exit 0`,
	`r=0`,
	`set -f; IFS=,`,
	`for e in $m; do`,
	`  case $e in ?*:/*) ;; *) echo "vmchamp: bad mount $e" >&2; r=1; continue ;; esac`,
	`  tag=${e%%:*} dir=${e#*:}`,
	`  mkdir -p "$dir"`,
	`  mountpoint -q "$dir" && continue`,
	`  c= o=rw`,
	`  [ "$dir" != `+GuestBinDir+` ] || o=`+guestBinMountOpts,
	`  if [ -e /sys/fs/selinux/enforce ]; then`,
	`    case $dir in /work) c=`+SELinuxWorkContext+` ;; /home/?*) c=`+SELinuxHomeContext+` ;; `+GuestBinDir+`) c=`+SELinuxGuestBinContext+` ;; esac`,
	`  fi`,
	`  if [ -n "$c" ] && mount -t virtiofs -o "$o,context=$c" "$tag" "$dir"; then continue; fi`,
	`  mount -t virtiofs -o "$o" "$tag" "$dir" || { echo "vmchamp: mounting $tag on $dir failed" >&2; r=1; }`,
	`done`,
	`exit $r`,
)

// mountsUnit, vmchamp-mounts, runs mountsScript before local-fs.target.
var mountsUnit = []string{
	"[Unit]",
	"Description=vmchamp: mount the host's dirs",
	vmOnly,
	"DefaultDependencies=no",
	"After=systemd-remount-fs.service",
	"Before=local-fs.target systemd-user-sessions.service",
	"[Service]",
	"Type=oneshot",
	"RemainAfterExit=yes",
	"ExecStart=" + mountsPath,
	"[Install]",
	"WantedBy=local-fs.target",
}

// vsockSocket and vsockService run one sshd per connection on vsock port 22;
// -e logs to the journal, not into the socket.
var (
	vsockSocket = []string{
		"[Unit]",
		"Description=vmchamp: sshd on vsock",
		vmOnly,
		"[Socket]",
		"ListenStream=vsock::22",
		"Accept=yes",
		"[Install]",
		"WantedBy=sockets.target",
	}
	vsockService = []string{
		"[Unit]",
		"Description=vmchamp: sshd for a vsock connection",
		"After=vmchamp-boot.service",
		"[Service]",
		"ExecStart=-/usr/sbin/sshd -i -e",
		"StandardInput=socket",
		"StandardError=journal",
		"RuntimeDirectory=sshd",
		"RuntimeDirectoryPreserve=yes",
	}
)

// hostnameDropIn skips vmchamp-hostname in a VM: vmchamp-boot sets the
// hostname from the kernel command line already, and the unit would hold
// network-pre.target back until the shares are mounted.
var hostnameDropIn = []string{
	"[Unit]",
	"ConditionVirtualization=!vm",
}

// CmdlineReclaim on the kernel command line starts vmchamp-reclaimd: the
// machine has a balloon with free page reporting.
const CmdlineReclaim = "vmchamp.reclaim"

// reclaimdUnit gives the guest's idle page cache back to the host; needs
// cgroup v2 memory.reclaim (Linux 5.19).
var reclaimdUnit = []string{
	"[Unit]",
	"Description=vmchamp: give the idle page cache back to the host",
	vmOnly,
	"ConditionKernelCommandLine=" + CmdlineReclaim,
	"ConditionPathExists=/sys/fs/cgroup/memory.reclaim",
	guestBinCondition,
	guestBinAfter,
	"[Service]",
	"ExecStart=" + GuestBin + " internal reclaimd",
	"Restart=on-failure",
	"RestartSec=30",
	"[Install]",
	"WantedBy=multi-user.target",
}

// inodedUnit has the guest forget cached files of the shares before the
// host's virtiofsd runs out of open files (guest.Inoded).
var inodedUnit = []string{
	"[Unit]",
	"Description=vmchamp: keep the shares below the host's limit of open files",
	vmOnly,
	"ConditionKernelCommandLine=" + CmdlineShareFiles,
	guestBinCondition,
	guestBinAfter,
	"[Service]",
	"ExecStart=" + GuestBin + " internal inoded",
	"Restart=on-failure",
	"RestartSec=30",
	"[Install]",
	"WantedBy=multi-user.target",
}

// sshPenalties turn off PerSourcePenalties (OpenSSH 9.8) where supported: all
// VM connections come from netd's one address, so probes while sshd starts
// would lock out everyone. sshd -t needs host keys: throwaway ones, removed
// in the same step so no image layer has them.
var sshPenalties = []string{
	`ssh-keygen -A`,
	`mkdir -p /run/sshd`,
	`if /usr/sbin/sshd -t -f /dev/null -h ` + hostKey + ` -o PerSourcePenalties=no 2>/dev/null; then sed -i '1i PerSourcePenalties no' /etc/ssh/sshd_config; fi`,
	`/usr/sbin/sshd -t`,
	`rm -f /etc/ssh/ssh_host_*`,
}

// containerMasks are units container images mask that a VM needs.
var containerMasks = []string{
	"getty.target", "systemd-remount-fs.service",
	"dev-hugepages.mount", "sys-fs-fuse-connections.mount",
}

// stopTimeouts have a vm's shutdown end within engine.vmStopTimeout (60 s)
// when something in it ignores SIGTERM: systemd then kills that alone, instead
// of the host the whole machine. The distros' 90 s (user@.service: 60 to 120 s)
// are longer, and login sessions, the user manager and the network end one
// after the other. A service, dockerd with its containers too, has the most; a
// unit that sets its own TimeoutStopSec keeps it.
var stopTimeouts = []string{
	writeLines("/etc/systemd/system.conf.d/10-vmchamp.conf", []string{"# Installed by vmchamp: within the host's 60 s.", "[Manager]", "DefaultTimeoutStopSec=45s"}),
	writeLines("/etc/systemd/user.conf.d/10-vmchamp.conf", []string{"# Installed by vmchamp: before user@.service's end.", "[Manager]", "DefaultTimeoutStopSec=15s"}),
	writeLines("/etc/systemd/system/user@.service.d/10-vmchamp.conf", []string{"# Installed by vmchamp: within the host's 60 s.", "[Service]", "TimeoutStopSec=20s"}),
	writeLines("/etc/systemd/system/session-.scope.d/10-vmchamp.conf", []string{"# Installed by vmchamp: they end before user@.service.", "[Scope]", "TimeoutStopSec=10s"}),
}

// vmStep turns the base into a VM's: d's kernel step, then guest network and VM units.
func vmStep(d *Distro, u, arch string) string {
	unit := func(name string, lines []string) string {
		return `printf '%s\n' ` + quoteAll(lines) + ` > /etc/systemd/system/` + name
	}
	script := []string{
		"set -e",
		stepMark("VM"),
		"umask 022",
		"mkdir -p /opt/vmchamp " + GuestBinDir,
	}
	script = append(script, d.guestNet...)
	script = append(script, "mkdir -p /etc/systemd/system.conf.d /etc/systemd/user.conf.d /etc/systemd/system/user@.service.d /etc/systemd/system/session-.scope.d")
	script = append(script, stopTimeouts...)
	if d.SELinux {
		script = append(script, `printf '%s\n' `+quoteAll(selinuxConfig)+` > /etc/selinux/config`,
			// The policy silently denies systemd's module_request, so the
			// AF_VSOCK socket fails unless vsock is loaded at boot.
			`mkdir -p /etc/modules-load.d`,
			`echo vsock > /etc/modules-load.d/vmchamp-vsock.conf`,
			`m=$(mktemp -d)`,
			`printf '%s\n' `+quoteAll(selinuxModule)+` > "$m/vmchamp.cil"`,
			`semodule -i "$m/vmchamp.cil"`,
			`rm -rf "$m"`)
	}
	script = append(script,
		`printf '%s\n' `+quoteAll(VMBootScript(u))+` > `+VMBootPath,
		`printf '%s\n' `+quoteAll(mountsScript)+` > `+mountsPath,
		`chmod 755 `+VMBootPath+` `+mountsPath,
		unit("vmchamp-boot.service", VMBootUnit),
		unit("vmchamp-mounts.service", mountsUnit),
		unit("vmchamp-growfs.service", VMGrowfsUnit),
		unit("vmchamp-ssh-vsock.socket", vsockSocket),
		unit("vmchamp-ssh-vsock@.service", vsockService),
		`mkdir -p /etc/systemd/system/vmchamp-hostname.service.d`,
		unit("vmchamp-hostname.service.d/vm.conf", hostnameDropIn),
		unit("vmchamp-reclaimd.service", reclaimdUnit),
		unit("vmchamp-inoded.service", inodedUnit),
		"systemctl enable vmchamp-boot.service vmchamp-mounts.service vmchamp-growfs.service vmchamp-ssh-vsock.socket vmchamp-reclaimd.service vmchamp-inoded.service",
		// A slim image's default may be graphical.target.
		`systemctl set-default multi-user.target`,
		// Without the gettys the console log stays empty (logind: bootStep).
		`systemctl unmask `+strings.Join(containerMasks, " "),
		// Only VMBootScript's ed25519 host key; started as a container,
		// the base still makes its own keys.
		`mkdir -p /etc/systemd/system/vmchamp-host-keys.service.d`,
		`printf '%s\n' '[Unit]' 'ConditionVirtualization=!vm' > /etc/systemd/system/vmchamp-host-keys.service.d/vm.conf`,
		`systemctl mask sshd-keygen@rsa.service sshd-keygen@ecdsa.service sshdgenkeys.service`,
		`sed -i '/^HostKey /d' /etc/ssh/sshd_config`,
		`sed -i '1i HostKey `+hostKey+`' /etc/ssh/sshd_config`,
	)
	script = append(script, sshPenalties...)
	// With nested, /dev/kvm is root:kvm 0660: group kvm runs VMs without sudo.
	script = append(script, `getent group kvm >/dev/null || groupadd -r kvm`, `usermod -aG kvm `+shq.Quote(u))
	return "RUN set -e; " + stepMark("kernel") + "; " + d.kernel(cmp.Or(arch, runtime.GOARCH)) + "\n" +
		"RUN " + strings.Join(script, "; ") + "\n"
}
