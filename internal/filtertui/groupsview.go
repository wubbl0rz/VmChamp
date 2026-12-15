package filtertui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// gkey names a group of the pane: its origin and name.
type gkey struct{ origin, name string }

func keyOf(g GroupRow) gkey { return gkey{g.Origin, g.Name} }

// groupsState is the state of the groups pane.
type groupsState struct {
	on       bool // the groups show, not the rules
	cur, top int  // in the list of groups
	open     gkey // the group whose entries show; zero: none
	ecur     int  // in its entries
	etop     int

	editing bool // an entry is edited (in Model.edit)
	adding  bool // it is a new one
	editAt  int  // its index in the group's entries

	naming bool      // a new group's name is typed (in Model.edit)
	copyOf *GroupRow // the group a new one copies (c)
	armed  gkey      // d once on a group rules use: d again deletes it
	rule   *ruleSave // a rule edit waiting for its new group (+ new group…)
	save   bool      // the question on save with global groups changed
	wide   *GroupRow // a on a wide group (@internet, @host, ...): the question first
}

// ruleSave is a rule being edited while its new group is made.
type ruleSave struct {
	edit   textinput.Model
	at     int
	adding bool
	tok    string
}

// newGroup is the last completion at a rule's target: it makes a group.
const newGroup = "+ new group…"

// fixedGroups are the groups of srcs, shown only.
func fixedGroups(srcs []egress.GroupSource) []GroupRow {
	var out []GroupRow
	for _, s := range srcs {
		gs, _, _ := s.Groups()
		for _, g := range gs {
			out = append(out, GroupRow{Name: g.Name, Origin: g.Origin, G: g})
		}
	}
	return out
}

// globalGroups are the staged global groups, as egress reads them.
func (m Model) globalGroups() []egress.Group {
	gs, _ := egress.ParseGroups(m.stagedGlobal(), egress.OriginGlobal)
	return gs
}

// sources are the levels of groups of the staged rules: vmchamp's, the
// features' and the staged global ones.
func (m Model) sources() []egress.GroupSource {
	return append(slices.Clone(m.cfg.Fixed), egress.StaticSource(m.globalGroups()...))
}

// stagedRules is the rules file with the staged rows.
func (m Model) stagedRules() []byte {
	return build(m.base, m.read, m.items)
}

// stagedGlobal is the global groups file with the staged global groups.
func (m Model) stagedGlobal() []byte {
	return applyGroups(m.gbase, egress.OriginGlobal, m.groupsRead, m.groups)
}

// groupChanges are the own groups new or changed, and those deleted.
func (m Model) groupChanges() (changed, gone int) {
	for _, g := range m.groups {
		if g.changed() {
			changed++
		}
	}
	for _, g := range m.groupsRead {
		if m.ownIndex(keyOf(g)) < 0 {
			gone++
		}
	}
	return changed, gone
}

// ownIndex is the index in m.groups of the group k, -1 if none.
func (m Model) ownIndex(k gkey) int {
	return slices.IndexFunc(m.groups, func(g GroupRow) bool { return keyOf(g) == k })
}

// globalChanged are the global groups changed, new or deleted.
func (m Model) globalChanged() []string {
	var out []string
	for _, g := range m.groups {
		if g.own() && g.changed() {
			out = append(out, g.Name)
		}
	}
	for _, g := range m.groupsRead {
		if g.own() && m.ownIndex(keyOf(g)) < 0 {
			out = append(out, g.Name)
		}
	}
	return out
}

// rows are the groups of the pane, in order: the own ones (staged),
// the features', vmchamp's.
func (m Model) rows() []GroupRow {
	out := slices.Concat(m.groups, m.fixed)
	sortGroups(out)
	return out
}

// shownRows are the indexes of rows the search keeps.
func (m Model) shownRows(rows []GroupRow) []int {
	q := strings.ToLower(m.search.Value())
	var out []int
	for i, g := range rows {
		if fuzzy(strings.ToLower(g.Name+" "+g.Origin+" "+m.groupShort(g)), q) {
			out = append(out, i)
		}
	}
	return out
}

// curGroup is the group at the cursor, ok false if none.
func (m Model) curGroup() (GroupRow, bool) {
	rows := m.rows()
	vis := m.shownRows(rows)
	if len(vis) == 0 {
		return GroupRow{}, false
	}
	return rows[vis[min(m.gview.cur, len(vis)-1)]], true
}

