package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/filtertui"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// vmchamp filter manages the rules of network mode filtered (<key>.rules).
// A running machine's netd rereads the file on each connection, so changes
// apply at once.

var filterSubs = []string{"add", "blocked", "groups", "rm", "test"}

// filterOpts are the options of filter's subcommands (add, blocked, test).
type filterOpts struct {
	top, recent, follow, clear  *bool
	yes                         *bool
	udp                         *bool
	verbose                     *bool
	at                          *int
	since                       *time.Duration
	kind, forDur, note, machine *string
}

func filterFlags() (*flag.FlagSet, filterOpts) {
	fl := newFlags("filter")
	var o filterOpts
	o.at = fl.Int("at", 0, "add: insert as rule `N`")
	o.clear = fl.Bool("clear", false, "blocked: empty the record; asks first")
	o.yes = fl.Bool("yes", false, "blocked: do not ask (--clear)")
	fl.BoolVar(o.yes, "y", false, "")
	o.follow = fl.Bool("follow", false, "blocked: show new blocks as they happen")
	o.kind = fl.String("kind", "", "blocked: show only refusals of `KIND`: dns, tcp, udp or icmp")
	o.recent = fl.Bool("recent", false, "blocked: sort by last seen, not by count")
	o.since = fl.Duration("since", 0, "blocked: show only targets seen in the last `DURATION`")
	o.top = fl.Bool("top", false, "add: insert as the first rule")
	o.note = fl.String("note", "", "add: add `TEXT` as a comment")
	o.forDur = fl.String("for", "", "add: remove the rule after `DURATION` (1m to 24h)")
	o.verbose = fl.Bool("verbose", false, "filter, filter add: list the shared hosts a rule opens; groups show: list every network, address and name")
	o.udp = fl.Bool("udp", false, "test: test a udp connection, not tcp")
	o.machine = machineFlag(fl)
	return fl, o
}

func filter(ctx context.Context, args []string) error {
	filterHelp(args)
	fl, o := filterFlags()
	sub := ""
	if len(args) > 0 && slices.Contains(filterSubs, args[0]) {
		sub, args = args[0], args[1:]
	}
	pos := parseInterspersed(fl, args)
	atSet := false
	fl.Visit(func(f *flag.Flag) { atSet = atSet || f.Name == "at" })
	if sub != "add" && (*o.top || atSet || *o.forDur != "" || *o.note != "") {
		commandError("filter", "--top, --at, --for and --note are options of filter add")
	}
	if strings.ContainsAny(*o.note, "\n\r") {
		commandError("filter", "--note: a note is one line")
	}
	var dur time.Duration
	if *o.forDur != "" {
		var err error
		if dur, err = parseNetworkFor(*o.forDur); err != nil {
			commandError("filter", "%v", err)
		}
		if *o.top || atSet {
			commandError("filter", "--for is a timed rule, before all the rules file's: no --top or --at with it")
		}
		if *o.note != "" {
			commandError("filter", "--for is a timed rule, not written into the rules file: it keeps no note (no --note with it)")
		}
	}
	if sub != "blocked" && (*o.recent || *o.follow || *o.clear || *o.since != 0 || *o.kind != "") {
		commandError("filter", "--recent, --since, --kind, --follow and --clear are options of filter blocked")
	}
	if *o.yes && (sub != "blocked" || !*o.clear) {
		commandError("filter", "--yes is an option of filter blocked --clear")
	}
	if !slices.Contains([]string{"", "add", "groups"}, sub) && *o.verbose {
		commandError("filter", "--verbose is an option of filter, filter add and filter groups show")
	}
	if sub != "test" && *o.udp {
		commandError("filter", "--udp is an option of filter test")
	}
	switch sub {
	case "blocked":
		return filterBlockedCmd(ctx, pos, o)
	case "groups":
		return filterGroupsCmd(ctx, pos, o)
	case "test":
		return filterTestCmd(ctx, pos, o)
	}
	rest := pos
	if w := filterOldMachine(sub, rest); w != "" {
		oldMachineArg(ctx, strings.TrimSpace("filter "+sub), w, rest[1:])
		if sub == "add" {
			// Maybe a rule with a misspelt word.
			if werr := ruleWordError(w, rest[1:]); werr != nil {
				return werr
			}
		}
	}
	switch {
	case sub == "":
		if len(rest) > 0 {
			commandError("filter", "unexpected arguments %q", rest)
		}
	case len(rest) == 0 && sub == "add" && !tuiTerminal():
		commandError("filter", "which rule? As in: vmchamp filter add allow name/https github.com:@https (in a terminal, filter add alone opens the filter view)")
	case len(rest) == 0 && sub == "add" && (*o.top || atSet || *o.note != "" || dur != 0):
		commandError("filter", "--top, --at, --note and --for need a rule")
	case sub == "add" && slices.ContainsFunc(rest, func(a string) bool { return strings.Contains(a, "#") }):
		commandError("filter", "%v", errNoteInRule)
	case len(rest) == 0 && sub == "add":
	case len(rest) == 0 && sub == "rm" && tuiTerminal():
	case len(rest) == 0:
		commandError("filter", "which rule? Its number (vmchamp filter; t1 for a timed one) or its text")
	case *o.top && atSet:
		commandError("filter", "--top or --at, not both")
	case atSet && *o.at < 1:
		commandError("filter", "--at %d: rules count from 1 (--top is the first, without --at the last)", *o.at)
	}
	p, err := target(ctx, *o.machine)
	if err != nil {
		return err
	}
	engine.SetLockOwner("filter " + p.Name)
	w := os.Stdout
	switch sub {
	case "add":
		if len(rest) == 0 {
			return filterTUI(ctx, p, filtertui.BlockedPane)
		}
		if dur != 0 {
			return timedAdd(p, w, strings.Join(rest, " "), dur, *o.verbose)
		}
		n := *o.at
		if *o.top {
			n = 1
		}
		return rulesAdd(p, w, strings.Join(rest, " "), *o.note, n, *o.verbose)
	case "rm":
		if len(rest) == 0 {
			return filterTUI(ctx, p, filtertui.RulesPane)
		}
		return rulesRm(p, w, strings.Join(rest, " "))
	}
	if !*o.verbose && tuiTerminal() {
		return filterTUI(ctx, p, filtertui.RulesPane)
	}
	return rulesList(ctx, p, w, *o.verbose)
}

