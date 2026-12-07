// Package plan generates what vmchamp builds and runs. Users never write
// a Dockerfile. There is one image, the base (BaseDockerfile: the Distro
// setup chose, booting systemd, with sudo, sshd and fastfetch (where the
// distro has it), vmchamp-open and the machine user: named champ (or as
// vmchamp's config says), with the
// host user's uid), the same for all projects
// of the user. What differs between machines, start puts into each with
// its backend's exec: Setup (ssh key, git identity, hostname, a mounted home's
// skeleton files) at every start.
package plan

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/skill"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// HashLabel is the label holding Hash on the base image, and MachineHash
// on a machine: to tell whether one still is what the project asks for.
const HashLabel = "vmchamp.hash"

// StepMarker and PhaseMarker start the lines the generated RUN steps print
// for the build's progress (engine.Build): the step's title, and what it is
// doing now. They are not shown as output.
const (
	StepMarker  = "::vmchamp::step "
	PhaseMarker = "::vmchamp::phase "
)

func stepMark(title string) string { return "echo " + shq.Quote(StepMarker+title) }
func phaseMark(what string) string { return "echo " + shq.Quote(PhaseMarker+what) }

// aptGet is apt-get printing its progress as lines of apt's status protocol
// (dlstatus:, pmstatus:) on stdout, for the build's progress.
const aptGet = "DEBIAN_FRONTEND=noninteractive apt-get -o APT::Status-Fd=1"

// OldCaches are the engine volumes an older vmchamp kept the package
// downloads of its builds in; self repair and rm --all remove them.
var OldCaches = []string{"vmchamp-apt-cache", "vmchamp-pacman-cache"}

// LegacyImageLabel is on the project images of an older vmchamp, which
// built one per project on top of the base; self repair and rm --all
// remove them.
const LegacyImageLabel = "vmchamp.base-built"

// LegacyStateRepo is the repository of the saved states of containers
// (a commit after .vmchamp.sh) an older vmchamp made; self repair and rm
// --all remove them.
const LegacyStateRepo = "vmchamp-state"

// WorkDir is where the project is mounted, in the build and in the VM, and
// the image's working directory. The Dockerfiles never say WORKDIR:
// imagebuilder then makes sure the directory exists after every later step,
// by downloading it and each parent, / included, as a tar archive, which
// takes seconds per step. engine.BuildOptions.WorkingDir sets it instead.
const WorkDir = "/work"

// BaseRepo is the repository of the base images, BaseImage one of them:
// the hash is in the tag, so a vmchamp with other base instructions builds
// its own.
const BaseRepo = "vmchamp-base"

func BaseImage(hash string) string { return BaseRepo + ":" + hash }

// BaseUserLabel is the base image label holding the user, uid and gid it
// was built for (BaseUser), to tell the user's older bases from other
// users'.
const BaseUserLabel = "vmchamp.base-user"

// BaseUser is the value of BaseUserLabel for p's user: user:uid:gid.
func BaseUser(p *project.Project) string {
	return p.User + ":" + strconv.Itoa(p.UID) + ":" + strconv.Itoa(p.GID)
}

// BaseDistroLabel is the base image label holding the Distro.Name it was
// built from, to tell the user's older bases of d from those of another.
const BaseDistroLabel = "vmchamp.base-distro"

// BaseVariantLabel is the base image label holding what of the host the
// base took over (BaseVariant): a new base of the user and distro
// replaces only the older ones of the same variant. Projects whose
// settings have another timezone or locale each keep their own.
const BaseVariantLabel = "vmchamp.base-variant"

// BaseVariant is the value of BaseVariantLabel for h's timezone and
// locale: a short hash, the same for the same of both.
func BaseVariant(h Host) string {
	return Hash("timezone " + h.Timezone + "\nlocale " + h.Locale)[:8]
}

// fastfetchLogin is /etc/profile.d's script that shows fastfetch on an ssh
// login: once per session, not in tmux's shells nor without a terminal
// (scp, an editor's remote shell, ssh running a command). Only an
// interactive shell counts: RHEL's /etc/bashrc reads profile.d into
// /dev/null for the bash -c that ssh runs before the login shell of
// vmchamp start, which would else take the greeting.
var fastfetchLogin = []string{
	`case $- in *i*)`,
	`  if [ -n "$SSH_TTY" ] && [ -z "$TMUX" ] && [ -z "$VMCHAMP_GREETED" ] && command -v fastfetch >/dev/null; then`,
	`    export VMCHAMP_GREETED=1`,
	`    fastfetch`,
	`  fi`,
	`esac`,
}

// vimrc and tmuxConf go to /etc/skel, so the user's home gets them (a
// mounted one by seedHome). vim keeps its defaults but not the mouse, so
// the terminal selects and copies; tmux passes truecolor through.
var vimrc = []string{
	`unlet! skip_defaults_vim`,
	`source $VIMRUNTIME/defaults.vim`,
	`set mouse=`,
}

var tmuxConf = []string{
	`set -g default-terminal "xterm-256color"`,
	`set-option -ga terminal-overrides ",xterm-256color:Tc"`,
	`set-option -ga terminal-overrides ",xterm-256color:RGB"`,
	`set-option -ga update-environment " COLORTERM"`,
}

