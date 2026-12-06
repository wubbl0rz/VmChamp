package main

// vmchamp filter test <target>: which rule of the project's decides a
// connection, and why (egress.Rules.Explain). It reads the rules file
// and the groups only: no machine needs to run.

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// filterTestCmd is filter test [name | dir] <target> [--udp]. It exits
// 1 if every answer it shows is denied, 2 if it cannot read what it
// needs (the arguments, the project, the rules).
func filterTestCmd(ctx context.Context, pos []string, o filterOpts) error {
	tgt := ""
	switch len(pos) {
	case 0:
		commandError("filter", "test what? As in: vmchamp filter test https://pypi.org, github.com:22, 10.0.0.5:5432")
	case 1:
	case 2:
		tgt, pos = pos[0], pos[1:]
	default:
		commandError("filter", "unexpected arguments %q", pos[2:])
	}
	q, err := testQuery(pos[0], *o.udp)
	if err != nil {
		commandError("filter", "%v", err)
	}
	p, err := target(ctx, tgt)
	if err != nil {
		ui.Error(os.Stderr, err)
		os.Exit(2)
	}
	allowed, err := filterTest(ctx, p, os.Stdout, pos[0], q)
	if err != nil {
		ui.Error(os.Stderr, err)
		os.Exit(2)
	}
	if !allowed {
		os.Exit(1)
	}
	return nil
}

