package plan

import (
	"path"
	"runtime"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// BaseKindLabel is the label of a VM base (BaseDockerfile with vm):
// BaseKindVM. A base without it is a container's.
const BaseKindLabel = "vmchamp.base-kind"

const BaseKindVM = "vm"

// VMKernel and VMInitrd are the VM base's kernel and initramfs, which
// every Distro.kernel leaves.
const (
	VMKernel = "/boot/vmchamp/vmlinuz"
	VMInitrd = "/boot/vmchamp/initrd"
)

// The kernel command line's parameters a VM reads at boot:
// vmchamp.key=<base64 of the public key line>, vmchamp.rootkey=<the same
// of root's>, vmchamp.host=<hostname>,
// vmchamp.mounts=vol0:/work,vol1:/home/u (virtiofs tag:path, by ","),
// vmchamp.net=<network mode> (engine.NetInternet, ...).
const (
	CmdlineKey     = "vmchamp.key"
	CmdlineRootKey = "vmchamp.rootkey"
	CmdlineHost    = "vmchamp.host"
	CmdlineMounts  = "vmchamp.mounts"
	CmdlineNet     = "vmchamp.net"
)

// VMRootFlags are the mount options of a vm machine's root (the kernel's
// rootflags=): discard gives what the guest frees back to the disk file
// on the host right away, not only at fstrim.timer's weekly run, which
// stays as a backstop. It costs little.
const VMRootFlags = "discard"

// Ext4Opts are the mkfs.ext4 options of d's VM disk: without the
// features newer than d's e2fsprogs (orphan_file: 1.47), whose fsck
// would fail on the root at boot.
func (d *Distro) Ext4Opts() []string { return []string{"-O", "^orphan_file,^metadata_csum_seed"} }

// vmModules go into the initramfs: the virtio bus, disk, net and console,
// virtiofs, vsock, the root's ext4. Built-in ones are fine.
var vmModules = []string{
	"virtio_pci", "virtio_mmio", "virtio_blk", "virtio_net", "virtio_console",
	"virtiofs", "vsock", "vmw_vsock_virtio_transport", "ext4",
}

// newestKernel sets $v to the version of the kernel installed last (the
// build's uname -r is the host's).
const newestKernel = `v=$(ls /lib/modules | sort -V | tail -n 1)`

// initramfsTools is the kernel step of the Debian family: image(arch) and
// initramfs-tools with only vmModules (MODULES=list), the packages net
// besides.
func initramfsTools(image func(arch string) string, net ...string) func(string) string {
	return func(arch string) string {
		pkgs := append([]string{image(arch), "initramfs-tools", "zstd", "kmod", "e2fsprogs"}, net...)
		return strings.Join([]string{
			"mkdir -p /etc/initramfs-tools/conf.d " + path.Dir(VMKernel),
			`printf '%s\n' ` + quoteAll(vmModules) + ` > /etc/initramfs-tools/modules`,
			`echo MODULES=list > /etc/initramfs-tools/conf.d/vmchamp`,
			phaseMark("apt update"), aptGet + " update",
			phaseMark("install"), aptGet + " install -y --no-install-recommends " + strings.Join(pkgs, " "),
			newestKernel,
			// The package's hook made it already.
			`[ -e "/boot/initrd.img-$v" ] || update-initramfs -c -k "$v"`,
			`cp "/boot/vmlinuz-$v" ` + VMKernel,
			`cp "/boot/initrd.img-$v" ` + VMInitrd,
			`apt-mark hold $(dpkg-query -W -f '${Package}\n' | grep -E '^linux-(image|modules)-')`,
			phaseMark("clean up"), "apt-get clean", "rm -rf /var/lib/apt/lists/*",
		}, "; ")
	}
}

// dracutConf is dracut's config for the VM, written by dracutDrivers:
// generic, with the modules mods.
const dracutConf = `/etc/dracut.conf.d/vmchamp.conf`

func dracutDrivers(mods string) string {
	return `printf '%s\n' 'hostonly="no"' "add_drivers+=\" ` + mods + ` \"" > ` + dracutConf
}

// dracutModules sets $m to the vmModules kernel $v has: dracut drops all
// add_drivers after one it does not find (EL9 has no virtio_mmio), and
// still succeeds.
var dracutModules = `m=; for d in ` + strings.Join(vmModules, " ") + `; do if modinfo -k "$v" "$d" >/dev/null 2>&1; then m="$m $d"; else echo "vmchamp: kernel $v has no $d" >&2; fi; done`

// dracut is the kernel step of Fedora and EL: dracut's config first, so
// the kernel package's own initramfs is generic too, then kernel-core and
// extra (the guest network's packages, SELinux's), dnfHold keeping the
// kernel as it is.
func dracut(extra ...string) func(string) string {
	pkgs := append([]string{"kernel-core", "dracut", "e2fsprogs", "kmod"}, extra...)
	return func(string) string {
		return strings.Join([]string{
			// See elInstall.
			"ulimit -n 1024",
			"mkdir -p " + path.Dir(dracutConf) + " " + path.Dir(VMKernel),
			dracutDrivers(strings.Join(vmModules, " ")),
			phaseMark("install"), "dnf -y --setopt=install_weak_deps=False install " + strings.Join(pkgs, " "),
			newestKernel,
			dracutModules,
			dracutDrivers("$m"),
			phaseMark("initramfs"), `dracut -f ` + VMInitrd + ` "$v"`,
			`cp "/lib/modules/$v/vmlinuz" ` + VMKernel,
			// kernel-install's, for a boot loader (/boot/<machine-id>/$v).
			`rm -rf /boot/initramfs-*.img /boot/loader; for d in /boot/*/; do if [ -e "$d$v" ]; then rm -rf "$d"; fi; done`,
			// EL's kernel needs linux-firmware (EL8: 1.7 GB), a VM none.
			`fw=$(rpm -qa 'linux-firmware*'); [ -z "$fw" ] || rpm -e --nodeps $fw`,
			dnfHold,
			phaseMark("clean up"), "dnf clean all",
		}, "; ")
	}
}

// dnfHold keeps the kernel packages as they are (not kernel-headers:
// glibc-devel needs it), and linux-firmware out.
const dnfHold = `{ [ -e /etc/dnf/dnf.conf ] || printf '[main]\n' > /etc/dnf/dnf.conf; }; ` +
	`sed -i '/^\[main\]/a excludepkgs=kernel,kernel-core,kernel-modules,kernel-modules-core,linux-firmware*' /etc/dnf/dnf.conf`

// mkinitcpio is the Arch family's kernel step, with the kernel package
// pkg: no autodetect (the build's hardware is not the VM's), no kms (no
// GPU).
func mkinitcpio(pkg string) func(string) string {
	return func(string) string {
		pacman := "pacman --disable-sandbox --noconfirm"
		return strings.Join([]string{
			"mkdir -p /etc/mkinitcpio.conf.d " + path.Dir(VMKernel),
			`printf 'MODULES=(%s)\n' ` + shq.Quote(strings.Join(vmModules, " ")) + ` > /etc/mkinitcpio.conf.d/vmchamp.conf`,
			phaseMark("install"), pacman + " -Syu --needed " + pkg + " mkinitcpio e2fsprogs",
			newestKernel,
			phaseMark("initramfs"), `mkinitcpio -k "$v" -S autodetect,kms -g ` + VMInitrd,
			`cp "/lib/modules/$v/vmlinuz" ` + VMKernel,
			// The package hook's, for a boot loader.
			"rm -f /boot/initramfs-*.img",
			`sed -i '/^\[options\]/a IgnorePkg = ` + pkg + `' /etc/pacman.conf`,
			phaseMark("clean up"), "rm -rf /var/cache/pacman/pkg/*",
		}, "; ")
	}
}

// The guest networks (Distro.guestNet): DHCP from netd on the virtio NIC
// (eth0, net.ifnames=0 on the command line), and only there: Docker's
// veths in the machine are no business of networkd or NetworkManager.
var (
	networkd = []string{
		`mkdir -p /etc/systemd/network`,
		`printf '%s\n' '[Match]' 'Driver=virtio_net' '[Network]' 'DHCP=ipv4' > /etc/systemd/network/50-vmchamp.network`,
		// The build's resolv.conf is the engine's, bind-mounted.
		`printf '%s\n' 'L+ /etc/resolv.conf - - - - ../run/systemd/resolve/stub-resolv.conf' > /etc/tmpfiles.d/vmchamp-resolv.conf`,
		// No cache: netd answers by the rules of the moment, so a
		// rule change (a deny: NXDOMAIN) takes effect at once, not
		// after the TTL of an earlier answer. netd is a hop away.
		// zz-: the drop-ins of /etc and /usr/lib are read in the order
		// of their names, the last setting wins: Ubuntu's own
		// (cache-no-negative.conf, Cache=no-negative) sorts after 50-.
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

// HostKeySerial is the virtio serial of the read-only disk that brings
// the machine's ssh host key, which vmchamp made on the host and pins
// (engine's hostkey.go): its private key in PEM, padded with NULs.
const HostKeySerial = "vmchamp-hostkey"

// cmdlineArgs sets each variable of vars (variable: parameter) to its
// parameter's value on the kernel command line.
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

// VMBootScript installs the keys (base64) for u and for root (vmchamp
// logs in as root: engine.vmTarget) and the hostname from the kernel
// command line, and the ed25519 host key from the disk of serial
// HostKeySerial (found by /sys/block/*/serial, no udev needed), at every
// boot: vmchamp pins that key. Without that disk (a base booted
// otherwise) it makes one if there is none that ssh-keygen can read.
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
		// Also when the file is there but empty or cut short: a machine killed
		// (qemu, cache=writeback) soon after its first boot may keep such a
		// file. sync: the next such kill keeps this one.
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

// VMBootUnit, vmchamp-boot, runs VMBootScript early, before sshd (also on
// vsock) and logins.
var VMBootUnit = []string{
	"[Unit]",
	"Description=vmchamp: the key and hostname from the kernel command line",
	vmOnly,
	"DefaultDependencies=no",
	"After=local-fs.target",
	"Before=sysinit.target network-pre.target systemd-user-sessions.service vmchamp-hostname.service ssh.service sshd.service ssh.socket vmchamp-ssh-vsock.socket",
	"Wants=network-pre.target",
	"[Service]",
	"Type=oneshot",
	"ExecStart=" + VMBootPath,
	"[Install]",
	"WantedBy=sysinit.target",
}

// VMGrowfsUnit, vmchamp-growfs, grows the root to its disk, which may
// have grown since the last boot.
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

// selinuxPackages are what the VM base of an SELinux Distro
// (Distro.SELinux) installs with its kernel: the targeted policy (with
// policycoreutils), and container-selinux, which has container_file_t
// for /work (SELinuxWorkContext) and what Docker or Podman in the machine
// need.
var selinuxPackages = []string{"selinux-policy-targeted", "container-selinux"}

// selinuxConfig is the SELinux Distro's /etc/selinux/config in its VM
// base: enforcing, whatever the image or a package left there.
var selinuxConfig = []string{
	"# vmchamp: SELinux enforcing, the targeted policy",
	"SELINUX=enforcing",
	"SELINUXTYPE=targeted",
}

// selinuxModule is the policy module vmchamp (CIL) the SELinux Distro's
// VM base installs: what sshd on vsock (vmchamp-ssh-vsock, sshd -i with
// the accepted socket from systemd) needs and EL 9's policy lacks, the
// socket's getattr, read and write for sshd and its privilege-separated
// child (sshd_net_t). Each rule is optional: one whose type the policy
// does not have (sshd_net_t is gone where sshd-session has types of its
// own) is left out, not an error. On Fedora sshd -i forks before it execs
// sshd-session (sshd_session_t), which then signals that child, still
// sshd_t: the policy denies it. systemd makes the listening socket with
// the label of the service's sshd (sshd_t); EL 8's policy does not let
// it (init_t) create a vsock_socket of another domain, and the socket
// unit fails.
//
// The rest is for a policy behind its systemd (Fedora rawhide: systemd
// 263, selinux-policy 45.26). systemd-networkd is a link to the multicall
// networkctl (bin_t), so networkd runs as unconfined_service_t, and
// systemd-networkd.socket fails (its netlink socket gets that label),
// resolved may not connect to networkd's resolve hook. Labeling
// networkctl systemd_networkd_exec_t instead confines networkd under a
// policy that does not know the new binary (its fd store, memfds of
// tmpfs_t, denied): it fails. logind maps /run/systemd/login-counters
// (init_var_run_t); systemd removes its links in /run/varlink/registry.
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

// The contexts vm-mounts gives the shares under SELinux: virtiofs has no
// labels of its own (virtiofs_t, which sshd may not even search). The
// home is the user's (user_home_t); /work container_file_t, which the
// user writes and containers in the machine may mount without
// label=disable.
const (
	SELinuxHomeContext = "system_u:object_r:user_home_t:s0"
	SELinuxWorkContext = "system_u:object_r:container_file_t:s0"
)

// The guest binary: the host's vmchamp, a read-only virtiofs share of
// tag GuestBinTag (engine's ensureGuestBin), which vm-mounts mounts at
// GuestBinDir, as GuestBin, the same path as in a container (its boot
// volume). The units of the guest tools run it after vmchamp-mounts
// (guestBinAfter) and only where it is (guestBinCondition), so a
// machine without it (a base started as a container on another engine)
// still boots.
const (
	GuestBinTag  = "vmchamp"
	GuestBinDir  = "/.vmchamp"
	GuestBinName = "vmchamp"
	GuestBin     = GuestBinDir + "/" + GuestBinName
)

// SELinuxGuestBinContext is the guest binary's context under SELinux:
// bin_t, which systemd's units may run (as unconfined_service_t).
const SELinuxGuestBinContext = "system_u:object_r:bin_t:s0"

// guestBinMountOpts are the guest binary's mount options: read-only
// (virtiofsd refuses writes anyway), no setuid, no devices.
const guestBinMountOpts = "ro,nosuid,nodev"

// guestBinAfter and guestBinCondition go into the [Unit] of a unit that
// runs GuestBin.
const (
	guestBinAfter     = "After=vmchamp-mounts.service"
	guestBinCondition = "ConditionPathIsExecutable=" + GuestBin
)

const mountsPath = "/opt/vmchamp/vm-mounts"

// mountsScript mounts the virtiofs shares of the kernel command line,
// GuestBinDir read-only (guestBinMountOpts). With an SELinux policy
// loaded, /work, a dir in /home (the home) and GuestBinDir get a context
// (SELinuxWorkContext, SELinuxHomeContext, SELinuxGuestBinContext); if
// the policy refuses that mount (no such type), it is made without.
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

// mountsUnit, vmchamp-mounts, runs mountsScript before the local file
// systems are there.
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

// vsockSocket and vsockService, vmchamp-ssh-vsock, run sshd on vsock
// port 22, one per connection. sshd -e logs to stderr: the journal, not
// the socket.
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

// hostnameDropIn makes vmchamp-hostname (hostnameUnit) of a VM run
// `vmchamp internal guest hostname` from the guest binary, set-hostname where it is
// not there.
var hostnameDropIn = []string{
	"[Unit]",
	guestBinAfter,
	"[Service]",
	"ExecStart=",
	"ExecStart=/bin/sh -c 'if [ -x " + GuestBin + " ]; then exec " + GuestBin + " internal guest hostname; fi; exec " + hostnameScriptPath + "'",
}

// CmdlineReclaim, a bare parameter on the kernel command line, starts
// vmchamp-reclaimd: the machine has a balloon with free page reporting,
// which gives what it reclaims back to the host.
const CmdlineReclaim = "vmchamp.reclaim"

// reclaimdUnit, vmchamp-reclaimd, runs `vmchamp internal reclaimd` (package guest)
// from the guest binary: the guest's idle page cache goes back to the
// host. Only with cgroup v2's memory.reclaim (Linux 5.19) and
// CmdlineReclaim.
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

// sshPenalties turn off sshd's PerSourcePenalties (OpenSSH 9.8) where it
// has them: in a VM every connection comes from netd's one address, so a
// few failed or probing ones (waiting for sshd) would lock out everyone.
// An older sshd refuses the keyword, so it is tried first; then the whole
// config must pass. Both need host keys, which the machine has none of
// yet: throwaway ones of every type at their real places (so that any
// HostKey line, the distro's too, finds its key and sshd -t says nothing
// unless the config is wrong), removed in the same step, so no image
// layer has them. The step's set -e fails the build on a bad config.
var sshPenalties = []string{
	`ssh-keygen -A`,
	`mkdir -p /run/sshd`,
	`if /usr/sbin/sshd -t -f /dev/null -h ` + hostKey + ` -o PerSourcePenalties=no 2>/dev/null; then sed -i '1i PerSourcePenalties no' /etc/ssh/sshd_config; fi`,
	`/usr/sbin/sshd -t`,
	`rm -f /etc/ssh/ssh_host_*`,
}

// containerMasks are the units container images mask that a VM needs
// (vmStep unmasks them).
var containerMasks = []string{
	"getty.target", "systemd-remount-fs.service",
	"dev-hugepages.mount", "sys-fs-fuse-connections.mount",
}

// vmStep makes the base one for a VM: d's kernel step, and a step for the
// guest network, the units of the VM (key, hostname and mounts from the
// command line, growing the root, sshd on vsock) and what undoes a
// container image's masks.
func vmStep(d *Distro, u string) string {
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
	if d.SELinux {
		script = append(script, `printf '%s\n' `+quoteAll(selinuxConfig)+` > /etc/selinux/config`,
			// The policy does not let systemd load a module on demand
			// (module_request, not even logged): vmchamp-ssh-vsock's
			// AF_VSOCK socket would fail where no vsock device loaded it
			// (a machine with a NIC).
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
		"systemctl enable vmchamp-boot.service vmchamp-mounts.service vmchamp-growfs.service vmchamp-ssh-vsock.socket vmchamp-reclaimd.service",
		// A slim image's may be graphical.target.
		`systemctl set-default multi-user.target`,
		// What a container image masks (AlmaLinux's: the gettys,
		// remount-fs; logind bootStep unmasks) a VM has: without the
		// gettys an empty console log. A no-op where not masked.
		`systemctl unmask `+strings.Join(containerMasks, " "),
		// Only the ed25519 host key, VMBootScript's: the distros' own
		// keygen units would make the others. Started as a container
		// (no VMBootScript), the base makes them as before.
		`mkdir -p /etc/systemd/system/vmchamp-host-keys.service.d`,
		`printf '%s\n' '[Unit]' 'ConditionVirtualization=!vm' > /etc/systemd/system/vmchamp-host-keys.service.d/vm.conf`,
		`systemctl mask sshd-keygen@rsa.service sshd-keygen@ecdsa.service sshdgenkeys.service`,
		`sed -i '/^HostKey /d' /etc/ssh/sshd_config`,
		`sed -i '1i HostKey `+hostKey+`' /etc/ssh/sshd_config`,
	)
	script = append(script, sshPenalties...)
	// With nested, udev makes /dev/kvm root:kvm 0660: the user in group
	// kvm runs VMs without sudo.
	script = append(script, `getent group kvm >/dev/null || groupadd -r kvm`, `usermod -aG kvm `+shq.Quote(u))
	return "RUN set -e; " + stepMark("kernel") + "; " + d.kernel(runtime.GOARCH) + "\n" +
		"RUN " + strings.Join(script, "; ") + "\n"
}