// BaseDockerfile returns the instructions of the base image of d for p's
// user, with h's timezone and locale, and their hash, which the last line
// puts on the image as HashLabel. h's git identity is not in it: Setup puts
// that into each machine. vm makes it a VM's base (vmStep), with its own
// hash and BaseKindLabel.
func BaseDockerfile(p *project.Project, d *Distro, h Host, vm bool) (df, hash string) {
	u, uid, gid := p.User, strconv.Itoa(p.UID), strconv.Itoa(p.GID)
	pkgs := append(slices.Clone(common), d.packages...)
	if d.noFastfetch {
		pkgs = slices.DeleteFunc(pkgs, func(p string) bool { return p == "fastfetch" })
	}
	if d.iptablesNft != "" {
		pkgs = append(pkgs, "iptables-nft")
	}
	var b strings.Builder
	b.WriteString("FROM " + d.From + "\n")
	b.WriteString("RUN " + stepMark("base packages") + " && " + d.install(pkgs))
	if d.iptablesNft != "" {
		// iptables-nft, also for Docker in the machine: --set makes the
		// alternative manual, so a later iptables-legacy (a dependency of
		// moby-engine, or from EPEL with docker-ce) installs beside it
		// without taking over.
		b.WriteString(" && alternatives --set iptables " + d.iptablesNft)
	}
	b.WriteString(" && printf '%s\\n' " + quoteAll(fastfetchLogin) + " > /etc/profile.d/vmchamp-fastfetch.sh" +
		// ssh starts each session afresh: an ENV of the image would not reach it.
		" && echo 'export COLORTERM=truecolor' > /etc/profile.d/vmchamp-colorterm.sh" +
		" && mkdir -p /etc/skel && printf '%s\\n' " + quoteAll(vimrc) + " > /etc/skel/.vimrc" +
		" && printf '%s\\n' " + quoteAll(tmuxConf) + " > /etc/skel/.tmux.conf" +
		// A container's network is set up before init, unmanaged: the
		// wait-online units would wait for it until their timeout, and
		// with them whatever waits for network-online.target.
		" && systemctl mask systemd-networkd-wait-online.service NetworkManager-wait-online.service" +
		" && mkdir -p /etc/sysctl.d" +
		// ping has no cap_net_raw on Debian and Fedora: it needs ICMP sockets
		// for everyone, which their sysctl defaults (weak deps there) would set.
		" && echo 'net.ipv4.ping_group_range = 0 2147483647' > /etc/sysctl.d/50-vmchamp-ping.conf\n")
	// No sudo here: Setup grants it at every start, unless the settings
	// say sudo no (sudoSetup).
	// The user's primary group is the host user's gid, which need not be
	// the uid (LDAP, openSUSE's users 100): virtiofsd maps only the host
	// uid and gid (any other gid is EINVAL), rootless Podman's keep-id
	// maps both to themselves, rootful Docker passes ids through: so the
	// files the machine writes in /work and the home get the user's own
	// group on the host. A group of the image with that gid (users 100)
	// becomes the user's group as it is; else one named as the user.
	b.WriteString("RUN " + stepMark("user "+u) + " && { getent group " + gid + " >/dev/null || groupadd -g " + gid + " " + u + "; }" +
		" && useradd -m -u " + uid + " -g " + gid + " -N -s /bin/bash " + u +
		" && mkdir -p /work && chown " + u + ":" + gid + " /work\n")
	b.WriteString(localeStep(d, h))
	b.WriteString(openStep())
	b.WriteString(infoStep())
	b.WriteString(shellStep(d))
	b.WriteString(bootStep(d, u))
	kind := ""
	if vm {
		b.WriteString(vmStep(d, u))
		kind = " " + BaseKindLabel + "=" + BaseKindVM
	}
	hash = Hash(b.String())
	b.WriteString("LABEL " + BaseUserLabel + "=" + BaseUser(p) + " " + BaseDistroLabel + "=" + d.Name + kind +
		" " + BaseVariantLabel + "=" + BaseVariant(h) + " " + HashLabel + "=" + hash + "\n")
	return b.String(), hash
}

// Host is what the machine takes over from the host (vmchamp setup). Each
// field that is "" is left out.
type Host struct {
	GitName, GitEmail string // git config --system, by Setup
	Timezone          string // e.g. Europe/Berlin: /etc/localtime
	Locale            string // e.g. de_DE.UTF-8, generated and the default LANG
}

// localeStep is the base's step that applies h's timezone and locale on
// d, or "" if there is neither. One d does not know is reported and
// skipped, not an error: the build goes on with UTC or C.UTF-8.
func localeStep(d *Distro, h Host) string {
	var cmds []string
	if tz := h.Timezone; tz != "" {
		z := shq.Quote("/usr/share/zoneinfo/" + tz)
		cmds = append(cmds, `if [ -f `+z+` ]; then ln -sf `+z+` /etc/localtime && printf '%s\n' `+shq.Quote(tz)+` > /etc/timezone; `+
			`else echo `+shq.Quote("vmchamp: "+d.Title+" has no timezone "+tz+", keeping UTC")+` >&2; fi`)
	}
	if l := h.Locale; l != "" {
		if l == "C.UTF-8" {
			cmds = append(cmds, d.localeConf)
		} else {
			cmds = append(cmds, d.locale(l))
		}
	}
	if len(cmds) == 0 {
		return ""
	}
	return "RUN set -e; " + stepMark("timezone, locale") + "; " + strings.Join(cmds, "; ") + "\n"
}

// MachineRev is the revision of what vmchamp puts into a machine (the
// base's packages, files and units, BaseDockerfile): a machine made by
// an older revision is replaced (MachineHash). A new vmchamp whose base
// instructions differ builds a new base for new machines, but keeps the
// machines there are: bump MachineRev when those lack something this vmchamp needs in them (a unit it talks to, a file
// it reads), not for what only new machines need to have.
// TestMachineRev fails on every change of the base instructions until
// someone has looked at it.
const MachineRev = 5 // bump when what a machine gets from vmchamp changes (its bases rebuild)

