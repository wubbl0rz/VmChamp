package main

// Shell completion for vmchamp filter, which depends on the project's rules
// and groups. The scripts call "vmchamp internal complete filter WORD..."
// (the last word is the one being completed) and get one "word<TAB>desc"
// line per candidate. Candidates ending in ":" (ports follow) or "/"
// (https://) take no trailing space.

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

var completeCommands = map[string]func(ctx context.Context, w io.Writer, words []string){
	"filter":   filterComplete,
	"machines": func(ctx context.Context, w io.Writer, words []string) { machinesComplete(ctx, w, words, false) },
	"scratch":  func(ctx context.Context, w io.Writer, words []string) { machinesComplete(ctx, w, words, true) },
	"features": featuresComplete,
	"help":     helpComplete,
	"self":     selfComplete,
	"setup":    setupComplete,
	"move":     moveComplete,
	"secret":   secretComplete,
	"mounts":   mountsComplete,
}

// machinesComplete completes the last of words as the value of -m (the
// static scripts ask it right after -m, --machine): machineValueCands.
func machinesComplete(ctx context.Context, w io.Writer, words []string, scratch bool) {
	cur := machineValueWord(words[len(words)-1])
	writeCands(w, machineValueCands(ctx, cur, words, scratch), cur)
}

// isMachineOpt reports whether a is -m or --machine (its value follows).
func isMachineOpt(a string) bool { return a == "-m" || a == "--machine" }

// machineValueWord is cur without a leading --machine= or -m=.
func machineValueWord(cur string) string {
	for _, p := range []string{"--machine=", "-m="} {
		if v, ok := strings.CutPrefix(cur, p); ok {
			return v
		}
	}
	return cur
}

// looksLikePath reports whether a word is a directory to vmchamp's -m: with
// a /, or starting with . or ~.
func looksLikePath(s string) bool {
	return strings.Contains(s, "/") || strings.HasPrefix(s, ".") || strings.HasPrefix(s, "~")
}

// machineValueCands are the candidates for -m's value cur: a path-like word
// is a directory (the shell's, pathCands); else the machine names not
// given with -m in words yet, or directories if no name fits. scratch:
// scratch machines only, never a directory.
func machineValueCands(ctx context.Context, cur string, words []string, scratch bool) []cand {
	if !scratch && looksLikePath(cur) {
		return pathCands(compDirs)
	}
	_, given := machineWords(words)
	cs := slices.DeleteFunc(machineCands(ctx, scratch), func(c cand) bool { return slices.Contains(given, c.word) })
	if !scratch && !slices.ContainsFunc(cs, func(c cand) bool { return strings.HasPrefix(c.word, cur) }) {
		return pathCands(compDirs)
	}
	return cs
}

// machineWords splits words (cur last) for a dynamic completion: the
// words without the -m options before cur, and the -m values given.
func machineWords(words []string) (rest, given []string) {
	prev := words[:len(words)-1]
	for i := 0; i < len(prev); i++ {
		switch a := prev[i]; {
		case isMachineOpt(a):
			if i+1 < len(prev) {
				given = append(given, prev[i+1])
			}
			i++
		case machineValueWord(a) != a:
			given = append(given, machineValueWord(a))
		default:
			rest = append(rest, a)
		}
	}
	return append(rest, words[len(words)-1]), given
}

// machineComplete is the start of a dynamic completion for a command with
// -m: done when cur is -m's value (its candidates are then written);
// else words without the -m options and the machine they give ("": the
// current directory's).
func machineComplete(ctx context.Context, w io.Writer, words []string) (rest []string, machine string, done bool) {
	cur := words[len(words)-1]
	if len(words) > 1 && isMachineOpt(words[len(words)-2]) || machineValueWord(cur) != cur {
		machinesComplete(ctx, w, words, false)
		return nil, "", true
	}
	rest, given := machineWords(words)
	if len(given) > 0 {
		machine = given[len(given)-1]
	}
	return rest, machine, false
}

// machineOptCand is the candidate for --machine among a command's options.
var machineOptCand = cand{"--machine", "the machine by name or directory, not this directory's"}

// runComplete is the hidden "vmchamp internal complete <command> WORD...".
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

type cand struct{ word, desc string }

// Path directives: instead of candidates, a single line of an empty word,
// a tab and "files" or "dirs" tells the script to let the shell complete
// files (and directories) or directories itself, as only the shell gets
// ~, quoting, hidden files and the / after a directory right. No
// candidate is ever empty, so the line is never one.
const (
	compFiles = "files"
	compDirs  = "dirs"
)

// pathCands are the candidates for a path directive (compFiles, compDirs).
func pathCands(kind string) []cand { return []cand{{"", kind}} }

// writeCands writes the candidates starting with cur, one "word<TAB>desc"
// line each; a path directive (pathCands) as it is.
func writeCands(w io.Writer, cs []cand, cur string) {
	for _, c := range cs {
		if c.word == "" {
			fmt.Fprintf(w, "\t%s\n", c.desc)
		} else if strings.HasPrefix(c.word, cur) {
			fmt.Fprintf(w, "%s\t%s\n", c.word, strings.NewReplacer("\t", " ", "\n", " ").Replace(c.desc))
		}
	}
}

// machineCands are the machine names as ls lists them, described by state,
// project directory (or scratch) and vm/container.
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

