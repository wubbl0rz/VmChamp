package guest

// vmchamp-info filter: read-only views of the network rules (network
// mode filtered) in the machine. The rules live on the host; the host
// computes these views (with the same code as vmchamp filter) and hands
// them over the bridge (a net request, package bridge) as JSON, without
// a word of the rules file's comments. Nothing here can change rules,
// groups or the record of blocks.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// NetRules is the rules as the host has them: each as written (without
// its comment) and in words, the groups they use, and what is wrong.
type NetRules struct {
	// Network is the project's network mode: the rules count only in
	// filtered.
	Network string    `json:"network,omitempty"`
	Rules   []NetRule `json:"rules"`
	// Timed are the timed rules in force (vmchamp filter add --for on
	// the host): before Rules, each until its end.
	Timed    []NetRule  `json:"timed,omitempty"`
	Groups   []NetGroup `json:"groups,omitempty"`
	Warnings []string   `json:"warnings,omitempty"`
}

// NetRule is a rule: its number, its text (normalised, no comment) and
// what it does in words.
type NetRule struct {
	Num   int    `json:"num"`
	Text  string `json:"text"`
	Words string `json:"words,omitempty"`
	// Timed: a timed rule, its name ("t1"; Num 0), Until its end.
	Timed string    `json:"timed,omitempty"`
	Until time.Time `json:"until,omitzero"`
}

// Label is "rule 3", or "timed rule t1".
func (r *NetRule) Label() string {
	if r.Timed != "" {
		return "timed rule " + r.Timed
	}
	return fmt.Sprintf("rule %d", r.Num)
}

// untilWords is "until 10:42, 8 min left" for the end until at now.
func untilWords(until, now time.Time) string {
	mins := max(1, int((until.Sub(now)+time.Minute-1)/time.Minute))
	left := fmt.Sprintf("%d min", mins)
	if mins >= 60 {
		left = fmt.Sprintf("%dh %02d min", mins/60, mins%60)
	}
	return fmt.Sprintf("until %s, %s left", until.Local().Format("15:04"), left)
}

// RulesCount is "4 rules", "4 rules + 1 timed".
func (r *NetRules) RulesCount() string {
	s := rulesCount(len(r.Rules))
	if len(r.Timed) > 0 {
		s += fmt.Sprintf(" + %d timed", len(r.Timed))
	}
	return s
}

// NetGroup is a group a rule uses: kind, where it comes from, what it
// holds in short.
type NetGroup struct {
	Name    string `json:"name"`
	Kind    string `json:"kind,omitempty"`
	Origin  string `json:"origin,omitempty"`
	Content string `json:"content,omitempty"`
}

// NetTest is the answer of vmchamp-info filter test: which rule decides
// a connection to Target, each answer if it depends on what the
// connection carries.
type NetTest struct {
	Target   string      `json:"target"`
	Query    string      `json:"query"` // the connection in words
	Allowed  bool        `json:"allowed"`
	Answers  []NetAnswer `json:"answers"`
	Warnings []string    `json:"warnings,omitempty"`
	Network  string      `json:"network,omitempty"`
}

// NetAnswer is one answer: allowed or denied, by which rule (nil: none
// allows it), and if denied the rule to ask for.
type NetAnswer struct {
	Carries  string   `json:"carries,omitempty"` // "as HTTPS (...)" if the answers differ by it
	Allowed  bool     `json:"allowed"`
	Rule     *NetRule `json:"rule,omitempty"`
	Entry    string   `json:"entry,omitempty"`    // the group entry that took it
	Excluded []string `json:"excluded,omitempty"` // rules an exclude kept from taking it
	Broken   string   `json:"broken,omitempty"`   // the deciding rule's group cannot be used
	NoDNS    bool     `json:"no_dns,omitempty"`   // netd's DNS does not answer for the name
	Ask      string   `json:"ask,omitempty"`      // the rule that would allow it
	Group    string   `json:"group,omitempty"`    // a group the name is in
	AskGroup string   `json:"ask_group,omitempty"`
	Above    int      `json:"above,omitempty"` // add the rule above this deny rule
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

// ErrNoBridge: the host's bridge does not serve the machine (vmchamp
// start on the host starts it): no live data.
var ErrNoBridge = errors.New("no live data: no bridge (vmchamp start on the host)")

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

// InfoFilter is vmchamp-info filter [test <target> | blocked] [--udp]
// [--json] (args after filter): it writes the view to w and says how
// to exit: 0, 1 (test: denied), 2 (no answer, a wrong use: the error
// on ew).
func InfoFilter(w, ew io.Writer, args []string) int {
	var pos []string
	asJSON, udp := false, false
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "--udp":
			udp = true
		case "-h", "--help":
			fmt.Fprintln(w, FilterUsage)
			return 0
		default:
			if strings.HasPrefix(a, "-") {
				fmt.Fprintf(ew, "vmchamp-info filter: unknown option %s\n%s\n", a, FilterUsage)
				return 2
			}
			pos = append(pos, a)
		}
	}
	fail := func(err error) int {
		fmt.Fprintf(ew, "vmchamp-info filter: %v\n", err)
		return 2
	}
	usage := func(msg string) int {
		fmt.Fprintf(ew, "vmchamp-info filter: %s\n%s\n", msg, FilterUsage)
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
		return usage("--udp is an option of filter test")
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
		if err := WriteNetBlocked(w, &b, now()); err != nil {
			return fail(err)
		}
		return 0
	case "test":
		if len(pos) != 1 {
			return usage("test what? As in: vmchamp-info filter test https://pypi.org, github.com:22, 10.0.0.5:5432")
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
		if !t.Allowed {
			code = 1
		}
		if asJSON {
			if c := enc(&t); c != 0 {
				return c
			}
			return code
		}
		if err := WriteNetTest(w, &t); err != nil {
			return fail(err)
		}
		return code
	}
	return usage("filter " + sub + ": want test or blocked")
}