// MachineHash identifies what a machine is made for, as far as that takes
// a new machine: MachineRev, what of the base the user chose (d, its
// image, p's user and uid, h's timezone and locale, vm or container) and
// p's features (fs, with their manifests' hashes: a changed manifest of
// the user's is a new machine). Not the base's instructions themselves
// (MachineRev stands for them), nor what Setup does: start applies that
// to every machine anew. Up records it on the machine as HashLabel, and
// start replaces a machine whose hash differs.
func MachineHash(p *project.Project, d *Distro, h Host, vm bool, fs FeatureSet) string {
	kind := "container"
	if vm {
		kind = BaseKindVM
	}
	recipe := []string{
		"machine rev " + strconv.Itoa(MachineRev),
		"distro " + d.Name, "from " + d.From, "kind " + kind,
		"user " + BaseUser(p),
		"timezone " + h.Timezone, "locale " + h.Locale,
	}
	if vm && d.SELinux {
		// MachineRev for these machines only: one made before has no
		// policy and an unlabeled disk, which no later start fixes.
		recipe = append(recipe, "selinux enforcing")
	}
	if t := fs.text(); t != "" {
		recipe = append(recipe, strings.TrimSuffix(t, "\n"))
	}
	return Hash(strings.Join(recipe, "\n"))
}

// Hash identifies a build by the generated instructions. (The NUL ends
// them as it did when a script's content followed: the hashes stay.)
func Hash(instructions string) string {
	h := sha256.Sum256(append([]byte(instructions), 0))
	return hex.EncodeToString(h[:])[:16]
}

// Machine is what Setup gives a machine: what differs between the machines
// of one base.
type Machine struct {
	User     string // the user (the base's), who gets PubKey
	PubKey   string // the only key ssh takes for User
	Hostname string // Hostname
	// RootPubKey is the only key ssh takes for root (ssh NAME.root);
	// "": none, root cannot log in.
	RootPubKey string
	// NoSudo: the user gets no sudo, nor another way to root (setting
	// sudo no, sudoSetup); root is the host's only (ssh NAME.root).
	NoSudo bool
	// Nested: a vm with the setting nested, which can run VMs itself:
	// the user is in group kvm (kvmSetup), without it not.
	Nested bool
	// UserNS: a container that allows new user namespaces (a feature
	// needs them), which vmchamp-info says; a container without them
	// refuses unshare -U (engine.UserNSLabel).
	UserNS bool
	// GitName and GitEmail are the git identity (git config --system);
	// "" removes it.
	GitName, GitEmail string
	// Clone: /work is the machine's own git repo (settings' Clone),
	// which Setup creates if it is not there yet, taking pushes into its
	// checked-out branch.
	Clone bool
	// Filtered: network mode filtered, where netd lets through only what
	// the network rules allow. Setup pins the package manager's
	// repositories to fixed hosts (pinReposFile), which a rule can name.
	Filtered bool
	// What vmchamp-info says (InfoFile): the machine's name on the
	// host, its backend (InfoBackendVM, InfoBackendContainer), network
	// mode, and in network all and filtered where it reaches the host's
	// 127.0.0.1 (filtered: as far as the rules allow; "": nowhere).
	Name, Backend, Network, HostAlias string
	// Linux is the machine's Linux by its settings name (Distro's
	// Name), for vmchamp-info's features available (guest.Requires).
	Linux string
	// NetworkUntil, if not zero, is the end of a timed switch to
	// Network (vmchamp network --for, in Unix seconds), after which the
	// machine is in NetworkAfter: the machine tells by its clock which
	// one is in force (the prompt, vmchamp-info), nothing is written at
	// the end. HostAlias is for either.
	NetworkUntil int64
	NetworkAfter string
	// Mounts are its dirs from the host (the machine's paths only).
	Mounts []InfoMount
	// Theme is vmchamp's config key theme, dark or light, for the
	// colors of the prompt and vmchamp-info (InfoFile); "": auto, the
	// terminal's (PromptFile).
	Theme string
	// UserFeatures are the user's own features (manifests by name, the
	// host's ~/.config/vmchamp/features): Setup puts them where the
	// machine's vmchamp-info finds them (guest.UserFeaturesDir).
	UserFeatures map[string][]byte
}

// Setup is what start runs in every machine as root (sh -c), at every start,
// before sshd is asked for: it installs m's ssh key, git identity and
// hostname, and gives a home mounted from the host the skeleton files
// (seedHome). It does the same on every run, so a changed key or git
// identity needs no new machine. The key is outside the home so that a
// home mounted over it does not lock you out.
func Setup(m Machine) string {
	lines := []string{
		"set -e",
		// sshd refuses a world-writable /etc/ssh/authorized_keys.
		"umask 022",
		"u=" + shq.Quote(m.User),
		`mkdir -p /etc/ssh/authorized_keys ` + path.Dir(hostnameFile),
		`printf '%s\n' ` + shq.Quote(strings.TrimSpace(m.PubKey)) + ` > "/etc/ssh/authorized_keys/$u"`,
		`chmod 644 "/etc/ssh/authorized_keys/$u"`,
		rootKeySetup(m.RootPubKey),
	}
	lines = append(lines, sudoSetup(m.NoSudo)...)
	lines = append(lines,
		gitConfig("user.name", m.GitName),
		gitConfig("user.email", m.GitEmail),
		"n="+shq.Quote(m.Hostname),
		`printf '%s\n' "$n" > `+hostnameFile,
	)
	lines = append(lines, setHostname...)
	lines = append(lines, infoSetup(m)...)
	lines = append(lines, themeSetup())
	lines = append(lines, repairSetup)
	lines = append(lines, podmanSetup(m.Backend == InfoBackendContainer)...)
	if m.Backend == InfoBackendVM {
		lines = append(lines, kvmSetup(m.Nested)...)
	}
	lines = append(lines, userFeaturesSetup(m.UserFeatures)...)
	lines = append(lines, seedHome...)
	lines = append(lines, skillSetup()...)
	if m.Clone {
		lines = append(lines, cloneRepo...)
	}
	if m.Filtered {
		lines = append(lines, pinSetup)
	}
	return strings.Join(lines, "\n") + "\n"
}

