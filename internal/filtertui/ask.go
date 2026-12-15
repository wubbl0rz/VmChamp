package filtertui

// The machine's asks (askrule): an agent in the machine asked for rules
// (vmchamp-info filter ask), up to asks.MaxOpen at once. They show on
// top of the blocked pane, each marked; Enter on one opens a choice
// (allow until the machine stops, allow always, deny), d denies, A
// allows all after a confirmation that lists each again. As every
// change here they are staged: Ctrl+S writes the rules (noted "asked by
// NAME", "· until stop" if so) and then the answers.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/wubbl0rz/VmChamp/internal/asks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// askRow is the index of the shown ask k (0 the first) in the blocked
// pane's visible rows: askRow(0) is -2, the next -3 and so on (-1 is no
// row, blocks count from 0).
func askRow(k int) int { return -2 - k }

// isAskRow tells whether the visible row i is an ask's.
func isAskRow(i int) bool { return i <= askRow(0) }

// askOf is the shown ask of the visible row i, nil if it is none.
func (m Model) askOf(i int) *asks.Ask {
	k := askRow(0) - i
	as := m.shownAsks()
	if !isAskRow(i) || k >= len(as) {
		return nil
	}
	return &as[k]
}

// askAnswer is the staged answer to an ask.
type askAnswer struct {
	rule      string
	asked     time.Time
	allow     bool
	untilStop bool
}

// of tells whether the answer is to a.
func (x askAnswer) of(a asks.Ask) bool { return x.rule == a.Rule && x.asked.Equal(a.Asked) }

// askChoice is the open choice of the ask dialog.
type askChoice struct {
	on    bool
	sel   int // 0 until stop, 1 always, 2 deny
	rule  string
	asked time.Time // the ask it opened on
}

// allChoice is the open "allow all asked" dialog: the asks it lists.
type allChoice struct {
	on      bool
	sel     int // 0 until stop, 1 always, 2 back
	asks    []asks.Ask
	compact bool // one line per ask: the window is too low for more
}

// shownAsks are the open asks not answered (staged), oldest first.
func (m Model) shownAsks() []asks.Ask {
	var out []asks.Ask
	for _, a := range m.asks {
		if !slices.ContainsFunc(m.answers, func(x askAnswer) bool { return x.of(a) }) {
			out = append(out, a)
		}
	}
	return out
}

// shownAsk is the shown ask of rule asked at asked, nil if it is not.
func (m Model) shownAsk(rule string, asked time.Time) *asks.Ask {
	for _, a := range m.shownAsks() {
		if a.Rule == rule && a.Asked.Equal(asked) {
			return &a
		}
	}
	return nil
}

// refreshAsk reads the open asks anew; a staged answer to one that is no
// longer open goes.
func (m *Model) refreshAsk() {
	m.asks = m.env.Asks()
	m.answers = slices.DeleteFunc(m.answers, func(x askAnswer) bool {
		return !slices.ContainsFunc(m.asks, x.of)
	})
}

// askRule is a's rule as the staged rules read it, if a machine may ask
// for it by now (the groups may have changed since the bridge checked
// it); else why not.
func (m *Model) askRule(a asks.Ask) (egress.Rule, string) {
	r, err := m.rs.ParseLine(a.Rule)
	if err != nil {
		return r, err.Error()
	}
	if w := r.Wide(); w != "" {
		return r, "not allowed, too wide for a machine to ask: " + w
	}
	return r, ""
}

// answerAsk stages the answer to the shown ask a: allowing stages its
// rule (last, noted) if it is not there already. False if it could not
// (m.errText says why).
func (m *Model) answerAsk(a asks.Ask, allow, untilStop bool) bool {
	if !allow {
		m.answers = append(m.answers, askAnswer{rule: a.Rule, asked: a.Asked})
		m.say("denied: " + a.Rule + " (Ctrl+S saves)")
		return true
	}
	r, why := m.askRule(a)
	if why != "" {
		m.errText = why
		return false
	}
	m.answers = append(m.answers, askAnswer{rule: a.Rule, asked: a.Asked, allow: true, untilStop: untilStop})
	if m.hasOn(a.Rule) < 0 {
		// Also when it is there but off (a suggestion of the template):
		// the new one carries the ask's note (until stop goes by it).
		m.items = append(m.items, Item{Text: r.Text, Note: asks.Note(m.cfg.Name, untilStop), orig: -1})
		m.analyze()
	}
	m.say("allowed: " + a.Rule + map[bool]string{true: " until stop", false: " always"}[untilStop] + " (Ctrl+S saves)")
	return true
}

