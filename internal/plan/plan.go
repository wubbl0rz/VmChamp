// Package plan generates what vmchamp builds and runs. One base image per
// user and distro (BaseDockerfile: systemd, sshd, sudo, the machine user
// with the host uid); what differs per machine, Setup applies at every start.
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

// HashLabel holds Hash on a base image and MachineHash on a machine, to tell if it is current.
const HashLabel = "vmchamp.hash"

// StepMarker and PhaseMarker prefix the progress lines RUN steps print for
// engine.Build; they are not shown as output. WarnMarker starts a warning a
// RUN step or Setup prints on stderr: the host shows the rest as a warning
// line that stays (engine.Build, start's setup), not as passing output. A
// marker, not a plain "warn: ", as tools in a feature print that themselves.
const (
	StepMarker  = "::vmchamp::step "
	PhaseMarker = "::vmchamp::phase "
	WarnMarker  = "::vmchamp::warn "
)

func stepMark(title string) string { return "echo " + shq.Quote(StepMarker+title) }
func phaseMark(what string) string { return "echo " + shq.Quote(PhaseMarker+what) }

// warnMark prints msg as a WarnMarker line on stderr.
func warnMark(msg string) string { return "echo " + shq.Quote(WarnMarker+msg) + " >&2" }

// aptGet prints apt's status protocol on stdout, for the build's progress.
const aptGet = "DEBIAN_FRONTEND=noninteractive apt-get -o APT::Status-Fd=1"

// WorkDir is where the project is mounted and the working directory. Set via
// engine.BuildOptions.WorkingDir, not WORKDIR: imagebuilder would re-check it
// after every step by downloading each parent as tar, seconds per step.
const WorkDir = "/work"

// BaseRepo is the base images' repository; the hash is the tag, so other
// base instructions get their own image.
const BaseRepo = "vmchamp-base"

func BaseImage(hash string) string { return BaseRepo + ":" + hash }

// BaseUserLabel holds BaseUser, to tell the user's older bases from other users'.
const BaseUserLabel = "vmchamp.base-user"

// BaseUser is the value of BaseUserLabel for p's user: user:uid:gid.
func BaseUser(p *project.Project) string {
	return p.User + ":" + strconv.Itoa(p.UID) + ":" + strconv.Itoa(p.GID)
}

// BaseDistroLabel holds the Distro.Name a base was built from.
const BaseDistroLabel = "vmchamp.base-distro"

// BaseVariantLabel holds BaseVariant: a new base replaces only older ones of
// the same variant, so projects with another timezone or locale keep theirs.
const BaseVariantLabel = "vmchamp.base-variant"

// BaseVariant is a short hash of h's timezone and locale, and of the
// machine's arch unless it is amd64 (archLine).
func BaseVariant(h Host) string {
	return Hash("timezone " + h.Timezone + "\nlocale " + h.Locale + archLine("\n", h.Arch))[:8]
}

// archLine is sep+"arch "+arch for a machine arch other than amd64, else "":
// amd64 hashes stay what they were before arches entered them (no new
// MachineRev), and an arm64 one is the same whether made on an arm64 host
// or elsewhere.
func archLine(sep, arch string) string {
	if arch == "" || arch == "amd64" {
		return ""
	}
	return sep + "arch " + arch
}

// vimPlugin holds vmchamp's vim settings where the system vimrc sources no
// local file: vim loads it for every user, after the vimrcs.
const vimPlugin = "/usr/share/vim/vimfiles/plugin/vmchamp.vim"