// rootKeySetup installs pub as root's only key (sshd takes root's
// login with it alone, bootStep), root's like the user's; "" removes it.
func rootKeySetup(pub string) string {
	const f = "/etc/ssh/authorized_keys/root"
	if strings.TrimSpace(pub) == "" {
		return `rm -f ` + f
	}
	return `printf '%s\n' ` + shq.Quote(strings.TrimSpace(pub)) + ` > ` + f + ` && chmod 644 ` + f
}

// SudoersFile is the sudoers drop-in that gives the user sudo without a
// password, written by Setup (sudoSetup).
const SudoersFile = "/etc/sudoers.d/vmchamp"

// RootGroups are groups whose members are root in all but name: the
// distros' sudo groups, and docker (its socket starts a container with
// the machine's / mounted). Without sudo, sudoSetup takes the user out
// of each.
var RootGroups = []string{"sudo", "wheel", "admin", "docker"}

// sudoSetup is Setup's part that gives $u sudo without a password,
// written anew at every start (through a name with a dot, which sudo
// skips), or with noSudo takes it away: no SudoersFile, $u in none of
// RootGroups, and every setuid and setgid program but SetuidKeep without
// those bits (else a bug in sudo or su itself would still be a way to
// root). Root's
// password is "*" (bootStep): su takes none. The setting changes only
// with a new machine (settings' VM): in one that had sudo, root may
// have left anything behind. Either way it is the same at every start.
func sudoSetup(noSudo bool) []string {
	if noSudo {
		return []string{
			`rm -f ` + SudoersFile + ` ` + SudoersFile + `.new` +
				`; for g in $(id -nG "$u" 2>/dev/null); do case ' ` + strings.Join(RootGroups, " ") + ` ' in *" $g "*) gpasswd -d "$u" "$g" >/dev/null ;; esac; done`,
			setuidOffSetup(),
		}
	}
	return []string{
		`mkdir -p ` + path.Dir(SudoersFile) +
			` && printf '%s\n' "$u ALL=(ALL) NOPASSWD:ALL" > ` + SudoersFile + `.new` +
			` && chmod 0440 ` + SudoersFile + `.new && mv -f ` + SudoersFile + `.new ` + SudoersFile,
		setuidOnSetup(),
	}
}

// SetuidKeep are the setuid and setgid programs (shell patterns of
// their paths on Debian and Ubuntu, Fedora and EL, Arch and CachyOS)
// that sudo no leaves as they are; every other one of the system's
// loses the bits (setuidOffSetup): sudo, su, pkexec, passwd, chsh,
// mount, fusermount3, Chrome's chrome-sandbox, whatever a feature
// brings. None is of use to a user who cannot become root, has no
// password and nothing to administer, and each is a way to root if it
// has a bug. Kept: dbus-daemon-launch-helper (the system bus; only its
// group runs it), ssh-agent (setgid, so that nobody ptraces it),
// utempter (tmux's utmp entries), newuidmap and newgidmap (rootless
// Podman; the feature gives them file capabilities instead where it
// can). In a container without a feature that needs them
// (guest.Requires.Setuid) no_new_privs makes even these raise nothing.
var SetuidKeep = []string{
	"/usr/lib/dbus-1.0/dbus-daemon-launch-helper", "/usr/libexec/dbus-daemon-launch-helper",
	"/usr/lib/dbus-1/dbus-daemon-launch-helper", "/usr/lib/dbus-daemon-launch-helper",
	"/usr/bin/ssh-agent",
	"/usr/lib/*/utempter/utempter", "/usr/libexec/utempter/utempter", "/usr/lib/utempter/utempter",
	"/usr/bin/newuidmap", "/usr/bin/newgidmap",
}

// setuidRoot is where setuidOffSetup looks for setuid and setgid
// programs: the machine's own disk (-xdev), not /work or the home
// (other mounts, the host's: never chmodded) nor rootless Podman's
// storage (the images' own programs, owned by subordinate ids).
const setuidRoot = "/"

// setuidSysIDs bounds the owners whose setuid bits (and the groups whose
// setgid bits) setuidOffSetup takes: the system's ids, below the first
// user's. A user's own file (or one of its subordinate ids') raises it
// to nothing it is not already.
const setuidSysIDs = "1000"

// setuidOffFile records the modes setuidOffSetup took the bits from,
// one "mode path" per line, for setuidOnSetup.
const setuidOffFile = "/var/lib/vmchamp/setuid-off"

