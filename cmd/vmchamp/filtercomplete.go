package main

// The shell completion of vmchamp filter, which depends on what is
// typed and on the project's rules and the groups: the scripts ask vmchamp
// internal complete filter WORD... (the words after filter, the last one the
// word being completed) and get a line per candidate: the whole word, a
// tab, its description. A candidate ending in : (a target, its ports
// follow) or / (https://) takes no space after it.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// completeCommands are the commands completed by vmchamp internal complete.
var completeCommands = map[string]func(ctx context.Context, w io.Writer, words []string){
	"filter":   filterComplete,
	"machines": func(ctx context.Context, w io.Writer, words []string) { machinesComplete(ctx, w, words, false) },
	"scratch":  func(ctx context.Context, w io.Writer, words []string) { machinesComplete(ctx, w, words, true) },
	"features": func(_ context.Context, w io.Writer, _ []string) { writeCands(w, featureCands(), "") },
	"help":     helpComplete,
	"self":     selfComplete,
}

// machinesComplete writes the machine names (scratch: the scratch
// ones) but those among words before the last (notGiven); words are the
// words after a command that takes several (rm), or [""].
func machinesComplete(ctx context.Context, w io.Writer, words []string, scratch bool) {
	writeCands(w, notGiven(machineCands(ctx, scratch), words), "")
}

// runComplete is the hidden vmchamp internal complete <command> WORD...
func runComplete(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return nil
	}
	f, ok := completeCommands[args[0]]
	if !ok {
		return nil
	}
	words := args[1:]
	if len(words) == 0 {
		words = []string{""}
	}
	f(ctx, os.Stdout, words)
	return nil
}

// cand is a candidate of completion.
type cand struct{ word, desc string }

// writeCands writes the candidates of cs that start with cur: the
// word, a tab, the description, a line each.
func writeCands(w io.Writer, cs []cand, cur string) {
	for _, c := range cs {
		if strings.HasPrefix(c.word, cur) {
			fmt.Fprintf(w, "%s\t%s\n", c.word, strings.NewReplacer("\t", " ", "\n", " ").Replace(c.desc))
		}
	}
}

// notGiven are the candidates of cs that are none of the words before the
// last of words (the one completed): a command that takes several names
// (rm a b) is not offered a name it has already.
func notGiven(cs []cand, words []string) []cand {
	given := words[:len(words)-1]
	return slices.DeleteFunc(cs, func(c cand) bool { return slices.Contains(given, c.word) })
}

// machineCands are the names of the machines as ls lists them
// (scratch: of the scratch ones only), each described by its state,
// its project directory (or scratch) and whether it is a vm or a
// container.
func machineCands(ctx context.Context, scratch bool) []cand {
	ms, err, _ := installedMachines(ctx)
	if err != nil {
		return nil
	}
	home := homeDir()
	var cs []cand
	for _, m := range ms {
		name := project.NameOf(m.Name)
		if name == m.Name || scratch && m.Labels[engine.ScratchLabel] != "true" {
			continue
		}
		cs = append(cs, cand{name, m.State + " · " + tildeHome(owner(&m), home) + " · " + m.Caps().Noun})
	}
	slices.SortFunc(cs, func(a, b cand) int { return strings.Compare(a.word, b.word) })
	return cs
}

// featureCands are the features there are (built-in and the user's),
// each with its summary.
func featureCands() []cand {
	b, err := guest.Builtin()
	if err != nil {
		return nil
	}
	var u map[string]*guest.Feature
	if dir, err := project.FeaturesDir(); err == nil {
		u, _ = guest.LoadUserFeatures(dir, b)
	}
	cat := guest.CatalogWith(b, u)
	var cs []cand
	for _, n := range slices.Sorted(maps.Keys(cat)) {
		d := compOneLine(cat[n].Summary)
		if cat[n].User {
			d = "yours: " + d
		}
		cs = append(cs, cand{n, d})
	}
	return cs
}

// filterSubDescs describe filter's subcommands.
var filterSubDescs = map[string]string{
	"add":     "add a rule (without one: pick from what was blocked)",
	"blocked": "what the rules refused",
	"groups":  "the groups the rules may use",
	"rm":      "remove a rule",
	"test":    "which rule decides a URL, host:port or address:port",
}