// askNet asks the host's bridge for a net view (bridge.NetRules, ...)
// and decodes its JSON into v; a var for tests.
var askNet = func(what, proto, target string, v any) error {
	text, err := askBridge(what, proto, target)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(text), v); err != nil {
		return fmt.Errorf("the host's answer: %v", err)
	}
	return nil
}

// FilterUsage is vmchamp-info filter's usage.
const FilterUsage = `usage: vmchamp-info filter [--json]
       vmchamp-info filter test [--udp] [--json] <target>
       vmchamp-info filter blocked [--json]
Read-only views of the network rules (network mode filtered), from the
host: they change only there (vmchamp filter).
  filter          the rules in words, the groups they use, what is wrong
  filter test     which rule decides a connection to <target> (a URL,
                  a name, name:port, address:port, host:port; --udp),
                  and the rule to ask for when denied; exit 0 allowed,
                  1 denied, 2 not known
  filter blocked  what netd refused recently, with the rule to ask for`

// WriteNetRules writes r as vmchamp-info filter shows it.
func WriteNetRules(w io.Writer, r *NetRules) error {
	var b strings.Builder
	fmt.Fprintf(&b, "network rules · %s (change them on the host: vmchamp filter)\n", r.RulesCount())
	width := 0
	for _, x := range append(r.Rules, r.Timed...) {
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
	if len(r.Timed) > 0 {
		b.WriteString("timed rules, before those above (they win), each ends by itself (a timed allow made on the host)\n")
		tw := len(r.Timed[len(r.Timed)-1].Timed)
		for _, x := range r.Timed {
			fmt.Fprintf(&b, "  %*s  %-*s  %s · timed · %s\n", tw, x.Timed, width, x.Text, x.Words, untilWords(x.Until, now()))
		}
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
	for _, s := range r.Warnings {
		ui.Warn(&b, "%s", s)
	}
	if r.Network != "" && r.Network != "filtered" {
		fmt.Fprintf(&b, "the machine is in network mode %s: the rules count only in filtered\n", r.Network)
	}
	b.WriteString("which rule decides: vmchamp-info filter test <target>; refused lately: vmchamp-info filter blocked\n")
	_, err := io.WriteString(w, b.String())
	return err
}

// WriteNetTest writes t as vmchamp-info filter test shows it.
func WriteNetTest(w io.Writer, t *NetTest) error {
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
	for _, s := range t.Warnings {
		ui.Warn(&b, "%s", s)
	}
	if t.Network != "" && t.Network != "filtered" {
		fmt.Fprintf(&b, "the machine is in network mode %s: the rules count only in filtered\n", t.Network)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeNetAnswer(b *strings.Builder, a NetAnswer, in string) {
	head := in[2:]
	for _, x := range a.Excluded {
		fmt.Fprintf(b, "%s%s\n", in, x)
	}
	switch {
	case a.Rule == nil:
		fmt.Fprintf(b, "%sdenied: no rule allows it\n", head)
	case a.Allowed && a.Rule.Timed != "":
		fmt.Fprintf(b, "%sallowed by timed rule %s: %s · %s\n", head, a.Rule.Timed, a.Rule.Text, a.Rule.Words)
		fmt.Fprintf(b, "%s%s, a timed allow made on the host; after it the rules decide again\n", in, untilWords(a.Rule.Until, now()))
	case a.Allowed:
		fmt.Fprintf(b, "%sallowed by rule %d: %s · %s\n", head, a.Rule.Num, a.Rule.Text, a.Rule.Words)
	default:
		fmt.Fprintf(b, "%sdenied by rule %d: %s · %s\n", head, a.Rule.Num, a.Rule.Text, a.Rule.Words)
	}
	if a.Broken != "" {
		fmt.Fprintf(b, "%sits group cannot be used (%s): as a deny it takes everything on its ports\n", in, a.Broken)
	}
	if a.Entry != "" {
		fmt.Fprintf(b, "%sby %s\n", in, a.Entry)
	}
	if a.NoDNS {
		fmt.Fprintf(b, "%snetd's DNS does not answer for that name either: no allow rule mentions it\n", in)
	}
	if a.Ask != "" {
		fmt.Fprintf(b, "%sask for: %s%s\n", in, a.Ask, askNotes(a.Group, a.AskGroup, a.Above))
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

// WriteNetBlocked writes bl as vmchamp-info filter blocked shows it.
func WriteNetBlocked(w io.Writer, bl *NetBlocked, now time.Time) error {
	var b strings.Builder
	src := "from the running netd"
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
	for _, s := range bl.Warnings {
		ui.Warn(&b, "%s", s)
	}
	if bl.Network != "" && bl.Network != "filtered" {
		fmt.Fprintf(&b, "the machine is in network mode %s: the rules count only in filtered\n", bl.Network)
	}
	if len(bl.Targets) > 0 {
		b.WriteString("ask for the rule you need (not \"internet\"); it is added on the host: vmchamp filter add\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// blockAsk is the rule to ask for of t, with what to know of it.
func blockAsk(t NetBlock) string {
	if t.AllowedBy != nil && t.AllowedBy.Timed != "" {
		return fmt.Sprintf("allowed by now (timed rule %s: %s, %s)", t.AllowedBy.Timed, t.AllowedBy.Text, untilWords(t.AllowedBy.Until, now()))
	}
	if t.AllowedBy != nil {
		return fmt.Sprintf("allowed by now (rule %d: %s)", t.AllowedBy.Num, t.AllowedBy.Text)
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
