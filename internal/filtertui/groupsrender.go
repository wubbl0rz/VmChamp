package filtertui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The groups pane: a line per group (name, origin, kind, content in
// short; vmchamp's and the features' dim), or the entries of one.

// kindWord is what a group of kind k holds, short.
func kindWord(k egress.GroupKind) string {
	switch k {
	case egress.GroupAddr:
		return "addresses"
	case egress.GroupName:
		return "names"
	case egress.GroupPort:
		return "ports"
	}
	return ""
}

// groupRight is what the right of g's line says: its users (a global
// one), that it hides one of vmchamp's or is hidden, an error.
func (m Model) groupRight(g GroupRow) string {
	var parts []string
	if g.own() {
		if n := len(m.usersOf(g.Name)); n > 0 {
			parts = append(parts, dim.Render("used by "+projects(n)))
		}
	}
	switch {
	case g.own() && m.groupErr(g) != "":
		parts = append(parts, ui.Red("invalid"))
	case g.own():
		if _, ok := m.hides(g); ok {
			parts = append(parts, ui.Yellow("hides"))
		}
	default:
		if _, ok := m.hiddenBy(g); ok {
			parts = append(parts, "hidden")
		}
	}
	return strings.Join(parts, "  ")
}

func (m Model) groupLine(g GroupRow, w int, sel bool) string {
	mark := "  "
	if g.changed() {
		mark = m.accent().Render("+ ")
	}
	left := fmt.Sprintf(" %s%-18s %-16s %-9s ", mark, g.Name, g.Origin, kindWord(kindOf(g)))
	right := m.groupRight(g)
	rw := lipgloss.Width(right)
	room := max(10, w-lipgloss.Width(left)-rw-2)
	content := m.groupShort(g)
	if len([]rune(content)) >= room {
		content = string([]rune(content)[:room-2]) + "…"
	}
	line := left + pad(content, room)
	if right != "" {
		line += " " + right
	}
	if !g.own() {
		line = dim.Render(ansiStrip(line))
	}
	return m.row(line, w, sel)
}

// entries are g's entries as lines of its block: own ones as written,
// the others' from its group.
func entries(g GroupRow) []Entry {
	if g.own() {
		return g.Entries
	}
	var out []Entry
	for _, e := range g.G.Include {
		out = append(out, Entry{Word: "include", Value: e})
	}
	for _, e := range g.G.Exclude {
		out = append(out, Entry{Word: "exclude", Value: e})
	}
	return out
}

func (m Model) entryLine(g GroupRow, i, w int, sel bool) string {
	e := entries(g)[i]
	mark := "  "
	if g.own() && !slices.Contains(g.orig, e) {
		mark = m.accent().Render("+ ")
	}
	word := fmt.Sprintf("%-7s", e.Word)
	if e.Word == "exclude" {
		word = ui.Red(word)
	}
	line := pad(fmt.Sprintf(" %s%s %s", mark, word, e.Value), 44)
	if e.Note != "" {
		line += dim.Render("# " + e.Note)
	}
	if !g.own() {
		line = dim.Render(ansiStrip(line))
	}
	return m.row(line, w, sel)
}

// scroll is the first of n rows to show in rows lines, so the cursor
// c shows (top: the first shown before).
func scroll(c, top, n, rows int) int {
	if c < top {
		top = c
	}
	if c >= top+rows {
		top = c - rows + 1
	}
	return max(0, min(top, n-rows))
}

// groupsLines are the groups pane in at most rows lines.
func (m *Model) groupsLines(w, rows int) ([]string, scrolled) {
	if g, ok := m.openGroup(); ok {
		return m.entriesLines(g, w, rows)
	}
	all := m.rows()
	vis := m.shownRows(all)
	if len(vis) == 0 {
		return []string{dim.Render("  no groups match")}, scrolled{}
	}
	c := min(m.gview.cur, len(vis)-1)
	m.gview.top = scroll(c, m.gview.top, len(vis), rows)
	var out []string
	for k := m.gview.top; k < len(vis) && k < m.gview.top+rows; k++ {
		out = append(out, m.groupLine(all[vis[k]], w, k == c))
	}
	return out, scrolled{n: len(vis), top: m.gview.top, shown: len(out)}
}

// entriesLines are g's entries, the one edited in place.
func (m *Model) entriesLines(g GroupRow, w, rows int) ([]string, scrolled) {
	es := entries(g)
	n := len(es)
	if m.gview.editing && m.gview.adding {
		n++
	}
	if n == 0 {
		what := "  no entries"
		if eg := g.group(); eg.Dynamic {
			what = "  " + eg.Note + ": netd fills it in when it decides"
		}
		return []string{dim.Render(what)}, scrolled{}
	}
	c := min(m.gview.ecur, n-1)
	m.gview.etop = scroll(c, m.gview.etop, n, rows)
	var out []string
	shown := 0
	for k := m.gview.etop; k < n && len(out) < rows; k++ {
		switch {
		case m.gview.editing && k == m.gview.editAt:
			out = append(out, m.editLinesWith(w, 3, []int{7}, m.entrySuggestions)...)
		case m.gview.editing && m.gview.adding && k > m.gview.editAt:
			out = append(out, m.entryLine(g, k-1, w, false))
		default:
			out = append(out, m.entryLine(g, k, w, k == c && !m.gview.editing))
		}
		if len(out) <= rows {
			shown++
		}
	}
	return out, scrolled{n: n, top: m.gview.etop, shown: max(1, shown)}
}

// groupsPaneHint is the hint bar on the groups pane.
func (m Model) groupsPaneHint() (hintKind, string) {
	switch {
	case m.gview.naming:
		return noHint, "" // the question has the line
	case m.gview.editing:
		e, _ := m.typedEntry()
		switch {
		case m.editErr != "":
			return errHint, m.editErr
		case e.Value == "":
			return infoHint, "include|exclude  entry  [# note]   a network (10.0.0.0/8), a name (*.example.com) or a port (443, 8000-8100)"
		}
		return noHint, ""
	}
	g, ok := m.openGroup()
	if !ok {
		g, ok = m.curGroup()
	}
	if !ok {
		return noHint, ""
	}
	if g.own() && m.gview.armed == keyOf(g) {
		return warnHint, fmt.Sprintf("%s is used by %s: without it those rules are invalid; d again deletes it", g.Name, m.usedBy(g))
	}
	if g.own() {
		if e := m.groupErr(g); e != "" {
			return errHint, e
		}
	}
	if g.own() && g.changed() {
		us := m.usersOf(g.Name)
		if len(us) > 0 {
			return warnHint, fmt.Sprintf("global: saving applies it to %s: %s", projects(len(us)), strings.Join(us, ", "))
		}
	}
	if h, ok := m.hides(g); ok {
		return warnHint, fmt.Sprintf("hides %s %s: the rules use yours; rename yours to use %s", whose(h), h.Name, whose(h))
	}
	if o, ok := m.hiddenBy(g); ok {
		return infoHint, fmt.Sprintf("hidden: the rules use yours (%s)", o.Origin)
	}
	if note := g.group().Note; note != "" {
		return infoHint, note
	}
	if c, ok := m.rs.Content(g.Name, m.cfg.LAN); ok && len(c) > 0 && kindOf(g) == egress.GroupAddr && len(g.group().Exclude) > 0 {
		return infoHint, fmt.Sprintf("holds %d %s: %s", len(c), map[bool]string{true: "network", false: "networks"}[len(c) == 1], strings.Join(c, ", "))
	}
	return noHint, ""
}

// questionLine is the line of a question of the groups pane (a new
// group's name), "" if none.
func (m Model) questionLine(w int) string {
	switch {
	case m.gview.naming:
		v := m.edit.Value()
		pos := min(m.edit.Position(), len(v))
		cur := lipgloss.NewStyle().Reverse(true)
		view := v + cur.Render(" ")
		if pos < len(v) {
			view = v[:pos] + cur.Render(v[pos:pos+1]) + v[pos+1:]
		}
		what := "new global group"
		if m.gview.copyOf != nil {
			what = "copy " + m.gview.copyOf.Name + " as global group"
		}
		line := bold.Render(what) + "  " + view
		if m.editErr != "" {
			line += "  " + ui.Tag(ui.KindError) + " " + m.editErr
		}
		return lipgloss.NewStyle().MaxWidth(w).Render(line)
	}
	return ""
}

// groupsKeys are the keys of the groups view now, the most important
// first: @ back to the rules (not in the global editor: it has none).
func (m Model) groupsKeys() []string {
	k := keyHelp
	switch {
	case m.gview.naming:
		return []string{k("Enter", "take"), k("Esc", "cancel")}
	case m.gview.editing:
		return []string{k("Tab", "complete"), k("↑↓", "pick"), k("Enter", "take"), k("Esc", "cancel"), k("PgUp/PgDn", "page")}
	case m.typing:
		return []string{k("Enter", "done"), k("Esc", "clear")}
	}
	var out []string
	rules := []string{k("@", "rules")}
	if m.cfg.Global {
		rules = nil
	}
	if g, ok := m.openGroup(); ok {
		if g.own() {
			out = []string{k("e", "edit"), k("a", "add"), k("d", "delete"), k("c", "copy"), k("Ctrl+S", "save")}
		} else {
			out = []string{k("c", "copy")}
		}
		return slices.Concat(out, []string{k("Esc", "back")}, rules, []string{k("q", "quit"), k("↑↓", "select"), k("PgUp/PgDn", "page"), k("Home/End", "top/end")})
	}
	back := k("Esc", "rules")
	if m.cfg.Global {
		back = k("Esc", "quit")
	}
	// A project's: a allows the group in its rules, n makes a new one;
	// the global view has no rules: a makes a new one there.
	out = []string{k("Enter", "entries"), k("a", "allow"), k("n", "new"), k("e", "edit"), k("d", "delete"), k("c", "copy"), k("Ctrl+S", "save")}
	if m.cfg.Global {
		out = []string{k("Enter", "entries"), k("e", "edit"), k("a", "new"), k("d", "delete"), k("c", "copy"), k("Ctrl+S", "save")}
	}
	out = append(out, rules...)
	return append(out, back, k("q", "quit"), k("↑↓", "select"), k("PgUp/PgDn", "page"), k("Home/End", "top/end"))
}

// groupsTitle is the title of the groups box: the view's name, and the
// group whose entries show.
func (m Model) groupsTitle() string {
	if g, ok := m.openGroup(); ok {
		return "groups › " + g.Name + " · " + g.Origin
	}
	return "groups"
}