// groupsSubDescs describe filter groups' subcommands.
var groupsSubDescs = map[string]string{
	"show": "show a group: its entries, content and users",
}

// kindDescs describe the kind/proto of a rule.
var kindDescs = []cand{
	{"ip/tcp", "tcp by the destination address"},
	{"ip/udp", "udp by the destination address"},
	{"ip/icmp", "ping by the destination address"},
	{"name/https", "HTTPS by its TLS server name"},
	{"name/http", "plain HTTP by its Host"},
}

// filterFlagNames are the options of filter sub (groups: of groups
// gsub), as filter takes them.
func filterFlagNames(sub, gsub string) []string {
	var names []string
	switch sub {
	case "":
		names = []string{"verbose"}
	case "add":
		names = []string{"top", "at", "note", "for", "verbose"}
	case "blocked":
		names = []string{"recent", "since", "kind", "follow", "clear"}
	case "groups":
		if gsub == "show" {
			names = []string{"verbose"}
		}
	case "test":
		names = []string{"udp"}
	}
	return names
}

// filterSinceValues are the times completion offers for --since.
var filterSinceValues = []string{"10m", "1h", "24h"}

// filterFlagsOf are the options of filter sub (groups: of groups
// gsub), with their descriptions.
func filterFlagsOf(sub, gsub string) []cand {
	fl, _ := filterFlags()
	var cs []cand
	for _, n := range filterFlagNames(sub, gsub) {
		_, usage := flag.UnquoteUsage(fl.Lookup(n))
		if before, after, ok := strings.Cut(usage, ": "); ok && slices.Contains(filterSubs, strings.Fields(before)[0]) {
			usage = after // "add: as the first rule", "blocked: …"
		}
		if n == "verbose" {
			// "filter, filter add: …; groups show: …": the part for sub.
			a, b, _ := strings.Cut(usage, "; groups show: ")
			usage = a[strings.Index(a, ": ")+2:]
			if sub == "groups" {
				usage = b
			}
		}
		cs = append(cs, cand{"--" + n, compOneLine(strings.Join(strings.Fields(usage), " "))})
	}
	return append(cs, cand{"--help", "show help"})
}