// openGroup is the group whose entries show.
func (m Model) openGroup() (GroupRow, bool) {
	if m.gview.open == (gkey{}) {
		return GroupRow{}, false
	}
	for _, g := range m.rows() {
		if keyOf(g) == m.gview.open {
			return g, true
		}
	}
	return GroupRow{}, false
}

// hides is the group of vmchamp's that own group g hides.
func (m Model) hides(g GroupRow) (GroupRow, bool) {
	if !g.own() {
		return GroupRow{}, false
	}
	for _, f := range m.fixed {
		if f.Name == g.Name && f.vmchamps() {
			return f, true
		}
	}
	return GroupRow{}, false
}

// hiddenBy is the own group that hides g (one of vmchamp's).
func (m Model) hiddenBy(g GroupRow) (GroupRow, bool) {
	if !g.vmchamps() {
		return GroupRow{}, false
	}
	for _, o := range m.groups {
		if o.Name == g.Name {
			return o, true
		}
	}
	return GroupRow{}, false
}

// groupErr is why own group g cannot be used, "" if it can.
func (m Model) groupErr(g GroupRow) string {
	if !g.own() {
		if _, broken, ok := m.rs.Group(g.Name); ok && broken != "" && !g.vmchamps() {
			return broken
		}
		return g.G.Broken
	}
	if _, errs := egress.CheckGroup(g.group()); len(errs) > 0 {
		return errs[0].Error()
	}
	for _, o := range slices.Concat(m.groups, m.fixed) {
		if o.Name == g.Name && o.Origin != g.Origin && !o.vmchamps() {
			return fmt.Sprintf("%s is defined twice, %s and %s: a name means the same everywhere", g.Name, g.Origin, o.Origin)
		}
	}
	if _, broken, ok := m.rs.Group(g.Name); ok && broken != "" {
		return broken
	}
	return ""
}

// kindOf is what g holds.
func kindOf(g GroupRow) egress.GroupKind {
	if !g.own() {
		return g.G.Kind
	}
	k, _ := egress.CheckGroup(g.group())
	return k
}

// groupShort is g's content in short.
func (m Model) groupShort(g GroupRow) string {
	eg := g.group()
	if eg.Dynamic {
		return eg.Note
	}
	s := strings.Join(eg.Include, ", ")
	if len(eg.Exclude) > 0 {
		s += " without " + strings.Join(eg.Exclude, ", ")
	}
	return s
}

// usersOf are the projects whose rules use the global group name: the
// others' as saved, this project's as staged.
func (m Model) usersOf(name string) []string {
	var out []string
	for _, u := range m.users[name] {
		if u != m.cfg.Name {
			out = append(out, u)
		}
	}
	if !m.cfg.Global && len(m.ruleUses(name)) > 0 {
		out = append(out, m.cfg.Name)
	}
	slices.Sort(out)
	return out
}

// ruleUses are the numbers of the staged rules that use the group name
// (0 for an off one).
func (m Model) ruleUses(name string) []int {
	var out []int
	for i, it := range m.items {
		if usesGroup(it.Text, name) {
			out = append(out, m.num[i])
		}
	}
	return out
}

// projects is "3 projects", "1 project".
func projects(n int) string {
	if n == 1 {
		return "1 project"
	}
	return fmt.Sprintf("%d projects", n)
}

// jumpTo shows the groups with the cursor on the group name (the one
// the rules use: the user's over vmchamp's); "": where it was.
func (m *Model) jumpTo(name string) {
	m.gview.on, m.gview.open = true, gkey{}
	m.search.SetValue("")
	if name == "" {
		return // where it was the last time
	}
	rows := m.rows()
	at := -1
	for i, g := range rows {
		if g.Name == name && (at < 0 || g.own()) {
			at = i
		}
	}
	if at >= 0 {
		m.gview.cur = at
	} else {
		m.say("no group " + name)
	}
}