// filterBlockedCmd: the argument is the search text.
func filterBlockedCmd(ctx context.Context, pos []string, o filterOpts) error {
	bo := blockedOpts{view: blocks.View{Recent: *o.recent, Since: *o.since, Kind: *o.kind}, follow: *o.follow, clear: *o.clear, yes: *o.yes}
	// The machine and the text, or with --clear any word: the machine the
	// old way.
	if len(pos) == 2 || bo.clear && len(pos) == 1 {
		oldMachineArg(ctx, "filter blocked", pos[0], pos[1:])
	}
	switch {
	case bo.view.Kind != "" && !slices.Contains(blocks.Kinds, bo.view.Kind):
		commandError("filter", "--kind %s: one of %s", bo.view.Kind, strings.Join(blocks.Kinds, ", "))
	case bo.view.Since < 0:
		commandError("filter", "--since %s: a time back from now, as 1h", bo.view.Since)
	case bo.clear && (bo.follow || len(pos) > 0):
		commandError("filter", "--clear takes only -m")
	case len(pos) > 1:
		commandError("filter", "unexpected arguments %q", pos[1:])
	}
	if len(pos) == 1 {
		bo.text = pos[0]
	}
	p, err := target(ctx, *o.machine)
	if err != nil {
		return err
	}
	blockedTextHint(os.Stderr, bo.text)
	return filterBlocked(ctx, p, os.Stdout, bo)
}

// blockedTextHint catches "filter blocked add ..." meant as "filter add".
func blockedTextHint(w io.Writer, text string) {
	if text != "blocked" && slices.Contains(filterSubs, text) {
		ui.Problem(w, ui.KindHint, fmt.Sprintf("showing blocks matching %q; meant the subcommand?", text), "vmchamp filter "+text)
	}
}

// filterOldMachine is the first of args if it may be the machine given the
// old way, without -m: the list takes no argument, and a rule (add, or rm
// with more words) starts with a rule word.
func filterOldMachine(sub string, args []string) string {
	if len(args) == 0 {
		return ""
	}
	switch sub {
	case "":
		return args[0]
	case "add":
		// A quoted rule in one argument also starts with its rule word.
		if f := strings.Fields(args[0]); len(f) == 0 || !isRuleWord(f[0]) {
			return args[0]
		}
	case "rm":
		if !isRuleRef(args[0]) && !isRuleWord(args[0]) && len(args) > 1 {
			return args[0]
		}
	}
	return ""
}

