package main

import (
	"io"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// bashCompletion writes a bash (4+) script: the function _vmchamp,
// registered with complete -F. It needs no bash-completion package.
func bashCompletion(w io.Writer, cmds []compCommand) error {
	var b strings.Builder
	names := make([]string, len(cmds))
	for i, c := range cmds {
		names[i] = c.name
	}
	b.WriteString(`# bash completion for vmchamp, from: vmchamp completion bash

# __vmchamp_add LINES: the lines of LINES (a word, a tab, its
# description) whose word starts with $cur into cands, each word once.
__vmchamp_add() {
	local l w
	while IFS= read -r l; do
		w=${l%%$'\t'*}
		[[ -n $w && $w == "$cur"* && -z ${seen[$w]-} ]] || continue
		seen[$w]=1
		cands+=("$l")
	done <<<"$1"
}

# __vmchamp_reply: cands into COMPREPLY. bash shows no descriptions of
# its own, so where more than one candidate fits each gets its
# description after it, padded, in parentheses, cut to $COLUMNS: bash
# lists them, and as the words differ before their padding it inserts
# no more than their common start, never a description. One candidate,
# or a menu completion (COMP_TYPE % or *, which inserts each in turn):
# the bare word, which bash inserts. In the order given (rule numbers,
# ports), not sorted as text.
__vmchamp_reply() {
	local c w d n width=0 cols=${COLUMNS:-80}
	COMPREPLY=()
	((${#cands[@]})) && compopt -o nosort 2>/dev/null
	for c in "${cands[@]}"; do
		w=${c%%$'\t'*}
		((${#w} > width)) && width=${#w}
	done
	for c in "${cands[@]}"; do
		w=${c%%$'\t'*} d=
		[[ $c == *$'\t'* ]] && d=${c#*$'\t'}
		n=$((cols - width - 6))
		if [[ -n $d && ${#cands[@]} -gt 1 && $COMP_TYPE != 37 && $COMP_TYPE != 42 ]] && ((n > 8)); then
			((${#d} > n)) && d=${d:0:n-1}…
			printf -v w '%-*s  (%s)' "$width" "$w" "$d"
		fi
		COMPREPLY+=("$w")
	done
}

_vmchamp() {
	local cur=${COMP_WORDS[COMP_CWORD]} prev=${COMP_WORDS[COMP_CWORD-1]}
	local -a cands=()
	local -A seen=()
	COMPREPLY=()
	if ((COMP_CWORD == 1)); then
		# vmchamp's own options for a word that starts with -, else the commands.
		if [[ $cur == -* ]]; then
			mapfile -t COMPREPLY < <(compgen -W ` + shq.Quote(strings.Join(topOptions, " ")) + ` -- "$cur")
		else
			mapfile -t COMPREPLY < <(compgen -W ` + shq.Quote(strings.Join(names, " ")) + ` -- "$cur")
		fi
		return
	fi
	# opts: all options; vals: options that take a value; args: positionals
	# (lines of word, tab, description, as all candidates below);
	# target: the positional may be a directory; names: the command for the
	# machine names it may be; multi: every positional is one, not only
	# the first (names then leaves out those on the line); sub: the
	# command for the candidates of the second positional, after one of
	# args; fv: the values of an option, by
	# option; fn: the command for the values of an option, by option;
	# dyn: the
	# command that completes all after the command itself
	local opts vals args target names multi sub dyn
	local -A fv=() fn=()
	case ${COMP_WORDS[1]} in
`)
	for _, c := range cmds {
		if c.dynamic != "" {
			b.WriteString("\t" + shq.Quote(c.name) + ")\n")
			b.WriteString("\t\tdyn=" + shq.Quote(dynamicCommand(c.dynamic)) + "\n")
			b.WriteString("\t\t;;\n")
			continue
		}
		var opts, vals, fv, fn []string
		for _, f := range c.flags {
			opts = append(opts, "--"+f.name)
			if !f.boolean {
				vals = append(vals, "--"+f.name)
			}
			if len(f.values) > 0 {
				fv = append(fv, "["+shq.Quote("--"+f.name)+"]="+shq.Quote(bashLines(f.values, c.descs)))
			}
			if f.valueNames != "" {
				fn = append(fn, "["+shq.Quote("--"+f.name)+"]="+shq.Quote(namesCommand(f.valueNames)))
			}
		}
		opts = append(opts, "--help")
		b.WriteString("\t" + shq.Quote(c.name) + ")\n")
		b.WriteString("\t\topts=" + shq.Quote(strings.Join(opts, " ")) + "\n")
		b.WriteString("\t\tvals=" + shq.Quote(strings.Join(vals, " ")) + "\n")
		b.WriteString("\t\targs=" + shq.Quote(bashLines(c.args, c.descs)) + "\n")
		if c.target {
			b.WriteString("\t\ttarget=1\n")
		}
		if c.multi {
			b.WriteString("\t\tmulti=1\n")
		}
		if c.names != "" && c.multi {
			// The words after the command up to the one completed.
			b.WriteString("\t\tnames=" + shq.Quote(givenNamesCommand(c.names, `"${COMP_WORDS[@]:2:COMP_CWORD-1}"`)) + "\n")
		} else if c.names != "" {
			b.WriteString("\t\tnames=" + shq.Quote(namesCommand(c.names)) + "\n")
		}
		if c.subNames != "" {
			b.WriteString("\t\tsub=" + shq.Quote(namesCommand(c.subNames)) + "\n")
		}
		if len(fv) > 0 {
			b.WriteString("\t\tfv=(" + strings.Join(fv, " ") + ")\n")
		}
		if len(fn) > 0 {
			b.WriteString("\t\tfn=(" + strings.Join(fn, " ") + ")\n")
		}
		b.WriteString("\t\t;;\n")
	}
	b.WriteString(`	*) return ;;
	esac
	if [[ -n $dyn ]]; then
		# The words after the command as typed: bash splits a word at :
		# and = (COMP_WORDBREAKS), so they are read again from the line
		# up to the cursor. The candidates are whole words; readline
		# replaces only what follows the word's last : or =, so what lies
		# before goes.
		local line=${COMP_LINE:0:COMP_POINT} c pre= nospace= b
		local -a ws=()
		read -ra ws <<<"$line"
		[[ $line == *[[:space:]] ]] && ws+=("")
		c=${ws[${#ws[@]}-1]}
		for ((b = ${#c} - 1; b >= 0; b--)); do
			if [[ ${c:b:1} == [=:] && $COMP_WORDBREAKS == *"${c:b:1}"* ]]; then
				pre=${c:0:b+1}
				break
			fi
		done
		# Options are shown bare, as those of the other commands.
		local w
		while IFS= read -r c; do
			w=${c%%$'\t'*}
			[[ $w == *[:/=] ]] && nospace=1
			[[ $w == -* ]] && c=$w
			cands+=("${c#"$pre"}")
		done < <(eval "$dyn"' "${ws[@]:2}"' 2>/dev/null)
		[[ -n $nospace ]] && compopt -o nospace 2>/dev/null
		__vmchamp_reply
		return
	fi
	# Right after an option that takes a value (also --opt=value, as "="
	# splits words): its values if it has any (fv, fn), else nothing.
	local opt=
	if [[ $cur == = ]]; then
		opt=$prev cur=
	elif [[ $prev == = ]]; then
		opt=${COMP_WORDS[COMP_CWORD-2]}
	elif [[ " $vals " == *" $prev "* ]]; then
		opt=$prev
	else
		opt=-
	fi
	if [[ $opt != - ]]; then
		if [[ -n $opt && -n ${fv[$opt]+x} ]]; then
			__vmchamp_add "${fv[$opt]}"
			__vmchamp_reply
		elif [[ -n $opt && -n ${fn[$opt]+x} ]]; then
			__vmchamp_add "$(eval "${fn[$opt]}")"
			__vmchamp_reply
		fi
		return
	fi
	local i
	if [[ $cur != -* && ( -n $args || -n $target || -n $names || -n $sub ) ]]; then
		# Only the first positional is completed, unless multi (or the
		# second with sub).
		local w skip= npos=0
		for ((i = 2; i < COMP_CWORD; i++)); do
			w=${COMP_WORDS[i]}
			if [[ $w == = ]]; then
				skip=1
			elif [[ -n $skip ]]; then
				skip=
			elif [[ $w == -* ]]; then
				[[ " $vals " == *" $w "* ]] && skip=1
			elif [[ -n $sub && $npos == 0 ]]; then
				npos=1
			elif [[ -z $multi ]]; then
				return
			fi
		done
		if ((npos == 1)); then
			__vmchamp_add "$(eval "$sub")"
			__vmchamp_reply
			return
		fi
		# A word that looks like a path (with a /, or starting with . or ~)
		# is a directory, as vmchamp reads it too. Else it is a name;
		# directories only if no name fits, and never mixed with names,
		# as -o filenames would make the names paths too.
		if [[ -z $target || ( $cur != */* && $cur != .* && $cur != '~'* ) ]]; then
			__vmchamp_add "$args"
			[[ -z $names ]] || __vmchamp_add "$(eval "$names")"
		fi
		__vmchamp_reply
		if [[ -n $target && ${#COMPREPLY[@]} == 0 ]]; then
			compopt -o filenames 2>/dev/null
			mapfile -t COMPREPLY < <(compgen -d -- "$cur")
		fi
		return
	fi
	# Options already on the line are not offered again (--help may be).
	local used=" " o left=
	for ((i = 2; i < COMP_CWORD; i++)); do
		used+="${COMP_WORDS[i]} "
	done
	for o in $opts; do
		[[ $o != --help && $used == *" $o "* ]] || left+="$o "
	done
	mapfile -t COMPREPLY < <(compgen -W "$left" -- "$cur")
}
complete -F _vmchamp vmchamp
`)
	_, err := io.WriteString(w, b.String())
	return err
}

// bashLines are vals for __vmchamp_add: a line each, the value, a tab,
// its description in descs.
func bashLines(vals []string, descs map[string]string) string {
	lines := make([]string, len(vals))
	for i, v := range vals {
		lines[i] = v + "\t" + strings.ReplaceAll(compOneLine(descs[v]), "\t", " ")
	}
	return strings.Join(lines, "\n")
}
