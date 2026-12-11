package filtertui

// The machine's ask (askrule): an agent in the machine asked for a rule
// (vmchamp-info filter ask). It shows on top of the blocked pane, marked;
// Enter opens a choice (allow until the machine stops, allow always,
// deny), d denies. As every change here it is staged: Ctrl+S writes the
// rule (noted "asked by NAME", "· until stop" if so) and then the answer.

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/wubbl0rz/VmChamp/internal/asks"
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
	on  bool
	sel int // 0 until stop, 1 always, 2 deny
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
	m.answer = &askAnswer{rule: a.Rule, allow: allow, untilStop: untilStop}
	if !allow {
		m.say("denied (Ctrl+S saves)")
		return
	}
	if m.hasOn(a.Rule) < 0 {
		r, err := m.rs.ParseLine(a.Rule)
		if err != nil {
			m.answer = nil
			m.errText = err.Error()
			return
		}
		// Also when it is there but off (a suggestion of the template):
		// the new one carries the ask's note (until stop goes by it).
		m.items = append(m.items, Item{Text: r.Text, Note: asks.Note(m.cfg.Name, untilStop), orig: -1})
		m.analyze()
	}
	m.say("allowed (Ctrl+S saves)")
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
		sel := m.achoice.sel
		m.achoice = askChoice{}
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
	return "the machine asks for it · why (from the agent): " + strings.TrimSpace(why)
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
	lines := []string{
		bold.Render(m.cfg.Name + " asks for a network rule"),
		wrap.Render(a.Rule),
		"",
		dim.Render("why (from the agent, not checked):"),
		wrap.Render(ui.Yellow("“") + why + ui.Yellow("”")),
		"",
		opt(0, "allow until the machine stops"),
		opt(1, "allow always"),
		opt(2, "deny (not asked again for an hour)"),
		"",
		strings.Join([]string{k("↑↓", "pick"), k("Enter", "ok"), k("Esc", "back")}, "   "),
	}
	return dialogS().Render(strings.Join(lines, "\n"))
}
