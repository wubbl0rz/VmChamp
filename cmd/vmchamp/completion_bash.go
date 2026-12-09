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
	# the first (names then leaves out those on the line); fv: the
	# values of an option, by option; dyn: the command that completes
	# all after the command itself
	local opts vals args target names multi dyn
	local -A fv=()
	case ${COMP_WORDS[1]} in
`)
	for _, c := range cmds {
		if c.dynamic != "" {
			b.WriteString("\t" + shq.Quote(c.name) + ")\n")
			b.WriteString("\t\tdyn=" + shq.Quote(dynamicCommand(c.dynamic)) + "\n")
			b.WriteString("\t\t;;\n")
			continue
		}
		var opts, vals, fv []string
		for _, f := range c.flags {
			opts = append(opts, "--"+f.name)
			if !f.boolean {
				vals = append(vals, "--"+f.name)
			}
			if len(f.values) > 0 {
				fv = append(fv, "["+shq.Quote("--"+f.name)+"]="+shq.Quote(bashLines(f.values, c.descs)))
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
			b.WriteString("\t\tnames=" + shq.Quote(givenNamesCommand(c.names, `"${COMP_WORDS[@]:2:COMP_CWORD-1}"`)) + "\n")
		} else if c.names != "" {
			b.WriteString("\t\tnames=" + shq.Quote(namesCommand(c.names)) + "\n")
		}
		if len(fv) > 0 {
			b.WriteString("\t\tfv=(" + strings.Join(fv, " ") + ")\n")
		}
		b.WriteString("\t\t;;\n")
	}
	b.WriteString(`	*) return ;;
	esac
	if [[ -n $dyn ]]; then
		# The words after the command as typed (quotes and backslashes
		# kept, so "a\ b" is one word): bash splits a word at : and =
		# (COMP_WORDBREAKS) too, so COMP_WORDS with no blank between them
		# on the line are joined again. The candidates are whole words;
		# readline replaces only what follows the word's last : or =, so
		# what lies before goes.
		local line=${COMP_LINE:0:COMP_POINT} c pre= nospace= b w path=
		local -a ws=()
		for ((b = 0; b <= COMP_CWORD; b++)); do
			w=${COMP_WORDS[b]}
			if ((b == 0)) || [[ $line == [[:space:]]* ]]; then
				ws+=("$w")
			else
				ws[${#ws[@]}-1]+=$w
			fi
			line=${line#"${line%%[![:space:]]*}"}
			line=${line#"$w"}
		done
		local word=${ws[${#ws[@]}-1]}
		for ((b = ${#word} - 1; b >= 0; b--)); do
			if [[ ${word:b:1} == [=:] && $COMP_WORDBREAKS == *"${word:b:1}"* ]]; then
				pre=${word:0:b+1}
				break
			fi
		done
		# Options are shown bare, as those of the other commands. A line
		# of an empty word, a tab and files or dirs (vmchamp's pathCands)
		# leaves the paths to bash.
		while IFS= read -r c; do
			w=${c%%$'\t'*}
			if [[ -z $w ]]; then
				path=${c#*$'\t'}
				continue
			fi
			[[ $w == *[:/=] ]] && nospace=1
			[[ $w == -* ]] && c=$w
			cands+=("${c#"$pre"}")
		done < <(eval "$dyn"' "${ws[@]:2}"' 2>/dev/null)
		if [[ -n $path ]]; then
			# compgen takes the word quoted as typed and keeps a leading ~;
			# -o filenames quotes what readline inserts and puts / and no
			# space after a directory.
			local -a ps=()
			if [[ $path == dirs ]]; then
				mapfile -t ps < <(compgen -d -- "$word")
			else
				mapfile -t ps < <(compgen -f -- "$word")
			fi
			((${#ps[@]})) && compopt -o filenames 2>/dev/null
			for c in "${ps[@]}"; do
				# After a : or = readline cannot tell a directory: the / here.
				if [[ -n $pre ]]; then
					w=$c
					[[ $w == '~/'* ]] && w=$HOME/${w:2}
					[[ -d $w ]] && c+=/ && compopt -o nospace 2>/dev/null
				fi
				COMPREPLY+=("${c#"$pre"}")
			done
			return
		fi
		[[ -n $nospace ]] && compopt -o nospace 2>/dev/null
		__vmchamp_reply
		return
	fi
	# Right after an option that takes a value (also --opt=value, as "="
	# splits words): its values if it has any (fv), else nothing.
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
		fi
		return
	fi
	local i
	if [[ $cur != -* && ( -n $args || -n $target || -n $names ) ]]; then
		# Only the first positional is completed, unless multi.
		local w skip=
		for ((i = 2; i < COMP_CWORD; i++)); do
			w=${COMP_WORDS[i]}
			if [[ $w == = ]]; then
				skip=1
			elif [[ -n $skip ]]; then
				skip=
			elif [[ $w == -* ]]; then
				[[ " $vals " == *" $w "* ]] && skip=1
			elif [[ -z $multi ]]; then
				return
			fi
		done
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

// bashLines are vals for __vmchamp_add: one "value<TAB>description" line each.
func bashLines(vals []string, descs map[string]string) string {
	lines := make([]string, len(vals))
	for i, v := range vals {
		lines[i] = v + "\t" + strings.ReplaceAll(compOneLine(descs[v]), "\t", " ")
	}
	return strings.Join(lines, "\n")
}
