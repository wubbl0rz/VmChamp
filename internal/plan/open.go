package plan

import (
	"encoding/base64"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/secret"
	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// OpenCommand is vmchamp-open; the bridge's ssh runs its --serve. Protocol: package bridge.
const OpenCommand = "/usr/local/bin/vmchamp-open"

// ForwardCommand is vmchamp-forward, a link to vmchamp-open that acts by its name.
const ForwardCommand = "/usr/local/bin/vmchamp-forward"

// ForwardCompletion is vmchamp-forward's bash completion, loaded on first use.
const ForwardCompletion = "/usr/share/bash-completion/completions/vmchamp-forward"

// OpenCompletion completes vmchamp-open, the editors' commands and
// vmchamp-copy; bash-completion finds it through a link per command name.
const OpenCompletion = "/usr/share/bash-completion/completions/vmchamp-open"

// CopyCommand is vmchamp-copy, another link to vmchamp-open: stdin to the host's clipboard.
const CopyCommand = "/usr/local/bin/vmchamp-copy"

// NotifyCommand is vmchamp-notify, another link to vmchamp-open: a notice to the user.
const NotifyCommand = "/usr/local/bin/vmchamp-notify"

// SecretCommand is vmchamp-secret, another link to vmchamp-open: a secret
// listed by name, read once the user says yes.
const SecretCommand = "/usr/local/bin/vmchamp-secret"

// SecretZsh and SecretFish complete vmchamp-secret in zsh (Debian's dir,
// then Fedora's and Arch's) and fish; bash's is in OpenCompletion.
var SecretZsh = []string{"/usr/share/zsh/vendor-completions/_vmchamp-secret", "/usr/share/zsh/site-functions/_vmchamp-secret"}

const SecretFish = "/usr/share/fish/vendor_completions.d/vmchamp-secret.fish"

// secretFirstWait is how many seconds vmchamp-secret waits for the host's
// first answer (asking, or the content under a grant), secretWait for the
// last: the user's time and some to spare.
const secretFirstWait = 15

var secretWait = int(bridge.SecretWait/time.Second) + 15

// secretReadWait is how many seconds it waits after the host said it
// reads (from a manager, which may ask to unlock, or a command).
var secretReadWait = int(secret.ReadWait/time.Second) + 15

// maxNotifyStdin is the most bytes vmchamp-notify - reads from stdin,
// notifyStdinWait the most seconds it reads them for; the text it sends
// is then cut to bridge.MaxNotifyIn bytes.
const maxNotifyStdin, notifyStdinWait = 4 << 10, 5

// answerWait is how many seconds vmchamp-open waits for the host's answer.
// copyAnswerWait outlasts the host's copy: both its waits, a second each
// for killing, and one to spare.
const answerWait = 5

const copyAnswerWait = int((bridge.CopyFetchWait+bridge.CopyClipWait)/time.Second) + 3

// Seconds vmchamp-open waits for a missing bridge: longer soon after boot,
// as start must set the machine up again first, else just for an ssh reconnect.
const bridgeWait, bridgeBootWait, bridgeBootTime = 3, 30, 300

// openScript is vmchamp-open (POSIX sh). The machine is untrusted and the host
// rechecks everything; the script just must be correct and never hang.
//
// Writes go through timeout, since opening a FIFO without a reader blocks.
// --serve opens the FIFO read-write so it never sees EOF, and ends when its
// stdin or stdout goes: subshells kill the main shell, whose trap runs at
// once because it sits in wait.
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
# Set: wait at most this many seconds for a bridge (vmchamp-notify).
maxwait=
# Where the processes are (vmchamp-notify's own terminal).
proc=/proc
# How many seconds vmchamp-notify - reads stdin at most.
nwait=@NOTIFYSTDINWAIT@
nobridge='no bridge, run vmchamp start on the host'
# How many seconds send waits for the host's answer.
aw=@ANSWERWAIT@

# The exit status of die (vmchamp-secret's is 4).
dcode=1

die() {
	printf '%s: %s\n' "$me" "$*" >&2
	exit "$dcode"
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

@KEPTPORTS@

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

nusage() {
	cat <<'EOF'
usage: vmchamp-notify [--title LABEL] [--popup] [--] TEXT...
       vmchamp-notify [--title LABEL] [--popup] -
       vmchamp-notify --test [--popup] [TEXT...]

Shows TEXT to the user as a notice: on the host's desktop, else in
the user's terminal. The words are joined by spaces. - as the only
word reads the text from stdin: the first @MAXNOTIFYSTDINKIB@ KiB, what comes in @NOTIFYSTDINWAIT@ s;
line breaks and tabs become spaces; an empty stdin shows nothing, exit
0. Without -, stdin is not read. The text - itself: -- -.

Options:
  --title LABEL
              show LABEL in the title: vmchamp · NAME · LABEL
  --popup     experimental: show it in vmchamp's own window with an OK
              button, on the X display of your ssh login to the host
              used last (ssh -Y: trusted X11 forwarding), else of
              vmchamp start; if that fails, as a notice
  --test     send a test notice (TEXT or a text of its own) and
              print the way it went; exit 1 if it reached nobody
  --          the next word is TEXT, even if it starts with -
  -h, --help  show this help

Examples:
  vmchamp-notify build done
  make; vmchamp-notify "make ended: $?"
  vmchamp-notify --title claude 'needs input'
  git log -1 --format=%s | vmchamp-notify -
  make 2>&1 | tail -1 | vmchamp-notify -

The title always starts with vmchamp and the machine's name. The text
is plain text on one line, at most @MAXNOTIFY@ characters: control and
invisible characters are taken out. Notices: @NOTIFYBURST@ at once, then
one every @NOTIFYEVERY@ seconds; more are dropped.

The way, the first that works: the notification server of the host's
desktop (D-Bus); the terminal of your ssh login to the host that you
used last (OSC 777: WezTerm, Ghostty, kitty, foot); that of your ssh
login to this machine. A tmux or herdr on the host does not pass the
last one on.

It exits 0 once the text is handed over, shown or not, so it is safe
in hooks of agents; so does - with nothing on stdin. Exit status 1:
a usage error, or no text. With
the setting notify no the host shows nothing (on the host: vmchamp
setup notify=no); it applies at once.

The host must run the machine with vmchamp start.
EOF
}

susage() {
	cat <<'EOF'
usage: vmchamp-secret [-q] NAME
       vmchamp-secret --list

Asks the user on the host to read the secret listed as NAME (a file,
their keyring, rbw or a command of theirs), and prints it on stdout,
byte for byte (at most @MAXSECRETKIB@ KiB).
The user lists them on the host (vmchamp secret add) and answers
in a desktop notice or at a terminal there (vmchamp secret pending).
It waits up to @SECRETWAIT@ seconds for the answer.

Options:
  --list      list the names with their comments, a line each
  -q          print no line on stderr while it asks
  -h, --help  show this help

Examples:
  GITHUB_TOKEN=$(vmchamp-secret gh-token) gh release create v1
  vmchamp-secret --list

Exit status: 0 the content is printed; 1 the user said no, nobody
answered in time, or it asked again too soon after a no; 2 no such
name, or a usage error; 3 nobody to ask on the host; 4 anything else.

Once printed the content is in this machine: anything here can read
it. Do not store it in files. The host must run the machine with
vmchamp start.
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
	[ -z "$maxwait" ] || n=$maxwait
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

# notify is vmchamp-notify: the host shows the notice (nsend), else
# it goes to this machine's own terminal (gpty), else nowhere.
notify() {
	label= test= text= dd= pop=
	while [ $# -gt 0 ]; do
		case $1 in
		-h | --help)
			nusage
			exit 0
			;;
		--test)
			test=1
			shift
			;;
		--popup)
			pop=' popup'
			shift
			;;
		--title)
			[ $# -ge 2 ] || {
				nusage >&2
				die "--title takes a label"
			}
			label=$2
			shift 2
			;;
		--title=*)
			label=${1#--title=}
			shift
			;;
		--)
			dd=--
			shift
			break
			;;
		-) break ;;
		-*)
			nusage >&2
			die "unknown option $1"
			;;
		*) break ;;
		esac
	done
	if [ $# -eq 1 ] && [ "$1" = - ] && [ "$dd" != -- ]; then
		# What comes in nwait s (cat passes it on at once, head -c would
		# hold it), the first bytes of it: then head ends, cat and a
		# writer of more get SIGPIPE; nothing hangs. No NULs (the shell
		# would drop them, bash with a warning); white space runs as one
		# space, trimmed.
		text=$(timeout "$nwait" cat 2>/dev/null | head -c @MAXNOTIFYSTDIN@ | tr -d '\000' | tr -s '\t\n\r\v\f ' '     ' | sed 's/^ //; s/ $//')
		case $text in *[![:space:]]*) ;; *) nothing "the text from stdin is empty" ;; esac
	elif [ $# -gt 0 ]; then
		IFS=' '
		text="$*"
		unset IFS
	elif [ -n "$test" ]; then
		text='a test notice of vmchamp-notify'
	else
		nusage >&2
		die "no text: give it as words, or - to read it from stdin"
	fi
	text=$(printf '%s' "$text" | head -c @MAXNOTIFYIN@)
	case $text in *[![:space:]]*) ;; *) die "the text is empty" ;; esac
	e=$(printf '%s' "$text" | base64 | tr -d '\n')
	lb=-
	[ -z "$label" ] || lb=$(printf '%s' "$label" | head -c @MAXLABELIN@ | base64 | tr -d '\n')
	[ -n "$e" ] && [ -n "$lb" ] || die "base64 failed"
	ans=$(nsend "${prefix}notify $e $lb $$$pop" 2>/dev/null)
	case $ans in
	"err "*) die "${ans#err }" ;;
	"ok popup") shown "popup on the host's X display" ;;
	"ok dbus") shown "desktop (D-Bus)" ;;
	"ok pty /dev/pts/"*) shown "host terminal ${ans#ok pty }" ;;
	"ok dropped") nothing "dropped by the host: more than @NOTIFYBURST@ notices at once, then one every @NOTIFYEVERY@ seconds" ;;
	"ok off") nothing "notices are off for this machine (setting notify on the host)" ;;
	esac
	# Nobody on the host, or no host: this machine's terminal.
	t=$(gpty)
	if [ -n "$t" ] && gwrite "$t"; then
		shown "machine terminal $t"
	fi
	case $ans in
	"ok none") nothing "no notification server on the host's desktop, no ssh login terminal on the host or in this machine" ;;
	*) nothing "no bridge (vmchamp start on the host), no ssh login terminal in this machine" ;;
	esac
}