// vimDefaults are vmchamp's vim settings for every user and their file, d's
// vimrcLocal or else vimPlugin: no mouse, so the terminal selects and
// copies; no swap files; undo history kept and the backup while writing in
// the home, not beside the files in /work. Features are checked, for a
// vim without them.
func vimDefaults(d *Distro) (file string, lines []string) {
	plugin := d.vimrcLocal == ""
	// block is body if cond; as a plugin, also only where no vimrc set opts.
	block := func(cond string, opts []string, body ...string) []string {
		var conds []string
		if cond != "" {
			conds = append(conds, cond)
		}
		if plugin {
			for _, o := range opts {
				conds = append(conds, "s:Free('"+o+"')")
			}
		}
		if len(conds) == 0 {
			return body
		}
		out := []string{"if " + strings.Join(conds, " && ")}
		for _, l := range body {
			out = append(out, "  "+l)
		}
		return append(out, "endif")
	}
	lines = []string{`" vmchamp's vim settings for every user; a ~/.vimrc can change them.`}
	if plugin {
		file = vimPlugin
		lines = append(lines,
			`" The system vimrc sources no local file, so they are a plugin, loaded`,
			`" after the vimrcs: each is set only where no vimrc set it (vim's own`,
			`" defaults.vim aside, it may set mouse=a).`,
			`function! s:Free(opt)`,
			`  let l:set = execute('verbose set ' . a:opt . '?')`,
			`  return l:set !~# "\t" || l:set =~# '/defaults\.vim\>'`,
			`endfunction`)
	} else {
		file = d.vimrcLocal
		lines = append(lines,
			`" vim loads defaults.vim itself only without a ~/.vimrc, and after this`,
			`" file, where its mouse=a would win.`)
		lines = append(lines, block("has('eval')", nil,
			`source $VIMRUNTIME/defaults.vim`,
			`let g:skip_defaults_vim = 1`)...)
	}
	lines = append(lines, `" No mouse: the terminal selects and copies.`)
	lines = append(lines, block("", []string{"mouse"}, `set mouse=`)...)
	lines = append(lines, `" No swap files; undo history and the backup while writing in the home.`)
	lines = append(lines, block("", []string{"swapfile"}, `set noswapfile`)...)
	lines = append(lines, block("has('persistent_undo')", []string{"undofile", "undodir"},
		`if !isdirectory($HOME . '/.vim/undo')`,
		`  call mkdir($HOME . '/.vim/undo', 'p', 0700)`,
		`endif`,
		`set undodir=~/.vim/undo// undofile`)...)
	lines = append(lines, block("has('eval')", []string{"backupdir"},
		`if !isdirectory($HOME . '/.vim/backup')`,
		`  call mkdir($HOME . '/.vim/backup', 'p', 0700)`,
		`endif`,
		`set backupdir=~/.vim/backup//`)...)
	return file, lines
}

// tmuxConf goes to /etc/skel: tmux passes truecolor through.
var tmuxConf = []string{
	`set -g default-terminal "xterm-256color"`,
	`set-option -ga terminal-overrides ",xterm-256color:Tc"`,
	`set-option -ga terminal-overrides ",xterm-256color:RGB"`,
	`set-option -ga update-environment " COLORTERM"`,
}