// testQuery reads the target of filter test: a URL (https://x/… is tcp
// to x:443 carrying x as its TLS server name, http:// as its HTTP
// Host), name:port (443 TLS, 80 HTTP, else no name: ssh, a database),
// a name (443, TLS), address:port; host is the host (@host). udp: a udp
// flow, which carries no name, to the port given.
func testQuery(s string, udp bool) (egress.Query, error) {
	q := egress.Query{Proto: "tcp"}
	if udp {
		q.Proto = "udp"
	}
	host, port := s, ""
	if scheme, _, ok := strings.Cut(s, "://"); ok {
		u, err := url.Parse(s)
		if err != nil {
			return q, fmt.Errorf("%s: %v", s, err)
		}
		switch strings.ToLower(scheme) {
		case "https":
			q.Carries, port = egress.WhatTLS, "443"
		case "http":
			q.Carries, port = egress.WhatHTTP, "80"
		default:
			return q, fmt.Errorf("%s: a URL of https or http, or host:port", s)
		}
		if udp {
			return q, fmt.Errorf("%s: a URL is tcp, --udp wants host:port", s)
		}
		host = u.Hostname()
		if u.Port() != "" {
			port = u.Port()
		}
	} else if h, pt, ok := strings.Cut(s, ":"); ok {
		host, port = h, pt
	}
	switch {
	case port == "" && udp:
		return q, fmt.Errorf("%s: which port? As in %s:53", s, s)
	case port == "":
		port, q.Carries = "443", egress.WhatTLS
	}
	q.Port = egress.ParsePort(port)
	if q.Port == 0 {
		return q, fmt.Errorf("%s: port %s: 1 to 65535", s, port)
	}
	if q.Carries == "" && !udp && !strings.Contains(s, "://") {
		q.Carries = map[int]string{443: egress.WhatTLS, 80: egress.WhatHTTP}[q.Port]
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "host" {
		host = "127.0.0.1"
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if !a.Is4() {
			return q, fmt.Errorf("%s: IPv4 only, the machine's network has no IPv6", s)
		}
		q.Addr, q.Carries = a, ""
		return q, nil
	}
	if host == "" || strings.Trim(host, "abcdefghijklmnopqrstuvwxyz0123456789.-_") != "" || !strings.Contains(host, ".") {
		return q, fmt.Errorf("%s: not a URL, a name (with its dots), host:port or address:port", s)
	}
	q.Name = host
	return q, nil
}

// queryWords is q in words: "tcp to pypi.org:443, carrying its TLS
// server name".
func queryWords(q egress.Query) string {
	to := q.Name
	switch {
	case q.Addr.IsLoopback():
		to = "the host (@host)"
	case q.Addr.IsValid():
		to = q.Addr.String()
	}
	s := fmt.Sprintf("%s to %s:%d", q.Proto, to, q.Port)
	if q.Addr.IsLoopback() {
		s = fmt.Sprintf("%s to port %d of %s", q.Proto, q.Port, to)
	}
	switch q.Carries {
	case egress.WhatTLS:
		s += ", HTTPS (TLS server name " + q.Name + ")"
	case egress.WhatHTTP:
		s += ", plain HTTP (Host " + q.Name + ")"
	default:
		if q.Proto == "tcp" && q.Name != "" {
			s += ", carrying no name (as ssh or a database; https://" + q.Name + ":" + strconv.Itoa(q.Port) + " for TLS)"
		}
	}
	return s
}

// filterTest is filter test: which rule decides q (arg as given), the
// group entry that took it, the excludes that kept rules above from
// taking it, and if none allows it, the rule that would. A name on a
// port but 443 and 80 (name:port) may carry its name or not: if that
// changes the answer, it gives each (as HTTPS, as HTTP, without a name).
// allowed: any answer it gives allows it.
func filterTest(ctx context.Context, p *project.Project, w io.Writer, arg string, q egress.Query) (allowed bool, err error) {
	_, _, rs, errs, err := projectRules(p)
	if err != nil {
		return false, err
	}
	lan := netd.HostNetworks()
	e, alts, allowed := testAnswers(rs, q, lan)
	if len(alts) == 0 {
		fmt.Fprintf(w, "%s: %s\n", ui.Bold(arg), queryWords(q))
		writeAnswer(w, rs, q, e, "  ")
	} else {
		fmt.Fprintf(w, "%s: %s to %s:%d, the answer depends on what it carries:\n", ui.Bold(arg), q.Proto, q.Name, q.Port)
		for _, a := range alts {
			fmt.Fprintf(w, "  %s:\n", carriesWords(a))
			writeAnswer(w, rs, a, rs.Explain(a, lan), "      ")
		}
		fmt.Fprintf(w, "  %s:\n", carriesWords(q))
		writeAnswer(w, rs, q, e, "      ")
	}
	w = ui.Problems(w)
	if len(errs) > 0 {
		lines, _, _ := ruleErrors(errs)
		if len(lines) > 0 {
			ui.Warn(w, "this is the answer of the rules file as it is now, without its lines with errors")
		}
		warnRuleErrors(ctx, p, w, errs, "vmchamp filter")
	}
	if e.Rule != nil && e.Rule.Timed == 0 {
		hiddenInfo(rs, w, e.Rule.Num)
	}
	for _, h := range hiddenTakes(rs, lan, append(alts, q)...) {
		ui.Warn(w, "%s", h)
	}
	modeHint(p, w)
	return allowed, nil
}

// testAnswers is rs's answer for q, and the other queries whose answer
// differs from it: a name on a port but 443 and 80 may carry its name
// or not. allowed: any of them allows it.
func testAnswers(rs *egress.Rules, q egress.Query, lan []netip.Prefix) (e egress.Explanation, alts []egress.Query, allowed bool) {
	e = rs.Explain(q, lan)
	allowed = e.Allowed
	if q.Proto == "tcp" && q.Name != "" && q.Carries == "" && q.Port != 443 && q.Port != 80 {
		for _, what := range []string{egress.WhatTLS, egress.WhatHTTP} {
			a := q
			a.Carries = what
			if x := rs.Explain(a, lan); x.Allowed != e.Allowed || ruleRef(x.Rule) != ruleRef(e.Rule) {
				alts = append(alts, a)
				allowed = allowed || x.Allowed
			}
		}
	}
	return e, alts, allowed
}

// ruleRef is r's name ("3", "t1"), "" for nil.
func ruleRef(r *egress.Rule) string {
	if r == nil {
		return ""
	}
	return r.Ref()
}

// carriesWords is what the tcp flow q carries, for an answer of each.
func carriesWords(q egress.Query) string {
	switch q.Carries {
	case egress.WhatTLS:
		return "as HTTPS (TLS server name " + q.Name + ")"
	case egress.WhatHTTP:
		return "as HTTP (Host " + q.Name + ")"
	}
	return "without a name (ssh, a database …)"
}

// writeAnswer writes e, the answer of rs for q: the excludes that kept
// rules from it, the rule that decides, and if none allows it, the rule
// that would; each line indented by in (the first by in less two).
func writeAnswer(w io.Writer, rs *egress.Rules, q egress.Query, e egress.Explanation, in string) {
	head := in[2:]
	for _, x := range e.Excluded {
		fmt.Fprintf(w, "%s%s (%s) would take it by %s, but exclude %s takes it out\n", in, x.Rule.Label(), x.Rule.Text, entryWords(x.Rule, x.Entry), x.Exclude)
	}
	switch {
	case e.Rule == nil:
		fmt.Fprintf(w, "%s%s: no rule allows it\n", head, ui.Red("denied"))
	case e.Allowed && e.Rule.Timed > 0:
		fmt.Fprintf(w, "%s%s by timed rule %s: %s%s\n", head, ui.Green("allowed"), e.Rule.Ref(), e.Rule.Text, ui.Aside(ruleWords(rs, *e.Rule)))
		fmt.Fprintf(w, "%s%s, before the rules file's rules (vmchamp filter rm %s ends it now)\n", in, untilWords(e.Rule.Until, timedNow()), e.Rule.Ref())
		fmt.Fprintf(w, "%s%s\n", in, ui.Dim("after it: "+afterTimed(rs, q)))
	case e.Allowed:
		fmt.Fprintf(w, "%s%s by rule %d (line %d): %s%s\n", head, ui.Green("allowed"), e.Rule.Num, e.Rule.Line, e.Rule.Text, ui.Aside(ruleWords(rs, *e.Rule)))
	default:
		fmt.Fprintf(w, "%s%s by rule %d (line %d): %s%s\n", head, ui.Red("denied"), e.Rule.Num, e.Rule.Line, e.Rule.Text, ui.Aside(ruleWords(rs, *e.Rule)))
	}
	if e.Rule != nil {
		if e.Broken {
			fmt.Fprintf(w, "%sits group cannot be used (%s): as a deny it takes everything on its ports\n", in, e.Rule.Broken())
		}
		if e.Entry != "" {
			fmt.Fprintf(w, "%sby %s\n", in, entryWords(*e.Rule, e.Entry))
		}
	}
	if e.Allowed {
		return
	}
	if q.Name != "" && !e.Resolves {
		fmt.Fprintf(w, "%s%s\n", in, ui.Dim("netd's DNS does not answer for "+q.Name+" either: no allow rule mentions it"))
	}
	if sug := testSuggestion(q); sug != "" {
		at := ""
		if e.Rule != nil {
			at = fmt.Sprintf("--at %d ", e.Rule.Num) // above the deny
		}
		fmt.Fprintf(w, "%sto allow it: %s\n", in, ui.Cyan(addCommand(at, sug, "")))
		if g, alt := groupSuggestion(rs, q.Name, sug); alt != "" {
			fmt.Fprintf(w, "%s%s is in %s: %s\n", in, q.Name, g, ui.Cyan(addCommand(at, alt, "")))
		}
	}
}

// afterTimed is what rs's file rules alone say of q: what decides once
// the timed rules end.
func afterTimed(rs *egress.Rules, q egress.Query) string {
	file, _ := rs.WithTimed(nil, timedNow())
	e := file.Explain(q, netd.HostNetworks())
	switch {
	case e.Rule == nil:
		return "denied, no rule of the file allows it"
	case e.Allowed:
		return fmt.Sprintf("allowed by rule %d too (%s)", e.Rule.Num, e.Rule.Text)
	}
	return fmt.Sprintf("denied by rule %d (%s)", e.Rule.Num, e.Rule.Text)
}

// entryWords is how the group entry took a flow for rule r: "@pypi's
// entry files.pythonhosted.org".
func entryWords(r egress.Rule, entry string) string {
	if strings.HasPrefix(r.Target, "@") {
		return r.Target + "'s entry " + entry
	}
	return entry
}

// testSuggestion is the rule that would allow q.
func testSuggestion(q egress.Query) string {
	addr := ""
	if q.Addr.IsLoopback() {
		addr = "host"
	} else if q.Addr.IsValid() {
		addr = q.Addr.String()
	}
	switch q.Carries {
	case egress.WhatTLS:
		return "allow name/https " + q.Name + ":" + portOf(q.Port)
	case egress.WhatHTTP:
		return "allow name/http " + q.Name + ":" + portOf(q.Port)
	}
	if q.Name != "" && q.Port != 443 && q.Port != 80 || q.Name == "" {
		return egress.Suggest(q.Proto, q.Name, addr, q.Port)
	}
	// A name on 443 or 80 carrying none: by its addresses.
	return fmt.Sprintf("allow ip/%s %s:%d", q.Proto, q.Name, q.Port)
}

// portOf is how a suggestion writes port: its shipped group if it has
// one of its own.
func portOf(port int) string {
	if g, ok := map[int]string{22: "@ssh", 53: "@dns", 80: "@http", 443: "@https"}[port]; ok {
		return g
	}
	return strconv.Itoa(port)
}

// groupSuggestion is a group of rs that takes the name (not @distro if
// another does) and rule (a suggestion for name) with that group as
// its target, if rs takes it so; "" if none.
func groupSuggestion(rs *egress.Rules, name, rule string) (group, alt string) {
	f := strings.Fields(rule)
	if name == "" || len(f) != 3 {
		return "", ""
	}
	t, ports, hasPorts := strings.Cut(f[2], ":")
	if t != name {
		return "", ""
	}
	gs := rs.GroupsOf(name)
	if len(gs) > 1 {
		for i, g := range gs {
			if g.Name == "@distro" {
				gs = append(gs[:i], gs[i+1:]...)
				break
			}
		}
	}
	for _, g := range gs {
		f[2] = g.Name
		if hasPorts {
			f[2] += ":" + ports
		}
		s := strings.Join(f, " ")
		if _, err := rs.ParseLine(s); err == nil {
			return g.Name, s
		}
	}
	return "", ""
}
