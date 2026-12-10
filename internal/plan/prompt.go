package plan

import (
	"path"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// PromptFile is vmchamp's default bash prompt: user@machine colored by the
// network mode, read from InfoFile by bash itself at every prompt (no
// program per prompt). No terminal title: that belongs to the terminal.
//
// Theme order as in guest.Theme: InfoFile, VMCHAMP_THEME, ThemeFile, dark.
// The terminal is never asked (OSC 11): typed keys could be lost and a late
// answer would land in the shell.
//
// It replaces PS1 only while that is a distro default, via PROMPT_COMMAND
// since ~/.bashrc sets its own after the system's; a user's PS1 stays.
const PromptFile = BashDir + "/10-prompt.sh"

// ThemeFile is the theme vmchamp start last found, for a plain ssh session.
// Owned by the user so start's ssh session can write it (RememberTheme).
const ThemeFile = "/var/lib/vmchamp/theme"

// themeSetup makes ThemeFile the user's ($u), keeping its content.
func themeSetup() string {
	return `mkdir -p ` + path.Dir(ThemeFile) + `; [ -f ` + ThemeFile + ` ] && [ ! -L ` + ThemeFile + ` ] || { rm -rf ` + ThemeFile + ` && : > ` + ThemeFile +
		`; }; chown "$u" ` + ThemeFile + `; chmod 644 ` + ThemeFile
}

// RememberTheme is run by start's ssh session before the shell, without a
// round trip of its own; quiet where ThemeFile is not writable. "" for an
// unknown theme.
func RememberTheme(theme string) string {
	if theme != ui.ThemeDark && theme != ui.ThemeLight {
		return ""
	}
	s := `{ read -r t <` + ThemeFile + `; } 2>/dev/null; [ "$t" = ` + theme + ` ] || printf "%s\n" ` + theme + ` >` + ThemeFile
	return `sh -c ` + shq.Quote(s) + ` 2>/dev/null; `
}

// themeFallback (POSIX sh) fills shell variable v, unless already dark or
// light, from VMCHAMP_THEME, else themeFile.
func themeFallback(v, themeFile string) []string {
	return []string{
		`case $` + v + ` in dark | light) ;; *) ` + v + `=${` + ui.ThemeEnv + `-} ;; esac`,
		`case $` + v + ` in dark | light) ;; *) { read -r ` + v + ` <` + shq.Quote(themeFile) + `; } 2>/dev/null || : ;; esac`,
	}
}

// promptScript is PromptFile; tests pass other paths.
func promptScript(infoFile, themeFile string) string {
	color := func(mode string, light bool) string { return `$'\e[` + ui.ModeSGR(mode, light) + `m'` }
	s := `# vmchamp's default prompt (installed by vmchamp): user@machine:path$,
# user@machine in the color of the machine's network mode (internet,
# filtered, closed, all), read from @INFO@ at every prompt.
# The colors suit the terminal's theme, dark or light: vmchamp's config
# (theme in @INFO@), else VMCHAMP_THEME (vmchamp start sends it), else
# the theme vmchamp start last found (@THEME@), else dark. The terminal
# is never asked: its answer could eat what you type meanwhile.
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
	local s=$? k v name= mode= until= after= now theme=
	if [[ -r @INFO@ ]]; then
		while IFS='=' read -r k v; do
			case $k in
			name) name=$v ;;
			network) mode=$v ;;
			network_until) until=$v ;;
			network_after) after=$v ;;
			theme) theme=$v ;;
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
	# The config's theme (a start may change it), else the session's,
	# else the one vmchamp start remembered.
	@FALLBACK@
	case $theme/$mode in
	light/internet) __vmchamp_color=@INTERNET_LIGHT@ ;;
	light/filtered) __vmchamp_color=@FILTERED_LIGHT@ ;;
	light/closed) __vmchamp_color=@CLOSED_LIGHT@ ;;
	light/all) __vmchamp_color=@ALL_LIGHT@ ;;
	*/internet) __vmchamp_color=@INTERNET@ ;;
	*/filtered) __vmchamp_color=@FILTERED@ ;;
	*/closed) __vmchamp_color=@CLOSED@ ;;
	*/all) __vmchamp_color=@ALL@ ;;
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
		"@INFO@", shq.Quote(infoFile), "@THEME@", shq.Quote(themeFile), "@FALLBACK@", strings.Join(themeFallback("theme", themeFile), "\n\t"),
		"@INTERNET@", color("internet", false), "@FILTERED@", color("filtered", false),
		"@CLOSED@", color("closed", false), "@ALL@", color("all", false),
		"@INTERNET_LIGHT@", color("internet", true), "@FILTERED_LIGHT@", color("filtered", true),
		"@CLOSED_LIGHT@", color("closed", true), "@ALL_LIGHT@", color("all", true),
	).Replace(s)
}