// groupsKey is a key on the groups pane (no question, no edit).
func (m Model) groupsKey(k string) (tea.Model, tea.Cmd) {
	g, ok := m.openGroup()
	if ok {
		return m.entriesKey(k, g)
	}
	rows := m.rows()
	vis := m.shownRows(rows)
	c := &m.gview.cur
	cur, has := m.curGroup()
	if k != "d" {
		m.gview.armed = gkey{}
	}
	switch k {
	case "q", "ctrl+c":
		return m.quit()
	case "ctrl+s":
		return m.saveKey()
	case "esc":
		switch {
		case m.search.Value() != "":
			m.search.SetValue("")
		case m.cfg.Global:
			return m.quit()
		default:
			return m.toRules()
		}
	case "@":
		if !m.cfg.Global {
			return m.toRules()
		}
	case "/":
		m.typing = true
		return m, m.search.Focus()
	case "up":
		*c = max(0, *c-1)
	case "down":
		*c = min(len(vis)-1, *c+1)
	case "pgup", "pgdown":
		*c = paged(k, *c, m.page(RulesPane), len(vis))
	case "home":
		*c = 0
	case "end":
		*c = max(0, len(vis)-1)
	case "e", "enter":
		if has {
			m.gview.open, m.gview.ecur, m.gview.etop = keyOf(cur), 0, 0
			if !cur.own() && k == "e" {
				m.say(whoseGroup(cur) + ": c makes a copy you can change")
			}
		}
	case "a":
		// A project's groups view: allow the group here (the global one
		// has no rules: a makes a new group there, as n).
		if !m.cfg.Global {
			if has && egress.WideGroup(cur.Name) {
				g := cur
				m.gview.wide = &g
				return m, nil
			}
			if has {
				return m.allowGroupHere(cur)
			}
			break
		}
		return m, m.startNew(nil)
	case "n":
		return m, m.startNew(nil)
	case "c":
		if has {
			if cur.group().Dynamic {
				m.say("nothing to copy")
				break
			}
			cp := cur
			return m, m.startNew(&cp)
		}
	case "d", "delete":
		if !has {
			break
		}
		if !cur.own() {
			m.say(whoseGroup(cur) + ": c makes a copy you can change")
			break
		}
		if m.gview.armed != keyOf(cur) && m.usedBy(cur) != "" {
			m.gview.armed = keyOf(cur)
			break
		}
		m.gview.armed = gkey{}
		i := m.ownIndex(keyOf(cur))
		m.groups = slices.Delete(slices.Clone(m.groups), i, i+1)
		m.analyze()
		m.say("deleted")
	}
	m.clampGroups()
	return m, nil
}

// toRules leaves the groups for the main view (rules and blocked); a
// rule waiting for a new group is edited again, without one.
func (m Model) toRules() (tea.Model, tea.Cmd) {
	if m.gview.rule != nil {
		return m, m.backToRule("")
	}
	m.gview.on, m.gview.open = false, gkey{}
	m.search.SetValue("")
	m.clamp()
	return m, nil
}

// whose is "the vmchamp", "feature docker's": who g is of, before its
// name.
func whose(g GroupRow) string {
	if g.Origin == egress.OriginShipped {
		return "the vmchamp"
	}
	return g.Origin + "'s"
}

// theirs is "the vmchamp one", "feature docker's": g, by who it is of.
func theirs(g GroupRow) string {
	if g.Origin == egress.OriginShipped {
		return "the vmchamp one"
	}
	return g.Origin + "'s"
}

// whoseGroup is "a vmchamp group", "feature docker's group".
func whoseGroup(g GroupRow) string {
	if g.Origin == egress.OriginShipped {
		return "a vmchamp group"
	}
	return g.Origin + "'s group"
}

// usedBy says which rules use own group g: "rule 2, rule 5 and 3 other
// projects"; "" none.
func (m Model) usedBy(g GroupRow) string {
	var who []string
	for _, n := range m.ruleUses(g.Name) {
		if n > 0 {
			who = append(who, fmt.Sprintf("rule %d", n))
		} else {
			who = append(who, "an off rule")
		}
	}
	if g.own() {
		others := slices.DeleteFunc(m.usersOf(g.Name), func(u string) bool { return u == m.cfg.Name && !m.cfg.Global })
		switch {
		case len(others) == 0:
		case m.cfg.Global:
			who = append(who, projects(len(others)))
		case len(others) == 1:
			who = append(who, "1 other project")
		default:
			who = append(who, fmt.Sprintf("%d other projects", len(others)))
		}
	}
	switch len(who) {
	case 0:
		return ""
	case 1:
		return who[0]
	}
	return strings.Join(who[:len(who)-1], ", ") + " and " + who[len(who)-1]
}