// featureCands are all features (built-in and the user's) with summaries.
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

var filterSubDescs = map[string]string{
	"add":     "add a rule",
	"blocked": "show what the rules refused",
	"groups":  "list the groups rules can use",
	"rm":      "remove a rule",
	"test":    "show which rule decides a connection",
}

var groupsSubDescs = map[string]string{
	"show": "show one group: entries, content, users",
}

var kindDescs = []cand{
	{"ip/tcp", "tcp by the destination address"},
	{"ip/udp", "udp by the destination address"},
	{"ip/icmp", "ping by the destination address"},
	{"name/https", "HTTPS by its TLS server name"},
	{"name/http", "plain HTTP by its Host"},
}

// filterFlagNames are the options of filter sub (or of groups gsub).
func filterFlagNames(sub, gsub string) []string {
	var names []string
	switch sub {
	case "":
		names = []string{"verbose", "machine"}
	case "add":
		names = []string{"top", "at", "note", "for", "verbose", "machine"}
	case "blocked":
		names = []string{"recent", "since", "kind", "follow", "clear", "yes", "machine"}
	case "groups":
		if gsub == "show" {
			names = []string{"verbose", "machine"}
		}
	case "rm":
		names = []string{"machine"}
	case "test":
		names = []string{"udp", "machine"}
	}
	return names
}

var filterSinceValues = []string{"10m", "1h", "24h"}

// filterFlagsOf is filterFlagNames with descriptions.
func filterFlagsOf(sub, gsub string) []cand {
	fl, _ := filterFlags()
	var cs []cand
	for _, n := range filterFlagNames(sub, gsub) {
		_, usage := flag.UnquoteUsage(fl.Lookup(n))
		if before, after, ok := strings.Cut(usage, ": "); ok && slices.Contains(filterSubs, strings.Fields(before)[0]) {
			usage = after // "add: as the first rule", "blocked: …"
		}
		if n == "verbose" {
			// Usage reads "filter, filter add: …; groups show: …": take sub's part.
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

// filterComplete writes the candidates for the last of words (the words
// after vmchamp filter).
func filterComplete(ctx context.Context, w io.Writer, words []string) {
	words, machine, done := machineComplete(ctx, w, words)
	if done {
		return
	}
	cur := words[len(words)-1]
	var pos []string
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
			// --at: before rule N, or after the last.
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
	if len(pos) == 0 {
		for _, s := range filterSubs {
			cs = append(cs, cand{s, filterSubDescs[s]})
		}
		return
	}
	rest := pos[1:]
	switch sub {
	case "rm":
		// Offer rule numbers only (tN for timed ones), as filter lists
		// them, though rm also takes the rule's text.
		if len(rest) == 0 {
			cs = ruleNumbers(completeProject(ctx, machine))
		}
	case "add":
		p := completeProject(ctx, machine)
		if len(rest) == 2 && strings.Contains(cur, ":") {
			cs = append(cs, portCands(completeRules(p), cur)...)
		} else {
			cs = append(cs, ruleCands(p, rest)...)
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
		cs = groupCands(completeProject(ctx, machine), gsub, rest)
	case "test":
		if len(rest) == 0 {
			cs = append(cs, cand{"https://", "a URL: tcp 443, its TLS server name"}, cand{"http://", "a URL: tcp 80, its HTTP Host"}, cand{"host:", "the host's 127.0.0.1 (@host): host:PORT"})
		}
	}
}

// isRuleRef reports whether s is a rule number (3) or a timed rule's (t1).
func isRuleRef(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n > 0 || egress.ParseTimedRef(s) > 0
}

// completeProject is machine's project ("": the current directory's), or
// nil.
func completeProject(ctx context.Context, machine string) *project.Project {
	p, err := target(ctx, machine)
	if err != nil {
		return nil
	}
	return p
}

func completeRules(p *project.Project) *egress.Rules {
	if p == nil {
		rs, _ := egress.Parse(nil, hostGroupSources(plan.Distros[0]))
		return rs
	}
	_, b, _ := readRulesFile(p)
	rs, _ := parseRules(p, b)
	return rs
}

func completeRulesFile(p *project.Project) (*egress.Rules, []string) {
	if p == nil {
		return completeRules(nil), nil
	}
	_, b, _ := readRulesFile(p)
	rs, _ := parseRules(p, b)
	return rs, strings.Split(string(b), "\n")
}

// ruleDesc is the rule's text with its line's # note, as filter lists it;
// timed rules also show the time left.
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

func ruleNumbers(p *project.Project) []cand {
	var cs []cand
	rs, lines := completeRulesFile(p)
	for _, r := range append(rs.List(), rs.Timed()...) {
		cs = append(cs, cand{r.Ref(), ruleDesc(r, lines)})
	}
	return cs
}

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

// ruleCands are the candidates for the next word of a rule (allow, kind,
// target) given rest.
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
	// Targets end in ":" since ports follow.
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

// groupCands are the candidates for filter groups gsub after rest (group,
// entry).
func groupCands(p *project.Project, gsub string, rest []string) []cand {
	var cs []cand
	if gsub == "show" && len(rest) == 0 {
		for _, g := range sortedGroups(completeRules(p).Groups()) {
			cs = append(cs, cand{g.Name, g.Kind.String() + ", " + groupDesc(g)})
		}
	}
	return cs
}
