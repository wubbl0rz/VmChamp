package main

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// zshCompletion writes a zsh completion script. It works both as a
// _vmchamp file in $fpath and with source <(vmchamp completion zsh).
func zshCompletion(w io.Writer, cmds []compCommand) error {
	var b strings.Builder
	b.WriteString(`#compdef vmchamp

# The candidates in $1, lines of candidate, tab, description (as vmchamp
# internal complete gives them), described and in their order; one ending in :,
# / or = takes no space. A leading ~ (a host path in the home) is
# inserted as it is, so the shell expands it: compadd would quote it
# (\~), the rest is quoted here (-Q).
_vmchamp_lines() {
  local -a lines sp nos tsp tnos
  local l w c d r=1
  lines=(${(f)1})
  for l in $lines; do
    w=${l%%$'\t'*} c=$w d=
    [[ $l == *$'\t'* ]] && d=${l#*$'\t'}
    [[ $w == '~' || $w == '~/'* ]] && c='~'${(q)w#'~'}
    c=${c//\\/\\\\}
    c=${c//:/\\:}
    [[ -n $d ]] && c+=":$d"
    if [[ $w == '~' || $w == '~/'* ]]; then
      if [[ $w == *[:/=] ]]; then tnos+=("$c"); else tsp+=("$c"); fi
    elif [[ $w == *[:/=] ]]; then nos+=("$c"); else sp+=("$c"); fi
  done
  (( $#sp )) && _describe -V -t values value sp && r=0
  (( $#nos )) && _describe -V -t values value nos -S '' && r=0
  (( $#tsp )) && _describe -V -t values value tsp -Q && r=0
  (( $#tnos )) && _describe -V -t values value tnos -Q -S '' && r=0
  return r
}

# A command whose candidates vmchamp gives (vmchamp internal complete), given
# the words typed after vmchamp. An empty word, a tab and dirs or keyfiles
# (vmchamp's pathCands) leaves the paths to zsh, which knows ~ and quoting;
# keyfiles are files and directories, but no *.pub (a private key file).
_vmchamp_dynamic() {
  local out
  out=$("$@" "${(@)words[2,CURRENT]}" 2>/dev/null)
  case $out in
    ($'\tdirs') _directories ;;
    ($'\tkeyfiles') _files -F '(*.pub)' ;;
    (*) _vmchamp_lines "$out" ;;
  esac
}

_vmchamp() {
  local curcontext="$curcontext" state line ret=1
  typeset -A opt_args

  _arguments -C \
    '(- *)--help[show help]' \
    '(- *)--version[print vmchamp'\''s version]' \
    '1: :->command' \
    '*:: :->args' && ret=0

  case $state in
    command)
      local -a commands
      commands=(
`)
	for _, c := range cmds {
		if c.hidden {
			continue
		}
		fmt.Fprintf(&b, "        %s\n", shq.Quote(zshDescribeName(c.name)+":"+compOneLine(c.summary)))
	}
	b.WriteString(`      )
      _describe -t commands 'vmchamp command' commands && ret=0
      ;;
    args)
      curcontext="${curcontext%:*:*}:vmchamp-$line[1]:"
      case $line[1] in
`)
	for _, c := range cmds {
		fmt.Fprintf(&b, "        %s)\n", shq.Quote(c.name))
		if c.dynamic != "" {
			fmt.Fprintf(&b, "          _vmchamp_dynamic %s && ret=0\n          ;;\n", dynamicCommand(c.dynamic))
			continue
		}
		// No -A: options may follow positionals (parseInterspersed).
		b.WriteString("          _arguments \\\n")
		b.WriteString("            '(- *)--help[show help]'")
		for _, f := range c.flags {
			if f.machine != "" {
				// vmchamp completes the value: machines, or directories.
				act := ":machine:{_vmchamp_dynamic " + dynamicCommand(f.machine) + "}"
				desc := "[" + zshArgEscape(compOneLine(f.usage)) + "]"
				pre := "(-m --machine)"
				if f.multi {
					pre = "*"
				}
				fmt.Fprintf(&b, " \\\n            %s", shq.Quote(pre+"--machine="+desc+act))
				fmt.Fprintf(&b, " \\\n            %s", shq.Quote(pre+"-m+"+desc+act))
				continue
			}
			spec := "--" + f.name
			if !f.boolean {
				spec += "="
			}
			spec += "[" + zshArgEscape(compOneLine(f.usage)) + "]"
			if !f.boolean {
				act := "_default"
				if len(f.values) > 0 {
					act = zshValues(f.values, c.descs)
				}
				spec += ":" + zshArgEscape(f.name) + ":" + act
			}
			fmt.Fprintf(&b, " \\\n            %s", shq.Quote(spec))
		}
		if len(c.args) > 0 {
			fmt.Fprintf(&b, " \\\n            %s", shq.Quote("1: :"+zshValues(c.args, c.descs)))
		}
		b.WriteString(" && ret=0\n          ;;\n")
	}
	b.WriteString(`      esac
      ;;
  esac

  return ret
}

if [[ $funcstack[1] == _vmchamp ]]; then
  # autoloaded from $fpath: this file is the body of _vmchamp
  _vmchamp "$@"
elif (( $+functions[compdef] )); then
  # sourced
  compdef _vmchamp vmchamp
fi
`)
	_, err := io.WriteString(w, b.String())
	return err
}

// zshValues is an _arguments action of the candidates vals: (a b c),
// or ((a\:description b c)) if descs describes any of them.
func zshValues(vals []string, descs map[string]string) string {
	described := slices.ContainsFunc(vals, func(v string) bool { return descs[v] != "" })
	items := make([]string, len(vals))
	for i, v := range vals {
		items[i] = zshValueEscape(v)
		if described && descs[v] != "" {
			items[i] += `\:` + zshValueEscape(compOneLine(descs[v]))
		}
	}
	if described {
		return "((" + strings.Join(items, " ") + "))"
	}
	return "(" + strings.Join(items, " ") + ")"
}

// zshArgEscape escapes the characters that _arguments treats specially in
// option descriptions and messages.
var zshArgEscape = strings.NewReplacer(`\`, `\\`, `:`, `\:`, `[`, `\[`, `]`, `\]`).Replace

// zshDescribeName escapes a name for a _describe "name:description" item;
// the description may contain colons, the name may not.
var zshDescribeName = strings.NewReplacer(`\`, `\\`, `:`, `\:`).Replace

// zshValueEscape backslash-escapes non-plain characters: zsh evaluates
// _arguments (a b c) actions.
func zshValueEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if !compPlain(r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// compPlain reports whether r needs no quoting in any shell.
func compPlain(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
		strings.ContainsRune("-_./+,@%", r)
}

// compOneLine returns the first line of s, without surrounding space.
func compOneLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return strings.TrimSpace(s)
}