// ruleWordError returns an error if w (no machine, no rule word) looks like
// a typo for a rule: rest starts with a kind/proto, or w is a group word.
func ruleWordError(w string, rest []string) error {
	lw := strings.ToLower(w)
	switch {
	case lw == "group" || lw == "include" || lw == "exclude":
		return fmt.Errorf("%s: groups are made in the filter view: vmchamp filter groups (in a terminal)", w)
	case len(rest) > 0 && (strings.HasPrefix(strings.ToLower(rest[0]), "ip/") || strings.HasPrefix(strings.ToLower(rest[0]), "name/")):
		return fmt.Errorf("%s: want allow or deny, as vmchamp filter add allow %s", w, strings.Join(rest, " "))
	}
	return nil
}

func isRuleWord(s string) bool {
	s = strings.ToLower(s)
	return s == "allow" || s == "deny"
}

// readRulesFile returns p's rules file and its content (nil if missing).
func readRulesFile(p *project.Project) (string, []byte, error) {
	path, err := p.SafeRulesFile()
	if err != nil {
		return "", nil, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return path, nil, nil
	}
	return path, b, err
}

// rulesList prints p's rules numbered as add --at and rm take them, then
// what is wrong with them and whether p's network mode uses them.
func rulesList(ctx context.Context, p *project.Project, w io.Writer, verbose bool) error {
	path, b, err := readRulesFile(p)
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	fmt.Fprintln(w, reportHead(p, "network rules", tildeHome(path, home)))
	rs, errs := parseRules(p, b)
	list := rs.List()
	lines := strings.Split(string(b), "\n")
	width, textWidth := len(strconv.Itoa(len(list))), 0
	for _, r := range list {
		textWidth = max(textWidth, len(r.Text))
	}
	for _, t := range projectTimed(p) {
		textWidth = max(textWidth, len(t.Text))
	}
	textWidth = min(textWidth, 44)
	for _, r := range list {
		line := fmt.Sprintf("  %*d  %-*s  %s", width, r.Num, textWidth, r.Text, ui.Dim(ruleWords(rs, r)))
		if _, c, ok := strings.Cut(lines[r.Line-1], "#"); ok && strings.TrimSpace(c) != "" {
			line += "  " + ui.Dim("# "+strings.TrimSpace(c))
		}
		fmt.Fprintln(w, line)
	}
	timedList(p, w, rs, textWidth)
	if used := usedGroups(rs); len(used) > 0 {
		fmt.Fprintln(w, ui.Dim("  groups used: "+strings.Join(used, ", ")))
	}
	w = ui.Problems(w)
	warnRuleErrors(ctx, p, w, errs, "vmchamp filter")
	if len(list) == 0 {
		d := distroGroup(projectDistro(p))
		what := "no rules yet"
		if projectNetwork(p) == engine.NetFiltered {
			what += ": nothing is reachable"
		}
		ui.Problem(w, ui.KindHint, what+"; the package manager's group is @"+d, addCommand("", "allow name/http @"+d+":@http", ""))
		ui.Fix(w, addCommand("", "allow name/https @"+d+":@https", ""))
	}
	rulesInfo(rs, w, 0, verbose)
	for _, s := range featureSuggestionsMissing(p, rs) {
		ui.Problem(w, ui.KindHint, s[0], s[1])
	}
	modeHint(p, w)
	return nil
}

