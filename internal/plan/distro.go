package plan

import (
	"fmt"
	"path"
	"runtime"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// Distro is a Linux a machine can run: what differs between them (image,
// packages, ssh unit, locale); the rest of the instructions is shared.
type Distro struct {
	Name  string // as saved in the settings
	Title string // as setup shows it
	// From is the base image with its registry, so no short-name lookup
	// picks another. Release tags are pinned; rotation_test.go says when
	// a new release is due.
	From string
	// Arches are the GOARCH values the image exists for, nil: all.
	Arches []string

	// pages64K: its arm64 kernel has only 64K pages (VMError).
	pages64K bool

	// KernelHeld: a vm keeps the kernel of its base, package updates leave
	// it out.
	KernelHeld bool

	// install is the base packages step's body, without its step marker.
	install func(pkgs []string) string
	// packages are the distro's names for the rest of common, plus its own.
	packages []string
	// sysBashrc is the bashrc every interactive bash reads (SYS_BASHRC);
	// "": none (Fedora, EL), /etc/profile.d is used there.
	sysBashrc string
	// pkgHook runs RepairFile after every package transaction.
	pkgHook string
	// noFastfetch: the distro has no fastfetch, common's is left out.
	noFastfetch bool
	sshUnit     string // the unit of sshd
	// oldSSH: OpenSSH before 8.2: no Include, ChallengeResponseAuthentication.
	oldSSH bool
	// locale makes l (not C.UTF-8) the default, or warns and keeps C.UTF-8.
	locale func(l string) string
	// localeConf makes C.UTF-8 the default.
	localeConf string
	// iptablesNft, if set, is made the iptables alternative over legacy
	// (BaseDockerfile); "" where iptables needs nothing.
	iptablesNft string
	// kernel is the VM base's kernel step (vmStep) for a GOARCH: kernel,
	// virtio initramfs, guest network packages.
	kernel func(arch string) string
	// guestNet configures the VM's network: DHCP on eth0.
	guestNet []string
	// SELinux: the VM base boots enforcing the targeted policy; the
	// container base has no policy.
	SELinux bool
	// repoPins (pinReposFile) pin each mirrorlist/metalink repository to
	// one fixed host, as network rules name hosts. Idempotent.
	repoPins []string
	// repoHosts are the hosts after repoPins, for RepoHostsFor; archHosts,
	// if set, add a GOARCH's own first.
	repoHosts []string
	archHosts func(arch string) []string
	// uidmapCaps: newuidmap/newgidmap are setuid root (Debian); RepairFile
	// turns them into file capabilities.
	uidmapCaps bool
	// vimrcLocal is the file the distro's system vimrc sources, where
	// vmchamp's vim settings go (vimDefaults); "": it sources none, they are a
	// plugin then.
	vimrcLocal string
}

// Arches are the GOARCH values vmchamp runs machines on.
var Arches = []string{"amd64", "arm64"}

// RepoHostsFor are the hosts the network rules must allow in filtered mode
// for d's package manager to work on arch.
func (d *Distro) RepoHostsFor(arch string) []string {
	var hosts []string
	if d.archHosts != nil {
		hosts = d.archHosts(arch)
	}
	return slices.Concat(hosts, d.repoHosts)
}

// EmulatedFrom starts the name the engine keeps a distro's image of an
// emulated arch under (FromOn).
const EmulatedFrom = "localhost/vmchamp-"

// FromOn is the image d's base of a machine of the GOARCH arch ("" the
// host's) is built FROM: From for the host's arch; for an emulated one a
// local name of that arch's image (EmulatedFrom<arch>/<From>), which the
// engine gets by From's digest for the arch, so From's own tag keeps the
// host's image (an engine holds one image per tag).
func (d *Distro) FromOn(arch string) string {
	if arch == "" || arch == runtime.GOARCH {
		return d.From
	}
	return EmulatedFrom + arch + "/" + d.From
}

// Supported reports whether d runs on the host's architecture.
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
	var ok []string
	for _, o := range Distros {
		if o.SupportedOn(arch) {
			ok = append(ok, o.Name)
		}
	}
	return fmt.Errorf("%s has no image for %s (only %s): take %s in vmchamp setup", d.Name, arch, strings.Join(d.Arches, ", "), strings.Join(ok, ", "))
}

