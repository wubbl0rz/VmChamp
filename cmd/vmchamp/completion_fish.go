package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
)

// fishCompletion writes a fish completion script.
func fishCompletion(w io.Writer, cmds []compCommand) error {
	var b strings.Builder
	b.WriteString("# fish completion for vmchamp\n")
	b.WriteString("complete -c vmchamp -f\n")
	// The command is the first word that is no option: a word of a
	// command's (filter rm, features rm) is not the command rm.
	b.WriteString("function __vmchamp_using\n" +
		"    for w in (commandline -opc)[2..-1]\n" +
		"        string match -q -- '-*' $w; and continue\n" +
		"        contains -- $w $argv\n" +
		"        return\n" +
		"    end\n" +
		"    return 1\n" +
		"end\n")
	b.WriteString("complete -c vmchamp -n __fish_use_subcommand -l help -d 'show help'\n")
	b.WriteString("complete -c vmchamp -n __fish_use_subcommand -l version -d " + fishQuote("print vmchamp's version") + "\n")
	for _, c := range cmds {
		fmt.Fprintf(&b, "complete -c vmchamp -n __fish_use_subcommand -a %s -d %s\n",
			fishArg(c.name), fishQuote(compOneLine(c.summary)))
	}
	for _, c := range cmds {
		// The command c, not a word after it (help start: start is an
		// argument of help there).
		using := "__vmchamp_using " + fishQuote(c.name)
		cond := using
		// After --help or the argument (flag stops at it) nothing follows.
		cond += "; and not __fish_contains_opt help"
		if c.dynamic != "" {
			// vmchamp gives the candidates: the words after the command; in
			// its order (rule numbers), not sorted as text.
			fmt.Fprintf(&b, "complete -c vmchamp -n %s -f -k -a %s\n", fishQuote(cond),
				fishQuote("("+dynamicCommand(c.dynamic)+" (commandline -opc)[3..-1] (commandline -ct) 2>/dev/null)"))
			continue
		}
		// The command's own name is always seen, so it cannot tell (help help).
		var args []string
		for _, a := range c.args {
			if a != c.name {
				args = append(args, fishQuote(a))
			}
		}
		optCond := cond
		if len(args) > 0 {
			cond += "; and not __fish_seen_subcommand_from " + strings.Join(args, " ")
		}
		if !c.optsAfter {
			optCond = cond
		}
		fmt.Fprintf(&b, "complete -c vmchamp -n %s -l help -d 'show help'\n", fishQuote(cond))
		for _, f := range c.flags {
			// An option given already is not offered again.
			cond := optCond
			value, fcond := "", cond+"; and not __fish_contains_opt "+fishQuote(f.name)
			if len(f.values) > 0 {
				// Takes one of values: those, no files.
				value = " -r -f -a " + fishQuote(fishDescribed(f.values, c.descs))
				fcond = cond + "; and begin; not __fish_contains_opt " + fishQuote(f.name) +
					"; or __fish_prev_arg_in " + fishQuote("--"+f.name) + "; end"
			} else if f.valueNames != "" {
				// Takes one of what vmchamp gives: those, no files.
				value = " -r -f -a " + fishQuote("("+namesCommand(f.valueNames)+")")
				fcond = cond + "; and begin; not __fish_contains_opt " + fishQuote(f.name) +
					"; or __fish_prev_arg_in " + fishQuote("--"+f.name) + "; end"
			} else if !f.boolean {
				// Takes a value, which may be a file; the rule must still
				// hold right after the option, where its value goes.
				value = " -r -F"
				fcond = cond + "; and begin; not __fish_contains_opt " + fishQuote(f.name) +
					"; or __fish_prev_arg_in " + fishQuote("--"+f.name) + "; end"
			}
			fmt.Fprintf(&b, "complete -c vmchamp -n %s -l %s%s -d %s\n",
				fishQuote(fcond), fishQuote(f.name), value, fishQuote(compOneLine(f.usage)))
		}
		// shortcut: offered again after the first positional too, fish has no cheap test for it.
		// A word that looks like a path (with a /, or starting with . or ~)
		// is a directory, as vmchamp reads it too; else a name, a
		// directory only if no name fits.
		path := "string match -qr '^[.~]|/' -- (commandline -ct)"
		names := namesCommand(c.names)
		if c.multi {
			// The words after the command up to the one completed.
			names = givenNamesCommand(c.names, "(commandline -opc)[3..-1] (commandline -ct)")
		}
		if c.names != "" {
			ncond := cond
			if c.target {
				ncond += "; and not " + path
			}
			fmt.Fprintf(&b, "complete -c vmchamp -n %s -a %s\n", fishQuote(ncond), fishQuote("("+names+")"))
		}
		if c.target {
			dcond := cond
			if c.names != "" {
				dcond += "; and begin; " + path + "; or not string match -q -- (commandline -ct)'*' (" + names + "); end"
			}
			fmt.Fprintf(&b, "complete -c vmchamp -n %s -a %s\n", fishQuote(dcond), fishQuote("(__fish_complete_directories (commandline -ct))"))
		}
		if c.subNames != "" && len(args) > 0 {
			// The second positional: after one of args.
			scond := using + "; and __fish_seen_subcommand_from " + strings.Join(args, " ") +
				"; and not __fish_contains_opt help"
			fmt.Fprintf(&b, "complete -c vmchamp -n %s -a %s\n", fishQuote(scond), fishQuote("("+namesCommand(c.subNames)+")"))
		}
		for _, a := range c.args {
			desc := ""
			if i := slices.IndexFunc(cmds, func(o compCommand) bool { return o.name == a }); i >= 0 && c.name == "help" {
				desc = " -d " + fishQuote(compOneLine(cmds[i].summary))
			} else if d := c.descs[a]; d != "" {
				desc = " -d " + fishQuote(compOneLine(d))
			}
			fmt.Fprintf(&b, "complete -c vmchamp -n %s -a %s%s\n", fishQuote(cond), fishArg(a), desc)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// fishDescribed is a complete -a value of the candidates vals, each
// with its description in descs: a printf of "value<tab>description"
// lines, as fish reads them.
func fishDescribed(vals []string, descs map[string]string) string {
	args := []string{"printf", fishQuote(`%s\t%s\n`)}
	for _, v := range vals {
		args = append(args, fishQuote(v), fishQuote(compOneLine(descs[v])))
	}
	return "(" + strings.Join(args, " ") + ")"
}

// fishQuote quotes s as one single-quoted fish word.
func fishQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// fishArg quotes s for complete -a, whose value fish expands once more:
// a plain word as is, anything else quoted twice.
func fishArg(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !compPlain(r) }) < 0 {
		return s
	}
	return fishQuote(fishQuote(s))
}