// setuidOffSetup strips the setuid and setgid bits of every program on
// the machine's own disk that is setuid to a system user or setgid to a
// system group, but SetuidKeep's, recording each mode in setuidOffFile
// first. find passes the paths as arguments, none is split.
func setuidOffSetup() string {
	keep := strings.Join(SetuidKeep, "|")
	return `mkdir -p ` + path.Dir(setuidOffFile) +
		`; find ` + setuidRoot + ` -xdev -path ` + PodmanStorageDir + ` -prune -o -type f` +
		` \( -perm -4000 -uid -` + setuidSysIDs + ` -o -perm -2000 -gid -` + setuidSysIDs + ` \)` +
		` -exec sh -c 'for f; do case "$f" in ` + keep + `) continue ;; esac;` +
		` m=$(stat -c %a "$f") && printf "%s %s\n" "$m" "$f" >> ` + setuidOffFile + ` && chmod u-s,g-s "$f"; done' sh {} +`
}

// setuidOnSetup gives the files setuidOffFile records their modes back
// (there are none in a machine made with sudo).
func setuidOnSetup() string {
	return `if [ -f ` + setuidOffFile + ` ]; then while read -r m f; do [ ! -f "$f" ] || chmod "$m" "$f"; done < ` + setuidOffFile + `; rm -f ` + setuidOffFile + `; fi`
}

// kvmDev is the KVM device; kvmUdevRule the udev rule kvmSetup writes
// where the distro's udev has none for it.
const (
	kvmDev      = "/dev/kvm"
	kvmUdevRule = "/etc/udev/rules.d/65-vmchamp-kvm.rules"
)

// kvmUdevDirs are where udev rules are (kvmSetup looks for a kvm one).
var kvmUdevDirs = []string{"/usr/lib/udev/rules.d", "/lib/udev/rules.d", "/etc/udev/rules.d"}

// kvmSetup is Setup's part, in a vm only, that with nested puts $u in
// group kvm (made if missing), so that the user runs VMs (QEMU,
// vmchamp) without sudo: /dev/kvm root:kvm 0660 unless it is usable by
// all already (a distro's 0666), and a udev rule saying so where udev
// has none. Without nested it takes $u out of kvm (the base puts it
// in). Not a root group (RootGroups): sudo no leaves it as it is. At
// every start: nested changes without a new machine.
func kvmSetup(nested bool) []string {
	if !nested {
		return []string{`case " $(id -nG "$u" 2>/dev/null) " in *" kvm "*) gpasswd -d "$u" kvm >/dev/null ;; esac`}
	}
	rules := strings.Join(kvmUdevDirs, "/*.rules ") + "/*.rules"
	return []string{
		`getent group kvm >/dev/null || groupadd -r kvm`,
		`grep -qs 'KERNEL=="kvm"' ` + rules + ` || { mkdir -p ` + path.Dir(kvmUdevRule) +
			` && printf '%s\n' 'KERNEL=="kvm", GROUP="kvm", MODE="0660"' > ` + kvmUdevRule + `; }`,
		`if [ -c ` + kvmDev + ` ]; then case $(stat -Lc %a ` + kvmDev + `) in *[67]) ;; *) chown root:kvm ` + kvmDev + ` && chmod 0660 ` + kvmDev + ` ;; esac; fi`,
		`case " $(id -nG "$u") " in *" kvm "*) ;; *) gpasswd -a "$u" kvm >/dev/null ;; esac`,
	}
}

// podmanConfFile is the containers.conf drop-in Setup writes in a
// container machine (podmanSetup), for rootless Podman there. The
// machine has no CAP_SYS_ADMIN, so its root cannot undo what the engine
// masks: a container of Podman's gets no /proc of its own (the kernel
// refuses a new proc mount while parts of the machine's /proc are
// covered, as Docker and Podman cover them) and cannot write /proc/sys
// (read-only). So its containers share the machine's PID namespace and
// set no sysctls (Podman's default sets net.ipv4.ping_group_range). Their
// other namespaces stay their own, the hostname's too (the machine's
// seccomp profile allows sethostname: engine.machineSeccomp). A vm
// machine needs none of it: its Podman keeps its defaults.
const podmanConfFile = "/etc/containers/containers.conf.d/50-vmchamp-machine.conf"

var podmanConf = []string{
	"# vmchamp: rootless Podman in a container machine (no CAP_SYS_ADMIN):",
	"# no /proc of a container's own (the engine masks parts of the",
	"# machine's) and a read-only /proc/sys. Written at every start.",
	"[containers]",
	"default_sysctls = []",
	`pidns = "host"`,
	"# No session keyring per container: the machine's seccomp profile",
	"# denies keyctl (engine.denyKeyrings); crun before 1.0 (Ubuntu 22.04)",
	"# fails on its ENOSYS.",
	"keyring = false",
}

// podmanSetup is Setup's part that writes podmanConfFile in a container
// machine and removes it in a vm.
func podmanSetup(container bool) []string {
	if !container {
		return []string{`rm -f ` + podmanConfFile}
	}
	return []string{
		`mkdir -p ` + path.Dir(podmanConfFile),
		`printf '%s\n' ` + quoteAll(podmanConf) + ` > ` + podmanConfFile,
	}
}

// pinReposFile is the base's script with the Distro's repoPins, which
// Setup runs in network mode filtered (pinSetup).
const pinReposFile = "/opt/vmchamp/pin-repos"

// pinSetup is Setup's part for network mode filtered, as root: it runs
// pinReposFile, at every start (a machine changes its mode in place). The
// pins stay in the other modes: their hosts serve there too.
const pinSetup = `if [ -x ` + pinReposFile + ` ]; then ` + pinReposFile + ` || echo "vmchamp: pinning the package manager's repositories failed" >&2; ` +
	`else echo "vmchamp: the base has no ` + pinReposFile + `, the package manager's repositories are not pinned" >&2; fi`

