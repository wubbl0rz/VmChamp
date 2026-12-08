package plan

import (
	"encoding/base64"
	"path"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// InfoCommand is vmchamp-info: what this machine is, for a person or an
// AI agent in it (`vmchamp-info [--json]`). It runs `vmchamp internal guest
// info` from the guest binary (GuestBin: the host's vmchamp, in a vm and
// a container alike), so what it says updates with vmchamp. Not named
// vmchamp: the user may install the real one in the machine.
const InfoCommand = "/usr/local/bin/vmchamp-info"

// InfoFile is what Setup records of the machine at every start, for
// vmchamp internal guest info (package guest reads it, as guest.InfoFile):
// key=value lines.
const InfoFile = "/etc/vmchamp/machine"

// The kinds InfoFile records (guest.KindVM, ...): engine.Kind's names.
const (
	InfoKindVM        = "vm"
	InfoKindContainer = "container"
)

// InfoMount is a dir of the machine (Guest) that is the host's, for
// vmchamp-info: InfoFile's mount=<guest> lines. Not where it is on the
// host: that path names the host user and their dirs (audit VV-5).
type InfoMount struct{ Guest string }

// infoScript is vmchamp-info. Outside a vmchamp machine (no guest binary)
// it says so and fails.
var infoScript = `#!/bin/sh
# vmchamp-info: what this vmchamp machine is. Installed by vmchamp.
case ${1-} in
-h | --help)
	cat <<'EOF'
usage: vmchamp-info [-v] [--json]
       vmchamp-info filter [--json]
       vmchamp-info filter test [--udp] [--json] <target>
       vmchamp-info filter blocked [--json]
What this vmchamp machine is: its name, kind (vm or container),
distro and vmchamp, its network (internet: no LAN, no host; all: also
the LAN and the host's 127.0.0.1 at the alias shown; filtered: only what the
project's network rules allow (names by name, no proxy; the host at
the alias shown), changed only on the host: vmchamp filter;
closed: none), the dirs from the host (they survive replacing the
machine; the rest of its disk does not), CPUs, memory, disk and the
vmchamp-* helpers. -v adds a line on what each means; --json says it
all for programs (AI agents, scripts).
filter shows the network rules (filtered) in words, as the host has
them; filter test which rule decides a connection (a URL, a name,
name:port, address:port; exit 0 allowed, 1 denied, 2 not known) and
the rule to ask for; filter blocked what was refused lately. Read
only: the rules change on the host.
EOF
	exit 0
	;;
esac
b='@GUESTBIN@'
if [ ! -x "$b" ]; then
	echo "vmchamp-info: you are not in a vmchamp machine (no $b)" >&2
	exit 1
fi
exec "$b" internal guest info "$@"
`

// InfoCompletion is vmchamp-info's bash completion, where
// bash-completion loads it from on first use (a file of vmchamp's).
const InfoCompletion = "/usr/share/bash-completion/completions/vmchamp-info"

// infoCompletion is the bash completion of vmchamp-info: its options
// and the filter subcommands (InfoCompletion).
const infoCompletion = `# bash completion of vmchamp-info. Installed by vmchamp.
_vmchamp_info() {
	local cur=${COMP_WORDS[COMP_CWORD]} w sub= sub2=
	COMPREPLY=()
	for w in "${COMP_WORDS[@]:1:COMP_CWORD-1}"; do
		case $w in
		-*) ;;
		*) if [[ -z $sub ]]; then sub=$w; elif [[ -z $sub2 ]]; then sub2=$w; fi ;;
		esac
	done
	case $sub/$sub2 in
	/) COMPREPLY=($(compgen -W 'filter -v --json --help' -- "$cur")) ;;
	filter/) COMPREPLY=($(compgen -W 'test blocked --json --help' -- "$cur")) ;;
	filter/test) [[ $cur != -* ]] || COMPREPLY=($(compgen -W '--udp --json --help' -- "$cur")) ;;
	filter/blocked) COMPREPLY=($(compgen -W '--json --help' -- "$cur")) ;;
	esac
	return 0
}
complete -F _vmchamp_info vmchamp-info
`

// infoStep installs vmchamp-info at InfoCommand, root's, mode 0755,
// and its completion at InfoCompletion, mode 0644.
func infoStep() string {
	s := strings.ReplaceAll(infoScript, "@GUESTBIN@", GuestBin)
	return "RUN set -e; umask 022; " + stepMark(path.Base(InfoCommand)) + "; mkdir -p " + path.Dir(InfoCommand) +
		"; printf '%s' " + shq.Quote(base64.StdEncoding.EncodeToString([]byte(s))) + " | base64 -d > " + InfoCommand +
		"; chown root:root " + InfoCommand + "; chmod 755 " + InfoCommand +
		"; mkdir -p " + path.Dir(InfoCompletion) +
		"; printf '%s' " + shq.Quote(base64.StdEncoding.EncodeToString([]byte(infoCompletion))) + " | base64 -d > " + InfoCompletion +
		"; chmod 644 " + InfoCompletion + "\n"
}

// infoSetup is Setup's part that records m in InfoFile, written anew
// at every start (a container changes its network mode in place).
func infoSetup(m Machine) []string {
	kv := []string{
		"name=" + m.Name,
		"user=" + m.User,
		"kind=" + m.Kind,
		"kernel=" + kernelText(m.OwnKernel),
		"linux=" + m.Linux,
		"network=" + m.Network,
		"host_alias=" + m.HostAlias,
		"sudo=" + yesNo(!m.NoSudo),
		"theme=" + m.Theme,
	}
	if m.NetworkUntil != 0 {
		// A timed switch: network until then, then network_after.
		kv = append(kv, "network_until="+strconv.FormatInt(m.NetworkUntil, 10), "network_after="+m.NetworkAfter)
	}
	if m.CanNest {
		kv = append(kv, "nested="+yesNo(m.Nested))
	}
	if m.UserNS != nil {
		kv = append(kv, "userns="+yesNo(*m.UserNS))
	}
	for _, mt := range m.Mounts {
		kv = append(kv, "mount="+mt.Guest)
	}
	for i, l := range kv {
		// One line each: nothing of it may break the file.
		kv[i] = strings.Map(func(r rune) rune {
			if r < ' ' {
				return -1
			}
			return r
		}, l)
	}
	return []string{
		`mkdir -p ` + path.Dir(InfoFile),
		`printf '%s\n' ` + quoteAll(kv) + ` > ` + InfoFile + `.new`,
		`chmod 644 ` + InfoFile + `.new`,
		`mv -f ` + InfoFile + `.new ` + InfoFile,
	}
}

// yesNo is InfoFile's yes or no.
func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// kernelText is InfoFile's kernel (guest.InfoKernelOwn, InfoKernelHost).
func kernelText(own bool) string {
	if own {
		return "own"
	}
	return "host"
}