// BaseDockerfile returns the base image's Dockerfile for d and p's user and
// its hash (labelled HashLabel). vm adds vmStep and BaseKindLabel.
func BaseDockerfile(p *project.Project, d *Distro, h Host, vm bool) (df, hash string) {
	u, uid, gid := p.User, strconv.Itoa(p.UID), strconv.Itoa(p.GID)
	pkgs := append(slices.Clone(common), d.packages...)
	if d.noFastfetch {
		pkgs = slices.DeleteFunc(pkgs, func(p string) bool { return p == "fastfetch" })
	}
	if d.iptablesNft != "" {
		pkgs = append(pkgs, "iptables-nft")
	}
	vimFile, vimLines := vimDefaults(d)
	var b strings.Builder
	b.WriteString("FROM " + d.FromOn(h.Arch) + "\n")
	b.WriteString("RUN " + stepMark("base packages") + " && " + d.install(pkgs))
	if d.iptablesNft != "" {
		// Manual alternative, so a later iptables-legacy (moby-engine, EPEL
		// docker-ce) installs beside it without taking over.
		b.WriteString(" && alternatives --set iptables " + d.iptablesNft)
	}
	// The script line by line: a Dockerfile instruction ends at a newline.
	b.WriteString(" && printf '%s\\n' " + quoteAll(strings.Split(strings.TrimSuffix(fastfetchLogin, "\n"), "\n")) + " > /etc/profile.d/vmchamp-fastfetch.sh" +
		// ssh starts each session afresh: an ENV of the image would not reach it.
		" && echo 'export COLORTERM=truecolor' > /etc/profile.d/vmchamp-colorterm.sh" +
		" && mkdir -p " + path.Dir(vimFile) + " && printf '%s\\n' " + quoteAll(vimLines) + " > " + vimFile +
		" && mkdir -p /etc/skel && printf '%s\\n' " + quoteAll(tmuxConf) + " > /etc/skel/.tmux.conf" +
		// A container's network is unmanaged: wait-online would hang until timeout.
		" && systemctl mask systemd-networkd-wait-online.service NetworkManager-wait-online.service" +
		" && mkdir -p /etc/sysctl.d" +
		// ping has no cap_net_raw on Debian and Fedora; it needs ICMP sockets for all.
		" && echo 'net.ipv4.ping_group_range = 0 2147483647' > /etc/sysctl.d/50-vmchamp-ping.conf\n")
	// No sudo here: Setup grants it (sudoSetup).
	// Primary group = host gid (may differ from uid, e.g. users 100): virtiofsd
	// maps only the host uid and gid (others are EINVAL), so files in /work and
	// the home keep the user's host group. An existing group with that gid is reused
	// (below 1000 only the user's own or users: freeGIDStep).
	b.WriteString("RUN " + stepMark("user "+u) + " && " + freeGIDStep(p.GID, u) + "{ getent group " + gid + " >/dev/null || groupadd -g " + gid + " " + u + "; }" +
		" && useradd -m -u " + uid + " -g " + gid + " -N -s /bin/bash " + u +
		" && mkdir -p /work && chown " + u + ":" + gid + " /work\n")
	b.WriteString(localeStep(d, h))
	b.WriteString(openStep())
	b.WriteString(infoStep())
	b.WriteString(shellStep(d))
	b.WriteString(bootStep(d, u))
	kind := ""
	if vm {
		b.WriteString(vmStep(d, u, h.Arch))
		kind = " " + BaseKindLabel + "=" + BaseKindVM
	}
	hash = Hash(b.String())
	// Another setup's bases are its own (SetupLabel), under a tag of their
	// own: a build in one setup never re-tags another's. The default
	// setup's hash is the plain one.
	if v := SetupValue(); v != "" {
		hash = Hash(b.String() + SetupLabel + "=" + v + "\n")
		kind += " " + SetupLabel + "=" + v
	}
	b.WriteString("LABEL " + BaseUserLabel + "=" + BaseUser(p) + " " + BaseDistroLabel + "=" + d.Name + kind +
		" " + BaseVariantLabel + "=" + BaseVariant(h) + " " + HashLabel + "=" + hash + "\n")
	return b.String(), hash
}

// Host is what the machine takes over from the host; "" fields are left out.
type Host struct {
	GitName, GitEmail string // git config --system, by Setup
	Timezone          string // e.g. Europe/Berlin: /etc/localtime
	Locale            string // e.g. de_DE.UTF-8, generated and the default LANG
	// Arch is the machine's GOARCH ("" = amd64); in the hashes only when
	// not amd64 (archLine).
	Arch string
}

