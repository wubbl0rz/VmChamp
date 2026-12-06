package plan

import (
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// PromptFile is vmchamp's default bash prompt, a snippet of BashrcFile
// (which the system's bashrc sources last, shellStep): Debian's style,
// user@machine:path$, user@machine in the color of the machine's network
// mode (ui.ModeSGR), the path bold blue; root's root@machine:path#,
// root@machine bold red. No terminal title: that is the terminal's and
// its programs'.
//
// The mode is read from InfoFile at every prompt (Setup writes it anew
// at every start, a changed mode included), by bash itself: no program
// runs per prompt. Without the file or with a mode it does not know,
// user@machine is uncolored. During a timed switch (vmchamp network
// --for: network_until, network_after) " (internet until 14:32)" follows
// user@machine in that mode's color, the end in the machine's local
// time; past the end, by the machine's clock, the prompt is that of the
// mode after.
//
// Only the default: it sets PS1 only while PS1 is its own or one of the
// distros' defaults (bash's, /etc/bash.bashrc's, /etc/bashrc's and
// /etc/skel/.bashrc's of Debian, Ubuntu, Fedora, AlmaLinux, Arch and
// CachyOS). Their ~/.bashrc runs after the system's and sets its own
// (Debian's and Ubuntu's in green, Arch's plain): the hook in
// PROMPT_COMMAND puts ours in its place before the first prompt. A
// PS1 the user set (~/.bashrc, by hand) is none of those and stays.
const PromptFile = BashDir + "/10-prompt.sh"

// promptScript is PromptFile, reading the machine's record from
// infoFile (InfoFile; another in tests).
func promptScript(infoFile string) string {
	color := func(mode string) string { return `$'\e[` + ui.ModeSGR(mode) + `m'` }
	s := `# vmchamp's default prompt (installed by vmchamp): user@machine:path$,
# user@machine in the color of the machine's network mode (internet,
# filtered, closed, all), read from @INFO@ at every prompt.
# A PS1 of your own (in ~/.bashrc) wins: this one replaces only the
# distros' default prompts.
[ -n "${BASH_VERSION-}" ] || return 0
case $- in *i*) ;; *) return 0 ;; esac

# __vmchamp_default tells whether $1 is a distro's default PS1.
__vmchamp_default() {
	local p=$1 xterm="\[\e]0;${debian_chroot:+($debian_chroot)}\u@\h: \w\a\]"
	p=${p#"$xterm"}
	case $p in
	'\s-\v\$ ' | '[\u@\h \W]\$ ' | \
		'${debian_chroot:+($debian_chroot)}\u@\h:\w\$ ' | \
		'${debian_chroot:+($debian_chroot)}\[\033[01;32m\]\u@\h\[\033[00m\]:\[\033[01;34m\]\w\[\033[00m\]\$ ')
		return 0 ;;
	esac
	return 1
}

if [ "${EUID:-1}" = 0 ]; then
	__vmchamp_ps1='\[\e[01;31m\]\u@${__vmchamp_host}\[\e[0m\]${__vmchamp_timed}:\w\$ '
else
	__vmchamp_ps1='\[${__vmchamp_color}\]\u@${__vmchamp_host}${__vmchamp_until}\[\e[0m\]:\[\e[01;34m\]\w\[\e[0m\]\$ '
fi

# __vmchamp_prompt runs before each prompt: the machine's name and mode
# from @INFO@, and ours in place of a distro's default PS1.
__vmchamp_prompt() {
	local s=$? k v name= mode= until= after= now
	if [[ -r @INFO@ ]]; then
		while IFS='=' read -r k v; do
			case $k in
			name) name=$v ;;
			network) mode=$v ;;
			network_until) until=$v ;;
			network_after) after=$v ;;
			esac
		done <@INFO@
	fi
	__vmchamp_host=${name:-${HOSTNAME%%.*}}
	__vmchamp_until= __vmchamp_timed=
	if [[ $until =~ ^[0-9]{1,12}$ && -n $after ]]; then
		# A timed switch: its mode until then (local time), after it the other.
		printf -v now '%(%s)T' -1
		if ((now < until)); then
			printf -v __vmchamp_until ' (%s until %(%H:%M)T)' "$mode" "$until"
		else
			mode=$after
		fi
	fi
	case $mode in
	internet) __vmchamp_color=@INTERNET@ ;;
	filtered) __vmchamp_color=@FILTERED@ ;;
	closed) __vmchamp_color=@CLOSED@ ;;
	all) __vmchamp_color=@ALL@ ;;
	*) __vmchamp_color= __vmchamp_until= ;;
	esac
	if [[ -n $__vmchamp_until ]]; then
		# root's: in the mode's color after the red root@machine.
		__vmchamp_timed=$'\001'$__vmchamp_color$'\002'$__vmchamp_until$'\001\e[0m\002'
	fi
	if [[ $PS1 != "$__vmchamp_ps1" ]] && __vmchamp_default "$PS1"; then
		PS1=$__vmchamp_ps1
	fi
	return $s
}

__vmchamp_prompt
if [[ " ${PROMPT_COMMAND[*]-} " != *" __vmchamp_prompt "* ]]; then
	if ((BASH_VERSINFO[0] * 100 + BASH_VERSINFO[1] >= 501)); then
		# Not at index 0, which PROMPT_COMMAND=... in ~/.bashrc replaces.
		[[ -n "${PROMPT_COMMAND[*]-}" ]] || PROMPT_COMMAND=('')
		PROMPT_COMMAND+=(__vmchamp_prompt)
	else
		PROMPT_COMMAND="__vmchamp_prompt${PROMPT_COMMAND:+; $PROMPT_COMMAND}"
	fi
fi
`
	return strings.NewReplacer(
		"@INFO@", shq.Quote(infoFile),
		"@INTERNET@", color("internet"), "@FILTERED@", color("filtered"),
		"@CLOSED@", color("closed"), "@ALL@", color("all"),
	).Replace(s)
}
