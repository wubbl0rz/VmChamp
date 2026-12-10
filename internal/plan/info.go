package plan

import (
	"encoding/base64"
	"path"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// InfoCommand is vmchamp-info, which runs the guest binary so its output
// updates with vmchamp. Not named vmchamp: the user may install that in the machine.
const InfoCommand = "/usr/local/bin/vmchamp-info"

// InfoFile holds key=value lines Setup records at every start (guest.InfoFile).
const InfoFile = "/etc/vmchamp/machine"

// The kinds InfoFile records: engine.Kind's names.
const (
	InfoKindVM        = "vm"
	InfoKindContainer = "container"
)

// InfoMount is a machine dir shared from the host. The host path is left out:
// it names the host user and their dirs (audit VV-5).
type InfoMount struct {
	Guest    string
	ReadOnly bool // the host refuses writes (guest.InfoMount)
}

// infoScript is vmchamp-info.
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

// InfoCompletion is vmchamp-info's bash completion, loaded on first use.
const InfoCompletion = "/usr/share/bash-completion/completions/vmchamp-info"

// infoCompletion is InfoCompletion's content.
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

// infoStep installs vmchamp-info and its completion.
func infoStep() string {
	s := strings.ReplaceAll(infoScript, "@GUESTBIN@", GuestBin)
	return "RUN set -e; umask 022; " + stepMark(path.Base(InfoCommand)) + "; mkdir -p " + path.Dir(InfoCommand) +
		"; printf '%s' " + shq.Quote(base64.StdEncoding.EncodeToString([]byte(s))) + " | base64 -d > " + InfoCommand +
		"; chown root:root " + InfoCommand + "; chmod 755 " + InfoCommand +
		"; mkdir -p " + path.Dir(InfoCompletion) +
		"; printf '%s' " + shq.Quote(base64.StdEncoding.EncodeToString([]byte(infoCompletion))) + " | base64 -d > " + InfoCompletion +
		"; chmod 644 " + InfoCompletion + "\n"
}

// infoSetup rewrites InfoFile at every start: a container changes its network mode in place.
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
		// A timed switch: network until then, network_after afterwards.
		kv = append(kv, "network_until="+strconv.FormatInt(m.NetworkUntil, 10), "network_after="+m.NetworkAfter)
	}
	if m.CanNest {
		kv = append(kv, "nested="+yesNo(m.Nested))
	}
	if m.UserNS != nil {
		kv = append(kv, "userns="+yesNo(*m.UserNS))
	}
	for _, mt := range m.Mounts {
		if mt.ReadOnly {
			kv = append(kv, "mount="+mt.Guest+" ro")
		} else {
			kv = append(kv, "mount="+mt.Guest)
		}
	}
	for i, l := range kv {
		// Control characters could break the line format.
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
