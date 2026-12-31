package main

// vmchamp filter test <target>: which rule decides a connection and why
// (egress.Rules.Explain). Needs no running machine.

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

// filterTestCmd exits with filterTest's code, 2 also if it cannot read its
// arguments, the project or the rules.
func filterTestCmd(ctx context.Context, pos []string, o filterOpts) error {
	switch len(pos) {
	case 0:
		commandError("filter", "test what? As in: vmchamp filter test https://pypi.org, github.com:22, 10.0.0.5:5432")
	case 1:
	case 2:
		oldMachineArg(ctx, "filter test", pos[0], pos[1:])
		fallthrough
	default:
		commandError("filter", "unexpected arguments %q", pos[1:])
	}
	q, err := testQuery(pos[0], *o.udp)
	if err != nil {
		commandError("filter", "%v", err)
	}
	p, err := target(ctx, *o.machine)
	if err != nil {
		ui.Error(os.Stderr, err)
		os.Exit(2)
	}
	code, err := filterTest(ctx, p, os.Stdout, pos[0], q)
	if err != nil {
		ui.Error(os.Stderr, err)
		os.Exit(2)
	}
	if code != 0 {
		os.Exit(code)
	}
	return nil
}

// testQuery parses filter test's target: a URL (carrying the name as TLS
// SNI or HTTP Host), name:port (443 TLS, 80 HTTP, else no name), a bare
// name (443, TLS), address:port, or host (@host). A udp flow carries no name.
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
			return q, fmt.Errorf("%s: only https:// or http:// URLs, or host:port", s)
		}
		if udp {
			return q, fmt.Errorf("%s: --udp takes host:port, not a URL", s)
		}
		host = u.Hostname()
		if u.Port() != "" {
			port = u.Port()
		}
	} else if _, err := netip.ParseAddr(s); err == nil {
		// An IPv6 address alone: its colons are no port.
	} else if ap, err := netip.ParseAddrPort(s); err == nil {
		host, port = ap.Addr().String(), strconv.Itoa(int(ap.Port()))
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
		return q, fmt.Errorf("%s: a port is 1 to 65535", s)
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
			return q, fmt.Errorf("%s: IPv4 only, the machine network has no IPv6", s)
		}
		q.Addr, q.Carries = a, ""
		return q, nil
	}
	if host == "" || strings.Trim(host, "abcdefghijklmnopqrstuvwxyz0123456789.-_") != "" || !strings.Contains(host, ".") {
		return q, fmt.Errorf("%s: want a URL, a full name (pypi.org), name:port or address:port", s)
	}
	q.Name = host
	return q, nil
}

// queryWords is q in words: "HTTPS to pypi.org:443".
func queryWords(q egress.Query) string {
	to := q.Name
	switch {
	case q.Addr.IsLoopback():
		to = "the host (@host)"
	case q.Addr.IsValid():
		to = q.Addr.String()
	}
	proto := map[string]string{egress.WhatTLS: "HTTPS", egress.WhatHTTP: "HTTP"}[q.Carries]
	if proto == "" {
		proto = q.Proto
	}
	s := fmt.Sprintf("%s to %s:%d", proto, to, q.Port)
	if q.Addr.IsLoopback() {
		s = fmt.Sprintf("%s to port %d of %s", proto, q.Port, to)
	}
	if q.Carries == "" && q.Proto == "tcp" && q.Name != "" {
		s += ", no name to check (as ssh or a database; for HTTPS: https://" + q.Name + ":" + strconv.Itoa(q.Port) + ")"
	}
	return s
}

// filterTest shows the rule deciding q, the excludes that skipped earlier
// rules, and if denied, a rule that would allow it. On ports other than 443
// and 80 the flow may or may not carry its name; if that changes the answer,
// each variant is shown. code: 0 if any answer allows it, else 2 if one
// depends on the address of the name, else 1 (denied).
func filterTest(ctx context.Context, p *project.Project, w io.Writer, arg string, q egress.Query) (code int, err error) {
	_, _, rs, errs, err := projectRules(p)
	if err != nil {
		return 2, err
	}
	lan := netd.HostNetworks()
	e, alts, allowed, depends := testAnswers(rs, q, lan)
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
			ui.Warn(w, "the rules file has errors: this answer leaves out those lines")
		}
		warnRuleErrors(ctx, p, w, errs, "vmchamp filter")
	}
	for _, o := range e.Outcomes() {
		if o.Rule != nil {
			hiddenInfo(rs, w, o.Rule.Num)
		}
	}
	for _, h := range hiddenTakes(rs, lan, append(alts, q)...) {
		ui.Warn(w, "%s", h)
	}
	modeHint(p, w)
	switch {
	case allowed:
		return 0, nil
	case depends:
		return 2, nil
	}
	return 1, nil
}

// testAnswers is rs's answer for q plus the name-carrying variants that
// answer differently. allowed: any of them allows it; depends: any depends
// on the address of the name.
func testAnswers(rs *egress.Rules, q egress.Query, lan []netip.Prefix) (e egress.Explanation, alts []egress.Query, allowed, depends bool) {
	e = rs.Explain(q, lan)
	allowed, depends = e.Allowed, e.Depends()
	if q.Proto == "tcp" && q.Name != "" && q.Carries == "" && q.Port != 443 && q.Port != 80 {
		for _, what := range []string{egress.WhatTLS, egress.WhatHTTP} {
			a := q
			a.Carries = what
			if x := rs.Explain(a, lan); !x.Same(e) {
				alts = append(alts, a)
				allowed, depends = allowed || x.Allowed, depends || x.Depends()
			}
		}
	}
	return e, alts, allowed, depends
}