// filterComplete writes the candidates for the last of words, the
// words after vmchamp filter.
func filterComplete(ctx context.Context, w io.Writer, words []string) {
	cur := words[len(words)-1]
	var pos []string
	// The options that take a value, as filter's flag set has them.
	takesValue := map[string]bool{}
	fl, _ := filterFlags()
	fl.VisitAll(func(f *flag.Flag) {
		if !isBool(f) {
			takesValue["--"+f.Name], takesValue["-"+f.Name] = true, true
		}
	})
	prev := words[:len(words)-1]
	for i := 0; i < len(prev); i++ {
		a := prev[i]
		switch {
		case a == "--":
		case strings.HasPrefix(a, "-"):
			if takesValue[a] {
				i++
			}
		default:
			pos = append(pos, a)
		}
	}
	var cs []cand
	defer func() { writeCands(w, cs, cur) }()
	if len(prev) > 0 && takesValue[prev[len(prev)-1]] {
		switch strings.TrimLeft(prev[len(prev)-1], "-") {
		case "kind":
			for _, k := range blocks.Kinds {
				cs = append(cs, cand{k, "refused as " + k})
			}
		case "for":
			for _, d := range networkForValues {
				cs = append(cs, cand{d, "a timed rule for " + d})
			}
		case "since":
			for _, d := range filterSinceValues {
				cs = append(cs, cand{d, "seen within the last " + d})
			}
		case "at":
			// Where the rule goes: before rule N, or after the last.
			machine := ""
			if len(pos) > 1 && !isRuleWord(pos[1]) {
				machine = pos[1]
			}
			rs, lines := completeRulesFile(completeProject(ctx, machine))
			for _, r := range rs.List() {
				cs = append(cs, cand{strconv.Itoa(r.Num), "before: " + ruleDesc(r, lines)})
			}
			cs = append(cs, cand{strconv.Itoa(rs.Len() + 1), "after the last rule"})
		}
		return
	}
	sub := ""
	if len(pos) > 0 && slices.Contains(filterSubs, pos[0]) {
		sub = pos[0]
	}
	gsub := ""
	if sub == "groups" && len(pos) > 1 && slices.Contains(groupsSubs, pos[1]) {
		gsub = pos[1]
	}
	if strings.HasPrefix(cur, "-") {
		cs = filterFlagsOf(sub, gsub)
		return
	}
	machines := func() {
		for _, c := range machineCands(ctx, false) {
			cs = append(cs, cand{c.word, "machine: " + c.desc})
		}
	}
	if len(pos) == 0 {
		for _, s := range filterSubs {
			cs = append(cs, cand{s, filterSubDescs[s]})
		}
		machines()
		return
	}
	rest := pos[1:]
	switch sub {
	case "blocked":
		if len(rest) == 0 {
			machines()
		}
	case "rm":
		// A rule by its number (tN: a timed one), described by the rule.
		// rm takes the rule's text too, but completion offers the
		// numbers only: they are what filter lists.
		machine := ""
		if len(rest) > 0 && !isRuleWord(rest[0]) && !isRuleRef(rest[0]) {
			machine, rest = rest[0], rest[1:]
		}
		if len(rest) > 0 {
			return
		}
		cs = ruleNumbers(completeProject(ctx, machine))
		if machine == "" && !slices.ContainsFunc(cs, func(c cand) bool { return strings.HasPrefix(c.word, cur) }) {
			machines()
		}
	case "add":
		machine := ""
		if len(rest) > 0 && !isRuleWord(rest[0]) {
			machine, rest = rest[0], rest[1:]
		}
		p := completeProject(ctx, machine)
		if len(rest) == 2 && strings.Contains(cur, ":") {
			cs = append(cs, portCands(completeRules(p), cur)...)
		} else {
			cs = append(cs, ruleCands(p, rest)...)
		}
		if len(rest) == 0 && machine == "" && !slices.ContainsFunc(cs, func(c cand) bool { return strings.HasPrefix(c.word, cur) }) {
			machines()
		}
	case "groups":
		rest = rest[min(len(rest), 1):] // the subcommand of groups
		if gsub == "" {
			if len(pos) == 1 {
				for _, s := range groupsSubs {
					cs = append(cs, cand{s, groupsSubDescs[s]})
				}
			}
			return
		}
		machine := ""
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "@") {
			machine, rest = rest[0], rest[1:]
		}
		cs = groupCands(completeProject(ctx, machine), gsub, rest)
	case "test":
		// [name | dir] <target>: the machine first, if any.
		if len(rest) == 0 || len(rest) == 1 && slices.Contains(machineNameList(ctx, false), rest[0]) {
			cs = append(cs, cand{"https://", "a URL: tcp 443, its TLS server name"}, cand{"http://", "a URL: tcp 80, its HTTP Host"}, cand{"host:", "the host's 127.0.0.1 (@host): host:PORT"})
		}
		if len(rest) == 0 {
			machines()
		}
	}
}

// isRuleRef reports whether s names a rule as filter rm takes it: its
// number (3) or a timed rule's (t1).
func isRuleRef(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n > 0 || egress.ParseTimedRef(s) > 0
}

// completeProject is the project of machine ("": of the current
// directory), nil if there is none.
func completeProject(ctx context.Context, machine string) *project.Project {
	p, err := target(ctx, machine)
	if err != nil {
		return nil
	}
	return p
}

// completeRules are p's rules (none for nil), with its groups.
func completeRules(p *project.Project) *egress.Rules {
	if p == nil {
		rs, _ := egress.Parse(nil, hostGroupSources(plan.Distros[0]))
		return rs
	}
	_, b, _ := readRulesFile(p)
	rs, _ := parseRules(p, b)
	return rs
}

// completeRulesFile is completeRules with the lines of p's rules file.
func completeRulesFile(p *project.Project) (*egress.Rules, []string) {
	if p == nil {
		return completeRules(nil), nil
	}
	_, b, _ := readRulesFile(p)
	rs, _ := parseRules(p, b)
	return rs, strings.Split(string(b), "\n")
}