// VMError is why d cannot be a vm on the host goos/arch, nil if it can: Apple's
// CPUs have 4K and 16K pages only. In a container d runs on the engine's kernel.
func (d *Distro) VMError(goos, arch string) error {
	if d.pages64K && goos == "darwin" && arch == "arm64" {
		return fmt.Errorf("%s cannot be a vm on a Mac: its kernel needs 64K memory pages, which Apple's CPUs do not have (take another Linux, or backend container)", d.Name)
	}
	return nil
}

// Distros are the Linuxes setup offers, the first the default.
var Distros = []*Distro{Debian, Ubuntu, Fedora, Arch, CachyOS}

// MoreDistros are offered by name only.
var MoreDistros = []*Distro{DebianOldstable, DebianTesting, DebianSid, Ubuntu24, Ubuntu22, FedoraRawhide, Alma10, Alma9, Alma8}

// DistroByName returns the Distro named name, or nil.
func DistroByName(name string) *Distro {
	all := slices.Concat(Distros, MoreDistros)
	i := slices.IndexFunc(all, func(d *Distro) bool { return d.Name == name })
	if i < 0 {
		return nil
	}
	return all[i]
}

// common are packages with the same name on every distro: what vmchamp
// needs plus everyday dev tools.
var common = []string{
	"systemd", "dbus", "sudo", "ca-certificates", "curl", "git", "less", "gawk",
	"tzdata",
	"tmux", "htop", "psmisc", "bash-completion", "net-tools", "wget",
	"unzip", "lsof", "strace", "file", "jq", "fastfetch",
}

// Debian (stable, the default) and DebianOldstable are pinned by codename;
// names keep their role, so a new Debian release moves both up.
var (
	Debian          = apt("debian", "Debian 13 (trixie)", "docker.io/library/debian:trixie-slim", false)
	DebianOldstable = apt("debian-oldstable", "Debian 12 (bookworm)", "docker.io/library/debian:bookworm-slim", true)
	DebianTesting   = apt("debian-testing", "Debian (testing)", "docker.io/library/debian:testing-slim", false)
	DebianSid       = apt("debian-sid", "Debian (sid)", "docker.io/library/debian:sid-slim", false)
)

// Ubuntu is the newest LTS, Ubuntu24 and Ubuntu22 the two before, pinned by version.
var (
	Ubuntu   = ubuntu("ubuntu", "Ubuntu 26.04 LTS (resolute)", "docker.io/library/ubuntu:26.04", false, true)
	Ubuntu24 = ubuntu("ubuntu24", "Ubuntu 24.04 LTS (noble)", "docker.io/library/ubuntu:24.04", true, true)
	Ubuntu22 = ubuntu("ubuntu22", "Ubuntu 22.04 LTS (jammy)", "docker.io/library/ubuntu:22.04", true, false)
)

// aptDockerClean is apt config of the Debian and Ubuntu images (no
// package's file): it turns off apt's package cache and deletes it after
// every dpkg run and apt update. Bash completes package names (apt install
// <TAB>) only from that cache (apt-cache --no-generate), so it goes.
const aptDockerClean = "/etc/apt/apt.conf.d/docker-clean"