// saveKey is Ctrl+S: with global groups changed it asks first (they apply
// to other projects too).
func (m Model) saveKey() (tea.Model, tea.Cmd) {
	switch {
	case m.gview.rule != nil:
		m.say("finish the rule first (Esc)")
	case !m.Dirty():
		m.say("nothing changed")
	case len(m.globalChanged()) > 0:
		m.gview.save = true
	default:
		m.save(false)
	}
	return m, nil
}

func (m Model) saveAskKey(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "y", "ctrl+s", "enter":
		m.gview.save = false
		m.save(false)
	case "esc", "n", "q":
		m.gview.save = false
	}
	m.clampGroups()
	return m, nil
}

// globalNote is what saving the global groups changes for others:
// "@mirrors applies to 3 projects: a, b, c".
func (m Model) globalNote() []string {
	var out []string
	for _, n := range m.globalChanged() {
		us := m.usersOf(n)
		switch len(us) {
		case 0:
			out = append(out, n+": global, used by no project yet")
		default:
			out = append(out, fmt.Sprintf("%s applies to %s: %s", n, projects(len(us)), strings.Join(us, ", ")))
		}
	}
	return out
}

// entriesKey is a key on the entries of group g.
func (m Model) entriesKey(k string, g GroupRow) (tea.Model, tea.Cmd) {
	c := &m.gview.ecur
	n := len(g.Entries)
	if !g.own() {
		n = len(g.G.Include) + len(g.G.Exclude)
	}
	*c = max(0, min(*c, n-1)) // on an entry, whatever left it where
	switch k {
	case "q", "ctrl+c":
		return m.quit()
	case "ctrl+s":
		return m.saveKey()
	case "esc":
		return m.closeGroup()
	case "@":
		if m.cfg.Global {
			break
		}
		mm, cmd := m.closeGroup()
		if m := mm.(Model); m.gview.on {
			return m.toRules()
		}
		return mm, cmd
	case "up":
		*c = max(0, *c-1)
	case "down":
		*c = min(n-1, *c+1)
	case "pgup", "pgdown":
		*c = paged(k, *c, m.page(RulesPane), n)
	case "home":
		*c = 0
	case "end":
		*c = max(0, n-1)
	case "e", "enter", "a", "d", "delete":
		if !g.own() {
			m.say(whoseGroup(g) + ": c makes a copy you can change")
			break
		}
		switch {
		case k == "a":
			return m, m.startEntry(min(n, *c+1), true)
		case n == 0:
		case k == "e" || k == "enter":
			return m, m.startEntry(*c, false)
		default:
			*c = min(*c, n-1)
			e := g.Entries[*c]
			if e.Word == "include" && len(g.group().Include) == 1 {
				m.say("the last include: d on the group deletes it")
				break
			}
			i := m.ownIndex(keyOf(g))
			m.groups[i].Entries = slices.Delete(slices.Clone(g.Entries), *c, *c+1)
			n-- // the cursor stays on a row: d on the last one moves it up
			m.analyze()
			m.say("deleted")
		}
	case "c":
		if g.group().Dynamic {
			m.say("nothing to copy")
			break
		}
		cp := g
		return m, m.startNew(&cp)
	}
	m.gview.ecur = max(0, min(m.gview.ecur, n-1))
	return m, nil
}

// closeGroup leaves the entries of the open group: a new group without
// an include goes again; with a rule waiting for it, back to the rule.
func (m Model) closeGroup() (tea.Model, tea.Cmd) {
	g, _ := m.openGroup()
	m.gview.open = gkey{}
	name := g.Name
	if g.own() && g.isNew && len(g.group().Include) == 0 {
		i := m.ownIndex(keyOf(g))
		m.groups = slices.Delete(slices.Clone(m.groups), i, i+1)
		m.analyze()
		name = ""
	}
	if m.gview.rule != nil {
		return m, m.backToRule(name)
	}
	m.clampGroups()
	if i := slices.IndexFunc(m.rows(), func(r GroupRow) bool { return keyOf(r) == keyOf(g) }); i >= 0 && name != "" {
		m.search.SetValue("")
		m.gview.cur = i
	}
	return m, nil
}

