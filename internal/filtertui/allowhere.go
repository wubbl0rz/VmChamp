package filtertui

// a on a group in the groups view of a project: the rule that allows
// the group goes into the project's rules (or, there but off, a
// suggestion of the template, is turned on), and the rules show with
// it chosen. Not in the global groups view: it has no rules.

import (
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// groupAllowRule is the rule that allows group g, as the suggestions
// have it: a name group by HTTPS, an address group by TCP on every
// port. "" and why not for a port group (or one that holds nothing yet).
func groupAllowRule(g GroupRow) (rule, why string) {
	switch kindOf(g) {
	case egress.GroupName:
		return "allow name/https " + g.Name + ":@https", ""
	case egress.GroupAddr:
		return "allow ip/tcp " + g.Name + ":@allports", ""
	case egress.GroupPort:
		return "", "a port group: use it right of the : in a rule"
	}
	return "", g.Name + " holds nothing yet"
}

// wideKey answers the question before a on a wide group (@internet,
// @host, @lan, ...): y allows it on every port, else nothing.
func (m Model) wideKey(k string) (tea.Model, tea.Cmd) {
	g := m.gview.wide
	switch k {
	case "y":
		m.gview.wide = nil
		return m.allowGroupHere(*g)
	case "n", "esc", "q", "ctrl+c", "enter":
		m.gview.wide = nil
	}
	return m, nil
}

// wideDialog is the question before a on a wide group: what it holds,
// the rule, y or n.
func (m Model) wideDialog() string {
	g := *m.gview.wide
	rule, _ := groupAllowRule(g)
	inner := max(20, min(70, m.w-10))
	wrap := lipgloss.NewStyle().Width(inner)
	what := g.G.Note
	if gr, _, ok := m.rs.Group(g.Name); ok && gr.Note != "" {
		what = gr.Note
	}
	k := func(key, what string) string { return ui.Key(key) + " " + what }
	lines := []string{bold.Render("Allow " + g.Name + " on every port?")}
	if what != "" {
		lines = append(lines, wrap.Render(g.Name+": "+what))
	}
	lines = append(lines,
		wrap.Render(ui.Yellow("the machine reaches all of it, on all ports 1-65535")),
		wrap.Render(rule),
		"",
		strings.Join([]string{k("y", "allow"), k("n", "back")}, "   "))
	return dialogS().Render(strings.Join(lines, "\n"))
}

// allowGroupHere stages the rule that allows g in the project's rules
// (last), or turns it on where it is if it is there but off; then the
// rules show with it chosen. If it is on already, it says so.
func (m Model) allowGroupHere(g GroupRow) (tea.Model, tea.Cmd) {
	if m.gview.rule != nil {
		m.say("finish the rule first (Esc)")
		return m, nil
	}
	rule, why := groupAllowRule(g)
	if rule == "" {
		m.say(why)
		return m, nil
	}
	if i := m.hasOn(rule); i >= 0 {
		m.say(fmt.Sprintf("%s is allowed already: rule %d", g.Name, m.num[i]))
		return m, nil
	}
	r, err := m.rs.ParseLine(rule)
	if err != nil {
		m.say(err.Error())
		return m, nil
	}
	i := m.has(r.Text, -1)
	what := "turned on: " + r.Text
	m.items = slices.Clone(m.items)
	if i >= 0 {
		m.items[i].Off = false
	} else {
		m.items = append(m.items, Item{Text: r.Text, orig: -1})
		i = len(m.items) - 1
		what = "added: " + r.Text
	}
	m.analyze()
	mm, cmd := m.toRules()
	m = mm.(Model)
	m.focus = RulesPane
	m.cur[RulesPane] = i
	m.clamp()
	m.say(what)
	return m, cmd
}
