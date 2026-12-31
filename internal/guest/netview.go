package guest

// vmchamp-info filter: read-only views of the network rules in the machine.
// The host computes them and hands them over the bridge as JSON, without the
// rules file's comments.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// NetRules is the rules as the host has them, in words, with their groups
// and problems.
type NetRules struct {
	// Network is the project's network mode: the rules count only in
	// filtered.
	Network  string     `json:"network,omitempty"`
	Rules    []NetRule  `json:"rules"`
	Groups   []NetGroup `json:"groups,omitempty"`
	Warnings []string   `json:"warnings,omitempty"`
}

// NetRule is a rule: its number, its text (normalised, no comment) and
// what it does in words.
type NetRule struct {
	Num   int    `json:"num"`
	Text  string `json:"text"`
	Words string `json:"words,omitempty"`
}

// Label is "rule 3".
func (r *NetRule) Label() string { return fmt.Sprintf("rule %d", r.Num) }

// RulesCount is "4 rules".
func (r *NetRules) RulesCount() string { return rulesCount(len(r.Rules)) }

// NetGroup is a group a rule uses: kind, where it comes from, what it
// holds in short.
type NetGroup struct {
	Name    string `json:"name"`
	Kind    string `json:"kind,omitempty"`
	Origin  string `json:"origin,omitempty"`
	Content string `json:"content,omitempty"`
}

// NetTest is vmchamp-info filter test's answer: which rule decides a
// connection to Target, one answer per case if it depends on the traffic.
type NetTest struct {
	Target   string      `json:"target"`
	Query    string      `json:"query"` // the connection in words
	Allowed  bool        `json:"allowed"`
	Depends  bool        `json:"depends,omitempty"` // an answer depends on the address (NetAnswer.ByAddress)
	Answers  []NetAnswer `json:"answers"`
	Warnings []string    `json:"warnings,omitempty"`
	Network  string      `json:"network,omitempty"`
}

// NetOutcome is what the rules decide: allowed or denied, by which rule (nil:
// none allows it).
type NetOutcome struct {
	Allowed bool     `json:"allowed"`
	Rule    *NetRule `json:"rule,omitempty"`
	Entry   string   `json:"entry,omitempty"`  // the group entry that took it
	Broken  string   `json:"broken,omitempty"` // the deciding rule's group cannot be used
}

// NetAnswer is one answer, and if not allowed the rule to ask for.
type NetAnswer struct {
	Carries string `json:"carries,omitempty"` // "as HTTPS (...)" if the answers differ by it
	NetOutcome
	// ByAddress: the answer depends on the address the name resolves to:
	// the outcomes there are, the one without a rule last.
	ByAddress []NetOutcome `json:"by_address,omitempty"`
	Unless    string       `json:"unless,omitempty"`   // allowed, but not then
	Refused   string       `json:"refused,omitempty"`  // denied whatever the rules say: why
	Excluded  []string     `json:"excluded,omitempty"` // rules an exclude kept from taking it
	NoDNS     bool         `json:"no_dns,omitempty"`   // netd's DNS does not answer for the name
	Ask       string       `json:"ask,omitempty"`      // the rule that would allow it
	Group     string       `json:"group,omitempty"`    // a group the name is in
	AskGroup  string       `json:"ask_group,omitempty"`
	Above     int          `json:"above,omitempty"` // add the rule above this deny rule
}

// NetBlocked is what netd refused recently, by the record on the host.
type NetBlocked struct {
	Network  string     `json:"network,omitempty"`
	Live     bool       `json:"live"` // from the running netd, else the saved record
	Targets  []NetBlock `json:"targets"`
	More     int        `json:"more,omitempty"` // targets left out
	Warnings []string   `json:"warnings,omitempty"`
}