// localeStep applies h's timezone and locale, or "" for neither. An unknown
// timezone only warns: the build goes on with UTC.
func localeStep(d *Distro, h Host) string {
	var cmds []string
	if tz := h.Timezone; tz != "" {
		z := shq.Quote("/usr/share/zoneinfo/" + tz)
		cmds = append(cmds, `if [ -f `+z+` ]; then ln -sf `+z+` /etc/localtime && printf '%s\n' `+shq.Quote(tz)+` > /etc/timezone; `+
			`else `+warnMark(d.Title+" has no timezone "+tz+": the machine keeps UTC")+`; fi`)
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

// MachineRev is the revision of what vmchamp puts into a machine; older
// machines are replaced (MachineHash). Bump it when existing machines lack
// something vmchamp needs, not for what only new machines need.
// TestMachineRev fails on every base change until someone has looked.
const MachineRev = 44 // bump when what a machine gets from vmchamp changes (its bases rebuild)

// MachineHash covers everything that needs a new machine: MachineRev, the
// base choices and the features (with manifest hashes). Not the base
// instructions (MachineRev stands for them) nor Setup (rerun every start).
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
	if a := archLine("", h.Arch); a != "" {
		recipe = append(recipe, a)
	}
	if vm && d.SELinux {
		// Older machines have no policy and an unlabeled disk; no start fixes that.
		recipe = append(recipe, "selinux enforcing")
	}
	if t := fs.text(); t != "" {
		recipe = append(recipe, strings.TrimSuffix(t, "\n"))
	}
	return Hash(strings.Join(recipe, "\n"))
}

// Hash identifies a build by its instructions. The trailing NUL keeps
// existing hashes stable.
func Hash(instructions string) string {
	h := sha256.Sum256(append([]byte(instructions), 0))
	return hex.EncodeToString(h[:])[:16]
}

// Machine is what Setup gives a machine: what differs between machines of one base.
type Machine struct {
	User     string // the user (the base's), who gets PubKey
	PubKey   string // the only key ssh takes for User
	Hostname string // Hostname
	// RootPubKey is the only key ssh takes for root; "": root cannot log in.
	RootPubKey string
	// NoSudo: no sudo nor other way to root for the user (sudoSetup).
	NoSudo bool
	// Kind is InfoKindVM or InfoKindContainer; OwnKernel is false in a
	// container, which then gets podmanSetup's config.
	Kind      string
	OwnKernel bool
	// CanNest: the backend supports nesting; Nested: the user is in group kvm (kvmSetup).
	CanNest, Nested bool
	// UserNS, if not nil: whether the container allows new user namespaces
	// (engine.UserNSLabel), for vmchamp-info.
	UserNS *bool
	// GitName and GitEmail are the system git identity; "" removes it.
	GitName, GitEmail string
	// Clone: /work is the machine's own git repo, accepting pushes (cloneRepo).
	Clone bool
	// Filtered: network mode filtered; Setup pins the package repositories
	// to fixed hosts a rule can name (pinReposFile).
	Filtered bool
	// For vmchamp-info (InfoFile): name on the host, network mode, and how
	// it reaches the host's 127.0.0.1 ("": not at all).
	Name, Network, HostAlias string
	// SSH is its ssh host on the host (runcfg.Alias), for vmchamp-info.
	SSH string
	// Linux is the Distro's Name, for vmchamp-info's available features.
	Linux string
	// NetworkAfter, if not "", is the mode of the next start: Network is
	// in force only until the machine stops (setup network=…-until-stop).
	NetworkAfter string
	// Mounts are its dirs from the host (the machine's paths only).
	Mounts []InfoMount
	// Theme is dark or light for the prompt and vmchamp-info; "": auto.
	Theme string
	// Logins is the setting auth: whose missing program the shell names
	// (notFoundScript).
	Logins []string
	// NixDisk: /nix is a disk or a volume of its own (nixDiskScript).
	NixDisk bool
	// UserFeatures are the user's own feature manifests by name, for
	// vmchamp-info (guest.UserFeaturesDir).
	UserFeatures map[string][]byte
	// Custom is the project's custom setup as the host has it (package
	// custom), for the machine to read at CustomFile; "": none.
	Custom string
}

// Setup is the root script start runs in every machine before ssh. It is
// idempotent, so a changed key or identity needs no new machine. The key
// lives outside the home so a mounted home cannot lock you out.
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
	lines = append(lines, fastfetchSetup(m)...)
	lines = append(lines, repairSetup, notFoundSetup(m.Logins))
	if m.OwnKernel {
		lines = append(lines, vmKernelSetup)
	}
	if m.NixDisk {
		lines = append(lines, nixDiskSetup(m.User, "/home/"+m.User))
	}
	lines = append(lines, podmanSetup(!m.OwnKernel)...)
	lines = append(lines, usbSetup(m.OwnKernel)...)
	if m.CanNest {
		lines = append(lines, kvmSetup(m.Nested)...)
	}
	lines = append(lines, userFeaturesSetup(m.UserFeatures)...)
	lines = append(lines, customSetup(m.Custom)...)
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

// rootKeySetup installs pub as root's only key; "" removes it.
func rootKeySetup(pub string) string {
	const f = "/etc/ssh/authorized_keys/root"
	if strings.TrimSpace(pub) == "" {
		return `rm -f ` + f
	}
	return `printf '%s\n' ` + shq.Quote(strings.TrimSpace(pub)) + ` > ` + f + ` && chmod 644 ` + f
}

// SudoersFile is the drop-in giving the user passwordless sudo (sudoSetup).
const SudoersFile = "/etc/sudoers.d/vmchamp"

// RootGroups are root in all but name (docker: its socket can mount /);
// with sudo no, sudoSetup removes the user from each.
var RootGroups = []string{"sudo", "wheel", "admin", "docker"}

// sudoSetup gives $u passwordless sudo (written via a dotted name, which
// sudo skips), or with noSudo removes it: no SudoersFile, no RootGroups, and
// setuid/setgid bits stripped (setuidOffSetup) so a bug in sudo or su is no
// way to root. Root has password "*", so su takes none.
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

// SetuidKeep are the setuid/setgid programs (shell patterns) sudo no keeps;
// all others lose the bits (setuidOffSetup), as each is a way to root if
// buggy and useless without root. Kept: dbus-daemon-launch-helper (system
// bus), ssh-agent (setgid against ptrace), utempter (tmux utmp), newuidmap
// and newgidmap (rootless Podman). In a container without
// guest.Requires.Setuid, no_new_privs neuters even these.
var SetuidKeep = []string{
	"/usr/lib/dbus-1.0/dbus-daemon-launch-helper", "/usr/libexec/dbus-daemon-launch-helper",
	"/usr/lib/dbus-1/dbus-daemon-launch-helper", "/usr/lib/dbus-daemon-launch-helper",
	"/usr/bin/ssh-agent",
	"/usr/lib/*/utempter/utempter", "/usr/libexec/utempter/utempter", "/usr/lib/utempter/utempter",
	"/usr/bin/newuidmap", "/usr/bin/newgidmap",
}

// setuidRoot is searched with -xdev: never the host's mounts (/work, home);
// rootless Podman's storage is pruned (owned by subordinate ids).
const setuidRoot = "/"

// setuidSysIDs: only system-owned ids are stripped; a user's own setuid
// file grants nothing it doesn't already have.
const setuidSysIDs = "1000"

// setuidOffFile records "mode path" per stripped file, for setuidOnSetup.
const setuidOffFile = "/var/lib/vmchamp/setuid-off"

// setuidOffSetup strips setuid/setgid bits of system-owned programs but
// SetuidKeep, recording each mode first. find passes paths as args, unsplit.
func setuidOffSetup() string {
	keep := strings.Join(SetuidKeep, "|")
	return `mkdir -p ` + path.Dir(setuidOffFile) +
		`; find ` + setuidRoot + ` -xdev -path ` + PodmanStorageDir + ` -prune -o -type f` +
		` \( -perm -4000 -uid -` + setuidSysIDs + ` -o -perm -2000 -gid -` + setuidSysIDs + ` \)` +
		` -exec sh -c 'for f; do case "$f" in ` + keep + `) continue ;; esac;` +
		` m=$(stat -c %a "$f") && printf "%s %s\n" "$m" "$f" >> ` + setuidOffFile + ` && chmod u-s,g-s "$f"; done' sh {} +`
}

// setuidOnSetup restores the modes setuidOffFile records.
func setuidOnSetup() string {
	return `if [ -f ` + setuidOffFile + ` ]; then while read -r m f; do [ ! -f "$f" ] || chmod "$m" "$f"; done < ` + setuidOffFile + `; rm -f ` + setuidOffFile + `; fi`
}

// kvmUdevRule is written only where the distro has no kvm rule.
const (
	kvmDev      = "/dev/kvm"
	kvmUdevRule = "/etc/udev/rules.d/65-vmchamp-kvm.rules"
)

var kvmUdevDirs = []string{"/usr/lib/udev/rules.d", "/etc/udev/rules.d"}

// kvmSetup (vm only) puts $u in group kvm with nested, so the user runs VMs
// without sudo, or removes it. Runs every start: nested changes in place.
// kvm is not in RootGroups.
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

// GuestUSBRule gives the machine's user the USB devices the host passes
// to a vm (the setting devices, engine.VMSyncUSB), also with sudo no:
// every USB device on a vm's bus is one the user picked on the host. A
// file of ours; the node of a passed disk (group disk) stays root's. Not
// usb.RuleFile: a machine that runs vmchamp itself writes that one for
// its own machines.
const GuestUSBRule = "/etc/udev/rules.d/70-vmchamp-guest-usb.rules"

// oldUSBRule is where GuestUSBRule was before 2026-12-18, the path of
// usb.RuleFile; setup (every start) removes it only while it holds
// exactly the old guest rule.
const oldUSBRule = "/etc/udev/rules.d/70-vmchamp-usb.rules"

// usbRuleText is GuestUSBRule's printf ($u is the user).
const usbRuleText = `printf '%s\n' '# vmchamp: the USB devices the host passes (setting devices) are the user'"'"'s.' ` +
	`"SUBSYSTEM==\"usb\", ENV{DEVTYPE}==\"usb_device\", OWNER=\"$u\", MODE=\"0600\""`

// usbSetup writes GuestUSBRule in a vm ($u is the user), removes it in a
// container (there the bridge makes the nodes, the user's).
func usbSetup(vm bool) []string {
	lines := []string{
		`o=` + oldUSBRule,
		`if [ -f "$o" ] && [ "$(cat "$o"; echo x)" = "$(` + usbRuleText + `; echo x)" ]; then rm -f "$o"; fi`,
	}
	if !vm {
		return append(lines, `rm -f `+GuestUSBRule)
	}
	return append(lines,
		`r=`+GuestUSBRule,
		`mkdir -p "${r%/*}"`,
		usbRuleText+` > "$r"`,
	)
}

// podmanConfFile configures rootless Podman in a container machine. Without
// CAP_SYS_ADMIN the kernel refuses a new proc mount while the engine masks
// parts of /proc, and /proc/sys is read-only: so pidns=host and no sysctls.
// Other namespaces stay (engine.machineSeccomp allows sethostname).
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

// podmanSetup writes podmanConfFile in a container, removes it in a vm.
func podmanSetup(container bool) []string {
	if !container {
		return []string{`rm -f ` + podmanConfFile}
	}
	return []string{
		`mkdir -p ` + path.Dir(podmanConfFile),
		`printf '%s\n' ` + quoteAll(podmanConf) + ` > ` + podmanConfFile,
		userPidsCheck,
	}
}

// LingerDir holds logind's linger flags: the podman feature sets the
// user's, so the user's systemd starts at boot and stays (podman.socket,
// containers that outlive a login).
const LingerDir = "/var/lib/systemd/linger"

// userPidsCheck (a container with the podman feature, which sets linger)
// waits, bounded, for the user's systemd and checks that a delegated scope
// of it gets the pids controller, as each rootless Podman container needs:
// Podman sets a pids limit on cgroup v2 whether the controller is there
// or not ("crun: controller pids is not available under
// …/user@UID.service/…"). A user manager that came up without it lacks it
// for its whole life: it is restarted once when PID 1 gives user@ pids.
// When PID 1 gives none, a restart cannot help (the cause found: a
// process in the machine's root cgroup, engine.cgroupHandOver). Either
// failure is a warning, start goes on.
const userPidsCheck = `if command -v podman >/dev/null && command -v systemd-run >/dev/null && [ -e ` + LingerDir + `/"$u" ]; then
  uid=$(id -u "$u")
  pidsok() {
    i=0
    while ! systemctl -q is-active "user@$uid.service"; do
      i=$((i+1)); [ $i -le 60 ] || return 1; sleep 0.25
    done
    c=$(runuser -u "$u" -- env XDG_RUNTIME_DIR=/run/user/$uid DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/$uid/bus \
      timeout 10 systemd-run --user --scope -q -p Delegate=yes sh -c 'cat "/sys/fs/cgroup$(sed -n "s/^0:://p" /proc/self/cgroup)/cgroup.controllers"' 2>/dev/null) || return 1
    case " $c " in *" pids "*) return 0 ;; esac
    return 1
  }
  if ! pidsok; then
    if grep -qw pids "/sys/fs/cgroup/user.slice/user-$uid.slice/user@$uid.service/cgroup.controllers" 2>/dev/null; then
      systemctl restart "user@$uid.service" || true
      pidsok || echo "` + WarnMarker + `the user's systemd in the machine does not delegate the pids controller: rootless podman run may fail until the next start" >&2
    else
      echo "` + WarnMarker + `systemd in the machine has no pids controller for the user: rootless podman run fails until the next start" >&2
    fi
  fi
fi`

// pinReposFile runs the Distro's repoPins (pinSetup).
const pinReposFile = "/opt/vmchamp/pin-repos"

// pinSetup runs pinReposFile every start, as the mode changes in place. Pins
// stay in other modes: their hosts serve there too.
const pinSetup = `if [ -x ` + pinReposFile + ` ]; then ` + pinReposFile + ` || echo "` + WarnMarker + `pinning the package manager's repositories in the machine failed" >&2; ` +
	`else echo "` + WarnMarker + `the machine base has no ` + pinReposFile + `: the package manager's repositories are not pinned" >&2; fi`

// EgressProbe (root, sh -c) checks a machine has no network of its own: TCP
// to 1.1.1.1/2606:4700:4700::1111 :443, DNS to 8.8.8.8 (TCP and UDP) and a
// lookup, in parallel, 3s each. DNS counts only with an address, as a VMM's
// stack may answer any port 53 itself with NXDOMAIN. In a container also an
// AF_VSOCK socket: network namespaces don't scope vsock, so
// engine.machineSeccomp must deny it (a VM's vsock is its VMM's). Exit 0 if
// all fail, 1 printing what succeeded, 2 when tools are missing.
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

// hostnameFile holds the hostname Setup set, for hostnameScript at boot.
const hostnameFile = "/etc/vmchamp/hostname"

// setHostname sets hostname $n at runtime: the engine bind-mounts its own
// /etc/hostname during builds. /etc/hosts too, so sudo resolves it.
var setHostname = []string{
	`printf '%s\n' "$n" > /etc/hostname`,
	// Only if it differs: rootless Podman's root may not set it (no CAP_SYS_ADMIN).
	`[ "$(cat /proc/sys/kernel/hostname)" = "$n" ] || hostname "$n"`,
	`grep -qsE "[[:space:]]$n([[:space:]]|\$)" /etc/hosts || printf '127.0.1.1\t%s\n' "$n" >> /etc/hosts`,
}

const hostnameScriptPath = "/opt/vmchamp/set-hostname"

// hostnameScript sets the hostname Setup recorded, at every boot.
var hostnameScript = append([]string{
	"#!/bin/sh",
	`n=$(cat ` + hostnameFile + ` 2>/dev/null) && [ -n "$n" ] || exit 0`,
}, setHostname...)

// hostnameUnit runs hostnameScript before the network and hostname readers.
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

// hostKeysUnit makes per-machine ssh host keys at first boot. It runs before
// Fedora/EL's sshd-keygen@ units, so they skip instead of racing on a key.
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

// ShutdownFile records "reboot", "poweroff" or "halt". A container's systemd
// cannot reboot, it exits: engine.RebootedStopped reads this so the bridge
// restarts it. Removed at boot (shutdownTmpfiles).
const ShutdownFile = "/var/lib/vmchamp/shutdown"

// shutdownUnit writes t into ShutdownFile on the way to t.target. Not a
// template: instances get their own slice, which conflicts with shutdown.target.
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

const shutdownTmpfiles = "r " + ShutdownFile

// HomeSeedMark marks a mounted home that got the skeleton files (seedHome).
const HomeSeedMark = ".vmchamp-seed"

// seedAs runs the rest of a line as $u.
const seedAs = `runuser -u "$u" -- `

// seedHome copies /etc/skel into a mounted home once, so user changes stay.
// --update=none needs coreutils 9.3; older ones (Debian 12, Ubuntu 22.04,
// AlmaLinux 8/9) reject it and fall back to -n.
var seedHome = []string{
	`h=$(awk -F: -v u="$u" '$1==u{print $6}' /etc/passwd)`,
	`if mountpoint -q "$h" && [ ! -e "$h/` + HomeSeedMark + `" ]; then`,
	`  ` + seedAs + `sh -c '{ cp -r --update=none /etc/skel/. "$0/" 2>/dev/null || cp -rn /etc/skel/. "$0/"; } && touch "$0/` + HomeSeedMark + `"' "$h" ||`,
	`    echo "` + WarnMarker + `seeding the home $h in the machine failed" >&2`,
	`fi`,
}

// SkillDir holds the machine skill, renewed every start so it matches the
// running vmchamp's helpers. SkillLinks in the home point to it, where agents
// look for skills.
const SkillDir = "/usr/share/vmchamp/skills/" + skill.MachineName

var SkillLinks = []string{".agents/skills/" + skill.MachineName, ".claude/skills/" + skill.MachineName}

// skillSetup (after seedHome, which sets $h) writes the skill and, as the
// user, recreates missing SkillLinks, never replacing anything there (even
// a broken link). Link failures only warn.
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
		`  ` + seedAs + `sh -c 'for l do [ -e "$l" ] || [ -L "$l" ] || { mkdir -p "${l%/*}" && ln -s "$0" "$l"; } || echo "` + WarnMarker + `cannot link $l to $0 in the machine" >&2; done' ` +
			SkillDir + ` ` + strings.Join(links, " ") + ` ||`,
		`    echo "` + WarnMarker + `linking the machine skill in $h failed" >&2`,
		`fi`,
	}
}