// aptCleanUp ends an apt step: the downloaded packages go, the package
// cache is made again (apt-get clean deletes it too). It keeps both
// caches: without the source cache apt writes no package cache.
const aptCleanUp = "apt-get clean && apt-cache gencaches >/dev/null"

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
			// sshd's X11 forwarding (ssh -X) needs it.
			"xauth",
		},
		install: func(pkgs []string) string {
			return phaseMark("apt update") + " && rm -f " + aptDockerClean + " && " + aptGet + " update" +
				" && " + phaseMark("install") + " && " + aptGet + " install -y --no-install-recommends " + strings.Join(pkgs, " ") +
				// apt's lists stay (user F55): apt search/install work at once.
				" && " + phaseMark("clean up") + " && " + aptCleanUp
		},
		sysBashrc: "/etc/bash.bashrc",
		pkgHook:   hookDpkg,
		sshUnit:   "ssh.service",
		locale: func(l string) string {
			entry := shq.Quote(l + " UTF-8")
			return `if grep -qxF ` + entry + ` /usr/share/i18n/SUPPORTED; then printf '%s\n' ` + entry + ` >> /etc/locale.gen && locale-gen && update-locale LANG=` + shq.Quote(l) + `; ` +
				`else ` + warnMark(title+" has no locale "+l+": the machine keeps C.UTF-8") + `; fi`
		},
		localeConf: `update-locale LANG=C.UTF-8`,
		kernel:     initramfsTools(func(arch string) string { return "linux-image-" + arch }, "systemd-resolved"),
		guestNet:   networkd,
		// deb.debian.org is one fixed host (a CDN): nothing to pin.
		repoHosts:  []string{"deb.debian.org"},
		uidmapCaps: true,
		vimrcLocal: "/etc/vim/vimrc.local",
	}
}

// ubuntu removes the image's user ubuntu (uid 1000 may be the host's) and
// disables ssh.socket, which would hold port 22 against ssh.service.
// resolved: systemd-resolved is its own package (not on 22.04).
func ubuntu(name, title, from string, noFastfetch, resolved bool) *Distro {
	d := apt(name, title, from, noFastfetch)
	var net []string
	if resolved {
		net = []string{"systemd-resolved"}
	}
	d.kernel = initramfsTools(func(string) string { return "linux-image-virtual" }, net...)
	// The image's sources: archive and security on amd64, ports elsewhere.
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

// Fedora is the current release, pinned by number; FedoraRawhide the development branch.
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
			// sshd's X11 forwarding (ssh -X) needs it.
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
		kernel:      dracut(false, append(slices.Clone(selinuxPackages), "systemd-networkd", "systemd-resolved")...),
		guestNet:    networkd,
		SELinux:     true,
		repoPins:    fedoraPins,
		repoHosts:   []string{fedoraHost, codecsHost},
		vimrcLocal:  "/etc/vimrc.local",
	}
}

// fedoraHost pins Fedora's and EPEL's repositories in filtered mode;
// codecsHost serves Cisco's openh264 (enabled by default).
//
// dl.fedoraproject.org is the master mirror, meant for tier-1 mirrors and
// rate-limited at times
// (docs.fedoraproject.org/en-US/infra/sysadmin_sops/mastermirror/): a
// trade-off until a fixed public mirror is found.
const (
	fedoraHost = "dl.fedoraproject.org"
	codecsHost = "codecs.fedoraproject.org"
)

// fedoraOverride is dnf5's repo override drop-in: an empty metalink=
// unsets it; sections for absent repos are ignored.
const fedoraOverride = "/etc/dnf/repos.override.d/80-vmchamp-pins.repo"

// fedoraPins pin Fedora's repositories to fedoraHost and codecsHost.
// openh264's path needs the release number, which rawhide's $releasever is
// not: rpm -E %fedora is.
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

// epelPins swap EPEL's metalink for its baseurl on fedoraHost;
// epel-cisco-openh264 has no baseurl and gets codecsHost's.
var epelPins = []string{
	`for f in /etc/yum.repos.d/epel*.repo; do [ -e "$f" ] || continue; sed -i -E` +
		` -e 's|^metalink=(https://mirrors\.fedoraproject\.org/metalink\?repo=epel-cisco-openh264-([0-9]+)&arch=\$basearch)$|#metalink=\1\nbaseurl=https://` + codecsHost + `/openh264/epel/\2/$basearch/os/|'` +
		` -e 's|^metalink=|#metalink=|'` +
		` -e 's|^#baseurl=https://download\.example/pub/epel/|baseurl=https://` + fedoraHost + `/pub/epel/|' "$f"; done`,
}