// saveAnswer tells the record of asks the staged answers, once the rules
// are written: an allow only if its rule is in force by then.
func (m *Model) saveAnswer() error {
	xs := m.answers
	m.answers = nil
	var errs []error
	for _, a := range xs {
		if a.allow && m.hasOn(a.rule) < 0 {
			continue
		}
		if err := m.env.DecideAsk(a.rule, a.asked, a.allow, a.untilStop); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// denials is how many staged answers deny.
func (m Model) denials() int {
	n := 0
	for _, a := range m.answers {
		if !a.allow {
			n++
		}
	}
	return n
}

func (m Model) askKey(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "up", "shift+tab":
		m.achoice.sel = (m.achoice.sel + 2) % 3
	case "down", "tab":
		m.achoice.sel = (m.achoice.sel + 1) % 3
	case "enter":
		c := m.achoice
		m.achoice = askChoice{}
		a := m.shownAsk(c.rule, c.asked)
		if a == nil {
			m.warnText = "the ask of the machine changed: look at it again"
			break
		}
		m.answerAsk(*a, c.sel < 2, c.sel == 0)
		m.clamp()
	case "esc", "q":
		m.achoice = askChoice{}
	}
	return m, nil
}

// openAll opens the "allow all asked" dialog on the shown asks, with
// one line per ask if the window is too low for more; if it cannot list
// each of them even so, it says so and opens nothing.
func (m *Model) openAll() {
	as := m.shownAsks()
	if len(as) == 0 {
		return
	}
	for _, compact := range []bool{false, true} {
		m.all = allChoice{on: true, asks: as, compact: compact}
		if lipgloss.Height(m.allDialog()) <= m.h {
			return
		}
	}
	m.all = allChoice{}
	m.warnText = "the window is too small to list every ask: decide them one by one (Enter)"
}

func (m Model) allKey(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "up", "shift+tab":
		m.all.sel = (m.all.sel + 2) % 3
	case "down", "tab":
		m.all.sel = (m.all.sel + 1) % 3
	case "enter":
		c := m.all
		m.all = allChoice{}
		if c.sel == 2 {
			break
		}
		// Only what the dialog listed, and only if that is still all.
		if !slices.EqualFunc(c.asks, m.shownAsks(), func(a, b asks.Ask) bool {
			return a.Rule == b.Rule && a.Asked.Equal(b.Asked) && a.Why == b.Why
		}) {
			m.warnText = "the asks of the machine changed: look at them again"
			break
		}
		n, skip := 0, 0
		for _, a := range c.asks {
			if _, why := m.askRule(a); why != "" {
				skip++
				continue
			}
			if m.answerAsk(a, true, c.sel == 0) {
				n++
			}
		}
		msg := fmt.Sprintf("allowed %d asked %s", n, map[bool]string{true: "rule", false: "rules"}[n == 1])
		msg += map[bool]string{true: " until stop", false: " always"}[c.sel == 0]
		if skip > 0 {
			msg += fmt.Sprintf(", %d too wide left to decide", skip)
		}
		m.say(msg + " (Ctrl+S saves)")
		m.clamp()
	case "esc", "q":
		m.all = allChoice{}
	}
	return m, nil
}

// allDialog is the confirmation of "allow all asked": every rule again,
// what it opens and the agent's why, so none slips through unseen.
func (m Model) allDialog() string {
	if !m.all.on {
		return ""
	}
	inner := max(20, min(90, m.w-10))
	wrap := lipgloss.NewStyle().Width(inner)
	opt := func(i int, s string) string {
		if i == m.all.sel {
			return ui.Key("›") + " " + rev.Render(pad(s, inner-2))
		}
		return "  " + s
	}
	k := func(key, what string) string { return ui.Key(key) + " " + what }
	lines := []string{bold.Render(fmt.Sprintf("Allow all %d rules %s asks for?", len(m.all.asks), m.cfg.Name)), ""}
	for i, a := range m.all.asks {
		r, wide := m.askRule(a)
		head := fmt.Sprintf("%d. %s", i+1, a.Rule)
		if wide != "" {
			lines = append(lines, wrap.Render(head), wrap.Render(ui.Yellow("   skipped, decide it alone: "+wide)))
			continue
		}
		lines = append(lines, wrap.Render(head))
		if m.all.compact {
			continue
		}
		what, _ := m.askWhat(r.Text)
		if len(what) > 0 {
			lines = append(lines, wrap.Render(dim.Render("   "+what[0])))
		}
		why := strings.TrimSpace(a.Why)
		if why == "" {
			why = "-"
		}
		lines = append(lines, wrap.Render("   "+dim.Render("why (from the agent):")+" "+ui.Yellow("“")+why+ui.Yellow("”")))
	}
	lines = append(lines,
		"",
		opt(0, "allow all until the machine stops"),
		opt(1, "allow all always"),
		opt(2, "back (decide one by one)"),
		"",
		strings.Join([]string{k("↑↓", "pick"), k("Enter", "ok"), k("Esc", "back")}, "   "),
	)
	return dialogS().Render(strings.Join(lines, "\n"))
}