// startNew asks for the name of a new global group (a copy of cp, if
// not nil).
func (m *Model) startNew(cp *GroupRow) tea.Cmd {
	m.gview.copyOf = cp
	m.gview.naming = true
	m.edit = textinput.New()
	m.edit.Prompt = ""
	m.edit.CharLimit = 64
	v := "@"
	switch {
	case m.gview.copyOf != nil && m.gview.copyOf.own():
		v = m.gview.copyOf.Name + "-copy"
	case m.gview.copyOf != nil:
		v = m.gview.copyOf.Name + "-extra"
	case m.gview.rule != nil && strings.HasPrefix(m.gview.rule.tok, "@"):
		v = strings.ToLower(m.gview.rule.tok)
	}
	m.edit.SetValue(v)
	m.edit.CursorEnd()
	m.checkName()
	return m.edit.Focus()
}

// checkName checks the new group's name: editErr is why it cannot be.
func (m *Model) checkName() {
	m.editErr = ""
	name := strings.TrimSpace(m.edit.Value())
	if name == "@" || name == "" {
		return
	}
	if err := egress.CheckGroupName(name); err != nil {
		m.editErr = err.Error()
		return
	}
	for _, g := range slices.Concat(m.groups, m.fixed) {
		if g.Name == name && !g.vmchamps() {
			m.editErr = fmt.Sprintf("%s is a group of %s already: a name means the same everywhere", name, g.Origin)
			if g.own() {
				m.editErr = name + " is a global group already: a name means the same everywhere"
			}
			return
		}
	}
}

func (m Model) nameKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "ctrl+c":
		m.gview.naming, m.gview.copyOf, m.editErr = false, nil, ""
		if m.gview.rule != nil {
			return m, m.backToRule("")
		}
		return m, nil
	case "enter":
		m.checkName()
		name := strings.TrimSpace(m.edit.Value())
		if name == "@" || name == "" {
			m.editErr = "want a name: @ and lower case letters, digits, - or _"
		}
		if m.editErr != "" {
			return m, nil
		}
		g := GroupRow{Name: name, Origin: egress.OriginGlobal, isNew: true}
		if cp := m.gview.copyOf; cp != nil {
			eg := cp.group()
			for _, e := range eg.Include {
				g.Entries = append(g.Entries, Entry{Word: "include", Value: e})
			}
			for _, e := range eg.Exclude {
				g.Entries = append(g.Entries, Entry{Word: "exclude", Value: e})
			}
		}
		m.gview.naming, m.gview.copyOf = false, nil
		m.groups = append(slices.Clone(m.groups), g)
		m.analyze()
		m.search.SetValue("")
		m.gview.open, m.gview.ecur, m.gview.etop = keyOf(g), 0, 0
		if len(g.Entries) == 0 {
			return m, m.startEntry(0, true)
		}
		m.say("copied")
		return m, nil
	}
	var cmd tea.Cmd
	m.edit, cmd = m.edit.Update(msg)
	m.checkName()
	return m, cmd
}

// startEntry edits entry i of the open group (adding: a new one there).
func (m *Model) startEntry(i int, adding bool) tea.Cmd {
	g, _ := m.openGroup()
	v := "include "
	if adding && len(g.Entries) > 0 && i > 0 && g.Entries[i-1].Word == "exclude" {
		v = "exclude "
	}
	if !adding {
		v = g.Entries[i].text()
	}
	m.gview.editing, m.gview.adding, m.gview.editAt, m.editErr, m.sugSel = true, adding, i, "", 0
	m.gview.ecur = i
	m.edit = textinput.New()
	m.edit.Prompt = ""
	m.edit.CharLimit = 300
	m.edit.SetValue(v)
	m.edit.CursorEnd()
	m.checkEntry()
	return m.edit.Focus()
}

// typedEntry is the entry being edited, as typed; ok false if it is no
// entry (yet): editErr says why.
func (m Model) typedEntry() (Entry, string) {
	body, note, _ := strings.Cut(m.edit.Value(), "#")
	f := strings.Fields(strings.ToLower(body))
	switch {
	case len(f) == 0:
		return Entry{}, ""
	case len(f) == 1 && (f[0] == "include" || f[0] == "exclude"):
		return Entry{}, "want " + f[0] + " and an entry: a network, a name or a port"
	case len(f) == 1:
		return Entry{Word: "include", Value: f[0], Note: strings.TrimSpace(note)}, ""
	case f[0] != "include" && f[0] != "exclude":
		return Entry{}, f[0] + ": want include or exclude"
	case len(f) > 2:
		return Entry{}, "one entry per line"
	}
	return Entry{Word: f[0], Value: f[1], Note: strings.TrimSpace(note)}, ""
}