// unlessPrivate goes with every name a rule allows: what netd's DNS leaves
// out of its answers whatever the name (egress.Filter.Answer).
const unlessPrivate = "not if it resolves to an address of the host, or to a private one no ip/ rule allows"

// hostRefusedWords say why the host's own address is refused.
const hostRefusedWords = "an address of the host, which only rules for @host reach, at the host address of the machine"

// firstDeny is the first deny rule among e's outcomes, 0 for none: a rule to
// allow the target goes above it.
func firstDeny(e egress.Explanation) int {
	n := 0
	for _, o := range e.Outcomes() {
		if o.Rule != nil && !o.Allowed && (n == 0 || o.Rule.Num < n) {
			n = o.Rule.Num
		}
	}
	return n
}

func carriesWords(q egress.Query) string {
	switch q.Carries {
	case egress.WhatTLS:
		return "as HTTPS (TLS server name " + q.Name + ")"
	case egress.WhatHTTP:
		return "as HTTP (Host " + q.Name + ")"
	}
	return "without a name (ssh, a database …)"
}

// writeAnswer writes e indented by in (the first line by two less).
func writeAnswer(w io.Writer, rs *egress.Rules, q egress.Query, e egress.Explanation, in string) {
	head := in[2:]
	for _, x := range e.Excluded {
		fmt.Fprintf(w, "%s%s (%s) would take it by %s, but exclude %s takes it out\n", in, x.Rule.Label(), x.Rule.Text, entryWords(x.Rule, x.Entry), x.Exclude)
	}
	switch {
	case e.Refused != "":
		fmt.Fprintf(w, "%s%s: %s\n", head, ui.Red("denied"), hostRefusedWords)
	case e.Depends():
		fmt.Fprintf(w, "%s%s on the address %s resolves to, which is not looked up:\n", head, ui.Yellow("depends"), q.Name)
		for _, o := range e.ByAddr {
			writeOutcome(w, rs, o, in, " at any other address")
		}
		fmt.Fprintf(w, "%sfor one address: %s\n", in, ui.Cyan("vmchamp filter test"+udpOpt(q)+" ADDRESS:"+strconv.Itoa(q.Port)))
	default:
		writeOutcome(w, rs, e.Outcome, head, "")
	}
	if e.Allowed {
		if q.Name != "" {
			fmt.Fprintf(w, "%s%s\n", in, ui.Dim(unlessPrivate))
		}
		return
	}
	if q.Name != "" && !e.Resolves {
		fmt.Fprintf(w, "%s%s\n", in, ui.Dim("the machine cannot look up "+q.Name+" either: no allow rule names it"))
	}
	if sug := testSuggestion(q, e); sug != "" {
		at, what := "", "to allow it"
		if n := firstDeny(e); n != 0 {
			at = fmt.Sprintf("--at %d ", n) // above the deny
		}
		if e.Depends() {
			what = "to allow it at every address"
		}
		fmt.Fprintf(w, "%s%s: %s\n", in, what, ui.Cyan(addCommand(at, sug, "")))
		if g, alt := groupSuggestion(rs, q.Name, sug); alt != "" {
			fmt.Fprintf(w, "%s%s is in %s: %s\n", in, q.Name, g, ui.Cyan(addCommand(at, alt, "")))
		}
	}
}

// writeOutcome writes what the rules decide, indented by head, its details by
// two more; where goes with a denial by no rule.
func writeOutcome(w io.Writer, rs *egress.Rules, o egress.Outcome, head, where string) {
	in := head + "  "
	switch {
	case o.Rule == nil:
		fmt.Fprintf(w, "%s%s%s: no rule allows it\n", head, ui.Red("denied"), where)
		return
	case o.Allowed:
		fmt.Fprintf(w, "%s%s by rule %d (line %d): %s%s\n", head, ui.Green("allowed"), o.Rule.Num, o.Rule.Line, o.Rule.Text, ui.Aside(ruleWords(rs, *o.Rule)))
	default:
		fmt.Fprintf(w, "%s%s by rule %d (line %d): %s%s\n", head, ui.Red("denied"), o.Rule.Num, o.Rule.Line, o.Rule.Text, ui.Aside(ruleWords(rs, *o.Rule)))
	}
	if o.Broken {
		fmt.Fprintf(w, "%sits group cannot be used (%s): as a deny it takes everything on its ports\n", in, o.Rule.Broken())
	}
	if o.Entry != "" {
		fmt.Fprintf(w, "%sby %s\n", in, entryWords(*o.Rule, o.Entry))
	}
}

// udpOpt is " --udp" for a udp q.
func udpOpt(q egress.Query) string {
	if q.Proto == "udp" {
		return " --udp"
	}
	return ""
}

// entryWords reads like "@pypi's entry files.pythonhosted.org".
func entryWords(r egress.Rule, entry string) string {
	if strings.HasPrefix(r.Target, "@") {
		return r.Target + "'s entry " + entry
	}
	return entry
}

// testSuggestion is the rule that would allow q, which e does not.
func testSuggestion(q egress.Query, e egress.Explanation) string {
	addr := ""
	if q.Addr.IsLoopback() || e.Refused != "" {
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
	// A name on 443 or 80 carrying none: allow by its addresses.
	return fmt.Sprintf("allow ip/%s %s:%d", q.Proto, q.Name, q.Port)
}

// portOf writes port as its shipped group if it has one.
func portOf(port int) string {
	if g, ok := map[int]string{22: "@ssh", 53: "@dns", 80: "@http", 443: "@https"}[port]; ok {
		return g
	}
	return strconv.Itoa(port)
}

// groupSuggestion is a group of rs containing name (preferring others
// over @distro) and rule rewritten to target it; "" if none.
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