// langpack is the locale for Fedora and EL, which ship glibc-langpack-<language>.
func langpack(title string) func(l string) string {
	return func(l string) string {
		lang, _, _ := strings.Cut(l, "_")
		lang, _, _ = strings.Cut(lang, ".")
		return `if dnf -y install glibc-langpack-` + shq.Quote(lang) + `; then printf 'LANG=%s\n' ` + shq.Quote(l) + ` > /etc/locale.conf; ` +
			`else ` + warnMark(title+" has no locale "+l+": the machine keeps C.UTF-8") + `; fi`
	}
}

// Arch is archlinux:latest, x86-64 only (the official image has no other).
// The image's keyring checks signatures (SigLevel Required).
var Arch = &Distro{
	Name: "arch", Title: "Arch Linux (rolling)", From: "docker.io/library/archlinux:latest",
	Arches:   []string{"amd64"},
	packages: pacmanPackages,
	// Drop the image's NoExtract, so man pages, docs and locales install.
	install:    pacmanInstall(`sed -i '/^NoExtract/{/etc\/pacman/!d}' /etc/pacman.conf`),
	sysBashrc:  "/etc/bash.bashrc",
	pkgHook:    hookPacman,
	sshUnit:    "sshd.service",
	locale:     localeGen("Arch Linux"),
	localeConf: `printf 'LANG=C.UTF-8\n' > /etc/locale.conf`,
	kernel:     mkinitcpio("linux"),
	guestNet:   networkd,
	// One fixed mirror for network mode filtered.
	repoPins:   []string{archPin},
	repoHosts:  []string{archHost},
	vimrcLocal: archVimrcLocal,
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
	repoPins:   cachyPins,
	repoHosts:  []string{cachyHost, archHost},
	vimrcLocal: archVimrcLocal,
}

// archVimrcLocal is for the Arch family's /etc/vimrc, which has no local file
// but runs "runtime! archlinux.vim": every archlinux.vim in 'runtimepath', in
// order, the system's own in /usr/share/vim/vimfiles first. The site
// directory's after/ comes later, and the user's vimrc after all of them.
const archVimrcLocal = "/usr/share/vim/vimfiles/after/archlinux.vim"

// pacmanPackages are the Arch family's names for the rest of common.
var pacmanPackages = []string{
	"vim", "systemd-sysvcompat", "openssh", "procps-ng", "util-linux", "shadow",
	"inetutils", "findutils", "xz", "openbsd-netcat", "iputils", "bind", "iproute2",
	// node (from mise, …) needs it; Arch splits it off gcc-libs now.
	"libatomic",
	// sshd's X11 forwarding (ssh -X) needs it.
	"xorg-xauth",
}

// pacmanInstall installs for the Arch family after the optional prep command.
func pacmanInstall(prep string) func(pkgs []string) string {
	return func(pkgs []string) string {
		// pacman's hooks fail in a build container with its sandbox on.
		pacman := "pacman --disable-sandbox --noconfirm"
		s := phaseMark("install") + " && "
		if prep != "" {
			s += prep + " && "
		}
		return s + pacman + " -Syu --needed " + strings.Join(pkgs, " ") +
			// Reinstall glibc for the locale sources the image lacks.
			" && " + phaseMark("locales") + " && " + pacman + " -S glibc" +
			" && " + phaseMark("clean up") + " && rm -rf /var/cache/pacman/pkg/*"
	}
}

// localeGen is the locale for the Arch family, via locale-gen.
func localeGen(title string) func(l string) string {
	return func(l string) string {
		entry := shq.Quote(l + " UTF-8")
		return `if grep -qxF ` + entry + ` /usr/share/i18n/SUPPORTED; then printf '%s\n' ` + entry + ` >> /etc/locale.gen && locale-gen && printf 'LANG=%s\n' ` + shq.Quote(l) + ` > /etc/locale.conf; ` +
			`else ` + warnMark(title+" has no locale "+l+": the machine keeps C.UTF-8") + `; fi`
	}
}

// cachyHost (a CDN) and archHost (GeoDNS) are the fixed mirrors in
// filtered mode.
const (
	cachyHost = "cdn77.cachyos.org"
	archHost  = "geo.mirror.pkgbuild.com"
)