# shown ends vmchamp-notify: the notice went the way $1.
shown() {
	[ -z "$test" ] || printf '%s\n' "$1"
	exit 0
}

# nothing ends vmchamp-notify: the notice reached nobody, $1 says why;
# an error only for --test.
nothing() {
	[ -n "$test" ] || exit 0
	printf 'nothing: %s\n' "$1"
	exit 1
}

# nsend sends notify request $1 to the host, waiting at most a second
# for a bridge, and prints its answer: "ok WAY" or "err TEXT"; nothing
# without one in time.
nsend() {
	maxwait=1
	connect
	send "$1" || exit 0
	case $l in
	"${prefix}done $$ ok "*)
		printf 'ok %s\n' "$(printf '%s' "${l#"${prefix}done $$ ok "}" | base64 -d 2>/dev/null | tr -d '[:cntrl:]')"
		;;
	"${prefix}done $$ err "*)
		printf 'err %s\n' "$(printf '%s' "${l#"${prefix}done $$ err "}" | base64 -d 2>/dev/null | tr -d '[:cntrl:]')"
		;;
	esac
}

# gpty prints the terminal of the user's ssh login to this machine used
# last, if any: of the user's processes that lead a session with a
# terminal, under sshd (sshd-session from OpenSSH 9.8), the /dev/pts/N
# of the user's on their stdin with the newest access time (input sets
# it: w's IDLE).
gpty() {
	best= bt=0
	for d in "$proc"/[0-9]*; do
		p=${d##*/}
		[ "$(stat -c %u -- "$d" 2>/dev/null)" = "$uid" ] || continue
		st=$(cat -- "$d/stat" 2>/dev/null) || continue
		# pid (comm) state ppid pgrp session tty_nr …: after the last ")".
		st=${st##*) }
		# shellcheck disable=SC2086 # numbers and a letter
		set -- $st
		[ $# -ge 5 ] && [ "$4" = "$p" ] && [ "$5" != 0 ] || continue
		case $2 in '' | *[!0-9]*) continue ;; esac
		c=$(cat -- "$proc/$2/comm" 2>/dev/null) || continue
		case $c in sshd | sshd-session) ;; *) continue ;; esac
		t=$(readlink -- "$d/fd/0" 2>/dev/null) || continue
		case $t in /dev/pts/ | /dev/pts/*[!0-9]*) continue ;; /dev/pts/*) ;; *) continue ;; esac
		[ -c "$t" ] && mine "$t" || continue
		a=$(stat -c %X -- "$t" 2>/dev/null) || continue
		case $a in '' | *[!0-9]*) continue ;; esac
		[ -z "$best" ] || [ "$a" -gt "$bt" ] || continue
		best=$t bt=$a
	done
	printf '%s' "$best"
}

# gwrite writes the notice (text, label) to terminal $1 as OSC 777,
# without control characters, ";" as ",", cut short; it waits 2 s at
# most.
gwrite() {
	c1=$(printf '\302[\200-\237]')
	ti="vmchamp · $(uname -n)${label:+ · $label}"
	ti=$(printf '%s' "$ti" | head -c 200 | tr '\t\n\r;' '   ,' | tr -d '\000-\037\177' | sed "s/$c1//g")
	bo=$(printf '%s' "$text" | head -c 800 | tr '\t\n\r;' '   ,' | tr -d '\000-\037\177' | sed "s/$c1//g")
	timeout 2 sh -c 'printf "\033]777;notify;%s;%s\033\\" "$1" "$2" > "$3"' sh "$ti" "$bo" "$1" 2>/dev/null
}

# sfail ends vmchamp-secret with status $1 and the message $2.
sfail() {
	printf '%s: %s\n' "$me" "$2" >&2
	exit "$1"
}

# sline reads the next line of the host for vmchamp-secret from fd 3 (its
# FIFO r.$$, held open), waiting at most $1 seconds, into l.
sline() {
	l=$(timeout "$1" sh -c 'IFS= read -r l <&3 && printf "%s\n" "$l"' 2>/dev/null)
}

# secret is vmchamp-secret: the host asks the user, and only on yes puts
# the content into s.$$ (--secret-put), which goes to stdout.
secret() {
	quiet= list=
	while [ $# -gt 0 ]; do
		case $1 in
		-h | --help)
			susage
			exit 0
			;;
		-q)
			quiet=1
			shift
			;;
		--list)
			list=1
			shift
			;;
		--)
			shift
			break
			;;
		-*)
			susage >&2
			sfail 2 "unknown option $1"
			;;
		*) break ;;
		esac
	done
	dcode=4
	if [ -n "$list" ]; then
		[ $# -eq 0 ] || sfail 2 "--list takes no name"
		nowait=1
		connect
		send "${prefix}secrets $$" || die "the host does not answer (is vmchamp on the host older?)"
		failed "the host could not list them"
		case $l in
		"${prefix}done $$ ok") ;;
		"${prefix}done $$ ok "*) printf '%s' "${l#"${prefix}done $$ ok "}" | base64 -d | tr -d '\000-\010\013-\037\177' ;;
		*) die "the host gave no answer of the form" ;;
		esac
		exit 0
	fi
	[ $# -eq 1 ] || {
		susage >&2
		sfail 2 "give one NAME (vmchamp-secret --list lists them)"
	}
	name=$1
	case $name in
	[a-z0-9]*) ;;
	*) sfail 2 "$name: a name is 1 to @MAXSECRETNAME@ of a-z, 0-9, '.', '_' and '-', starting with a letter or digit" ;;
	esac
	case $name in *[!a-z0-9._-]*) sfail 2 "$name: a name is 1 to @MAXSECRETNAME@ of a-z, 0-9, '.', '_' and '-', starting with a letter or digit" ;; esac
	[ "${#name}" -le @MAXSECRETNAME@ ] || sfail 2 "$name: a name is at most @MAXSECRETNAME@ characters"
	# What asks, as this machine says: the parent's command line. The
	# host shows it as the machine's claim.
	c=$(tr '\000' ' ' < "/proc/$PPID/cmdline" 2>/dev/null | head -c @MAXCLAIM@)
	cl=-
	[ -z "$c" ] || cl=$(printf '%s' "$c" | base64 | tr -d '\n')
	[ -n "$cl" ] || cl=-
	connect
	sf=$dir/s.$$
	trap 'rm -f -- "$r" "$sf"' EXIT
	rm -f -- "$sf"
	# Held open, so the host's answers never wait for a reader, and read
	# a line at a time.
	exec 3<>"$r" || die "cannot open $r"
	timeout 2 sh -c 'printf "%s\n" "$1" > "$2"' sh "${prefix}secret $name $cl $$" "$fifo"
	s=$?
	[ "$s" -eq 124 ] && die "$nobridge (the bridge does not answer)"
	[ "$s" -eq 0 ] || die "cannot write to $fifo"
	sline @SECRETFIRST@
	case $l in
	"${prefix}done $$ asking "*)
		w=${l#"${prefix}done $$ asking "}
		ways=
		case ,$w, in *,desktop,*) ways="a desktop notice" ;; *,notice,*) ways="a notice" ;; esac
		case ,$w, in *,pending,*) ways="${ways:+$ways, }vmchamp secret pending" ;; esac
		[ -n "$quiet" ] || printf '%s: asking the user on the host for %s (%s) ...\n' "$me" "$name" "${ways:-$w}" >&2
		sline @SECRETWAIT@
		;;
	esac
	# The host reads from a manager or a command now, which may ask the
	# user to unlock first: wait longer.
	if [ "$l" = "${prefix}done $$ reading" ]; then
		sline @SECRETREAD@
	fi
	case $l in
	"${prefix}done $$ ok file")
		{ [ -f "$sf" ] && mine "$sf"; } || die "the host said yes, but $sf is not there"
		cat -- "$sf" || die "cannot read $sf"
		exit 0
		;;
	"${prefix}done $$ no "*)
		w=${l#"${prefix}done $$ no "}
		why=${w%% *}
		m=$(printf '%s' "${w#* }" | base64 -d 2>/dev/null | tr -d '[:cntrl:]')
		m="$name: ${m:-$why}"
		case $why in
		denied | timeout) sfail 1 "$m" ;;
		unknown) sfail 2 "$m (vmchamp-secret --list lists them)" ;;
		nobody) sfail 3 "$m" ;;
		*) sfail 4 "$m" ;;
		esac
		;;
	"${prefix}done $$ err "*) failed "the host refused" ;;
	'') die "the host does not answer (is vmchamp on the host older than vmchamp-secret?)" ;;
	esac
	die "the host gave no answer of the form"
}

# secretput writes stdin, the content for vmchamp-secret $1 that the host
# sends, to s.$1, only while that vmchamp-secret waits (its r.$1).
secretput() {
	case $1 in '' | *[!0-9]*) die "$1: not an id" ;; esac
	[ "${#1}" -le @MAXID@ ] || die "$1: not an id"
	rundir
	dirok || die "$nobridge"
	{ [ -p "$dir/r.$1" ] && mine "$dir/r.$1"; } || die "no vmchamp-secret $1 waits"
	f=$dir/s.$1
	umask 077
	{ rm -f -- "$f" "$f.t" && head -c @MAXSECRET1@ > "$f.t" && mv -f -- "$f.t" "$f"; } || {
		rm -f -- "$f.t"
		die "cannot write $f"
	}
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
	# Contents for vmchamp-secret that nobody took.
	rm -f -- "$dir"/s.*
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
			"${prefix}notify "*)
				case ${l#"$prefix"} in *[!A-Za-z0-9+/=\ -]*) continue ;; esac
				;;
			"${prefix}secret "* | "${prefix}secrets "*)
				case ${l#"$prefix"} in *[!A-Za-z0-9+/=._\ -]*) continue ;; esac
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
[ "$me" != '@NOTIFY@' ] || notify "$@"
[ "$me" != '@SECRET@' ] || secret "$@"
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
--secret-put)
	[ $# -eq 2 ] || die "--secret-put takes an id"
	secretput "$2"
	exit 0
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

// openScriptText fills openScript's @…@ from package bridge.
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
		"@NOTIFY@", path.Base(NotifyCommand),
		"@SECRET@", path.Base(SecretCommand),
		"@SECRETWAIT@", strconv.Itoa(secretWait),
		"@SECRETFIRST@", strconv.Itoa(secretFirstWait),
		"@SECRETREAD@", strconv.Itoa(secretReadWait),
		"@MAXSECRET1@", strconv.Itoa(secret.MaxSecret+1),
		"@MAXSECRETKIB@", strconv.Itoa(secret.MaxSecret>>10),
		"@MAXSECRETNAME@", strconv.Itoa(secret.MaxName),
		"@MAXCLAIM@", strconv.Itoa(bridge.MaxClaimIn),
		"@MAXNOTIFYIN@", strconv.Itoa(bridge.MaxNotifyIn),
		"@MAXNOTIFYSTDIN@", strconv.Itoa(maxNotifyStdin),
		"@MAXNOTIFYSTDINKIB@", strconv.Itoa(maxNotifyStdin>>10),
		"@NOTIFYSTDINWAIT@", strconv.Itoa(notifyStdinWait),
		"@MAXLABELIN@", strconv.Itoa(bridge.MaxLabelIn),
		"@MAXNOTIFY@", strconv.Itoa(bridge.MaxNotify),
		"@NOTIFYBURST@", strconv.Itoa(bridge.NotifyBurst),
		"@NOTIFYEVERY@", strconv.Itoa(int(1/bridge.NotifyRate)),
		"@MAXCOPY1@", strconv.Itoa(bridge.MaxCopy+1),
		"@MAXCOPYMIB@", strconv.Itoa(bridge.MaxCopy>>20),
		"@MAXCOPY@", strconv.Itoa(bridge.MaxCopy),
		"@MINHOSTPORT@", strconv.Itoa(bridge.MinHostPort),
		"@MAXFORWARDS@", strconv.Itoa(bridge.MaxForwards),
		"@KEPTPORTS@", bridge.KeptPortsText(),
		"@COPYBURST@", strconv.Itoa(bridge.CopyBurst),
		"@COPYEVERY@", strconv.Itoa(int(1/bridge.CopyRate)),
	).Replace(openScript)
}

// editorCases map each bridge.Editors command to its editor; editorUsage lists them.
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

// forwardCompletion offers forwarded host ports after --stop, else listening
// TCP ports not yet forwarded. It parses COMP_LINE itself since bash may or
// may not split 5000:80 at the colon (COMP_WORDBREAKS).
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

// forwardCompletionText fills forwardCompletion from package bridge.
func forwardCompletionText() string {
	return strings.NewReplacer(
		"@MINHOSTPORT@", strconv.Itoa(bridge.MinHostPort),
		"@FORWARD@", path.Base(ForwardCommand),
	).Replace(forwardCompletion)
}

// openCompletion is OpenCompletion's content.
const openCompletion = `# bash completion of vmchamp-open, the editors' commands, vmchamp-copy and vmchamp-notify. Installed by vmchamp.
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
_vmchamp_notify() {
	local cur=${COMP_WORDS[COMP_CWORD]} w
	COMPREPLY=()
	for w in "${COMP_WORDS[@]:1:COMP_CWORD-1}"; do
		[[ $w != -- ]] || return 0
	done
	if [[ ${COMP_WORDS[COMP_CWORD-1]} != --title && $cur == -* ]]; then
		COMPREPLY=($(compgen -W '--title --popup --test - -- --help' -- "$cur"))
	fi
	return 0
}
complete -o default -F _vmchamp_open @OPENERS@
complete -F _vmchamp_copy @COPY@
complete -F _vmchamp_notify @NOTIFY@
_vmchamp_secret() {
	local cur=${COMP_WORDS[COMP_CWORD]} n c w=0 i
	local -a names=() comments=()
	COMPREPLY=()
	for i in "${COMP_WORDS[@]:1:COMP_CWORD-1}"; do
		[[ $i == -q ]] || return 0
	done
	if [[ $cur == -* ]]; then
		COMPREPLY=($(compgen -W '-q --list --help' -- "$cur"))
		return 0
	fi
	while IFS=$'\t' read -r n c; do
		[[ -n $n && $n == "$cur"* ]] || continue
		names+=("$n")
		comments+=("$c")
	done < <(timeout 2 vmchamp-secret --list </dev/null 2>/dev/null)
	COMPREPLY=("${names[@]}")
	# More than one: each with its comment (bash inserts no more than
	# their common start); one alone, or in a menu completion, bare.
	if ((${#names[@]} > 1)) && [[ $COMP_TYPE != 37 && $COMP_TYPE != 42 ]]; then
		for n in "${names[@]}"; do ((${#n} > w)) && w=${#n}; done
		for i in "${!names[@]}"; do
			[[ -z ${comments[i]} ]] || printf -v 'COMPREPLY[i]' '%-*s  (%s)' "$w" "${names[i]}" "${comments[i]}"
		done
	fi
	return 0
}
complete -F _vmchamp_secret @SECRET@
`

// openCompleted are the command names OpenCompletion completes.
func openCompleted() (openers []string, copyCmd, notifyCmd, secretCmd string) {
	openers = []string{path.Base(OpenCommand)}
	for _, e := range bridge.Editors {
		openers = append(openers, e.Command)
	}
	return openers, path.Base(CopyCommand), path.Base(NotifyCommand), path.Base(SecretCommand)
}

// openCompletionText is openCompletion with the commands' names.
func openCompletionText() string {
	openers, copyCmd, notifyCmd, secretCmd := openCompleted()
	return strings.NewReplacer("@OPENERS@", strings.Join(openers, " "), "@COPY@", copyCmd, "@NOTIFY@", notifyCmd, "@SECRET@", secretCmd).Replace(openCompletion)
}

// secretZsh completes vmchamp-secret in zsh: the names with their
// comments, from the host at each Tab.
const secretZsh = `#compdef vmchamp-secret
# zsh completion of vmchamp-secret. Installed by vmchamp.
local -a names opts
local n c
opts=('-q:print no line on stderr while it asks' '--list:list the names with their comments' '--help:show help')
if [[ $PREFIX == -* ]]; then
	_describe -t options option opts
	return
fi
(( CURRENT == 2 )) || { (( CURRENT == 3 )) && [[ $words[2] == -q ]]; } || return 1
while IFS=$'\t' read -r n c; do
	[[ -n $n ]] && names+=("$n:$c")
done < <(timeout 2 vmchamp-secret --list </dev/null 2>/dev/null)
_describe -t secrets secret names
`

// secretFish completes vmchamp-secret in fish: --list's lines are
// "name<TAB>comment", fish's own form.
const secretFish = `# fish completion of vmchamp-secret. Installed by vmchamp.
complete -c vmchamp-secret -f
complete -c vmchamp-secret -s q -d 'print no line on stderr while it asks'
complete -c vmchamp-secret -l list -d 'list the names with their comments'
complete -c vmchamp-secret -s h -l help -d 'show help'
complete -c vmchamp-secret -a '(timeout 2 vmchamp-secret --list </dev/null 2>/dev/null)'
`

// openStep installs vmchamp-open, its symlinks and completions.
func openStep() string {
	links := ""
	for _, e := range bridge.Editors {
		links += "; ln -sf " + path.Base(OpenCommand) + " " + path.Join(path.Dir(OpenCommand), e.Command)
	}
	links += "; ln -sf " + path.Base(OpenCommand) + " " + ForwardCommand
	links += "; ln -sf " + path.Base(OpenCommand) + " " + CopyCommand
	links += "; ln -sf " + path.Base(OpenCommand) + " " + NotifyCommand
	links += "; ln -sf " + path.Base(OpenCommand) + " " + SecretCommand
	return "RUN set -e; umask 022; " + stepMark("vmchamp-open") +
		"; printf '%s' " + shq.Quote(base64.StdEncoding.EncodeToString([]byte(openScriptText()))) + " | base64 -d > " + OpenCommand +
		"; chown root:root " + OpenCommand + "; chmod 755 " + OpenCommand + links +
		"; mkdir -p " + path.Dir(ForwardCompletion) +
		"; printf '%s' " + shq.Quote(base64.StdEncoding.EncodeToString([]byte(forwardCompletionText()))) + " | base64 -d > " + ForwardCompletion +
		"; chmod 644 " + ForwardCompletion + openCompletionStep() + "\n"
}

// openCompletionStep installs OpenCompletion and its links.
func openCompletionStep() string {
	s := "; printf '%s' " + shq.Quote(base64.StdEncoding.EncodeToString([]byte(openCompletionText()))) + " | base64 -d > " + OpenCompletion +
		"; chmod 644 " + OpenCompletion
	openers, copyCmd, notifyCmd, secretCmd := openCompleted()
	for _, n := range append(openers[1:], copyCmd, notifyCmd, secretCmd) {
		s += "; ln -sf " + path.Base(OpenCompletion) + " " + path.Join(path.Dir(OpenCompletion), n)
	}
	// zsh and fish files even where no shell reads them: a few hundred
	// bytes.
	for _, f := range append(slices.Clone(SecretZsh), SecretFish) {
		text := secretZsh
		if f == SecretFish {
			text = secretFish
		}
		s += "; mkdir -p " + path.Dir(f) + "; printf '%s' " + shq.Quote(base64.StdEncoding.EncodeToString([]byte(text))) + " | base64 -d > " + f + "; chmod 644 " + f
	}
	return s
}