// withEntry is the open group's entries with e in place of the one
// edited (or new there).
func (m Model) withEntry(g GroupRow, e Entry) []Entry {
	es := slices.Clone(g.Entries)
	if m.gview.adding {
		return slices.Insert(es, min(m.gview.editAt, len(es)), e)
	}
	es[m.gview.editAt] = e
	return es
}

// checkEntry checks the entry being edited as its group would read it.
func (m *Model) checkEntry() {
	m.editErr = ""
	e, why := m.typedEntry()
	if why != "" || e.Value == "" {
		m.editErr = why
		return
	}
	g, _ := m.openGroup()
	for i, o := range g.Entries {
		if (m.gview.adding || i != m.gview.editAt) && o.Word == e.Word && o.Value == e.Value {
			m.editErr = "already there"
			return
		}
	}
	g.Entries = m.withEntry(g, e)
	if _, errs := egress.CheckGroup(g.group()); len(errs) > 0 {
		m.editErr = errs[0].Error()
	}
}

func (m Model) entryKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	g, _ := m.openGroup()
	switch msg.String() {
	case "esc":
		m.gview.editing = false
		m.editErr = ""
		if m.gview.adding && g.isNew && len(g.Entries) == 0 {
			return m.closeGroup()
		}
		if m.gview.adding {
			// Back on the entry a was pressed on: the new one's place
			// may be past the last entry.
			m.gview.ecur = max(0, min(m.gview.editAt-1, len(g.Entries)-1))
		}
		return m, nil
	case "ctrl+c":
		m.gview.editing = false
		return m.quit()
	case "tab", "right":
		if msg.String() == "tab" || cursorAt(m.edit) == len(m.edit.Value()) {
			if m.acceptEntry() {
				m.checkEntry()
				return m, nil
			}
		}
		if msg.String() == "tab" {
			return m, nil
		}
	case "up":
		m.sugSel = max(0, m.sugSel-1)
		return m, nil
	case "down":
		_, items := m.entrySuggestions()
		m.sugSel = min(max(0, len(items)-1), m.sugSel+1)
		return m, nil
	case "pgup", "pgdown":
		_, items := m.entrySuggestions()
		m.sugSel = paged(msg.String(), m.sugSel, dropRows, len(items))
		return m, nil
	case "enter":
		if m.checkEntry(); m.editErr != "" && m.acceptEntry() {
			m.checkEntry()
			return m, nil
		}
		e, _ := m.typedEntry()
		if m.editErr != "" || e.Value == "" {
			if m.editErr == "" {
				m.editErr = "want include or exclude and an entry: a network, a name or a port"
			}
			return m, nil
		}
		es := m.withEntry(g, e)
		// Includes first, then the excludes, as the file has them.
		slices.SortStableFunc(es, func(a, b Entry) int {
			return map[bool]int{true: 1, false: 0}[a.Word == "exclude"] - map[bool]int{true: 1, false: 0}[b.Word == "exclude"]
		})
		i := m.ownIndex(keyOf(g))
		m.groups[i].Entries = es
		m.gview.editing = false
		m.gview.ecur = slices.Index(es, e)
		m.analyze()
		if m.gview.adding {
			m.say("added")
		} else {
			m.say("changed")
		}
		return m, nil
	}
	var cmd tea.Cmd
	m.edit, cmd = m.edit.Update(msg)
	m.sugSel = 0
	m.checkEntry()
	return m, cmd
}