// askLine is the row of the visible ask row i in the blocked pane:
// marked, the rule.
func (m Model) askLine(i, w int, sel bool) string {
	a := m.askOf(i)
	left := "  " + ui.Yellow("asked") + "  " + a.Rule
	right := dim.Render(ago(m.cfg.Now().Sub(a.Asked)))
	lw := max(40, w-12)
	return m.row(pad(left, lw)+right, w, sel)
}

// askHint is the hint under the panes on the ask a: why, from the agent.
func (m Model) askHint(a *asks.Ask) string {
	why := a.Why
	if why == "" {
		why = "-"
	}
	h := "the machine asks for it · why (from the agent): " + strings.TrimSpace(why)
	if g := m.groupsHint(a.Rule); g != "" {
		h += "  ·  " + g
	}
	return h
}

// askShown is how many entries of a group the ask dialog writes out.
const askShown = 8

// askWhat are the lines of the ask dialog that say what its rule opens:
// the names (a group's written out, cut with "and N more"), how they
// are checked, the ports in words; wide why the rule is too wide for a
// machine to ask for by now (the groups may have changed), "" if not.
func (m Model) askWhat(rule string) (lines []string, wide string) {
	r, err := m.rs.ParseLine(rule)
	if err != nil {
		return nil, err.Error()
	}
	to := r.Target
	switch {
	case strings.HasPrefix(r.Target, "@"):
		c, _ := m.rs.Content(r.Target, m.cfg.LAN)
		if len(c) > askShown {
			c = append(c[:askShown:askShown], fmt.Sprintf("and %d more", len(c)-askShown))
		}
		if len(c) == 0 {
			c = []string{"nothing"}
		}
		to += " = " + strings.Join(c, ", ")
	case strings.HasPrefix(r.Target, "*."):
		to += " (every name under " + r.Target[2:] + ")"
	}
	by := map[egress.Proto]string{
		egress.HTTPS: "HTTPS, by the name the connection carries",
		egress.HTTP:  "plain HTTP, by the name the connection carries",
		egress.TCP:   "TCP to every address these names point to",
		egress.UDP:   "UDP to every address these names point to",
		egress.ICMP:  "ICMP to every address these names point to",
	}[r.Proto]
	ports := portWords(r.PortNumbers())
	if strings.HasPrefix(r.Ports, "@") {
		ports = r.Ports + " = " + ports
	}
	return []string{"to:    " + to, "as:    " + by, "ports: " + ports}, r.Wide()
}

// portWords says the ports ps (egress.Rule.PortNumbers) in words.
func portWords(ps string) string {
	switch {
	case ps == "":
		return "none (ICMP)"
	case ps == "1-65535":
		return "all ports 1-65535"
	case strings.ContainsAny(ps, ",-"):
		return "ports " + strings.ReplaceAll(ps, ",", ", ")
	}
	return "port " + ps
}

// askDialog is the choice: allow until the machine stops (first), allow
// always, deny; the agent's why marked as its words.
func (m Model) askDialog() string {
	a := m.shownAsk(m.achoice.rule, m.achoice.asked)
	if a == nil {
		return ""
	}
	inner := max(20, min(70, m.w-10))
	wrap := lipgloss.NewStyle().Width(inner)
	opt := func(i int, s string) string {
		if i == m.achoice.sel {
			return ui.Key("›") + " " + rev.Render(pad(s, inner-2))
		}
		return "  " + s
	}
	k := func(key, what string) string { return ui.Key(key) + " " + what }
	why := a.Why
	if why == "" {
		why = "-"
	}
	what, wide := m.askWhat(a.Rule)
	lines := []string{
		bold.Render(m.cfg.Name + " asks for a network rule"),
		wrap.Render(a.Rule),
	}
	for _, l := range what {
		lines = append(lines, wrap.Render(l))
	}
	if wide != "" {
		lines = append(lines, wrap.Render(ui.Yellow("too wide for a machine to ask, deny only: "+wide)))
	}
	lines = append(lines,
		"",
		dim.Render("why (from the agent, not checked):"),
		wrap.Render(ui.Yellow("“")+why+ui.Yellow("”")),
		"",
		opt(0, "allow until the machine stops"),
		opt(1, "allow always"),
		opt(2, "deny (not asked again for 5 minutes)"),
		"",
		strings.Join([]string{k("↑↓", "pick"), k("Enter", "ok"), k("Esc", "back")}, "   "),
	)
	return dialogS().Render(strings.Join(lines, "\n"))
}