// archPin writes a mirrorlist of archHost only; package updates leave a .pacnew.
const archPin = `printf '%s\n' '# vmchamp: network mode filtered' 'Server = https://` + archHost + `/$repo/os/$arch' > /etc/pacman.d/mirrorlist`

// cachyPins write each mirrorlist pacman.conf includes with one fixed host.
var cachyPins = []string{
	`printf '%s\n' '# vmchamp: network mode filtered' 'Server = https://` + cachyHost + `/repo/$arch/$repo' > /etc/pacman.d/cachyos-mirrorlist`,
	`printf '%s\n' '# vmchamp: network mode filtered' 'Server = https://` + cachyHost + `/repo/$arch_v3/$repo' > /etc/pacman.d/cachyos-v3-mirrorlist`,
	`printf '%s\n' '# vmchamp: network mode filtered' 'Server = https://` + cachyHost + `/repo/$arch_v4/$repo' > /etc/pacman.d/cachyos-v4-mirrorlist`,
	archPin,
}

// The EL distros, by major version. EPEL brings htop and fastfetch.
var (
	Alma8  = alma("8", true, "") // its iptables is nft only
	Alma9  = alma("9", false, "/usr/sbin/iptables-nft")
	Alma10 = alma("10", false, "/usr/sbin/iptables-nft")
)

// elPackages are the EL names for the rest of common.
var elPackages = []string{
	"vim-enhanced", "openssh-server", "openssh-clients", "procps-ng", "util-linux", "shadow-utils",
	"hostname", "findutils", "xz", "nmap-ncat", "iputils", "bind-utils", "iproute",
	// sshd's X11 forwarding (ssh -X) needs it.
	"xorg-x11-xauth",
}

// elInstall installs pkgs with pm after the repos commands. ulimit: rpm
// scriptlets close every possible fd, slow with a build's huge nofile limit.
func elInstall(pm, repos string, pkgs []string) string {
	return "ulimit -n 1024 && " + phaseMark("repositories") + " && " + repos +
		" && " + phaseMark("install") + " && " + pm + " -y install " + strings.Join(pkgs, " ") +
		" && " + phaseMark("clean up") + " && " + pm + " clean all"
}

func alma(v string, oldSSH bool, iptablesNft string) *Distro {
	vimrcLocal := "/etc/vimrc.local"
	if v == "8" {
		vimrcLocal = "" // its /etc/vimrc sources none
	}
	return &Distro{
		Name: "alma" + v, Title: "AlmaLinux " + v, From: "docker.io/library/almalinux:" + v,
		Arches:   []string{"amd64", "arm64"},
		pages64K: v == "8",
		// Its kernel-core needs linux-firmware (1.7 GB), so an update without
		// it is refused.
		KernelHeld: v == "8",
		packages:   append(slices.Clone(elPackages), "fastfetch"),
		install: func(pkgs []string) string {
			// The image may have curl-minimal, which curl replaces.
			return elInstall("dnf --setopt=install_weak_deps=False --allowerasing", "dnf -y install epel-release", pkgs)
		},
		pkgHook: hookDnf4,
		sshUnit: "sshd.service", oldSSH: oldSSH, iptablesNft: iptablesNft,
		locale:     langpack("AlmaLinux " + v),
		localeConf: `printf 'LANG=C.UTF-8\n' > /etc/locale.conf`,
		kernel:     dracut(v == "8", append(slices.Clone(selinuxPackages), "NetworkManager")...),
		guestNet:   networkManager,
		SELinux:    true,
		repoPins:   append([]string{almaPins}, epelPins...),
		repoHosts:  []string{almaHost, fedoraHost, codecsHost},
		vimrcLocal: vimrcLocal,
	}
}

// almaHost pins AlmaLinux's repositories in filtered mode.
const almaHost = "repo.almalinux.org"

// almaPins swap the mirrorlist for the commented-out baseurl (vault for the
// disabled debug and source repos).
const almaPins = `sed -i -E -e 's|^mirrorlist=|#mirrorlist=|' -e 's;^# ?baseurl=(https://(repo|vault)\.almalinux\.org/);baseurl=\1;' /etc/yum.repos.d/almalinux*.repo`
