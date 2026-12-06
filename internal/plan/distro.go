package plan

import (
	"fmt"
	"path"
	"runtime"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// Distro is a Linux the machine can run (vmchamp setup asks which). It
// holds what differs between them: the image, how to install packages,
// the ssh unit, where a locale comes from. The rest of the
// instructions is the same for all.
type Distro struct {
	Name  string // as saved in the settings
	Title string // as setup shows it
	// From is the image the base is built from, a tag, pulled anew for
	// each build: with its registry, so that no engine's short-name
	// lookup (Podman's registries.conf) picks another. A release's tag
	// is pinned (debian:trixie-slim, ubuntu:26.04, fedora:45): a new
	// release is a code update (rotation_test.go reports when one is
	// due); testing, sid, rawhide and the rolling ones move by nature.
	From string
	// Arches are the GOARCH values the image exists for, nil: all.
	Arches []string

	// install is the body of the base packages step, without its step
	// marker: the packages (basePackages plus distro-specific ones) and
	// cleaning up.
	install func(pkgs []string) string
	// packages are the distro's names for what basePackages names
	// generically (see common), plus its own.
	packages []string
	// sysBashrc is the system-wide bashrc every interactive bash reads
	// (bash built with SYS_BASHRC: Debian's, Arch's), which gets
	// vmchamp's one line (shellStep, RepairFile); "": none (Fedora's
	// and EL's bash reads /etc/bashrc only through ~/.bashrc), there
	// /etc/profile.d has vmchamp's.
	sysBashrc string
	// pkgHook is the package manager's hook that runs RepairFile after
	// every transaction (hookDpkg, hookDnf5, hookDnf4, hookPacman).
	pkgHook string
	// noFastfetch: the distro has no fastfetch, common's is left out.
	noFastfetch bool
	sshUnit     string // the unit of sshd
	// oldSSH is an OpenSSH before 8.2: its sshd_config has no Include
	// and it knows ChallengeResponseAuthentication, not
	// KbdInteractiveAuthentication.
	oldSSH bool
	// locale is the command that makes l (not C.UTF-8) the default
	// locale, or reports that the distro has none such and keeps C.UTF-8.
	locale func(l string) string
	// localeConf makes the locale already there, C.UTF-8, the default.
	localeConf string
	// iptablesNft is the path of iptables-nft where the distro's iptables
	// is an alternative that can be the legacy one: the base installs it
	// and makes it the alternative (BaseDockerfile). "": its iptables
	// needs nothing (nft only, or no nft at all).
	iptablesNft string
	// kernel is the VM base's kernel step (vmStep) on arch, a GOARCH: the
	// kernel, its initramfs with the virtio modules, the guest network's
	// packages, the kernel package held, and at last vmKernel and
	// vmInitrd.
	kernel func(arch string) string
	// guestNet configures the VM's network: DHCP on eth0.
	guestNet []string
	// SELinux: the VM base boots with SELinux's targeted policy,
	// enforcing: its kernel step installs selinuxPackages, vmStep writes
	// selinuxConfig, vmchamp-mkdisk labels the disk (by the image's
	// /etc/selinux/config), vm-mounts gives the shares a context. The
	// container base has no policy.
	SELinux bool
	// repoPins are the lines of pinReposFile, which Setup runs as root
	// in network mode filtered, at every start: they pin each repository
	// that uses a mirrorlist or metalink to one fixed host (a network rule
	// names hosts, a mirrorlist sends downloads to any mirror). Run
	// again, they give the same result.
	repoPins []string
	// repoHosts are the hosts the package manager downloads from after
	// repoPins, for RepoHostsFor; archHosts, if set, those of an
	// architecture (a GOARCH), which go first.
	repoHosts []string
	archHosts func(arch string) []string
	// uidmapCaps: the distro's newuidmap and newgidmap are setuid root
	// (Debian's uidmap); RepairFile makes them file capabilities
	// whenever apt installs them.
	uidmapCaps bool
}

// Arches are the GOARCH values vmchamp runs machines on, for
// RepoHostsFor.
var Arches = []string{"amd64", "arm64"}

// RepoHostsFor are the hosts d's package manager needs in network mode
// filtered on the architecture arch (a GOARCH; a machine has the host's):
// those its repositories are pinned to. The network rules must allow them
// for installing packages to work.
func (d *Distro) RepoHostsFor(arch string) []string {
	var hosts []string
	if d.archHosts != nil {
		hosts = d.archHosts(arch)
	}
	return slices.Concat(hosts, d.repoHosts)
}

// Supported reports whether d runs on this machine's architecture: the VM
// has the host's.
func (d *Distro) Supported() bool { return d.SupportedOn(runtime.GOARCH) }

// SupportedOn reports whether d has an image for the GOARCH arch.
func (d *Distro) SupportedOn(arch string) bool {
	return d.Arches == nil || slices.Contains(d.Arches, arch)
}

// ArchError is why d cannot run on the GOARCH arch, nil if it can.
func (d *Distro) ArchError(arch string) error {
	if d.SupportedOn(arch) {
		return nil
	}
	return fmt.Errorf("%s has no image for %s (only %s): take another Linux in vmchamp setup", d.Name, arch, strings.Join(d.Arches, ", "))
}

// Distros are the Linuxes setup offers, the first the default: of each
// family the newest release (Debian stable, the newest Ubuntu LTS,
// Fedora's release) and both of Arch's.
var Distros = []*Distro{Debian, Ubuntu, Fedora, Arch, CachyOS}

// MoreDistros are the Linuxes setup offers besides Distros, by name:
// Debian oldstable, testing and sid, the two older Ubuntu LTS, Fedora
// rawhide, the last three AlmaLinux.
var MoreDistros = []*Distro{DebianOldstable, DebianTesting, DebianSid, Ubuntu24, Ubuntu22, FedoraRawhide, Alma10, Alma9, Alma8}

// DistroByName returns the Distro (of Distros or MoreDistros) named name,
// nil if there is none.
func DistroByName(name string) *Distro {
	all := slices.Concat(Distros, MoreDistros)
	i := slices.IndexFunc(all, func(d *Distro) bool { return d.Name == name })
	if i < 0 {
		return nil
	}
	return all[i]
}

// common are what every base has, under the same name everywhere: what
// vmchamp itself needs (systemd as init, sshd, sudo, awk
// and runuser for the boot scripts), what Host takes over (tzdata), and
// the everyday tools of a dev box. Each Distro adds its names for the rest.
var common = []string{
	"systemd", "dbus", "sudo", "ca-certificates", "curl", "git", "less", "gawk",
	"tzdata",
	"tmux", "htop", "psmisc", "bash-completion", "net-tools", "wget",
	"unzip", "lsof", "strace", "file", "jq", "fastfetch",
}

// Debian is the default, the stable release, debian-oldstable the one
// before: pinned by codename (what debian:stable-slim and
// debian:oldstable-slim are today). The names keep their role, the
// titles name the release: on a new Debian both move one up (a code
// update; their machines become outdated as on any new base). testing
// and sid move by nature. oldstable (12) has no fastfetch.
var (
	Debian          = apt("debian", "Debian 13 (trixie)", "docker.io/library/debian:trixie-slim", false)
	DebianOldstable = apt("debian-oldstable", "Debian 12 (bookworm)", "docker.io/library/debian:bookworm-slim", true)
	DebianTesting   = apt("debian-testing", "Debian (testing)", "docker.io/library/debian:testing-slim", false)
	DebianSid       = apt("debian-sid", "Debian (sid)", "docker.io/library/debian:sid-slim", false)
)

// Ubuntu is the newest LTS, ubuntu24 and ubuntu22 the two before:
// pinned by version, the codename from the image's os-release. With the
// next LTS, ubuntu becomes it, ubuntu26 appears and ubuntu22 goes. The
// older LTS have no fastfetch.
var (
	Ubuntu   = ubuntu("ubuntu", "Ubuntu 26.04 LTS (resolute)", "docker.io/library/ubuntu:26.04", false, true)
	Ubuntu24 = ubuntu("ubuntu24", "Ubuntu 24.04 LTS (noble)", "docker.io/library/ubuntu:24.04", true, true)
	Ubuntu22 = ubuntu("ubuntu22", "Ubuntu 22.04 LTS (jammy)", "docker.io/library/ubuntu:22.04", true, false)
)

// apt makes a Distro of the Debian family; noFastfetch: it has none.
func apt(name, title, from string, noFastfetch bool) *Distro {
	return &Distro{
		Name: name, Title: title, From: from,
		noFastfetch: noFastfetch,
		packages: []string{
			"systemd-sysv", "openssh-server", "openssh-client", "procps",
			"vim", "locales", "adduser", "xz-utils", "netcat-openbsd", "iputils-ping",
			"dnsutils", "iproute2", "libpam-systemd",
			// setcap, for RepairFile.
			"libcap2-bin",
			// node (from mise, …) needs it.
			"libatomic1",
			// ssh -X/-Y: sshd's X11 forwarding stores the cookie with it.
			"xauth",
		},
		install: func(pkgs []string) string {
			return phaseMark("apt update") + " && " + aptGet + " update" +
				" && " + phaseMark("install") + " && " + aptGet + " install -y --no-install-recommends " + strings.Join(pkgs, " ") +
				" && " + phaseMark("clean up") + " && apt-get clean" +
				" && rm -rf /var/lib/apt/lists/*"
		},
		sysBashrc: "/etc/bash.bashrc",
		pkgHook:   hookDpkg,
		sshUnit:   "ssh.service",
		locale: func(l string) string {
			entry := shq.Quote(l + " UTF-8")
			return `if grep -qxF ` + entry + ` /usr/share/i18n/SUPPORTED; then printf '%s\n' ` + entry + ` >> /etc/locale.gen && locale-gen && update-locale LANG=` + shq.Quote(l) + `; ` +
				`else echo ` + shq.Quote("vmchamp: "+title+" has no locale "+l+", keeping C.UTF-8") + ` >&2; fi`
		},
		localeConf: `update-locale LANG=C.UTF-8`,
		kernel:     initramfsTools(func(arch string) string { return "linux-image-" + arch }, "systemd-resolved"),
		guestNet:   networkd,
		// deb.debian.org is one fixed host (a CDN), security included:
		// nothing to pin.
		repoHosts:  []string{"deb.debian.org"},
		uidmapCaps: true,
	}
}

// ubuntu is apt for an Ubuntu: its image (24.04 on) has a user ubuntu
// with uid 1000, which the machine user's (the host's uid) may be: the
// base removes it, home and group included, before it adds the machine
// user. sshd is started by ssh.socket, which would hold port 22 against
// ssh.service. resolved: systemd-resolved is a package of its own (not
// on 22.04).
func ubuntu(name, title, from string, noFastfetch, resolved bool) *Distro {
	d := apt(name, title, from, noFastfetch)
	var net []string
	if resolved {
		net = []string{"systemd-resolved"}
	}
	d.kernel = initramfsTools(func(string) string { return "linux-image-virtual" }, net...)
	// The image's sources: archive and security on amd64, ports
	// (ubuntu-ports) on the other architectures.
	d.repoHosts = d.repoHosts[1:]
	d.archHosts = func(arch string) []string {
		if arch == "amd64" {
			return []string{"archive.ubuntu.com", "security.ubuntu.com"}
		}
		return []string{"ports.ubuntu.com"}
	}
	install := d.install
	d.install = func(pkgs []string) string {
		return install(pkgs) + " && { userdel -r ubuntu 2>/dev/null || true; }" +
			" && { systemctl disable ssh.socket 2>/dev/null || true; }"
	}
	return d
}

// Fedora is the current release, pinned by number (what fedora:latest is
// today; a new release is a code update), rawhide the development branch.
var (
	Fedora        = fedora("fedora", "Fedora 45 (release)", "docker.io/library/fedora:45")
	FedoraRawhide = fedora("fedora-rawhide", "Fedora (rawhide)", "docker.io/library/fedora:rawhide")
)

func fedora(name, title, from string) *Distro {
	return &Distro{
		Name: name, Title: title, From: from,
		packages: []string{
			"vim-enhanced", "openssh-server", "openssh-clients", "procps-ng", "util-linux", "shadow-utils",
			"hostname", "findutils", "xz", "nmap-ncat", "iputils", "bind-utils", "iproute",
			"systemd-pam", "libatomic",
			// dnf5's hook for RepairFile.
			"libdnf5-plugin-actions",
			// ssh -X/-Y: sshd's X11 forwarding stores the cookie with it.
			"xorg-x11-xauth",
		},
		install: func(pkgs []string) string {
			dnf := "dnf -y --setopt=install_weak_deps=False"
			return phaseMark("install") + " && " + dnf + " install " + strings.Join(pkgs, " ") +
				" && " + phaseMark("clean up") + " && dnf clean all"
		},
		pkgHook:     hookDnf5,
		sshUnit:     "sshd.service",
		iptablesNft: "/usr/bin/iptables-nft",
		locale:      langpack(title),
		localeConf:  `printf 'LANG=C.UTF-8\n' > /etc/locale.conf`,
		kernel:      dracut(append(slices.Clone(selinuxPackages), "systemd-networkd", "systemd-resolved")...),
		guestNet:    networkd,
		SELinux:     true,
		repoPins:    fedoraPins,
		repoHosts:   []string{fedoraHost, codecsHost},
	}
}

// fedoraHost is Fedora's own download server, which Fedora's and EPEL's
// repositories are pinned to in network mode filtered; codecsHost has
// Cisco's openh264 (fedora-cisco-openh264, epel-cisco-openh264), a
// repository enabled by default.
//
// dl.fedoraproject.org is Fedora's master mirror, meant for the tier-1
// mirrors, not for clients: Fedora advises against large-scale use and
// it is rate-limited at times
// (docs.fedoraproject.org/en-US/infra/sysadmin_sops/mastermirror/). A
// trade-off for one fixed host in filtered mode, until a fixed public
// mirror is found instead.
const (
	fedoraHost = "dl.fedoraproject.org"
	codecsHost = "codecs.fedoraproject.org"
)

// fedoraOverride is dnf5's drop-in that overrides options of the
// repositories in /usr/share/dnf5/repos.d (Fedora has none in
// /etc/yum.repos.d): each section a repo id, an empty metalink= unsets
// it. A section without such a repository (rawhide on a release) is
// ignored.
const fedoraOverride = "/etc/dnf/repos.override.d/80-vmchamp-pins.repo"

// fedoraPins pin Fedora's repositories (those enabled by default, and
// updates-testing) to fedoraHost and codecsHost. openh264's path has the
// release number, which rawhide's $releasever ("rawhide") is not:
// rpm -E %fedora is, read at every start.
var fedoraPins = []string{
	`v=$(rpm -E %fedora)`,
	`mkdir -p ` + path.Dir(fedoraOverride),
	`printf '%s\n' ` + quoteAll([]string{
		"# vmchamp: network mode filtered, one fixed host per repository",
		"[fedora]", "metalink=", "baseurl=https://" + fedoraHost + "/pub/fedora/linux/releases/$releasever/Everything/$basearch/os/",
		"[updates]", "metalink=", "baseurl=https://" + fedoraHost + "/pub/fedora/linux/updates/$releasever/Everything/$basearch/",
		"[updates-testing]", "metalink=", "baseurl=https://" + fedoraHost + "/pub/fedora/linux/updates/testing/$releasever/Everything/$basearch/",
		"[rawhide]", "metalink=", "baseurl=https://" + fedoraHost + "/pub/fedora/linux/development/rawhide/Everything/$basearch/os/",
		"[fedora-cisco-openh264]", "metalink=",
	}) + ` "baseurl=https://` + codecsHost + `/openh264/$v/\$basearch/" > ` + fedoraOverride,
}

// epelPins pin EPEL's repositories (the EL bases have EPEL) to
// fedoraHost: the commented-out baseurl, with the real host, in place of
// the metalink. epel-cisco-openh264 (EPEL 9) has no baseurl: it gets
// codecsHost's.
var epelPins = []string{
	`for f in /etc/yum.repos.d/epel*.repo; do [ -e "$f" ] || continue; sed -i -E` +
		` -e 's|^metalink=(https://mirrors\.fedoraproject\.org/metalink\?repo=epel-cisco-openh264-([0-9]+)&arch=\$basearch)$|#metalink=\1\nbaseurl=https://` + codecsHost + `/openh264/epel/\2/$basearch/os/|'` +
		` -e 's|^metalink=|#metalink=|'` +
		` -e 's|^#baseurl=https://download\.example/pub/epel/|baseurl=https://` + fedoraHost + `/pub/epel/|' "$f"; done`,
}

// langpack is the locale of Fedora and the EL distros (title in the
// message): they ship locales by language, as glibc-langpack-<language>.
func langpack(title string) func(l string) string {
	return func(l string) string {
		lang, _, _ := strings.Cut(l, "_")
		lang, _, _ = strings.Cut(lang, ".")
		return `if dnf -y install glibc-langpack-` + shq.Quote(lang) + `; then printf 'LANG=%s\n' ` + shq.Quote(l) + ` > /etc/locale.conf; ` +
			`else echo ` + shq.Quote("vmchamp: "+title+" has no locale "+l+", keeping C.UTF-8") + ` >&2; fi`
	}
}

// Arch is archlinux:latest, rolling, x86-64 only (the Docker Official
// Image has no other). fastfetch comes from its extra repository.
// The image's keyring checks the signatures (SigLevel Required).
var Arch = &Distro{
	Name: "arch", Title: "Arch Linux (rolling)", From: "docker.io/library/archlinux:latest",
	Arches:   []string{"amd64"},
	packages: pacmanPackages,
	// The image leaves out the locale sources, man pages and docs
	// (pacman.conf's NoExtract): a dev box has them, glibc again brings
	// the locales. pacman.conf and the mirrorlist stay the image's.
	install:    pacmanInstall(`sed -i '/^NoExtract/{/etc\/pacman/!d}' /etc/pacman.conf`),
	sysBashrc:  "/etc/bash.bashrc",
	pkgHook:    hookPacman,
	sshUnit:    "sshd.service",
	locale:     localeGen("Arch Linux"),
	localeConf: `printf 'LANG=C.UTF-8\n' > /etc/locale.conf`,
	kernel:     mkinitcpio("linux"),
	guestNet:   networkd,
	// See CachyOS.
	repoPins:  []string{archPin},
	repoHosts: []string{archHost},
}

// CachyOS is cachyos/cachyos:latest, rolling, x86-64 only. Unlike the others, it is not a Docker
// Official Image (docker.io/library) but one of a community namespace,
// the CachyOS project's own.
var CachyOS = &Distro{
	Name: "cachyos", Title: "CachyOS (rolling)", From: "docker.io/cachyos/cachyos:latest",
	Arches:     []string{"amd64"},
	packages:   pacmanPackages,
	install:    pacmanInstall(""),
	sysBashrc:  "/etc/bash.bashrc",
	pkgHook:    hookPacman,
	sshUnit:    "sshd.service",
	locale:     localeGen("CachyOS"),
	localeConf: `printf 'LANG=C.UTF-8\n' > /etc/locale.conf`,
	kernel:     mkinitcpio("linux-cachyos"),
	guestNet:   networkd,
	// The mirrorlists get one fixed host each.
	repoPins:  cachyPins,
	repoHosts: []string{cachyHost, archHost},
}

// pacmanPackages are the Arch family's names for the rest of common.
var pacmanPackages = []string{
	"vim", "systemd-sysvcompat", "openssh", "procps-ng", "util-linux", "shadow",
	"inetutils", "findutils", "xz", "openbsd-netcat", "iputils", "bind", "iproute2",
	// node (from mise, …) needs it; Arch splits it off gcc-libs now.
	"libatomic",
	// ssh -X/-Y: sshd's X11 forwarding stores the cookie with it.
	"xorg-xauth",
}

// pacmanInstall is the install of the Arch family, after prep (a
// command, "": none).
func pacmanInstall(prep string) func(pkgs []string) string {
	return func(pkgs []string) string {
		// pacman's hooks (systemd-sysusers, …) refuse
		// to run in a build container with its sandbox; in the machine it
		// works as usual.
		pacman := "pacman --disable-sandbox --noconfirm"
		s := phaseMark("install") + " && "
		if prep != "" {
			s += prep + " && "
		}
		return s + pacman + " -Syu --needed " + strings.Join(pkgs, " ") +
			// The image comes without the locale sources: glibc again
			// brings them, for locale-gen.
			" && " + phaseMark("locales") + " && " + pacman + " -S glibc" +
			" && " + phaseMark("clean up") + " && rm -rf /var/cache/pacman/pkg/*"
	}
}

// localeGen is the locale of the Arch family (title in the message):
// locale-gen, if glibc knows l.
func localeGen(title string) func(l string) string {
	return func(l string) string {
		entry := shq.Quote(l + " UTF-8")
		return `if grep -qxF ` + entry + ` /usr/share/i18n/SUPPORTED; then printf '%s\n' ` + entry + ` >> /etc/locale.gen && locale-gen && printf 'LANG=%s\n' ` + shq.Quote(l) + ` > /etc/locale.conf; ` +
			`else echo ` + shq.Quote("vmchamp: "+title+" has no locale "+l+", keeping C.UTF-8") + ` >&2; fi`
	}
}

// cachyHost is the CachyOS mirror its repositories are pinned to in
// network mode filtered (the first of the image's list, a CDN), archHost
// Arch's GeoDNS mirror, for core, extra and multilib (Arch's and
// CachyOS's).
const (
	cachyHost = "cdn77.cachyos.org"
	archHost  = "geo.mirror.pkgbuild.com"
)

// archPin writes Arch's mirrorlist with only archHost. A newer
// mirrorlist package leaves it alone (a .pacnew).
const archPin = `printf '%s\n' '# vmchamp: network mode filtered' 'Server = https://` + archHost + `/$repo/os/$arch' > /etc/pacman.d/mirrorlist`

// cachyPins write the mirrorlists pacman.conf includes, each with only
// the fixed host: CachyOS's for its x86-64, -v3 and -v4 repositories, and
// Arch's (archPin).
var cachyPins = []string{
	`printf '%s\n' '# vmchamp: network mode filtered' 'Server = https://` + cachyHost + `/repo/$arch/$repo' > /etc/pacman.d/cachyos-mirrorlist`,
	`printf '%s\n' '# vmchamp: network mode filtered' 'Server = https://` + cachyHost + `/repo/$arch_v3/$repo' > /etc/pacman.d/cachyos-v3-mirrorlist`,
	`printf '%s\n' '# vmchamp: network mode filtered' 'Server = https://` + cachyHost + `/repo/$arch_v4/$repo' > /etc/pacman.d/cachyos-v4-mirrorlist`,
	archPin,
}

// The EL distros: the last three AlmaLinux, by major version (the tag
// follows its minor releases). EPEL brings htop and fastfetch.
var (
	Alma8  = alma("8", true, "") // its iptables is nft only
	Alma9  = alma("9", false, "/usr/sbin/iptables-nft")
	Alma10 = alma("10", false, "/usr/sbin/iptables-nft")
)

// elPackages are the EL names for the rest of common.
var elPackages = []string{
	"vim-enhanced", "openssh-server", "openssh-clients", "procps-ng", "util-linux", "shadow-utils",
	"hostname", "findutils", "xz", "nmap-ncat", "iputils", "bind-utils", "iproute",
	// ssh -X/-Y: sshd's X11 forwarding stores the cookie with it.
	"xorg-x11-xauth",
}

// elInstall installs pkgs with pm (dnf, with its options) after repos,
// the commands that add EPEL and the like. ulimit: rpm may close every
// possible fd in its scriptlets, which takes long with a build's huge
// nofile limit.
func elInstall(pm, repos string, pkgs []string) string {
	return "ulimit -n 1024 && " + phaseMark("repositories") + " && " + repos +
		" && " + phaseMark("install") + " && " + pm + " -y install " + strings.Join(pkgs, " ") +
		" && " + phaseMark("clean up") + " && " + pm + " clean all"
}

func alma(v string, oldSSH bool, iptablesNft string) *Distro {
	return &Distro{
		Name: "alma" + v, Title: "AlmaLinux " + v, From: "docker.io/library/almalinux:" + v,
		Arches:   []string{"amd64", "arm64"},
		packages: append(slices.Clone(elPackages), "fastfetch"),
		install: func(pkgs []string) string {
			// The image may have curl-minimal, which curl replaces.
			return elInstall("dnf --setopt=install_weak_deps=False --allowerasing", "dnf -y install epel-release", pkgs)
		},
		pkgHook: hookDnf4,
		sshUnit: "sshd.service", oldSSH: oldSSH, iptablesNft: iptablesNft,
		locale:     langpack("AlmaLinux " + v),
		localeConf: `printf 'LANG=C.UTF-8\n' > /etc/locale.conf`,
		kernel:     dracut(append(slices.Clone(selinuxPackages), "NetworkManager")...),
		guestNet:   networkManager,
		SELinux:    true,
		repoPins:   append([]string{almaPins}, epelPins...),
		repoHosts:  []string{almaHost, fedoraHost, codecsHost},
	}
}

// almaHost is AlmaLinux's own repository server, which its repositories
// are pinned to in network mode filtered.
const almaHost = "repo.almalinux.org"

// almaPins put the commented-out baseurl of AlmaLinux's repositories in
// place of their mirrorlist: almaHost (and vault.almalinux.org for the
// debug and source repositories of 9 and 10, all disabled).
const almaPins = `sed -i -E -e 's|^mirrorlist=|#mirrorlist=|' -e 's;^# ?baseurl=(https://(repo|vault)\.almalinux\.org/);baseurl=\1;' /etc/yum.repos.d/almalinux*.repo`
