package plan

import (
	"encoding/base64"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// OpenCommand is where the image has vmchamp-open: `vmchamp-open [path]` asks
// the host to open path (default .) in the editor, `vmchamp-open --serve` is
// what the bridge's ssh runs. See package bridge for the protocol.
const OpenCommand = "/usr/local/bin/vmchamp-open"

// ForwardCommand is vmchamp-forward, a link to vmchamp-open, which acts as
// vmchamp-forward under that name: `vmchamp-forward [hostport:]port...`
// asks the host to forward each port to its localhost:hostport.
const ForwardCommand = "/usr/local/bin/vmchamp-forward"

// ForwardCompletion is vmchamp-forward's bash completion, where
// bash-completion (in every base: common) loads it from on first use.
const ForwardCompletion = "/usr/share/bash-completion/completions/vmchamp-forward"

// OpenCompletion is the bash completion of vmchamp-open, the editors'
// commands and vmchamp-copy (openCompletion); bash-completion loads it
// on first use of each by the command's name: their names in its dir
// are links to it.
const OpenCompletion = "/usr/share/bash-completion/completions/vmchamp-open"

// CopyCommand is vmchamp-copy, the same: `... | vmchamp-copy` puts its
// stdin into the host's clipboard.
const CopyCommand = "/usr/local/bin/vmchamp-copy"

// answerWait is how many seconds vmchamp-open waits for the host's answer;
// vmchamp-copy waits copyAnswerWait, longer than the host may take to
// copy (it reads what to copy over an ssh of its own): both waits, a
// second each for what is killed at their end, and one to spare.
const answerWait = 5

const copyAnswerWait = int((bridge.CopyFetchWait+bridge.CopyClipWait)/time.Second) + 3

// How many seconds vmchamp-open waits for a bridge that is not there
// (yet): bridgeBootWait in the first bridgeBootTime seconds after the
// machine booted (a reboot inside: start sets it up and checks it again
// before a bridge serves), else bridgeWait (an ssh that reconnects).
const bridgeWait, bridgeBootWait, bridgeBootTime = 3, 30, 300

// openScript is vmchamp-open, a POSIX sh script. The machine is not trusted,
// the host checks everything again; the script only has to be correct and
// never to hang. The @…@ are filled in from package bridge (openScriptText).
//
// vmchamp-open writes one line to the FIFO, through timeout: opening a FIFO
// without a reader blocks. --serve keeps the FIFO open for reading and
// writing, so it never sees EOF on it, passes on only request lines, and
// ends when its stdin (the bridge's ssh) ends or its stdout breaks: two
// background subshells kill the main shell then, which waits in wait,
// where the trap runs at once.
const openScript = `#!/bin/sh
# vmchamp-open: open a path of this machine in the editor on the host.
# Installed by vmchamp. The host's bridge runs "vmchamp-open --serve".
set -u
LC_ALL=C
export LC_ALL
unset CDPATH
me=${0##*/}
# The editor, by the name it runs under (a symlink); none: ask the host.
case $me in
@EDITORCASES@*) want= ;;
esac
prefix='@PREFIX@'
nl='
'
uid=$(id -u)
# Set: fail at once without a bridge (vmchamp-forward --list).
nowait=
nobridge='no bridge, run vmchamp start on the host'
# How many seconds send waits for the host's answer.
aw=@ANSWERWAIT@

die() {
	printf '%s: %s\n' "$me" "$*" >&2
	exit 1
}

usage() {
	cat <<'EOF'
usage: vmchamp-open [--] [path]

Opens path in an editor on the host, over ssh. The default path is
the current directory.

Options:
  --          the next word is the path, even if it starts with -
  -h, --help  show this help

Examples:
  vmchamp-open
  vmchamp-open src/main.go
  vmchamp-code .

The editor: VMCHAMP_EDITOR on the host names it (zed, vscode,
cursor, jetbrains). Else, in a terminal, vmchamp-open asks, with
those the host has first. Without a terminal it takes the first the
host has. These open it in their editor, if the host has it:
@EDITORUSAGE@
Zed, VS Code, Cursor and the JetBrains Toolbox use the system's ssh
and find the machine. JetBrains Gateway's own ssh client may not.
The editors' remote servers download from their vendors' hosts. In
network mode filtered allow those hosts. In mode closed have the
editor upload its server (Zed: upload_binary_over_ssh).

The host must run the machine with vmchamp start.
EOF
}

fusage() {
	cat <<'EOF'
usage: vmchamp-forward [hostport:]port...
       vmchamp-forward --stop hostport...
       vmchamp-forward [--list]

Forwards each port of this machine to the host's 127.0.0.1:hostport.
hostport defaults to the same port. The order is docker's -p.

Options:
  --stop      end the forwards of these host ports
  --list      list the forwards as hostport:port, a line each. It
              fails at once if the host does not answer
  -h, --help  show this help

Examples:
  vmchamp-forward 8080
  vmchamp-forward 5000:8080 4000:1234 9000
  vmchamp-forward --stop 5000
  vmchamp-forward

Open a forward at the URL it prints, http://NAME.localhost:hostport.
Browsers take *.localhost to the host's loopback, but as a site of
its own. So the machine's pages get no cookies of your other
localhost apps. Services that trust the origin localhost, as Ollama
or dev APIs, do not trust them either.

A forward lasts until the machine stops, or until --stop ends it.
Without arguments vmchamp-forward lists the forwards. vmchamp status
on the host lists them too. In bash, Tab offers the ports the
machine listens on.

It forwards all or none. If one host port is taken, below @MINHOSTPORT@,
given twice or kept, none is forwarded, and the error names each.
--stop with a port that is not forwarded stops none. Kept are the
ports of the host's services: databases, Docker, Kubernetes, Ollama,
debuggers, proxies, X11, VNC and more. Without this, a service of
yours that is down would find its port taken by the machine, and
send it your passwords. Take another host port for them, as
15432:5432. The kept ports:
@KEPTPORTS@.

The host must run the machine with vmchamp start.
EOF
}

cusage() {
	cat <<'EOF'
usage: ... | vmchamp-copy

Puts its stdin into the host's clipboard: UTF-8 text of at most
@MAXCOPYMIB@ MiB.

Options:
  -h, --help  show this help

Examples:
  git diff | vmchamp-copy
  vmchamp-copy < notes.txt

Line ends at the end are cut off: echo x | vmchamp-copy copies x.
So a paste into a terminal never ends in Enter. It refuses control
characters but tab and line ends (\n, \r\n), and a lone \r. It
refuses invisible characters too: bidi controls such as U+202E,
zero-width spaces, line separators, blank letters such as U+3164 or
U+2800, and a combining mark at the start of a line.

Copies: @COPYBURST@ at once, then one every @COPYEVERY@ seconds. The
host shows a notification for each. With the setting clipboard quiet
it does not; no turns copying off. Both apply at once (on the host:
vmchamp setup clipboard=quiet).

The host must run the machine with vmchamp start, in a desktop
session: it needs wl-copy, xclip, xsel or pbcopy.
EOF
}

# mine tells whether $1 is the user's and not a symlink.
mine() {
	[ ! -L "$1" ] && [ "$(stat -c %u -- "$1" 2>/dev/null)" = "$uid" ]
}

# down dies if the machine shuts down (systemd says so): then a new
# session gets no XDG_RUNTIME_DIR, the user's goes, and the bridge with
# it; none of it comes back before the machine is up again.
down() {
	[ "$(timeout 2 systemctl is-system-running 2>/dev/null)" != stopping ] ||
		die "the machine is shutting down"
}

# rundir sets dir, fifo and pidfile from XDG_RUNTIME_DIR, which must be
# an absolute path to a directory of the user's.
rundir() {
	r=${XDG_RUNTIME_DIR:-}
	[ -n "$r" ] || { down && die "XDG_RUNTIME_DIR is not set"; }
	case $r in /*) ;; *) die "XDG_RUNTIME_DIR is not an absolute path" ;; esac
	{ [ -d "$r" ] && mine "$r"; } || { down && die "XDG_RUNTIME_DIR ($r) is not a directory of yours"; }
	dir=$r/'@FIFODIR@'
	fifo=$r/'@FIFO@'
	pidfile=$dir/serve.pid
}

# dirok tells whether dir is the user's, no symlink, mode 0700.
dirok() {
	[ -d "$dir" ] && mine "$dir" && [ "$(stat -c %a -- "$dir" 2>/dev/null)" = 700 ]
}

# isserve tells whether process $1 (not this one) is the user's
# vmchamp-open --serve.
isserve() {
	[ "$1" != "$$" ] && [ "$(stat -c %u -- "/proc/$1" 2>/dev/null)" = "$uid" ] || return 1
	tr '\0' '\n' < "/proc/$1/cmdline" 2>/dev/null | (
		p=
		while IFS= read -r a; do
			if [ -n "$p" ] && [ "$a" = --serve ]; then exit 0; fi
			case $a in vmchamp-open | */vmchamp-open) p=1 ;; *) p= ;; esac
		done
		exit 1
	)
}

# request asks the host to open path $1.
request() {
	p=$1
	[ -n "$p" ] || die "the path is empty"
	case $p in *"$nl"*) die "the path contains a newline" ;; esac
	# ./ keeps cd from taking - as $OLDPWD.
	case $p in /*) ;; *) p=./$p ;; esac
	if [ -d "$p" ]; then
		d=$p b=
	elif [ -e "$p" ]; then
		d=${p%/*} b=${p##*/}
		[ -n "$d" ] || d=/
	else
		die "$1: no such file or directory"
	fi
	# The x keeps $() from eating newlines at the end of the name.
	a=$(cd -P -- "$d" && pwd -P && echo x) || die "$1: cannot resolve the path"
	a=${a%?x}
	[ -z "$b" ] || a=${a%/}/$b
	case $a in /*) ;; *) die "$1: cannot resolve the path" ;; esac
	case $a in *[[:cntrl:]]*) die "$1: the path contains a newline or another control character" ;; esac
	[ "${#a}" -le @MAXPATH@ ] || die "$1: the path is longer than @MAXPATH@ bytes"
	e=$(printf '%s' "$a" | base64 | tr -d '\n')
	[ -n "$e" ] || die "base64 failed"
	connect
	# Without an editor of its own, in a terminal: the host may offer
	# a choice (it does not when VMCHAMP_EDITOR is set or it has one).
	if [ -z "$want" ] && [ -t 0 ] && [ -t 2 ]; then
		want=@MENU@
	fi
	sendopen "$want"
	case $l in
	"${prefix}done $$ choose "*)
		l=${l#"${prefix}done $$ choose "}
		case $l in '' | *[!a-z\ -]*) die "the host offers no editor" ;; esac
		# shellcheck disable=SC2086 # names: a-z and -, no globs
		set -- $l
		i=0
		for c do
			i=$((i + 1))
			# -name: not on the host; picked, the host says what it needs.
			case $c in
			@NOTFOUND@*) printf '  %s) %s (not found on the host)\n' "$i" "${c#@NOTFOUND@}" >&2 ;;
			*) printf '  %s) %s\n' "$i" "$c" >&2 ;;
			esac
		done
		printf 'Open in which editor? [1] ' >&2
		IFS= read -r k || k=
		[ -n "$k" ] || k=1
		i=0 pick=
		for c do
			i=$((i + 1))
			c=${c#@NOTFOUND@}
			if [ "$k" = "$i" ] || [ "$k" = "$c" ]; then pick=$c; fi
		done
		[ -n "$pick" ] || die "$k: no such editor"
		sendopen "$pick"
		;;
	esac
	failed "the host could not open it"
	exit 0
}

# sendopen asks the host to open $e in editor $1 ("": the host's choice)
# and sets l to its answer, or exits without one in time (a host from
# before answers, or a slow one): the request is on its way, nothing to
# say.
sendopen() {
	send "${prefix}open $e $$${1:+ $1}" || exit 0
}

# waitfifo waits for the FIFO of --serve, which a bridge on its way
# makes: after a boot until start has set the machine up again (up to
# @BOOTWAIT@ s, in its first @BOOTTIME@ s), else for an ssh that
# reconnects (up to @WAIT@ s). It fails without one in time, and dies at
# once in a machine that shuts down (down, asked once a second).
waitfifo() {
	n=@WAIT@
	up=$(cut -d . -f 1 /proc/uptime 2>/dev/null) || up=
	case $up in '' | *[!0-9]*) ;; *) [ "$up" -ge @BOOTTIME@ ] || n=@BOOTWAIT@ ;; esac
	[ -z "$nowait" ] || n=0
	n=$((n * 10))
	i=0
	until dirok && [ -p "$fifo" ] && mine "$fifo"; do
		[ "$i" -lt "$n" ] || return 1
		[ $((i % 10)) -ne 0 ] || down
		[ "$i" -ne 10 ] || printf '%s: waiting for the bridge (vmchamp start on the host)\n' "$me" >&2
		sleep 0.1
		i=$((i + 1))
	done
}

# connect waits for the bridge (waitfifo) and makes r.$$, the FIFO the
# host answers on, which --serve writes to.
connect() {
	rundir
	waitfifo || die "$nobridge"
	r=$dir/r.$$
	trap 'rm -f -- "$r"' EXIT
	trap 'exit 1' INT TERM HUP
	{ rm -f -- "$r" && mkfifo -m 600 -- "$r"; } || die "cannot create $r"
}

# send writes request line $1 to the host and sets l to its answer; it
# fails without one in time.
send() {
	timeout 2 sh -c 'printf "%s\n" "$1" > "$2"' sh "$1" "$fifo"
	s=$?
	[ "$s" -eq 124 ] && die "$nobridge (the bridge does not answer)"
	[ "$s" -eq 0 ] || die "cannot write to $fifo"
	l=$(timeout "$aw" sh -c 'head -n 1 < "$1"' sh "$r" 2>/dev/null)
}

# failed dies with what the host said went wrong, if its answer l is an
# error ($1 if it says nothing).
failed() {
	case $l in
	"${prefix}done $$ err "*)
		m=$(printf '%s' "${l#"${prefix}done $$ err "}" | base64 -d 2>/dev/null | tr -d '[:cntrl:]')
		die "${m:-$1}"
		;;
	esac
}

# isport tells whether $1 is a port: 1 to 65535, without leading zeros.
isport() {
	case $1 in '' | 0* | *[!0-9]*) return 1 ;; esac
	[ "${#1}" -le 5 ] && [ "$1" -le 65535 ]
}

# culprit adds $1 to bad, what is wrong with the arguments.
culprit() {
	bad="${bad:+$bad; }$1"
}

# hostport checks host port $1: a port, not privileged, not in seen
# (then it is).
hostport() {
	if ! isport "$1"; then
		culprit "$1: not a port (1-65535)"
	elif [ "$1" -lt @MINHOSTPORT@ ]; then
		culprit "$1: host port below @MINHOSTPORT@${hint:+ (take hostport:$1)}"
	else
		case $seen in
		*" $1 "*) culprit "$1: host port given twice" ;;
		*) seen="$seen$1 " ;;
		esac
	fi
}

# forward is vmchamp-forward.
forward() {
	list= bad= seen=' ' hint=1
	case ${1-} in
	-h | --help)
		fusage
		exit 0
		;;
	--list)
		[ $# -eq 1 ] || {
			fusage >&2
			die "--list takes no arguments"
		}
		list=1 nowait=1 req=forwards
		;;
	--stop)
		shift
		[ $# -ge 1 ] || {
			fusage >&2
			die "--stop takes host ports"
		}
		req=unforward hint=
		for h do
			hostport "$h"
			req="$req $h"
		done
		;;
	-*)
		fusage >&2
		die "unknown option $1"
		;;
	*)
		req=forwards
		[ $# -eq 0 ] || req=forward
		for a do
			case $a in
			*:*)
				h=${a%%:*} p=${a#*:}
				if [ -z "$h" ]; then
					culprit "$a: no host port before the colon"
				else
					hostport "$h"
				fi
				if [ -z "$p" ]; then
					culprit "$a: no port of the machine after the colon"
				else
					isport "$p" || culprit "$a: $p is not a port (1-65535)"
				fi
				;;
			*)
				h=$a p=$a
				hostport "$h"
				;;
			esac
			req="$req $p $h"
		done
		;;
	esac
	[ $# -le @MAXFORWARDS@ ] || die "at most @MAXFORWARDS@ ports at once"
	if [ -n "$bad" ]; then
		[ $# -le 1 ] || bad="$bad (none of the $# done)"
		die "$bad"
	fi
	connect
	send "${prefix}$req $$" || die "the host does not answer (is vmchamp on the host older?)"
	failed "the host refused"
	case $l in
	"${prefix}done $$ ok") t= ;;
	"${prefix}done $$ ok "*) t=$(printf '%s' "${l#"${prefix}done $$ ok "}" | base64 -d) ;;
	*) die "the host gave no answer of the form" ;;
	esac
	# forwards: the list; forward: what it asked for; a line
	# "<hostport> <port> <url>" each.
	case $req in
	forwards) [ -n "$t" ] || [ -n "$list" ] || echo "no ports forwarded" ;;
	"forward "*) ;;
	*) exit 0 ;;
	esac
	printf '%s\n' "$t" | while read -r h p u; do
		isport "$h" && isport "$p" || continue
		case $u in
		*[!a-z0-9.:/-]* | '') u=localhost:$h ;;
		http://*.localhost:"$h") ;;
		*) u=localhost:$h ;;
		esac
		if [ -n "$list" ]; then
			printf '%s:%s\n' "$h" "$p"
		else
			printf '%s -> %s\n' "$u" "$p"
		fi
	done
	exit 0
}

# copy is vmchamp-copy: stdin goes to c.$$, which the host reads with
# --copied once asked to.
copy() {
	case ${1-} in
	-h | --help)
		cusage
		exit 0
		;;
	esac
	[ $# -eq 0 ] || {
		cusage >&2
		die "takes no arguments, it copies its stdin"
	}
	[ ! -t 0 ] || {
		cusage >&2
		die "stdin is a terminal: pipe in what to copy"
	}
	connect
	c=$dir/c.$$
	trap 'rm -f -- "$r" "$c"' EXIT
	{ rm -f -- "$c" && head -c @MAXCOPY1@ > "$c"; } || die "cannot write $c"
	[ "$(($(wc -c < "$c")))" -le @MAXCOPY@ ] || die "that is more than @MAXCOPYMIB@ MiB"
	aw=@COPYWAIT@
	send "${prefix}copy $$" || die "the host does not answer (is vmchamp on the host older?)"
	failed "the host could not copy it"
	exit 0
}

# copied prints, for the host, what vmchamp-copy $1 wants copied.
copied() {
	case $1 in '' | *[!0-9]*) die "$1: not an id" ;; esac
	[ "${#1}" -le @MAXID@ ] || die "$1: not an id"
	rundir
	dirok || die "$nobridge"
	f=$dir/c.$1
	{ [ -f "$f" ] && mine "$f"; } || die "nothing to copy for $1"
	exec cat -- "$f"
}

# answers hands the host's answers, on stdin, to the vmchamp-open that waits
# on its r.<id>, a FIFO of the user's; a gone one is skipped.
answers() {
	while IFS= read -r l; do
		case $l in "${prefix}done "*) ;; *) continue ;; esac
		id=${l#"${prefix}done "}
		id=${id%% *}
		case $id in '' | *[!0-9]*) continue ;; esac
		[ "${#id}" -le @MAXID@ ] || continue
		f=$dir/r.$id
		{ [ -p "$f" ] && mine "$f"; } || continue
		timeout 1 sh -c 'printf "%s\n" "$1" > "$2"' sh "$l" "$f"
	done
}

# quit ends --serve: its helpers, and the FIFO and pidfile unless a newer
# --serve took them over.
quit() {
	trap '' INT TERM HUP
	kill $rd $wt 2>/dev/null
	if [ "$(head -c 20 -- "$pidfile" 2>/dev/null)" = "$$" ]; then
		rm -f -- "$fifo" "$pidfile"
	fi
	exit 0
}

# isboot tells whether $1 is a boot id: a UUID, lower case hex.
isboot() {
	case $1 in
	????????-????-????-????-????????????) ;;
	*) return 1 ;;
	esac
	case $1 in *[!0-9a-f-]*) return 1 ;; esac
}

# serve passes the requests written to the FIFO on to stdout. Given the
# boot the bridge knows ($1), it serves only in that one: in another, the
# machine rebooted since, and it only says so (start sets the machine up
# again, then a new bridge serves).
serve() {
	isboot "$1" || [ -z "$1" ] || die "$1: not a boot id"
	boot=$(cat /proc/sys/kernel/random/boot_id 2>/dev/null) || boot=
	isboot "$boot" || die "cannot read the boot id"
	if [ -n "$1" ] && [ "$1" != "$boot" ]; then
		printf '%srebooted %s\n' "$prefix" "$boot"
		exit 0
	fi
	rundir
	umask 077
	[ ! -L "$dir" ] || die "$dir is a symlink"
	[ -d "$dir" ] || mkdir -- "$dir" || die "cannot create $dir"
	mine "$dir" || die "$dir is not a directory of yours"
	chmod 700 -- "$dir" && dirok || die "$dir is not mode 0700"
	# One --serve per user: the newest. The pidfile is ours before the
	# older one ends, so that it leaves the files alone.
	old=
	if [ -f "$pidfile" ] && [ ! -L "$pidfile" ]; then
		old=$(head -c 20 -- "$pidfile" 2>/dev/null)
	fi
	{ printf '%s\n' "$$" > "$pidfile.$$" && mv -f -- "$pidfile.$$" "$pidfile"; } ||
		die "cannot write $pidfile"
	case $old in
	'' | *[!0-9]*) ;;
	*)
		if isserve "$old"; then
			kill "$old" 2>/dev/null
			i=0
			while [ "$i" -lt 30 ] && kill -0 "$old" 2>/dev/null; do
				sleep 0.1
				i=$((i + 1))
			done
		fi
		;;
	esac
	{ rm -f -- "$fifo" && mkfifo -m 600 -- "$fifo"; } || die "cannot create $fifo"
	exec 3<>"$fifo" || die "cannot open $fifo"
	exec 4<&0
	rd= wt=
	trap quit INT TERM HUP
	printf '%sready %s\n' "$prefix" "$boot" || quit
	# The reader: only request lines, at most @MAXLINE@ bytes with the
	# newline, go through.
	(
		exec 4<&-
		trap '' PIPE
		while IFS= read -r l <&3; do
			[ "${#l}" -lt @MAXLINE@ ] || continue
			case $l in
			"${prefix}open "*)
				e=${l#"${prefix}open "}
				i=${e#* }
				[ "$i" != "$e" ] || i=
				e=${e%% *}
				ed=${i#* }
				[ "$ed" != "$i" ] || ed=
				i=${i%% *}
				case $e in '' | *[!A-Za-z0-9+/=]*) continue ;; esac
				case $i in *[!0-9]*) continue ;; esac
				case $ed in *[!a-z]*) continue ;; esac
				;;
			"${prefix}forward "* | "${prefix}unforward "* | "${prefix}forwards "* | "${prefix}copy "*)
				case ${l#"$prefix"} in *[!a-z0-9\ ]*) continue ;; esac
				;;
			"${prefix}net "*)
				case ${l#"$prefix"} in *[!A-Za-z0-9+/=\ ]*) continue ;; esac
				;;
			*) continue ;;
			esac
			printf '%s\n' "$l" || break
		done
		kill "$$" 2>/dev/null
	) &
	rd=$!
	# The watcher: stdin's EOF ends --serve, and the reader even if
	# the main shell is gone.
	(
		exec 3<&-
		c=
		trap 'kill $c 2>/dev/null; exit 0' TERM
		answers <&4 &
		c=$!
		exec 4<&-
		wait "$c"
		kill "$rd" "$$" 2>/dev/null
	) >/dev/null &
	wt=$!
	exec 4<&-
	wait
	quit
}

[ "$me" != '@FORWARD@' ] || forward "$@"
[ "$me" != '@COPY@' ] || copy "$@"
case ${1-} in
-h | --help)
	usage
	exit 0
	;;
--serve)
	[ $# -le 2 ] || die "--serve takes at most a boot id"
	serve "${2-}"
	;;
--copied)
	[ $# -eq 2 ] || die "--copied takes an id"
	copied "$2"
	;;
--)
	shift
	;;
-*)
	usage >&2
	die "unknown option $1"
	;;
esac
[ $# -le 1 ] || {
	usage >&2
	die "takes at most one path"
}
request "${1-.}"
`

// openScriptText is openScript with the constants of package bridge.
func openScriptText() string {
	return openScriptWaits(bridgeWait, bridgeBootWait, bridgeBootTime)
}

// openScriptWaits is openScriptText with these waits for the bridge.
func openScriptWaits(wait, bootWait, bootTime int) string {
	return strings.NewReplacer(
		"@PREFIX@", bridge.Prefix,
		"@FIFODIR@", path.Dir(bridge.FIFO),
		"@FIFO@", bridge.FIFO,
		"@MAXPATH@", strconv.Itoa(bridge.MaxPath),
		"@MAXLINE@", strconv.Itoa(bridge.MaxLine),
		"@MAXID@", strconv.Itoa(bridge.MaxID),
		"@ANSWERWAIT@", strconv.Itoa(answerWait),
		"@COPYWAIT@", strconv.Itoa(copyAnswerWait),
		"@WAIT@", strconv.Itoa(wait),
		"@BOOTWAIT@", strconv.Itoa(bootWait),
		"@BOOTTIME@", strconv.Itoa(bootTime),
		"@MENU@", bridge.Menu,
		"@NOTFOUND@", bridge.NotFound,
		"@EDITORCASES@", editorCases,
		"@EDITORUSAGE@", editorUsage,
		"@FORWARD@", path.Base(ForwardCommand),
		"@COPY@", path.Base(CopyCommand),
		"@MAXCOPY1@", strconv.Itoa(bridge.MaxCopy+1),
		"@MAXCOPYMIB@", strconv.Itoa(bridge.MaxCopy>>20),
		"@MAXCOPY@", strconv.Itoa(bridge.MaxCopy),
		"@MINHOSTPORT@", strconv.Itoa(bridge.MinHostPort),
		"@MAXFORWARDS@", strconv.Itoa(bridge.MaxForwards),
		"@KEPTPORTS@", wrapWords(bridge.KeptPortsText(), 68),
		"@COPYBURST@", strconv.Itoa(bridge.CopyBurst),
		"@COPYEVERY@", strconv.Itoa(int(1/bridge.CopyRate)),
	).Replace(openScript)
}

// wrapWords breaks s into lines of at most width bytes, at spaces.
func wrapWords(s string, width int) string {
	var b strings.Builder
	n := 0
	for i, w := range strings.Fields(s) {
		switch {
		case i == 0:
		case n+1+len(w) > width:
			b.WriteByte('\n')
			n = 0
		default:
			b.WriteByte(' ')
			n++
		}
		b.WriteString(w)
		n += len(w)
	}
	return b.String()
}

// editorCases are the case branches that map a command of
// bridge.Editors to its editor; editorUsage lists them for usage.
var editorCases, editorUsage = func() (cases, usage string) {
	width := 0
	for _, e := range bridge.Editors {
		width = max(width, len(e.Command))
	}
	for _, e := range bridge.Editors {
		cases += e.Command + ") want=" + e.Name + " ;;\n"
		usage += "  " + e.Command + strings.Repeat(" ", width-len(e.Command)) + "  " + e.Name + "\n"
	}
	return cases, usage
}()

// forwardCompletion is the bash completion of vmchamp-forward
// (ForwardCompletion): host ports of the forwards after --stop (with
// the machine's port each reaches, where more than one fits), else
// the TCP ports the machine listens on that are not forwarded yet (as
// ss -ltn shows them, from /proc/net/tcp and tcp6), without a host port
// those of @MINHOSTPORT@ or more only. It asks the bridge with
// vmchamp-forward --list, which fails at once without one: then it
// offers no host ports, and says nothing either way. bash splits
// 5000:80 at the colon (COMP_WORDBREAKS) or not: it takes the words
// from COMP_LINE itself and gives only what follows the last colon when
// bash does split.
const forwardCompletion = `# bash completion of vmchamp-forward. Installed by vmchamp.
_vmchamp_forward() {
	local line=${COMP_LINE:0:COMP_POINT} cur w h p f st loc stop= pre=
	local -a words cands=()
	local -A on=() fwd=()
	COMPREPLY=()
	cur=${line##*[[:space:]]}
	read -ra words <<<"$line"
	[[ -z $cur ]] || unset 'words[${#words[@]}-1]'
	for w in "${words[@]:1}"; do
		case $w in
		--stop) stop=1 ;;
		--list | -h | --help) return 0 ;;
		*)
			p=${w##*:} h=${w%%:*}
			[[ ! $p =~ ^[0-9]+$ ]] || on[$p]=1
			[[ ! $h =~ ^[0-9]+$ ]] || on[h$h]=1
			;;
		esac
	done
	if [[ $cur == -* ]]; then
		[[ ${#words[@]} -gt 1 ]] || COMPREPLY=($(compgen -W '--stop --list --help' -- "$cur"))
		return 0
	fi
	while IFS=: read -r h p; do
		[[ $h =~ ^[0-9]+$ && $p =~ ^[0-9]+$ ]] && fwd[$h]=$p
	done < <(timeout 2 vmchamp-forward --list </dev/null 2>/dev/null)
	if [[ -n $stop ]]; then
		for h in "${!fwd[@]}"; do
			[[ -n ${on[h$h]-} ]] || cands+=("$h")
		done
	else
		[[ $cur != *:* ]] || pre=${cur%:*}:
		for p in "${fwd[@]}"; do on[$p]=1; done
		for f in /proc/net/tcp /proc/net/tcp6; do
			[[ -r $f ]] || continue
			while read -r _ loc _ st _; do
				[[ $st == 0A && $loc =~ :([0-9A-F]{4})$ ]] || continue
				p=$((16#${BASH_REMATCH[1]}))
				[[ -z ${on[$p]-} ]] || continue
				[[ -n $pre || $p -ge @MINHOSTPORT@ ]] || continue
				on[$p]=1
				cands+=("$pre$p")
			done <"$f"
		done
	fi
	COMPREPLY=($(compgen -W "${cands[*]}" -- "$cur"))
	if [[ -n $pre && $COMP_WORDBREAKS == *:* ]]; then
		COMPREPLY=("${COMPREPLY[@]#"$pre"}")
	fi
	# A host port after --stop stands for a forward: where more than one
	# fits, each is listed with the machine's port it reaches (bash
	# inserts no more than their common start, never that); one alone,
	# or in a menu completion (COMP_TYPE % or *), is inserted bare.
	if [[ -n $stop && ${#COMPREPLY[@]} -gt 1 && $COMP_TYPE != 37 && $COMP_TYPE != 42 ]]; then
		w=0
		for h in "${COMPREPLY[@]}"; do ((${#h} > w)) && w=${#h}; done
		for h in "${!COMPREPLY[@]}"; do
			printf -v 'COMPREPLY[h]' '%-*s  (to the machine'"'"'s port %s)' "$w" "${COMPREPLY[h]}" "${fwd[${COMPREPLY[h]}]}"
		done
	fi
	return 0
}
complete -F _vmchamp_forward @FORWARD@
`

// forwardCompletionText is forwardCompletion with the constants of
// package bridge.
func forwardCompletionText() string {
	return strings.NewReplacer(
		"@MINHOSTPORT@", strconv.Itoa(bridge.MinHostPort),
		"@FORWARD@", path.Base(ForwardCommand),
	).Replace(forwardCompletion)
}

// openCompletion is OpenCompletion: vmchamp-open and the editors'
// commands take -- and --help first, else a path (bash's default:
// files); vmchamp-copy --help alone (it reads stdin).
const openCompletion = `# bash completion of vmchamp-open, the editors' commands and vmchamp-copy. Installed by vmchamp.
_vmchamp_open() {
	local cur=${COMP_WORDS[COMP_CWORD]}
	COMPREPLY=()
	if ((COMP_CWORD == 1)) && [[ $cur == -* ]]; then
		COMPREPLY=($(compgen -W '-- --help' -- "$cur"))
	fi
	return 0
}
_vmchamp_copy() {
	COMPREPLY=()
	if ((COMP_CWORD == 1)); then
		COMPREPLY=($(compgen -W '--help' -- "${COMP_WORDS[COMP_CWORD]}"))
	fi
	return 0
}
complete -o default -F _vmchamp_open @OPENERS@
complete -F _vmchamp_copy @COPY@
`

// openCompleted are the commands OpenCompletion completes, by name.
func openCompleted() (openers []string, copyCmd string) {
	openers = []string{path.Base(OpenCommand)}
	for _, e := range bridge.Editors {
		openers = append(openers, e.Command)
	}
	return openers, path.Base(CopyCommand)
}

// openCompletionText is openCompletion with the commands' names.
func openCompletionText() string {
	openers, copyCmd := openCompleted()
	return strings.NewReplacer("@OPENERS@", strings.Join(openers, " "), "@COPY@", copyCmd).Replace(openCompletion)
}

// openStep installs vmchamp-open at OpenCommand, root's, mode 0755, the
// editors' commands (bridge.Editors), ForwardCommand and CopyCommand as
// symlinks to it, ForwardCompletion and OpenCompletion, mode 0644.
func openStep() string {
	links := ""
	for _, e := range bridge.Editors {
		links += "; ln -sf " + path.Base(OpenCommand) + " " + path.Join(path.Dir(OpenCommand), e.Command)
	}
	links += "; ln -sf " + path.Base(OpenCommand) + " " + ForwardCommand
	links += "; ln -sf " + path.Base(OpenCommand) + " " + CopyCommand
	return "RUN set -e; umask 022; " + stepMark("vmchamp-open") +
		"; printf '%s' " + shq.Quote(base64.StdEncoding.EncodeToString([]byte(openScriptText()))) + " | base64 -d > " + OpenCommand +
		"; chown root:root " + OpenCommand + "; chmod 755 " + OpenCommand + links +
		"; mkdir -p " + path.Dir(ForwardCompletion) +
		"; printf '%s' " + shq.Quote(base64.StdEncoding.EncodeToString([]byte(forwardCompletionText()))) + " | base64 -d > " + ForwardCompletion +
		"; chmod 644 " + ForwardCompletion + openCompletionStep() + "\n"
}

// openCompletionStep is the part of openStep that installs
// OpenCompletion, mode 0644, and the links to it.
func openCompletionStep() string {
	s := "; printf '%s' " + shq.Quote(base64.StdEncoding.EncodeToString([]byte(openCompletionText()))) + " | base64 -d > " + OpenCompletion +
		"; chmod 644 " + OpenCompletion
	openers, copyCmd := openCompleted()
	for _, n := range append(openers[1:], copyCmd) {
		s += "; ln -sf " + path.Base(OpenCompletion) + " " + path.Join(path.Dir(OpenCompletion), n)
	}
	return s
}
