package plan

// vmchamp's files for interactive bash and its repair script. Rule for system
// files: vmchamp writes files of its own; a package's file gets at most one
// marked line pointing to ours, which RepairFile puts back after every package
// transaction and at every start. No dpkg --force-conf*, nothing in the home.

import (
	"encoding/base64"
	"path"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// BashrcFile sources the snippets in BashDir once per interactive bash.
// Debian, Ubuntu and Arch reach it via bashrcLine; Fedora and AlmaLinux via
// profileFile, as their bash reads no system bashrc on its own.
const (
	BashrcFile = "/etc/vmchamp/bashrc"
	BashDir    = "/etc/vmchamp/bash.d"
)

// bashrcScript is BashrcFile's content.
const bashrcScript = `# vmchamp's bashrc (installed by vmchamp): the snippets in ` + BashDir + `,
# sorted, once in every interactive bash.
[ -n "${BASH_VERSION-}" ] || return 0
case $- in *i*) ;; *) return 0 ;; esac
[ -z "${__vmchamp_bashrc-}" ] || return 0
__vmchamp_bashrc=1
for __vmchamp_f in ` + BashDir + `/*.sh; do
	if [ -r "$__vmchamp_f" ]; then . "$__vmchamp_f"; fi
done
unset __vmchamp_f
`

// bashrcLine is vmchamp's one marked line in Distro.sysBashrc.
const bashrcLine = `if [ -r ` + BashrcFile + ` ]; then . ` + BashrcFile + `; fi # vmchamp`

// profileFile sources BashrcFile on distros without a sysBashrc.
const profileFile = "/etc/profile.d/vmchamp.sh"

var profileScript = []string{
	"# vmchamp (installed by vmchamp): its bashrc in interactive bash",
	`if [ -n "${BASH_VERSION-}" ] && [ -r ` + BashrcFile + ` ]; then`,
	`	case $- in *i*) . ` + BashrcFile + ` ;; esac`,
	"fi",
}

// RepairFile is run by the package manager's hook after every transaction
// and by Setup at every start.
const RepairFile = "/opt/vmchamp/repair"

// repairScript is RepairFile of d. It puts back the line in sysBashrc and
// gives newuidmap/newgidmap file capabilities instead of setuid root: in a
// container machine setuid root cannot write the map of the user's new user
// namespace (euid 0 is not its owner, so the kernel wants CAP_SYS_ADMIN over
// it). setcap runs before chmod u-s, so a failure leaves them setuid. --pre
// only takes the line out, so the package manager updates an unchanged
// sysBashrc without a conffile question or .pacnew. Never fails a
// transaction: exits 0.
func repairScript(d *Distro) string {
	l := []string{
		"#!/bin/sh",
		"# vmchamp's repair (installed by vmchamp): what vmchamp needs in files of",
		"# the distro's packages, put back after every package transaction and",
		"# at every start of the machine. Never fails: exits 0, problems to stderr.",
		`pre=; if [ "${1-}" = --pre ]; then pre=1; fi`,
	}
	if f := d.sysBashrc; f != "" {
		l = append(l,
			"# vmchamp's one line in "+f+" (its bashrc: "+BashrcFile+").",
			"f="+f,
			"l="+shq.Quote(bashrcLine),
			`if [ -n "$pre" ]; then`,
			`	if [ -f "$f" ] && grep -qxF "$l" "$f"; then`,
			`		grep -vxF "$l" "$f" > "$f.vmchamp-tmp"`,
			`		if [ $? -le 1 ] && cat "$f.vmchamp-tmp" > "$f"; then :; else echo "vmchamp repair: $f: cannot take the vmchamp line out" >&2; fi`,
			`		rm -f "$f.vmchamp-tmp"`,
			`	fi`,
			`	exit 0`,
			`fi`,
			`if ! grep -qxsF "$l" "$f"; then`,
			`	if [ -s "$f" ] && [ -n "$(tail -c 1 "$f")" ]; then echo >> "$f"; fi`,
			`	printf '%s\n' "$l" >> "$f" || echo "vmchamp repair: $f: cannot add the vmchamp line" >&2`,
			`fi`,
		)
	} else {
		l = append(l, `if [ -n "$pre" ]; then exit 0; fi`)
	}
	l = append(l,
		"# newuidmap and newgidmap: file capabilities, not setuid root.",
		"for id in uid gid; do",
		"	f=/usr/bin/new${id}map",
		`	[ -e "$f" ] || continue`,
		`	if [ -u "$f" ]; then`,
	)
	if d.uidmapCaps {
		l = append(l, `		setcap "cap_set${id}=ep" "$f" && chmod u-s "$f" || echo "vmchamp repair: $f stays setuid root" >&2`)
	} else {
		l = append(l, `		:`)
	}
	l = append(l,
		`	elif command -v podman >/dev/null 2>&1 && ! getcap "$f" 2>/dev/null | grep -q "cap_set$id"; then`,
		`		setcap "cap_set${id}=ep" "$f" || echo "vmchamp repair: $f has neither the setuid bit nor file capabilities: rootless Podman fails" >&2`,
		`	fi`,
		"done",
		"# A vm: its newest kernel, for the host's next start of it.",
		`if [ -z "${1-}" ] && [ -x `+VMKernelPath+` ]; then `+VMKernelPath+`; fi`,
		"exit 0",
	)
	return strings.Join(l, "\n") + "\n"
}

// Distro.pkgHook values: the package manager hooks that run RepairFile.
const (
	hookDpkg   = "dpkg"
	hookDnf5   = "dnf5"
	hookDnf4   = "dnf4"
	hookPacman = "pacman"
)

// Their files, all vmchamp's own.
const (
	// dpkg's own hooks, so a dpkg -i by hand is covered too, unlike apt's DPkg::Pre-Invoke.
	dpkgHookFile = "/etc/dpkg/dpkg.cfg.d/vmchamp-repair"
	// libdnf5's actions plugin (in Fedora's base).
	dnf5HookFile = "/etc/dnf/libdnf5-plugins/actions.d/vmchamp.actions"
	// dnf 4 (AlmaLinux): a plugin of ours in dnf.const.PLUGINPATH.
	dnf4HookName = "vmchamp_repair"
	dnf4ConfFile = "/etc/dnf/plugins/" + dnf4HookName + ".conf"
	pacmanPre    = "/etc/pacman.d/hooks/vmchamp-repair-pre.hook"
	pacmanPost   = "/etc/pacman.d/hooks/zz-vmchamp-repair.hook"
)

// ifRepair runs RepairFile with args if it is there.
func ifRepair(args string) string {
	c := RepairFile
	if args != "" {
		c += " " + args
	}
	return "if [ -x " + RepairFile + " ]; then " + c + "; fi"
}

var dpkgHook = []string{
	"# vmchamp (installed by vmchamp): its repair around every dpkg run (" + RepairFile + ")",
	"pre-invoke=" + ifRepair("--pre"),
	"post-invoke=" + ifRepair(""),
}

var dnf5Hook = []string{
	"# vmchamp (installed by vmchamp): its repair after every transaction",
	"post_transaction::::" + RepairFile,
}

var dnf4Plugin = []string{
	"# vmchamp (installed by vmchamp): its repair after every transaction.",
	"import subprocess",
	"import dnf",
	"",
	"",
	"class VmchampRepair(dnf.Plugin):",
	"    name = '" + dnf4HookName + "'",
	"",
	"    def transaction(self):",
	"        try:",
	"            subprocess.call(['" + RepairFile + "'])",
	"        except Exception as e:",
	"            print('vmchamp repair: %s' % e)",
}

var dnf4Conf = []string{"# vmchamp (installed by vmchamp)", "[main]", "enabled=1"}

// pacmanHooks: --pre before a transaction that changes sysBashrc, repair after every one.
func pacmanHooks(sysBashrc string) (pre, post []string) {
	pre = []string{
		"# vmchamp (installed by vmchamp): its line out of " + sysBashrc + " for the update",
		"[Trigger]", "Operation = Install", "Operation = Upgrade", "Type = Path", "Target = " + strings.TrimPrefix(sysBashrc, "/"),
		"", "[Action]", "Description = vmchamp: its line out of " + sysBashrc + " for the update",
		"When = PreTransaction", "Exec = " + RepairFile + " --pre",
	}
	post = []string{
		"# vmchamp (installed by vmchamp): its repair after every transaction",
		"[Trigger]", "Operation = Install", "Operation = Upgrade", "Operation = Remove", "Type = Package", "Target = *",
		"", "[Action]", "Description = vmchamp: repair",
		"When = PostTransaction", "Exec = " + RepairFile,
	}
	return pre, post
}

// writeLines is a shell command writing ls to f.
func writeLines(f string, ls []string) string {
	return "printf '%s\\n' " + quoteAll(ls) + " > " + f
}

// shellStep installs BashrcFile, the prompt, RepairFile and its hook, then
// runs RepairFile once to add the line to sysBashrc.
func shellStep(d *Distro) string {
	b64 := func(s, f string) string {
		return "printf '%s' " + shq.Quote(base64.StdEncoding.EncodeToString([]byte(s))) + " | base64 -d > " + f
	}
	cmds := []string{
		"set -e", "umask 022", stepMark("bash, repair"),
		"mkdir -p " + BashDir + " " + path.Dir(RepairFile),
		b64(bashrcScript, BashrcFile),
		b64(promptScript(InfoFile, ThemeFile), PromptFile),
		"chmod 644 " + BashrcFile + " " + PromptFile,
		b64(repairScript(d), RepairFile),
		"chmod 755 " + RepairFile,
	}
	if d.sysBashrc == "" {
		cmds = append(cmds, "mkdir -p "+path.Dir(profileFile), writeLines(profileFile, profileScript))
	}
	switch d.pkgHook {
	case hookDpkg:
		cmds = append(cmds, "mkdir -p "+path.Dir(dpkgHookFile), writeLines(dpkgHookFile, dpkgHook))
	case hookDnf5:
		cmds = append(cmds, "mkdir -p "+path.Dir(dnf5HookFile), writeLines(dnf5HookFile, dnf5Hook))
	case hookDnf4:
		cmds = append(cmds,
			// dnf's own Python (platform-python on EL 8) knows its plugin dir.
			`py=$(sed -n '1s/^#! *//p' /usr/bin/dnf)`,
			`pd=$($py -c 'import dnf.const; print(dnf.const.PLUGINPATH)')`,
			`mkdir -p "$pd" `+path.Dir(dnf4ConfFile),
			writeLines(`"$pd/`+dnf4HookName+`.py"`, dnf4Plugin),
			writeLines(dnf4ConfFile, dnf4Conf),
		)
	case hookPacman:
		pre, post := pacmanHooks(d.sysBashrc)
		cmds = append(cmds, "mkdir -p "+path.Dir(pacmanPost), writeLines(pacmanPre, pre), writeLines(pacmanPost, post))
	}
	cmds = append(cmds, RepairFile)
	return "RUN " + strings.Join(cmds, "; ") + "\n"
}

// repairSetup runs RepairFile at every start.
var repairSetup = ifRepair("--start")