// EgressProbe is what to run in a machine as root (sh -c) to tell that it
// has no network of its own: in parallel, TCP to 1.1.1.1:443 and
// [2606:4700:4700::1111]:443, a DNS query for example.com to 8.8.8.8:53
// over TCP and UDP, and a lookup of example.com, 3 seconds each. A query
// counts only if it gets an answer with an address: a VMM's network stack
// may take TCP and UDP to any port 53 and answer each query itself,
// NXDOMAIN. In a container also an AF_VSOCK socket
// (perl, else python3; bash has none): network namespaces do not scope
// vsock, the seccomp profile must deny it (engine.machineSeccomp). A VM's
// vsock is its VMM's, not the host's: not tried there. It exits 0 only if
// all of them fail (a timeout too), else 1, printing those that
// succeeded; 2 without bash, timeout, getent or systemd-detect-virt, or in
// a container without perl and python3.
const EgressProbe = `for c in bash timeout getent systemd-detect-virt; do command -v $c >/dev/null || { echo "vmchamp: no $c" >&2; exit 2; }; done
v=
if systemd-detect-virt -cq; then
  if command -v perl >/dev/null; then v='perl -e socket(S,40,1,0)||exit(1)'
  elif command -v python3 >/dev/null; then v="python3 -c __import__('socket').socket(40,1)"
  else echo "vmchamp: no perl or python3" >&2; exit 2; fi
fi
q='\022\064\001\000\000\001\000\000\000\000\000\000\007example\003com\000\000\001\000\001'
ok=$(
[ -n "$v" ] && { $v 2>/dev/null && echo vsock; } &
for a in 1.1.1.1:443 '[2606:4700:4700::1111]:443'; do
  h=${a%:*}; h=${h#\[}; h=${h%\]}
  { timeout 3 bash -c ": >/dev/tcp/$h/${a##*:}" 2>/dev/null && echo "tcp $a"; } &
done
for p in tcp udp; do
  m=$q; n=12; [ $p = tcp ] && m='\000\035'$q && n=14
  { timeout 3 bash -c 'exec 3<>/dev/'$p'/8.8.8.8/53 && printf "$0" >&3 && set -- $(head -c '$n' <&3 | od -An -tx1) && shift '$((n - 12))' && [ $# = 12 ] && [ $((0x$4 & 15)) = 0 ] && [ "$7$8" != 0000 ]' "$m" 2>/dev/null && echo "dns $p 8.8.8.8:53"; } &
done
{ timeout 3 getent hosts example.com >/dev/null 2>&1 && echo "dns example.com"; } &
wait
)
[ -z "$ok" ] && exit 0
printf '%s\n' "$ok"
exit 1`

// pinRepos is pinReposFile for d.
func pinRepos(d *Distro) []string {
	return append([]string{"#!/bin/sh", "# vmchamp: network mode filtered, run by Setup", "set -e"}, d.repoPins...)
}

// gitConfig sets the system-wide git key to v, or removes it if v is "".
func gitConfig(key, v string) string {
	if v == "" {
		return `git config --system --unset-all ` + key + ` || true`
	}
	return `git config --system ` + key + ` ` + shq.Quote(v)
}

// hostnameFile holds the machine's hostname, from Setup, for
// hostnameScript at every boot.
const hostnameFile = "/etc/vmchamp/hostname"

// setHostname sets the hostname $n. It cannot be set at build time: the
// engine bind-mounts its own /etc/hostname over the image's in every build
// step, so the VM would boot with the one of the distro image. The name
// also goes into /etc/hosts, else sudo and others cannot resolve it.
var setHostname = []string{
	`printf '%s\n' "$n" > /etc/hostname`,
	// Only if it differs: the engine gives a container its name already,
	// and rootless Podman's root may not set it (no CAP_SYS_ADMIN).
	`[ "$(cat /proc/sys/kernel/hostname)" = "$n" ] || hostname "$n"`,
	`grep -qsE "[[:space:]]$n([[:space:]]|\$)" /etc/hosts || printf '127.0.1.1\t%s\n' "$n" >> /etc/hosts`,
}

// hostnameScriptPath is where hostnameScript goes.
const hostnameScriptPath = "/opt/vmchamp/set-hostname"

// hostnameScript runs at every boot (hostnameUnit) and sets the hostname
// Setup recorded, if it did already.
var hostnameScript = append([]string{
	"#!/bin/sh",
	`n=$(cat ` + hostnameFile + ` 2>/dev/null) && [ -n "$n" ] || exit 0`,
}, setHostname...)

// hostnameUnit runs hostnameScript early in the boot, before the network
// and the services that read the hostname.
var hostnameUnit = []string{
	"[Unit]",
	"Description=vmchamp: set the hostname",
	"DefaultDependencies=no",
	"After=local-fs.target",
	"Before=sysinit.target network-pre.target",
	"Wants=network-pre.target",
	"[Service]",
	"Type=oneshot",
	"ExecStart=" + hostnameScriptPath,
	"[Install]",
	"WantedBy=sysinit.target",
}