// NetBlock is one refused target, with the rule to ask for.
type NetBlock struct {
	Target    string    `json:"target"`
	Kinds     []string  `json:"kinds"`
	Count     int       `json:"count"`
	Last      time.Time `json:"last"`
	Ask       string    `json:"ask,omitempty"`
	Names     int       `json:"names,omitempty"` // an offer of a wildcard of this many names
	Group     string    `json:"group,omitempty"`
	AskGroup  string    `json:"ask_group,omitempty"`
	DeniedBy  *NetRule  `json:"denied_by,omitempty"`
	AllowedBy *NetRule  `json:"allowed_by,omitempty"` // allowed by now
}

// ErrNoBridge: the host's bridge (started by vmchamp start) is not there.
var ErrNoBridge = errors.New("no live data: not connected to the host; run vmchamp start there")

// AskFilter fills in's Filter (network filtered) and, with blocked, its
// Blocked from the host; FilterError says why not.
func AskFilter(in *Info, blocked bool) {
	if in.Network.Mode != "filtered" {
		return
	}
	var r NetRules
	if err := askNet(bridgeNetRules, "", "", &r); err != nil {
		in.FilterError = err.Error()
		return
	}
	in.Filter = &r
	if blocked {
		var b NetBlocked
		if err := askNet(bridgeNetBlocked, "", "", &b); err == nil {
			in.Blocked = &b
		}
	}
}

// The net requests (bridge.NetRules, ...).
const (
	bridgeNetRules   = bridge.NetRules
	bridgeNetBlocked = bridge.NetBlocked
	bridgeNetTest    = bridge.NetTest
)

// InfoFilter is vmchamp-info filter; it returns the exit code: 0, 1 (test:
// denied), 2 (no answer or misuse, the error on ew).
func InfoFilter(w, ew io.Writer, args []string) int {
	for i, a := range args {
		if a == "ask" {
			return infoFilterAsk(w, ew, append(slices.Clone(args[:i]), args[i+1:]...))
		}
		if !strings.HasPrefix(a, "-") {
			break
		}
	}
	var pos []string
	asJSON, udp, verbose := false, false, false
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "--udp":
			udp = true
		case "-v", "--verbose":
			verbose = true
		case "-h", "--help":
			fmt.Fprintln(w, FilterUsage)
			return 0
		default:
			if strings.HasPrefix(a, "-") {
				fmt.Fprintf(ew, "error: unknown option %s\n  vmchamp-info filter --help\n", a)
				return 2
			}
			pos = append(pos, a)
		}
	}
	fail := func(err error) int {
		fmt.Fprintf(ew, "error: %v\n", err)
		return 2
	}
	usage := func(msg string) int {
		fmt.Fprintf(ew, "error: %s\n  vmchamp-info filter --help\n", msg)
		return 2
	}
	enc := func(v any) int {
		e := json.NewEncoder(w)
		e.SetIndent("", "  ")
		if err := e.Encode(v); err != nil {
			return fail(err)
		}
		return 0
	}
	sub := ""
	if len(pos) > 0 {
		sub, pos = pos[0], pos[1:]
	}
	if udp && sub != "test" {
		return usage("--udp works only with filter test")
	}
	if verbose && sub != "test" && sub != "blocked" {
		return usage("-v works only with filter test and filter blocked")
	}
	switch sub {
	case "":
		var r NetRules
		if err := askNet(bridgeNetRules, "", "", &r); err != nil {
			return fail(err)
		}
		if asJSON {
			return enc(&r)
		}
		if err := WriteNetRules(w, &r); err != nil {
			return fail(err)
		}
		return 0
	case "blocked":
		if len(pos) > 0 {
			return usage("blocked takes no arguments")
		}
		var b NetBlocked
		if err := askNet(bridgeNetBlocked, "", "", &b); err != nil {
			return fail(err)
		}
		if asJSON {
			return enc(&b)
		}
		if err := WriteNetBlocked(w, &b, now(), verbose); err != nil {
			return fail(err)
		}
		return 0
	case "test":
		if len(pos) != 1 {
			return usage("filter test wants one target, as in: vmchamp-info filter test https://pypi.org")
		}
		if err := bridge.CheckTarget(pos[0]); err != nil {
			return fail(fmt.Errorf("%s: %v", pos[0], err))
		}
		proto := "tcp"
		if udp {
			proto = "udp"
		}
		var t NetTest
		if err := askNet(bridgeNetTest, proto, pos[0], &t); err != nil {
			return fail(err)
		}
		code := 0
		switch {
		case t.Allowed:
		case t.Depends:
			code = 2 // on the address, which nobody looked up
		default:
			code = 1
		}
		if asJSON {
			if c := enc(&t); c != 0 {
				return c
			}
			return code
		}
		if err := WriteNetTest(w, &t, verbose); err != nil {
			return fail(err)
		}
		return code
	}
	return usage(sub + ": unknown view; want test, blocked or ask")
}

