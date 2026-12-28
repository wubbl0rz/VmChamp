package plan

import (
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// vmchamp auth hands a machine the login of Claude Code or Codex, never
// the program: the hint where it is missing names the vendor's page, and
// as an example the command of a package manager the machine has as a
// feature. vmchamp installs nothing: there are many ways, the user's to
// choose.

// authTool is a tool of vmchamp auth that is a program in the machine.
type authTool struct {
	cmd, name string // as typed, as called
	page      string // where its vendor says how to install it
	pkg       string // its name for mise and in nixpkgs
}

var authTools = []authTool{
	{"claude", "Claude Code", "https://code.claude.com/docs/en/setup", "claude-code"},
	{"codex", "Codex", "https://github.com/openai/codex", "codex"},
}

func (t authTool) mise() string   { return "mise use -g " + t.pkg + "@latest" }
func (t authTool) devbox() string { return "devbox global add " + t.pkg }

// missing is the hint that t is not in the machine.
func (t authTool) missing() string {
	return "vmchamp hands over only the login, install " + t.name + " in the machine yourself"
}

// ToolExample starts the hint's last line, before the example.
const ToolExample = "for example: "

// ToolMissing is the hint that cmd (claude, codex) is missing in a machine
// with features: what, the vendor's page, and a command for the machine as
// an example, "" without the feature mise or nix. All "" for another cmd.
func ToolMissing(cmd string, features []string) (what, page, example string) {
	i := slices.IndexFunc(authTools, func(t authTool) bool { return t.cmd == cmd })
	if i < 0 {
		return "", "", ""
	}
	t := authTools[i]
	switch {
	case slices.Contains(features, "mise"):
		example = t.mise()
	case slices.Contains(features, "nix"):
		example = t.devbox()
	}
	return t.missing(), t.page, example
}

// notFoundFile is the snippet of vmchamp's bashrc with notFoundScript. It
// comes after the features' (mise has a command_not_found_handle too).
// Setup writes it at every start, so no machine is made anew for it.
const notFoundFile = BashDir + "/90-not-found.sh"

// notFoundScript has an interactive bash give the hint of ToolMissing when
// one of cmds (claude, codex) is typed and not there. Who handled unknown
// commands before (mise, the distro's command-not-found) still does,
// first, and alone for every other command; without one the message is
// bash's own. "" without a tool.
//
// shortcut: bash only, zsh and fish show their own message. Add theirs
// once vmchamp has snippets for them.
func notFoundScript(cmds []string) string {
	var cases []string
	for _, t := range authTools {
		if slices.Contains(cmds, t.cmd) {
			cases = append(cases, "	"+t.cmd+") what="+shq.Quote(t.missing())+" page="+shq.Quote(t.page)+" mise="+shq.Quote(t.mise())+" devbox="+shq.Quote(t.devbox())+" ;;")
		}
	}
	if cases == nil {
		return ""
	}
	l := []string{
		"# vmchamp (installed by vmchamp): the machine gets a login of these tools",
		"# (vmchamp auth), not the program; bash says so when one is typed and not",
		"# there. An earlier handler still runs, before this.",
		"__vmchamp_h=$(declare -f command_not_found_handle)",
		`if [ -n "$__vmchamp_h" ]; then eval "__vmchamp_not_found ${__vmchamp_h#command_not_found_handle}"; fi`,
		"unset __vmchamp_h",
		"command_not_found_handle() {",
		"	local rc=127 what page mise devbox",
		"	if declare -F __vmchamp_not_found >/dev/null; then",
		`		__vmchamp_not_found "$@"`,
		"		rc=$?",
		"	else",
		`		printf 'bash: %s: command not found\n' "$1" >&2`,
		"	fi",
		`	[ "$rc" = 127 ] || return "$rc"`,
		"	case $1 in",
	}
	l = append(l, cases...)
	l = append(l,
		"	*) return 127 ;;",
		"	esac",
		`	printf 'hint: %s\n  %s\n' "$what" "$page" >&2`,
		`	if command -v mise >/dev/null; then printf '  `+ToolExample+`%s\n' "$mise" >&2`,
		`	elif command -v devbox >/dev/null; then printf '  `+ToolExample+`%s\n' "$devbox" >&2; fi`,
		"	return 127",
		"}",
	)
	return strings.Join(l, "\n") + "\n"
}

// notFoundSetup writes notFoundFile for cmds, or removes it.
func notFoundSetup(cmds []string) string {
	s := notFoundScript(cmds)
	if s == "" {
		return "rm -f " + notFoundFile
	}
	return "mkdir -p " + BashDir + " && printf '%s' " + shq.Quote(s) + " > " + notFoundFile + " && chmod 644 " + notFoundFile
}