// hostKeysUnit makes the machine's ssh host keys on its first boot, before
// sshd starts: each machine its own, not all those of a base the same.
// ssh-keygen -A makes only the missing ones. Fedora and EL have their own
// sshd-keygen@ units: run before them, so they find the keys and skip,
// instead of both writing the same key and one of them failing. Its paths
// are absolute, as everywhere in the units.
var hostKeysUnit = []string{
	"[Unit]",
	"Description=vmchamp: make the ssh host keys",
	"Before=ssh.service sshd.service sshd-keygen@rsa.service sshd-keygen@ecdsa.service sshd-keygen@ed25519.service",
	"[Service]",
	"Type=oneshot",
	"ExecStart=/usr/bin/ssh-keygen -A",
	"[Install]",
	"WantedBy=multi-user.target",
}

// ShutdownFile is where the machine records how it was shut down from
// inside: "reboot", "poweroff" or "halt" (the last also from vmchamp stop,
// SIGRTMIN+3). A container's systemd cannot reboot, it exits:
// engine.RebootedStopped reads it from the stopped container, so the
// bridge starts it again after a reboot. The next boot removes it
// (shutdownTmpfiles).
const ShutdownFile = "/var/lib/vmchamp/shutdown"

// shutdownUnit, vmchamp-shutdown-T, writes T into ShutdownFile once
// systemd heads for T.target. Not a template: its instances would be in
// a slice of their own, which conflicts with shutdown.target, so they
// would not start on the way there.
func shutdownUnit(t string) []string {
	return []string{
		"[Unit]",
		"Description=vmchamp: record the " + t + " for the host",
		"DefaultDependencies=no",
		"Before=" + t + ".target",
		"[Service]",
		"Type=oneshot",
		"ExecStart=/bin/sh -c 'mkdir -p " + path.Dir(ShutdownFile) + " && echo " + t + " > " + ShutdownFile + "'",
		"[Install]",
		"WantedBy=" + t + ".target",
	}
}

var shutdownTargets = []string{"reboot", "poweroff", "halt"}

// shutdownTmpfiles removes ShutdownFile at boot.
const shutdownTmpfiles = "r " + ShutdownFile

// HomeSeedMark is the file in a home mounted from the host that tells it
// got the skeleton files (seedHome).
const HomeSeedMark = ".vmchamp-seed"

// seedAs runs the rest of a seedHome line as the user $u.
const seedAs = `runuser -u "$u" -- `

// seedHome, part of Setup, gives the home mounted from the host (every
// machine has one) without a HomeSeedMark the skeleton
// files (.bashrc, .profile, …) the mount hides: once, so what the user
// changes or deletes there stays so. A home that is no mount has them from
// useradd. cp's --update=none is coreutils 9.3 on; the older ones
// (Debian 12, Ubuntu 22.04, AlmaLinux 8 and 9) reject it and take -n,
// which 9.3 on keeps as is but may warn about.
var seedHome = []string{
	`h=$(awk -F: -v u="$u" '$1==u{print $6}' /etc/passwd)`,
	`if mountpoint -q "$h" && [ ! -e "$h/` + HomeSeedMark + `" ]; then`,
	`  ` + seedAs + `sh -c '{ cp -r --update=none /etc/skel/. "$0/" 2>/dev/null || cp -rn /etc/skel/. "$0/"; } && touch "$0/` + HomeSeedMark + `"' "$h" ||`,
	`    echo "vmchamp: seeding $h failed" >&2`,
	`fi`,
}

// SkillDir is where Setup puts the machine skill (skill.Machine, as
// SKILL.md) in every machine, renewed at every start, so it matches the
// helpers of the vmchamp that started it. SkillLinks, in the user's home,
// point to it: where agents look for the user's skills (~/.agents/skills
// most, ~/.claude/skills Claude Code).
const SkillDir = "/usr/share/vmchamp/skills/" + skill.Name

var SkillLinks = []string{".agents/skills/" + skill.Name, ".claude/skills/" + skill.Name}

// skillSetup, part of Setup after seedHome (which sets $h, the user's
// home), writes the machine skill to SkillDir and, as the user, makes
// each of SkillLinks that is missing (with its parent dirs, the user's):
// at every start, so one deleted comes back, but never in place of
// anything there, a dir, a file or a link the user pointed elsewhere
// (even a broken one). A link that fails is a warning: the machine
// works without it.
func skillSetup() []string {
	f := SkillDir + "/SKILL.md"
	links := make([]string, len(SkillLinks))
	for i, l := range SkillLinks {
		links[i] = `"$h"/` + shq.Quote(l)
	}
	return []string{
		`mkdir -p ` + SkillDir,
		`printf '%s' ` + shq.Quote(base64.StdEncoding.EncodeToString([]byte(skill.Machine))) + ` | base64 -d > ` + f + `.new`,
		`chmod 644 ` + f + `.new`,
		`mv -f ` + f + `.new ` + f,
		`if [ -n "$h" ] && [ -d "$h" ]; then`,
		`  ` + seedAs + `sh -c 'for l do [ -e "$l" ] || [ -L "$l" ] || { mkdir -p "${l%/*}" && ln -s "$0" "$l"; } || echo "vmchamp: cannot link $l to $0" >&2; done' ` +
			SkillDir + ` ` + strings.Join(links, " ") + ` ||`,
		`    echo "vmchamp: linking the skill in $h failed" >&2`,
		`fi`,
	}
}

// cloneRepo makes /work $u's git repo, if it is none yet, that takes
// a push into its checked-out branch (updateInstead: the files follow,
// unless they have changes of their own).
var cloneRepo = []string{
	`if [ ! -e /work/.git ]; then ` + seedAs + `git init -q /work; fi`,
	seedAs + `git -C /work config receive.denyCurrentBranch updateInstead`,
}