// askNet asks the host's bridge for a net view (bridge.NetRules, ...)
// and decodes its JSON into v; a var for tests.
var askNet = func(what, proto, target string, v any) error {
	text, err := askBridge(what, proto, target)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(text), v); err != nil {
		return fmt.Errorf("cannot read the host's answer: %v", err)
	}
	return nil
}

// FilterUsage is vmchamp-info filter's usage.
const FilterUsage = `usage: vmchamp-info filter [--json]
       vmchamp-info filter test [--udp] [-v] [--json] <target>
       vmchamp-info filter blocked [-v] [--json]
       vmchamp-info filter ask <rule> --why <text> [--wait [d]] [--json]
Read-only views of the network rules (network mode filtered), from the
host: they change only there (vmchamp filter).
  filter          the rules in words, the groups they use, what is wrong
  filter test     which rule decides a connection to <target> (a URL,
                  a name, name:port, address:port, host:port; --udp),
                  and the rule to ask for when denied; exit 0 allowed,
                  1 denied, 2 not known or depends on the address
  filter blocked  what was refused lately, with the rule to ask for
  filter ask      ask the user for a rule: vmchamp-info filter ask --help
  -v              test, blocked: also each rule as the command to paste
                  on the host, alone on its line`

// WriteNetRules writes r as vmchamp-info filter shows it.
func WriteNetRules(w io.Writer, r *NetRules) error {
	var b strings.Builder
	fmt.Fprintf(&b, "network rules · %d · change them on the host: vmchamp filter\n", len(r.Rules))
	width := 0
	for _, x := range r.Rules {
		width = max(width, len(x.Text))
	}
	width = min(width, 44)
	nw := len(fmt.Sprint(len(r.Rules)))
	for _, x := range r.Rules {
		fmt.Fprintf(&b, "  %*d  %-*s  %s\n", nw, x.Num, width, x.Text, x.Words)
	}
	if len(r.Rules) == 0 {
		b.WriteString("  none: nothing is reachable\n")
	}
	if len(r.Groups) > 0 {
		b.WriteString("groups used\n")
		gw := 0
		for _, g := range r.Groups {
			gw = max(gw, len(g.Name))
		}
		for _, g := range r.Groups {
			fmt.Fprintf(&b, "  %-*s  %s\n", gw, g.Name, strings.Join(nonEmpty(g.Kind, g.Origin, g.Content), " · "))
		}
	}
	b.WriteString("which rule decides: vmchamp-info filter test <target>; refused lately: vmchamp-info filter blocked\n")
	writeNetWarnings(&b, r.Warnings, r.Network)
	_, err := io.WriteString(w, b.String())
	return err
}

// WriteNetTest writes t as vmchamp-info filter test shows it; verbose
// (-v) adds the rules to ask for as host commands.
func WriteNetTest(w io.Writer, t *NetTest, verbose bool) error {
	var b strings.Builder
	if len(t.Answers) == 1 {
		fmt.Fprintf(&b, "%s: %s\n", t.Target, t.Query)
		writeNetAnswer(&b, t.Answers[0], "    ")
	} else {
		fmt.Fprintf(&b, "%s: %s, the answer depends on what it carries:\n", t.Target, t.Query)
		for _, a := range t.Answers {
			fmt.Fprintf(&b, "  %s:\n", a.Carries)
			writeNetAnswer(&b, a, "      ")
		}
	}
	if verbose {
		seen := map[string]bool{}
		for _, a := range t.Answers {
			if a.Ask != "" && !seen[a.Ask] {
				seen[a.Ask] = true
				writeHostAdds(&b, "on the host:", a.Ask, a.Group, a.AskGroup, a.Above)
			}
		}
	}
	writeNetWarnings(&b, t.Warnings, t.Network)
	_, err := io.WriteString(w, b.String())
	return err
}

