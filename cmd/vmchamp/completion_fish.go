package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
)

func fishCompletion(w io.Writer, cmds []compCommand) error {
	var b strings.Builder
	b.WriteString("# fish completion for vmchamp\n")
	b.WriteString("complete -c vmchamp -f\n")
	// The command is the first non-option word, so the rm in filter rm is
	// not the command rm.
	b.WriteString("function __vmchamp_using\n" +
		"    for w in (commandline -opc)[2..-1]\n" +
		"        string match -q -- '-*' $w; and continue\n" +
		"        contains -- $w $argv\n" +
		"        return\n" +
		"    end\n" +
		"    return 1\n" +
		"end\n")
	// The candidates vmchamp gives (vmchamp internal complete); an empty
	// word, a tab and files or dirs (pathCands) leaves the paths to fish.
	b.WriteString("function __vmchamp_dynamic\n" +
		"    set -l out ($argv (commandline -opc)[3..-1] (commandline -ct) 2>/dev/null)\n" +
		"    switch \"$out\"\n" +
		"        case \\tfiles\n" +
		"            __fish_complete_path (commandline -ct)\n" +
		"        case \\tdirs\n" +
		"            __fish_complete_directories (commandline -ct)\n" +
		"        case '*'\n" +
		"            string join \\n -- $out\n" +
		"    end\n" +
		"end\n")
	b.WriteString("complete -c vmchamp -n __fish_use_subcommand -l help -d 'show help'\n")
	b.WriteString("complete -c vmchamp -n __fish_use_subcommand -l version -d " + fishQuote("print vmchamp's version") + "\n")
	for _, c := range cmds {
		fmt.Fprintf(&b, "complete -c vmchamp -n __fish_use_subcommand -a %s -d %s\n",
			fishArg(c.name), fishQuote(compOneLine(c.summary)))
	}
	for _, c := range cmds {
		// c as the command, not as a later word (help start).
		using := "__vmchamp_using " + fishQuote(c.name)
		cond := using
		// Nothing follows --help.
		cond += "; and not __fish_contains_opt help"
		if c.dynamic != "" {
			// -k keeps vmchamp's order (rule numbers), not sorted as text.
			fmt.Fprintf(&b, "complete -c vmchamp -n %s -f -k -a %s\n", fishQuote(cond),
				fishQuote("(__vmchamp_dynamic "+dynamicCommand(c.dynamic)+")"))
			continue
		}
		// The command's own name is always on the line, so help help cannot be detected.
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
		// Options may follow positionals (parseInterspersed).
		fmt.Fprintf(&b, "complete -c vmchamp -n %s -l help -d 'show help'\n", fishQuote(optCond))
		for _, f := range c.flags {
			cond := optCond
			value, fcond := "", cond+"; and not __fish_contains_opt "+fishQuote(f.name)
			if len(f.values) > 0 {
				value = " -r -f -a " + fishQuote(fishDescribed(f.values, c.descs))
				fcond = cond + "; and begin; not __fish_contains_opt " + fishQuote(f.name) +
					"; or __fish_prev_arg_in " + fishQuote("--"+f.name) + "; end"
			} else if !f.boolean {
				// The condition must still hold right after the option, where its
				// value goes.
				value = " -r -F"
				fcond = cond + "; and begin; not __fish_contains_opt " + fishQuote(f.name) +
					"; or __fish_prev_arg_in " + fishQuote("--"+f.name) + "; end"
			}
			fmt.Fprintf(&b, "complete -c vmchamp -n %s -l %s%s -d %s\n",
				fishQuote(fcond), fishQuote(f.name), value, fishQuote(compOneLine(f.usage)))
		}
		// Limitation: also offered after the first positional; fish has no cheap
		// test for that. A path-like word (/, or leading . or ~) completes as a
		// directory, as vmchamp reads it; else a name, or a directory if no name
		// fits.
		path := "string match -qr '^[.~]|/' -- (commandline -ct)"
		names := namesCommand(c.names)
		if c.multi {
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

// fishDescribed prints "value<tab>description" lines for complete -a.
func fishDescribed(vals []string, descs map[string]string) string {
	args := []string{"printf", fishQuote(`%s\t%s\n`)}
	for _, v := range vals {
		args = append(args, fishQuote(v), fishQuote(compOneLine(descs[v])))
	}
	return "(" + strings.Join(args, " ") + ")"
}

func fishQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// fishArg quotes twice for complete -a, which fish expands once more;
// plain words stay as they are.
func fishArg(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !compPlain(r) }) < 0 {
		return s
	}
	return fishQuote(fishQuote(s))
}