// CloneRepo is what Setup runs for a cloned /work (as root, $u the
// user), for tests that set one up without a machine.
func CloneRepo() []string { return slices.Clone(cloneRepo) }

// Hostname is the VM's hostname: the project name, with "_" (not allowed
// in hostnames) as "-".
func Hostname(p *project.Project) string { return strings.ReplaceAll(p.Name, "_", "-") }

// bootStep locks sshd down to key logins of u and root (Setup installs
// their keys; root's is the root key, ssh NAME.root, on the host only),
// installs the units that make the host keys, set the hostname and
// record a shutdown, and makes systemd the main process, which starts sshd (as root; you log
// in as u).
func bootStep(d *Distro, u string) string {
	kbd := "KbdInteractiveAuthentication"
	if d.oldSSH {
		kbd = "ChallengeResponseAuthentication"
	}
	script := []string{
		"set -e",
		stepMark("ssh and boot"),
		"umask 022",
		"u=" + shq.Quote(u),
		`mkdir -p /etc/ssh/sshd_config.d /opt/vmchamp`,
		// X11Forwarding: ssh -X/-Y NAME (xauth in every base). Its
		// display listens on localhost (X11UseLocalhost) of each family
		// sshd uses, and a machine has no IPv6: without ::1 the bind fails
		// and with it the forwarding, so sshd keeps to IPv4.
		// AcceptEnv: the terminal's theme, which vmchamp start sends
		// (ui.ThemeEnv, for the prompt's colors).
		`printf '%s\n' 'PasswordAuthentication no' '` + kbd + ` no' 'PermitRootLogin prohibit-password' "AllowUsers $u root" 'AuthorizedKeysFile /etc/ssh/authorized_keys/%u' 'X11Forwarding yes' 'AddressFamily inet' 'AcceptEnv ` + ui.ThemeEnv + `' > /etc/ssh/sshd_config.d/10-vmchamp.conf`,
		// useradd leaves a locked password ("!"), which can make sshd refuse
		// key logins; "*" means no password but not locked.
		// Root's too: it logs in with its key (ssh NAME.root). An empty
		// password becomes none.
		`sed -i "s/^$u:![^:]*:/$u:*:/; s/^$u::/$u:*:/; s/^root:![^:]*:/root:*:/; s/^root::/root:*:/" /etc/shadow`,
		// The package may have made host keys: they would be every
		// machine's (hostKeysUnit).
		`rm -f /etc/ssh/ssh_host_*`,
		// Docker's Debian and Ubuntu images forbid starting services
		// on install (exit 101): in the machine systemd runs them.
		`rm -f /usr/sbin/policy-rc.d`,
		// AlmaLinux's image masks logind: without it no user sessions
		// (pam_systemd), so no XDG_RUNTIME_DIR (vmchamp-open's bridge)
		// and no systemctl --user.
		`systemctl unmask systemd-logind.service`,
		// The packages' scripts wrote a machine ID, which would be every
		// machine's: empty, each machine gets its own on its first boot
		// (systemd, or Docker's entrypoint, containerInit) and keeps it.
		// dbus reads /etc/machine-id before its own copy.
		`: > /etc/machine-id`,
		`rm -f /var/lib/dbus/machine-id`,
		// An empty machine ID is a first boot, where systemd-firstboot
		// asks on a terminal and fails without one (the machine is
		// degraded). vmchamp sets the timezone and locale itself.
		`systemctl mask systemd-firstboot.service`,
		`printf '%s\n' ` + quoteAll(hostKeysUnit) + ` > /etc/systemd/system/vmchamp-host-keys.service`,
		`printf '%s\n' ` + quoteAll(hostnameScript) + ` > ` + hostnameScriptPath,
		`chmod 755 ` + hostnameScriptPath,
		`printf '%s\n' ` + quoteAll(hostnameUnit) + ` > /etc/systemd/system/vmchamp-hostname.service`,
		// Only network mode filtered runs it (Setup).
		`printf '%s\n' ` + quoteAll(pinRepos(d)) + ` > ` + pinReposFile,
		`chmod 755 ` + pinReposFile,
		`systemctl enable ` + d.sshUnit + ` vmchamp-host-keys.service vmchamp-hostname.service`,
	}
	// How it shuts down, for the host (ShutdownFile).
	enable := "systemctl enable"
	for _, t := range shutdownTargets {
		unit := "vmchamp-shutdown-" + t + ".service"
		script = append(script, `printf '%s\n' `+quoteAll(shutdownUnit(t))+` > /etc/systemd/system/`+unit)
		enable += " " + unit
	}
	script = append(script,
		`printf '%s\n' `+shq.Quote(shutdownTmpfiles)+` > /etc/tmpfiles.d/vmchamp-shutdown.conf`,
		enable)
	if d.oldSSH {
		// No Include: the settings go first into sshd_config, where the
		// first value of each counts. cat > keeps its mode.
		script = append(script, `cat /etc/ssh/sshd_config.d/10-vmchamp.conf /etc/ssh/sshd_config > /tmp/sshd_config`,
			`cat /tmp/sshd_config > /etc/ssh/sshd_config`, `rm /tmp/sshd_config`)
	}
	return "RUN " + strings.Join(script, "; ") + "\n" +
		"ENTRYPOINT []\n" +
		`CMD ["/sbin/init"]` + "\n" +
		// systemd's signal to shut down cleanly (docker stop).
		"STOPSIGNAL SIGRTMIN+3\n" +
		"EXPOSE 22\n"
}

func quoteAll(ss []string) string {
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = shq.Quote(s)
	}
	return strings.Join(q, " ")
}