// entrySuggestions are what fits the word at the cursor of the entry
// being edited: include or exclude, then what was blocked that fits
// the group's kind.
func (m Model) entrySuggestions() (tok string, items []sugg) {
	v := m.edit.Value()
	idx, tok, _ := word(v, cursorAt(m.edit))
	var all []sugg
	switch idx {
	case 0:
		all = []sugg{{"include", "it holds this"}, {"exclude", "but not this (after the includes)"}}
	case 1:
		// The kind of the group without the entry edited.
		g, _ := m.openGroup()
		if !m.gview.adding && m.gview.editAt < len(g.Entries) {
			g.Entries = slices.Delete(slices.Clone(g.Entries), m.gview.editAt, m.gview.editAt+1)
		}
		var kind egress.GroupKind
		if len(g.group().Include) > 0 {
			kind = kindOf(g)
		}
		seen := map[string]bool{}
		for _, t := range m.shownBlocks() {
			f := strings.Fields(t.Allow)
			if len(f) < 3 {
				continue
			}
			tgt, ports, _ := strings.Cut(f[2], ":")
			add := func(s string, k egress.GroupKind) {
				if s == "" || strings.HasPrefix(s, "@") || seen[s] || kind != 0 && kind != k {
					return
				}
				seen[s] = true
				all = append(all, sugg{s, fmt.Sprintf("blocked %d×", t.Count)})
			}
			if strings.HasPrefix(f[1], "name/") {
				add(tgt, egress.GroupName)
			} else {
				add(tgt, egress.GroupAddr)
			}
			add(ports, egress.GroupPort)
		}
	default:
		return tok, nil
	}
	return tok, filterSugg(all, tok)
}

// filterSugg are the candidates of all that fit tok: those it starts,
// then those that have it.
func filterSugg(all []sugg, tok string) []sugg {
	lt := strings.ToLower(tok)
	var pre, sub []sugg
	for _, c := range all {
		lc := strings.ToLower(c.text)
		switch {
		case lc == lt:
		case strings.HasPrefix(lc, lt):
			pre = append(pre, c)
		case lt != "" && strings.Contains(lc, lt):
			sub = append(sub, c)
		}
	}
	return slices.Concat(pre, sub)
}

// acceptEntry puts the pick in place of the word at the cursor (a space
// after include or exclude). False: nothing to take.
func (m *Model) acceptEntry() bool {
	tok, items := m.entrySuggestions()
	if len(items) == 0 {
		return false
	}
	c := items[min(m.sugSel, len(items)-1)]
	v := m.edit.Value()
	pos := cursorAt(m.edit)
	idx, _, _ := word(v, pos)
	before, after := v[:pos-len(tok)], v[pos:]
	ins := c.text
	if idx == 0 && !strings.HasPrefix(after, " ") {
		ins += " "
	}
	m.edit.SetValue(before + ins + after)
	setCursorAt(&m.edit, len(before)+len(ins))
	m.sugSel = 0
	return true
}

// toNewGroup leaves the rule being edited for a new group (+ new
// group…): it comes back with the group's name at the target.
func (m *Model) toNewGroup(tok string) tea.Cmd {
	m.gview.rule = &ruleSave{edit: m.edit, at: m.editAt, adding: m.adding, tok: tok}
	m.editing = false
	m.gview.on, m.gview.open = true, gkey{}
	return m.startNew(nil)
}

// backToRule edits the rule again; name: the new group, at the target.
func (m *Model) backToRule(name string) tea.Cmd {
	r := m.gview.rule
	m.gview.rule = nil
	m.gview.on, m.gview.open, m.gview.naming = false, gkey{}, false
	m.edit, m.editAt, m.adding, m.editing = r.edit, r.at, r.adding, true
	if name != "" {
		v := m.edit.Value()
		pos := cursorAt(m.edit)
		before, after := v[:pos-len(r.tok)], v[pos:]
		ins := name
		if f := strings.Fields(before); len(f) > 1 && strings.ToLower(f[1]) != "ip/icmp" && !strings.HasPrefix(after, ":") {
			ins += ":"
		}
		m.edit.SetValue(before + ins + after)
		setCursorAt(&m.edit, len(before)+len(ins))
	}
	m.sugSel = 0
	m.analyze()
	m.check()
	return m.edit.Focus()
}

// clampGroups keeps the cursors of the groups on rows.
func (m *Model) clampGroups() {
	n := len(m.shownRows(m.rows()))
	m.gview.cur = max(0, min(m.gview.cur, n-1))
	if g, ok := m.openGroup(); ok {
		m.gview.ecur = max(0, min(m.gview.ecur, len(g.Entries)-1))
	} else {
		m.gview.open = gkey{}
	}
}