// usedGroups are the groups rs's rules use, with origin: "@debian (vmchamp)".
func usedGroups(rs *egress.Rules) []string {
	var names []string
	for _, r := range append(rs.List(), rs.Timed()...) {
		for _, n := range []string{r.Target, r.Ports} {
			if strings.HasPrefix(n, "@") && !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		g, _, ok := rs.Group(n)
		switch {
		case !ok:
			out = append(out, n+" (defined nowhere)")
		case g.Origin == egress.OriginShipped && g.Kind == egress.GroupPort:
			// Already shown with each rule.
		default:
			out = append(out, fmt.Sprintf("%s (%s)", n, originWords(g)))
		}
	}
	return out
}

func sharedHostHint(w io.Writer, s egress.SharedHost, verbose bool) {
	fix := ""
	if s.Unnamed() && !verbose {
		fix = "vmchamp filter --verbose · shows them"
	}
	ui.Problem(w, ui.KindHint, s.String(), fix)
	if verbose {
		for _, l := range s.Lines() {
			fmt.Fprintln(w, "      "+ui.Safe(l))
		}
	}
}

// rulesInfo prints warnings for rs beyond parse errors; only limits them
// to one rule (Num; 0: all).
func rulesInfo(rs *egress.Rules, w io.Writer, only int, verbose bool) {
	for _, s := range rs.Shadowed() {
		if only == 0 || s.Rule.Num == only || s.By.Num == only {
			ui.Warn(w, "%s", s)
		}
	}
	for _, r := range rs.List() {
		if only != 0 && r.Num != only {
			continue
		}
		// Groups files with errors are reported with their errors.
		if b := r.Broken(); b != "" && b != egress.BrokenByErrors {
			does := "as an allow it matches nothing"
			if !r.Allow {
				does = "as a deny it takes every " + r.Kind.String() + "/" + r.Proto.String() + " connection on its ports"
			}
			ui.Warn(w, "rule %d (%s): %s; %s", r.Num, r.Text, b, does)
		}
	}
	for _, r := range rs.ResolverRules() {
		if only == 0 || r.Num == only {
			ui.Warn(w, "%s", resolverWarning(r))
		}
	}
	for _, s := range rs.SharedHosts() {
		if only == 0 || s.Rule.Num == only {
			sharedHostHint(w, s, verbose)
		}
	}
	if only == 0 {
		for _, d := range rs.Duplicates() {
			ui.Warn(w, "%s", d)
		}
	}
	hiddenInfo(rs, w, only)
}

// hiddenInfo warns where a user group hides one of vmchamp's; only limits
// it to one rule (Num; 0: all).
func hiddenInfo(rs *egress.Rules, w io.Writer, only int) {
	for _, h := range hiddenWarnings(rs, only) {
		ui.Warn(w, "%s", h)
	}
}

func hiddenWarnings(rs *egress.Rules, only int) []string {
	var out []string
	for _, h := range rs.Hidden() {
		if only == 0 || slices.ContainsFunc(rs.List(), func(r egress.Rule) bool {
			return r.Num == only && (r.Target == h.By.Name || r.Ports == h.By.Name)
		}) {
			out = append(out, h.String())
		}
	}
	return out
}

// hiddenTakes warns, once each, where a hidden vmchamp group would match
// the target of qs but the user's group of that name does not.
func hiddenTakes(rs *egress.Rules, lan []netip.Prefix, qs ...egress.Query) []string {
	var out []string
	for _, q := range qs {
		for _, t := range rs.HiddenTakes(q, lan) {
			if s := t.String(); !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	return out
}

// featureSuggestionsMissing are hints (what, command) for rules p's features
// suggest that rs lacks; nothing is added automatically.
func featureSuggestionsMissing(p *project.Project, rs *egress.Rules) [][2]string {
	s := projectSettings(p)
	if s == nil {
		return nil
	}
	have := map[string]bool{}
	for _, r := range rs.List() {
		have[r.Text] = true
	}
	var out [][2]string
	for _, sug := range guest.Suggestions(hostCatalog(), s.FeatureNames()) {
		if r, err := rs.ParseLine(sug.Rule); err == nil && have[r.Text] {
			continue
		}
		out = append(out, [2]string{sug.From + " suggests a rule", addCommand("", sug.Rule, suggestionNote(sug))})
	}
	return out
}

func resolverWarning(r egress.Rule) string {
	return fmt.Sprintf("rule %d (%s) opens an outside resolver: what it answers opens no address, but DNS to it is a way out past the rules (a DNS tunnel)", r.Num, r.Text)
}

// modeHint warns that p's rules are unused unless its network mode is
// filtered.
func modeHint(p *project.Project, w io.Writer) {
	if !hasSettings(p) {
		ui.Problem(w, ui.KindHint, "the rules are used only in network mode filtered, and "+p.Name+" has no settings yet", setupCommand(p))
		return
	}
	if network := projectNetwork(p); network != "" && network != engine.NetFiltered {
		ui.Problem(w, ui.KindHint, "the rules are used only in network mode filtered, "+p.Name+" is in "+network, setupCommand(p))
	}
}

func hasSettings(p *project.Project) bool {
	path, err := p.SettingsFile()
	return err == nil && project.IsFile(path)
}

// reportHead is the head line of a network report: "NAME  what · mode · path".
func reportHead(p *project.Project, what, path string) string {
	mode := ui.Dim("no settings yet")
	if hasSettings(p) {
		mode = ui.Dim("settings unreadable")
		if m := projectNetwork(p); m != "" {
			mode = ui.Mode(m, ui.Color())
		}
	}
	return ui.Bold(p.Name) + "  " + what + " " + ui.Dim("·") + " " + mode + ui.Aside(path)
}

// addRule inserts line as rule number at (0: after the last line); other
// lines stay untouched.
func addRule(data []byte, line string, at int, srcs []egress.GroupSource) ([]byte, error) {
	rs, _ := egress.Parse(data, srcs)
	list := rs.List()
	if at > len(list)+1 {
		return nil, fmt.Errorf("--at %d: there %s %d %s, so at most %d", at, map[bool]string{true: "is", false: "are"}[len(list) == 1], len(list), plural(len(list), "rule"), len(list)+1)
	}
	if at == 0 || at == len(list)+1 {
		s := string(data)
		if s != "" && !strings.HasSuffix(s, "\n") {
			s += "\n"
		}
		if endsInGroup(s) {
			s += "\n" // the rule ends the group anyway; a blank line shows it
		}
		return []byte(s + line + "\n"), nil
	}
	lines := strings.Split(string(data), "\n")
	i := list[at-1].Line - 1
	lines = slices.Insert(lines, i, line)
	return []byte(strings.Join(lines, "\n")), nil
}

// endsInGroup tells whether the last line of s belongs to a group block.
func endsInGroup(s string) bool {
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	last, _, _ := strings.Cut(lines[len(lines)-1], "#")
	w, _, _ := strings.Cut(strings.TrimSpace(strings.ToLower(last)), " ")
	return w == "group" || w == "include" || w == "exclude"
}

// removeRules drops the lines of rules nums; other lines stay untouched.
func removeRules(data []byte, nums []int, srcs []egress.GroupSource) []byte {
	rs, _ := egress.Parse(data, srcs)
	drop := map[int]bool{}
	for _, r := range rs.List() {
		if slices.Contains(nums, r.Num) {
			drop[r.Line-1] = true
		}
	}
	var keep []string
	for i, l := range strings.Split(string(data), "\n") {
		if !drop[i] {
			keep = append(keep, l)
		}
	}
	return []byte(strings.Join(keep, "\n"))
}

// writeRules replaces the file atomically (rename, following a symlink) so
// netd never reads half of it.
func writeRules(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

var errNoteInRule = errors.New(`a note goes in --note: vmchamp filter add --note "…" <rule>`)

// addCommand is a copyable "vmchamp filter add" line: no # in it, words
// quoted only where the shell would change them ('*.example.com:@https').
func addCommand(opts, rule, note string) string {
	s := "vmchamp filter add " + opts
	if note != "" {
		s += "--note " + noteWord(note) + " "
	}
	words := strings.Fields(rule)
	for i, f := range words {
		words[i] = shq.Word(f)
	}
	return s + strings.Join(words, " ")
}

// noteWord quotes note for a shell: double quotes where safe, else single.
func noteWord(note string) string {
	if strings.ContainsAny(note, "\"$`\\!") {
		return shq.Quote(note)
	}
	return `"` + note + `"`
}

// rulesAdd adds rule as number at (0: last), seeding the file from
// egress.Template if empty. It refuses unreadable and duplicate rules and
// warns about shadowed rules, missing name checks and outside resolvers.
func rulesAdd(p *project.Project, w io.Writer, rule, note string, at int, verbose bool) error {
	if strings.ContainsAny(rule+note, "\n\r") {
		return errors.New("a rule is one line")
	}
	if strings.Contains(rule, "#") {
		return errNoteInRule
	}
	text, comment := rule, note
	path, b, err := readRulesFile(p)
	if err != nil {
		return err
	}
	if b == nil {
		b = []byte(rulesTemplate(p))
	}
	srcs := ruleSources(p)
	old, _ := egress.Parse(b, srcs)
	r, err := old.ParseLine(text)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(text), err)
	}
	if i := slices.IndexFunc(old.List(), func(o egress.Rule) bool { return o.Text == r.Text }); i >= 0 {
		return fmt.Errorf("%s is there already: rule %d (vmchamp filter)", r.Text, i+1)
	}
	line := r.Text
	if c := strings.TrimSpace(comment); c != "" {
		line += "  # " + c
	}
	nb, err := addRule(b, line, at, srcs)
	if err != nil {
		return err
	}
	if err := writeRules(path, nb); err != nil {
		return err
	}
	rs, _ := egress.Parse(nb, srcs)
	num := cmp.Or(at, rs.Len())
	added := rs.List()[num-1]
	fmt.Fprintf(w, "added rule %d: %s%s\n", num, r.Text, ui.Aside(ruleWords(rs, added)))
	rulesInfo(rs, w, num, verbose)
	wildcardHint(w, added)
	for _, s := range rs.Shadowed() {
		if s.Rule.Num == num && s.By.Num < num && !s.Redundant() {
			ui.Problem(w, ui.KindHint, fmt.Sprintf("put it above rule %d", s.By.Num), fmt.Sprintf("vmchamp filter rm %d && %s", num, addCommand(fmt.Sprintf("--at %d ", s.By.Num), r.Text, note)))
		}
	}
	modeHint(p, w)
	return nil
}

// wildcardHint warns that allowing *.example.com lets the machine leak data
// to that domain's name servers via lookups of made-up names under it.
func wildcardHint(w io.Writer, r egress.Rule) {
	if d, ok := strings.CutPrefix(r.Target, "*."); ok && r.Allow && r.Kind == egress.KindName {
		ui.Hint(w, "%s lets the machine send data to %s's name servers through DNS lookups: keep the names narrow", r.Target, d)
	}
}

// rulesRm removes a rule by number or text (all rules with that text);
// timed rules go by name (t1) or text via timedRm.
func rulesRm(p *project.Project, w io.Writer, arg string) error {
	if n := egress.ParseTimedRef(arg); n > 0 {
		ok, err := timedRm(p, w, []int{n}, "")
		if err == nil && !ok {
			k := len(projectTimed(p))
			err = fmt.Errorf("no timed rule %s: there %s %d (vmchamp filter)", strings.ToLower(arg), map[bool]string{true: "is", false: "are"}[k == 1], k)
		}
		return err
	}
	path, b, err := readRulesFile(p)
	if err != nil {
		return err
	}
	srcs := ruleSources(p)
	rs, _ := egress.Parse(b, srcs)
	list := rs.List()
	var nums []int
	if n, err := strconv.Atoi(arg); err == nil {
		if n < 1 || n > len(list) {
			return fmt.Errorf("no rule %d: there %s %d (vmchamp filter)", n, map[bool]string{true: "is", false: "are"}[len(list) == 1], len(list))
		}
		nums = []int{n}
	} else {
		text, _, _ := strings.Cut(arg, "#")
		want := strings.Join(strings.Fields(strings.ToLower(text)), " ")
		if r, err := rs.ParseLine(text); err == nil {
			want = r.Text
		}
		for _, r := range list {
			if r.Text == want {
				nums = append(nums, r.Num)
			}
		}
		timed, err := timedRm(p, w, nil, want)
		if err != nil {
			return err
		}
		switch {
		case len(nums) == 0 && timed:
			return nil
		case len(nums) == 0:
			return fmt.Errorf("no rule %s (vmchamp filter)", want)
		}
	}
	if err := writeRules(path, removeRules(b, nums, srcs)); err != nil {
		return err
	}
	for _, n := range nums {
		fmt.Fprintf(w, "removed rule %d: %s\n", n, list[n-1].Text)
	}
	if rs.Len() == len(nums) {
		ui.Hint(w, "no rules left: nothing is reachable")
	}
	return nil
}

func runEditor(ctx context.Context, path string) error {
	editor := cmp.Or(os.Getenv("VISUAL"), os.Getenv("EDITOR"), "vi")
	// Through sh, like git: $EDITOR may carry arguments ("code -w").
	cmd := exec.CommandContext(ctx, "sh", "-c", editor+` "$1"`, "sh", path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", editor, path, err)
	}
	return nil
}