// ruleDesc describes rule r (of the file of lines) for completion: its
// text with the comment its line has after it (# note), as filter lists
// it; a timed rule's with the time it has left.
func ruleDesc(r egress.Rule, lines []string) string {
	if r.Timed > 0 {
		return r.Text + " · timed, " + leftText(r.Until.Sub(timedNow())) + " left"
	}
	d := r.Text
	if r.Line > 0 && r.Line <= len(lines) {
		if _, c, ok := strings.Cut(lines[r.Line-1], "#"); ok && strings.TrimSpace(c) != "" {
			d += "  # " + strings.TrimSpace(c)
		}
	}
	return d
}

// ruleNumbers are p's rules by number (timed ones as t1 …), for rm,
// each described by the rule.
func ruleNumbers(p *project.Project) []cand {
	var cs []cand
	rs, lines := completeRulesFile(p)
	for _, r := range append(rs.List(), rs.Timed()...) {
		cs = append(cs, cand{r.Ref(), ruleDesc(r, lines)})
	}
	return cs
}

// groupDesc describes g for completion: its origin and what it holds.
func groupDesc(g egress.Group) string {
	what := g.Note
	if what == "" || g.Kind == egress.GroupPort {
		what = groupShort(g)
	}
	if len(what) > 60 {
		what = what[:57] + "..."
	}
	return g.Origin + ": " + what
}

// ruleCands are the candidates for the word after rest, the words of a
// rule so far (allow, kind, target).
func ruleCands(p *project.Project, rest []string) []cand {
	switch len(rest) {
	case 0:
		return []cand{{"allow", "let it through"}, {"deny", "refuse it"}}
	case 1:
		if !isRuleWord(rest[0]) {
			return nil
		}
		return kindDescs
	case 2:
	default:
		return nil
	}
	kind, proto, _ := strings.Cut(strings.ToLower(rest[1]), "/")
	if kind != "ip" && kind != "name" {
		return nil
	}
	rs := completeRules(p)
	gs := sortedGroups(rs.Groups())
	var cs []cand
	if proto == "icmp" {
		for _, g := range gs {
			if g.Kind == egress.GroupAddr {
				cs = append(cs, cand{g.Name, groupDesc(g)})
			}
		}
		return append(cs, cand{"0.0.0.0/0", "every address"})
	}
	// Targets: each with its : (ports follow).
	for _, g := range gs {
		switch {
		case g.Kind == egress.GroupName && (kind == "name" || len(g.Exclude) == 0):
		case g.Kind == egress.GroupAddr && kind == "ip":
		default:
			continue
		}
		cs = append(cs, cand{g.Name + ":", groupDesc(g)})
	}
	if kind == "name" {
		cs = append(cs, cand{"*:", "any name"})
	} else {
		cs = append(cs, cand{"0.0.0.0/0:", "every address"})
	}
	return cs
}

// portCands are the candidates after the : of a target word cur.
func portCands(rs *egress.Rules, cur string) []cand {
	t, _, _ := strings.Cut(cur, ":")
	var cs []cand
	for _, g := range rs.Groups() {
		if g.Kind == egress.GroupPort {
			cs = append(cs, cand{t + ":" + g.Name, groupDesc(g)})
		}
	}
	for _, p := range []struct{ port, what string }{{"22", "ssh"}, {"80", "HTTP"}, {"443", "HTTPS"}, {"3306", "MySQL"}, {"5432", "PostgreSQL"}, {"6379", "Redis"}, {"8000-8100", "a range"}} {
		cs = append(cs, cand{t + ":" + p.port, p.what})
	}
	return cs
}

// groupCands are the candidates of filter groups gsub after rest (the
// group, the entry).
func groupCands(p *project.Project, gsub string, rest []string) []cand {
	var cs []cand
	if gsub == "show" && len(rest) == 0 {
		for _, g := range sortedGroups(completeRules(p).Groups()) {
			cs = append(cs, cand{g.Name, g.Kind.String() + ", " + groupDesc(g)})
		}
	}
	return cs
}