// cloneRepo makes /work a git repo of $u that takes pushes into its
// checked-out branch (updateInstead).
var cloneRepo = []string{
	`if [ ! -e /work/.git ]; then ` + seedAs + `git init -q /work; fi`,
	seedAs + `git -C /work config receive.denyCurrentBranch updateInstead`,
}

// CloneRepo returns cloneRepo, for tests without a machine.
func CloneRepo() []string { return slices.Clone(cloneRepo) }

// Hostname is the project name with "_" (invalid in hostnames) as "-".
func Hostname(p *project.Project) string { return strings.ReplaceAll(p.Name, "_", "-") }

// gitOptionalLocks is the environment every ssh session of a machine gets
// (sshd's SetEnv, see bootStep): git status does not rewrite the index.
const gitOptionalLocks = "GIT_OPTIONAL_LOCKS=0"

// bootStep restricts sshd to key logins of u and root, installs the host-key,
// hostname and shutdown units, and makes systemd the main process.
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
		// AddressFamily inet: the machine has no ::1, so X11 forwarding's
		// localhost bind would fail. AcceptEnv: the theme for the prompt.
		// SetEnv GIT_OPTIONAL_LOCKS=0: git status in the machine never
		// rewrites .git/index on its own. On a vm's virtiofs share the
		// guest sees a host rename (git's index.lock -> index) up to 1 s
		// late, so a status right after a host commit wrote the old index
		// back over the host's new one: the commit's files showed as
		// staged and changed on both sides (a commit without -a then
		// reverted them). Writes git needs (add, commit) still happen.
		// SetEnv is OpenSSH 8.7+; AlmaLinux 8's 8.0p1-35.el8_10 has it
		// backported (sshd -t passes, sessions get the variable).
		`printf '%s\n' 'PasswordAuthentication no' '` + kbd + ` no' 'PermitRootLogin prohibit-password' "AllowUsers $u root" 'AuthorizedKeysFile /etc/ssh/authorized_keys/%u' 'X11Forwarding yes' 'AddressFamily inet' 'AcceptEnv ` + ui.ThemeEnv + `' 'SetEnv ` + gitOptionalLocks + `' > /etc/ssh/sshd_config.d/10-vmchamp.conf`,
		// A locked password ("!") can make sshd refuse key logins; "*" is
		// no password but unlocked. Same for root; empty becomes "*".
		`sed -i "s/^$u:![^:]*:/$u:*:/; s/^$u::/$u:*:/; s/^root:![^:]*:/root:*:/; s/^root::/root:*:/" /etc/shadow`,
		// Host keys from the package would be shared by every machine.
		`rm -f /etc/ssh/ssh_host_*`,
		// Docker's Debian/Ubuntu images forbid starting services on install.
		`rm -f /usr/sbin/policy-rc.d`,
		// AlmaLinux masks logind: no user sessions, XDG_RUNTIME_DIR or systemctl --user.
		`systemctl unmask systemd-logind.service`,
		// Empty, so each machine gets its own ID on first boot.
		`: > /etc/machine-id`,
		`rm -f /var/lib/dbus/machine-id`,
		// Empty machine ID means first boot; firstboot would ask on a missing terminal.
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
		// No Include: prepend, as the first value wins. cat > keeps the mode.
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
