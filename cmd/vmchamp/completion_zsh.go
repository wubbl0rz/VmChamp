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
# / or = takes no space.
_vmchamp_lines() {
  local -a lines sp nos
  local l c d r=1
  lines=(${(f)1})
  for l in $lines; do
    c=${l%%$'\t'*} d=
    [[ $l == *$'\t'* ]] && d=${l#*$'\t'}
    c=${c//\\/\\\\}
    c=${c//:/\\:}
    [[ -n $d ]] && c+=":$d"
    if [[ ${l%%$'\t'*} == *[:/=] ]]; then nos+=("$c"); else sp+=("$c"); fi
  done
  (( $#sp )) && _describe -V -t values value sp && r=0
  (( $#nos )) && _describe -V -t values value nos -S '' && r=0
  return r
}

# A command whose candidates vmchamp gives (vmchamp internal complete), given
# the words typed after vmchamp.
_vmchamp_dynamic() {
  _vmchamp_lines "$("$@" "${(@)words[2,CURRENT]}" 2>/dev/null)"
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
		if c.optsAfter {
			b.WriteString("          _arguments \\\n")
		} else {
			b.WriteString("          _arguments -A '-*' \\\n")
		}
		b.WriteString("            '(- *)--help[show help]'")
		for _, f := range c.flags {
			spec := "--" + f.name
			if !f.boolean {
				spec += "="
			}
			spec += "[" + zshArgEscape(compOneLine(f.usage)) + "]"
			if !f.boolean {
				act := "_default"
				if len(f.values) > 0 {
					act = zshValues(f.values, c.descs)
				} else if f.valueNames != "" {
					act = "{_vmchamp_lines \"$(" + namesCommand(f.valueNames) + ")\"}"
				}
				spec += ":" + zshArgEscape(f.name) + ":" + act
			}
			fmt.Fprintf(&b, " \\\n            %s", shq.Quote(spec))
		}
		// args and names (network: a mode or a machine) are one spec:
		// _arguments refuses two of the same position.
		withNames := c.target || c.names != ""
		if len(c.args) > 0 && !withNames {
			fmt.Fprintf(&b, " \\\n            %s", shq.Quote("1: :"+zshValues(c.args, c.descs)))
		}
		if c.subNames != "" {
			fmt.Fprintf(&b, " \\\n            %s", shq.Quote("2: :{_vmchamp_lines \"$("+namesCommand(c.subNames)+")\"}"))
		}
		if withNames {
			// A word that looks like a path (with a /, or starting with .
			// or ~) is a directory, as vmchamp reads it too; else a name
			// (or one of args), a directory only if no name fits.
			act := "_directories"
			var lines []string
			if len(c.args) > 0 {
				lines = append(lines, zshDollar(bashLines(c.args, c.descs)+"\n"))
			}
			if c.names != "" && c.multi {
				// The words after the command up to the one completed.
				lines = append(lines, `"$(`+givenNamesCommand(c.names, `"${(@)words[2,CURRENT]}"`)+`)"`)
			} else if c.names != "" {
				lines = append(lines, `"$(`+namesCommand(c.names)+`)"`)
			}
			if len(lines) > 0 {
				act = `_vmchamp_lines ` + strings.Join(lines, "")
				if c.target {
					act = `if [[ $PREFIX == (*/*|.*|\~*) ]]; then _directories; else ` + act + ` || _directories; fi`
				}
			}
			pos := "1"
			if c.multi {
				pos = "*"
			}
			fmt.Fprintf(&b, " \\\n            %s", shq.Quote(pos+": :{"+act+"}"))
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

// zshDollar quotes s as a zsh $'…' word.
func zshDollar(s string) string {
	return "$'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\t", `\t`, "\n", `\n`).Replace(s) + "'"
}

// zshArgEscape escapes the characters that _arguments treats specially in
// option descriptions and messages.
var zshArgEscape = strings.NewReplacer(`\`, `\\`, `:`, `\:`, `[`, `\[`, `]`, `\]`).Replace

// zshDescribeName escapes a name for a _describe "name:description" item;
// the description may contain colons, the name may not.
var zshDescribeName = strings.NewReplacer(`\`, `\\`, `:`, `\:`).Replace

// zshValueEscape backslash-escapes every character of s that is not plain,
// for a value in an _arguments (a b c) action, which zsh evaluates.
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