// writeNetWarnings writes a view's warnings, last: the host's, then one
// if the machine is not in network mode filtered.
func writeNetWarnings(b *strings.Builder, warnings []string, network string) {
	for _, s := range warnings {
		ui.Warn(b, "%s", s)
	}
	if network != "" && network != "filtered" {
		ui.Warn(b, "network mode is %s; these rules apply only in mode filtered", network)
	}
}

func writeNetAnswer(b *strings.Builder, a NetAnswer, in string) {
	head := in[2:]
	for _, x := range a.Excluded {
		fmt.Fprintf(b, "%s%s\n", in, x)
	}
	switch {
	case a.Refused != "":
		fmt.Fprintf(b, "%sdenied: %s\n", head, a.Refused)
	case len(a.ByAddress) > 0:
		fmt.Fprintf(b, "%sdepends on the address the name resolves to, which is not looked up:\n", head)
		for _, o := range a.ByAddress {
			writeNetOutcome(b, o, in, " at any other address")
		}
	default:
		writeNetOutcome(b, a.NetOutcome, head, "")
	}
	if a.Unless != "" {
		fmt.Fprintf(b, "%s%s\n", in, a.Unless)
	}
	if a.NoDNS {
		fmt.Fprintf(b, "%sthe machine DNS does not resolve that name either: no allow rule mentions it\n", in)
	}
	if a.Ask != "" {
		fmt.Fprintf(b, "%sask for: %s%s\n", in, a.Ask, askNotes(a.Group, a.AskGroup, a.Above))
	}
}

// writeNetOutcome writes o indented by head, its details by two more; where
// goes with a denial by no rule.
func writeNetOutcome(b *strings.Builder, o NetOutcome, head, where string) {
	in := head + "  "
	switch {
	case o.Rule == nil:
		fmt.Fprintf(b, "%sdenied%s: no rule allows it\n", head, where)
	case o.Allowed:
		fmt.Fprintf(b, "%sallowed by rule %d: %s · %s\n", head, o.Rule.Num, o.Rule.Text, o.Rule.Words)
	default:
		fmt.Fprintf(b, "%sdenied by rule %d: %s · %s\n", head, o.Rule.Num, o.Rule.Text, o.Rule.Words)
	}
	if o.Broken != "" {
		fmt.Fprintf(b, "%sits group cannot be used (%s): as a deny it takes everything on its ports\n", in, o.Broken)
	}
	if o.Entry != "" {
		fmt.Fprintf(b, "%sby %s\n", in, o.Entry)
	}
}

// askNotes is what goes with a rule to ask for: the group's rule, and
// where it must go.
func askNotes(group, askGroup string, above int) string {
	s := ""
	if askGroup != "" {
		s += " (or the group " + group + ": " + askGroup + ")"
	}
	if above != 0 {
		s += fmt.Sprintf(" (above rule %d, which denies it)", above)
	}
	return s
}

