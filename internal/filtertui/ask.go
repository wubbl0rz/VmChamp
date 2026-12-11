package filtertui

// The machine's ask (askrule): an agent in the machine asked for a rule
// (vmchamp-info filter ask). It shows on top of the blocked pane, marked;
// Enter opens a choice (allow until the machine stops, allow always,
// deny), d denies. As every change here it is staged: Ctrl+S writes the
// rule (noted "asked by NAME", "· until stop" if so) and then the answer.

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/wubbl0rz/VmChamp/internal/asks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// askRow is the ask's index in the blocked pane's visible rows.
const askRow = -2

// askAnswer is the staged answer to the ask.
type askAnswer struct {
	rule      string
	allow     bool
	untilStop bool
}

// askChoice is the open choice of the ask dialog.
type askChoice struct {
	on   bool
	sel  int    // 0 until stop, 1 always, 2 deny
	rule string // the ask's rule it opened on
}

// shownAsk is the open ask, nil if none or answered (staged).
func (m Model) shownAsk() *asks.Ask {
	if m.ask == nil || m.answer != nil && m.answer.rule == m.ask.Rule {
		return nil
	}
	return m.ask
}

// refreshAsk reads the open ask anew; a staged answer to one that is no
// longer open goes.
func (m *Model) refreshAsk() {
	m.ask = m.env.Ask()
	if m.answer != nil && (m.ask == nil || m.ask.Rule != m.answer.rule) {
		m.answer = nil
	}
}

// answerAsk stages the answer to the open ask: allowing stages its rule
// (last, noted) if it is not there already.
func (m *Model) answerAsk(allow, untilStop bool) {
	a := m.shownAsk()
	if a == nil {
		return
	}
	if !allow {
		m.answer = &askAnswer{rule: a.Rule}
		m.say("denied: " + a.Rule + " (Ctrl+S saves)")
		return
	}
	// The groups may have changed since the bridge checked it.
	r, err := m.rs.ParseLine(a.Rule)
	if err != nil {
		m.errText = err.Error()
		return
	}
	if w := r.Wide(); w != "" {
		m.errText = "not allowed, too wide for a machine to ask: " + w
		return
	}
	m.answer = &askAnswer{rule: a.Rule, allow: true, untilStop: untilStop}
	if m.hasOn(a.Rule) < 0 {
		// Also when it is there but off (a suggestion of the template):
		// the new one carries the ask's note (until stop goes by it).
		m.items = append(m.items, Item{Text: r.Text, Note: asks.Note(m.cfg.Name, untilStop), orig: -1})
		m.analyze()
	}
	m.say("allowed: " + a.Rule + map[bool]string{true: " until stop", false: " always"}[untilStop] + " (Ctrl+S saves)")
}

// saveAnswer tells the record of asks the staged answer, once the rules
// are written: an allow only if its rule is in force by then.
func (m *Model) saveAnswer() error {
	a := m.answer
	m.answer = nil
	if a == nil {
		return nil
	}
	if a.allow && m.hasOn(a.rule) < 0 {
		return nil
	}
	return m.env.DecideAsk(a.rule, a.allow, a.untilStop)
}

func (m Model) askKey(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "up", "shift+tab":
		m.achoice.sel = (m.achoice.sel + 2) % 3
	case "down", "tab":
		m.achoice.sel = (m.achoice.sel + 1) % 3
	case "enter":
		sel, rule := m.achoice.sel, m.achoice.rule
		m.achoice = askChoice{}
		if a := m.shownAsk(); a == nil || a.Rule != rule {
			m.warnText = "the machine's ask changed: look at it again"
			break
		}
		m.answerAsk(sel < 2, sel == 0)
		m.clamp()
	case "esc", "q":
		m.achoice = askChoice{}
	}
	return m, nil
}

// askLine is the ask's row in the blocked pane: marked, the rule.
func (m Model) askLine(w int, sel bool) string {
	a := m.shownAsk()
	left := "  " + ui.Yellow("asked") + "  " + a.Rule
	right := dim.Render(ago(m.cfg.Now().Sub(a.Asked)))
	lw := max(40, w-12)
	return m.row(pad(left, lw)+right, w, sel)
}

// askHint is the hint under the panes on the ask: why, from the agent.
func (m Model) askHint() string {
	a := m.shownAsk()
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
	a := m.shownAsk()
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
		opt(2, "deny (not asked again for an hour)"),
		"",
		strings.Join([]string{k("↑↓", "pick"), k("Enter", "ok"), k("Esc", "back")}, "   "),
	)
	return dialogS().Render(strings.Join(lines, "\n"))
}