// WriteNetBlocked writes bl as vmchamp-info filter blocked shows it;
// verbose (-v) adds the rules to ask for as host commands.
func WriteNetBlocked(w io.Writer, bl *NetBlocked, now time.Time, verbose bool) error {
	var b strings.Builder
	src := "live"
	if !bl.Live {
		src = "from the record saved on the host"
	}
	fmt.Fprintf(&b, "blocked lately · %s\n", src)
	if len(bl.Targets) == 0 {
		b.WriteString("  nothing blocked yet\n")
	}
	var rows [][]string
	for _, t := range bl.Targets {
		tgt := t.Target
		if t.Group != "" {
			tgt += " (in " + t.Group + ")"
		}
		rows = append(rows, []string{tgt, fmt.Sprint(t.Count), ui.AgoAt(t.Last, now), strings.Join(t.Kinds, ","), blockAsk(t)})
	}
	if len(bl.Targets) > 0 {
		ui.Table(&b, []string{"target", "count", "last seen", "kind", "ask for"}, rows, 1)
	}
	if bl.More > 0 {
		fmt.Fprintf(&b, "  … %d more\n", bl.More)
	}
	if verbose {
		for _, t := range bl.Targets {
			if t.Ask != "" && t.AllowedBy == nil {
				above := 0
				if t.DeniedBy != nil {
					above = t.DeniedBy.Num
				}
				writeHostAdds(&b, t.Target+", on the host:", t.Ask, t.Group, t.AskGroup, above)
			}
		}
	}
	if len(bl.Targets) > 0 {
		b.WriteString("ask the user for the rule you need (not \"internet\"): vmchamp-info filter ask \"<rule>\" --why <text>\n")
	}
	writeNetWarnings(&b, bl.Warnings, bl.Network)
	_, err := io.WriteString(w, b.String())
	return err
}

// writeHostAdds writes rule (and its group's, askGroup) as the host command
// that adds it, each alone on its line with nothing in front, so a
// triple-click copies exactly the command; the label goes on the line above.
func writeHostAdds(b *strings.Builder, label, rule, group, askGroup string, above int) {
	name := machineName()
	fmt.Fprintf(b, "%s\n%s\n", label, HostAddCommand(name, rule, above))
	if askGroup != "" {
		fmt.Fprintf(b, "or the group %s:\n%s\n", group, HostAddCommand(name, askGroup, above))
	}
}

// machineName is the project's name as the host knows it (InfoFile), ""
// if not recorded; a var for tests.
var machineName = func() string { return readKV(path(InfoFile))[InfoName] }

// HostAddCommand is the host command that adds rule to machine's rules (-m;
// none if machine is ""), above rule above (0: last): vmchamp filter add -m
// myapp "allow name/https pypi.org:@https". A rule with a character the shell
// takes in double quotes is quoted in single quotes: the text comes from
// names the machine looked up.
func HostAddCommand(machine, rule string, above int) string {
	q := `"` + rule + `"`
	if strings.ContainsAny(rule, "\"$`\\!'\n\r") {
		q = shq.Quote(rule)
	}
	opts := ""
	if machine != "" {
		opts = "-m " + shq.Word(machine) + " "
	}
	if above > 0 {
		opts += fmt.Sprintf("--at %d ", above)
	}
	return "vmchamp filter add " + opts + q
}

// blockAsk is the rule to ask for of t, with what to know of it.
func blockAsk(t NetBlock) string {
	if t.AllowedBy != nil {
		return fmt.Sprintf("already allowed (rule %d: %s)", t.AllowedBy.Num, t.AllowedBy.Text)
	}
	s := t.Ask
	switch {
	case s == "" && strings.HasPrefix(t.Target, "host:"):
		s = "- (the host is @host: allow ip/tcp @host:<port>)"
	case s == "":
		s = "-"
	}
	if t.Names > 0 {
		s += fmt.Sprintf(" (%d names)", t.Names)
	}
	if t.AskGroup != "" {
		s += " or " + t.AskGroup
	}
	if t.DeniedBy != nil {
		s += fmt.Sprintf(" (denied by rule %d: %s, add it above)", t.DeniedBy.Num, t.DeniedBy.Text)
	}
	return s
}

// rulesCount is "1 rule", "4 rules".
func rulesCount(n int) string {
	if n == 1 {
		return "1 rule"
	}
	return fmt.Sprintf("%d rules", n)
}

func nonEmpty(ss ...string) []string {
	var out []string
	for _, s := range ss {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
