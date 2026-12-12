package filtertui

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// startEdit edits row i in place, as its line in the rules file (an
// off rule without its leading #).
func (m *Model) startEdit(i int, adding bool) tea.Cmd {
	m.editing, m.adding, m.editAt, m.editErr, m.sugSel = true, adding, i, "", 0
	m.edit = textinput.New()
	m.edit.Prompt = ""
	m.edit.CharLimit = 1000
	it := m.items[i]
	v := it.Text
	if it.Note != "" {
		v += "  # " + it.Note
	}
	m.edit.SetValue(v)
	m.edit.CursorEnd()
	m.check()
	return m.edit.Focus()
}

func (m Model) editKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		if m.adding {
			m.items = slices.Delete(m.items, m.editAt, m.editAt+1)
		}
		m.editing = false
		m.analyze()
		m.clamp()
		return m, nil
	case "ctrl+c":
		m.editing = false
		if m.adding {
			m.items = slices.Delete(m.items, m.editAt, m.editAt+1)
		}
		m.analyze()
		return m.quit()
	case "tab", "right":
		if msg.String() == "tab" || cursorAt(m.edit) == len(m.edit.Value()) {
			if m.accept() {
				m.check()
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
		_, items := m.suggestions()
		m.sugSel = min(max(0, len(items)-1), m.sugSel+1)
		return m, nil
	case "pgup", "pgdown":
		_, items := m.suggestions()
		m.sugSel = paged(msg.String(), m.sugSel, dropRows, len(items))
		return m, nil
	case "enter":
		// While the rule does not read yet, Enter takes the pick like
		// Tab; a rule that reads it takes as it is.
		if m.check(); m.editErr != "" && m.accept() {
			m.check()
			return m, nil
		}
		if m.editErr != "" || strings.TrimSpace(m.edit.Value()) == "" {
			if m.editErr == "" {
				m.editErr = "a rule is " + egress.Format
			}
			return m, nil
		}
		body, note, _ := strings.Cut(m.edit.Value(), "#")
		r, _ := m.rs.ParseLine(body)
		it := &m.items[m.editAt]
		it.Text, it.Note, it.Err = r.Text, strings.TrimSpace(note), ""
		m.editing = false
		m.analyze()
		if m.adding {
			m.say("added")
		} else {
			m.say("changed")
		}
		return m, nil
	}
	var cmd tea.Cmd
	m.edit, cmd = m.edit.Update(msg)
	m.sugSel = 0
	m.check()
	return m, cmd
}

// check reads the rule being edited: editErr is why it does not read
// ("" if it does, or is empty).
func (m *Model) check() {
	if !m.editing {
		return // left for a new group
	}
	m.editErr = ""
	body, _, _ := strings.Cut(m.edit.Value(), "#")
	if strings.TrimSpace(body) == "" {
		return
	}
	r, err := m.rs.ParseLine(body)
	if err != nil {
		m.editErr = err.Error()
		return
	}
	if j := m.has(r.Text, m.editAt); j >= 0 {
		if n := m.num[j]; n > 0 {
			m.editErr = fmt.Sprintf("already there: rule %d", n)
		} else {
			m.editErr = "already there"
		}
	}
}

// sugg is a completion candidate.
type sugg struct{ text, desc string }

var kinds = []sugg{
	{"name/https", "HTTPS to a name, the name is checked"},
	{"name/http", "plain HTTP to a name, the Host is checked"},
	{"ip/tcp", "TCP to an address, a net or a name's addresses"},
	{"ip/udp", "UDP to an address, a net or a name's addresses"},
	{"ip/icmp", "ping an address or a net"},
}

// word is the place of the word at the cursor of v (pos): 0 the action,
// 1 the kind, 2 the target, and the word up to the cursor; -1 in the
// note.
func word(v string, pos int) (idx int, tok string, fields []string) {
	before := v[:min(pos, len(v))]
	if strings.Contains(before, "#") {
		return -1, "", nil
	}
	f := strings.Fields(before)
	idx = len(f)
	last, _ := utf8.DecodeLastRuneInString(before)
	if !unicode.IsSpace(last) && len(f) > 0 {
		idx, tok = len(f)-1, f[len(f)-1]
	}
	return idx, tok, f
}

// suggestions are what fits the word at the cursor (tok, the part of
// it to complete) best first: allow or deny, the kinds, at the target
// the blocked names then the groups with their contents, after the
// colon the port groups (the kind's own first).
func (m Model) suggestions() (tok string, items []sugg) {
	v := m.edit.Value()
	idx, tok, f := word(v, cursorAt(m.edit))
	var all []sugg
	switch idx {
	case 0:
		all = []sugg{{"allow", "let it through"}, {"deny", "refuse it (above a wider allow)"}}
	case 1:
		all = kinds
	case 2:
		kind := strings.ToLower(f[1])
		if i := strings.Index(tok, ":"); i >= 0 {
			if kind == "ip/icmp" {
				return tok, nil
			}
			tok = tok[i+1:]
			all = m.portSuggestions(kind)
			break
		}
		all = m.targetSuggestions(kind)
		// Last: a new group, while no name is typed or a group's is.
		if tok == "" || strings.HasPrefix(tok, "@") {
			return tok, append(filterSugg(all, tok), sugg{newGroup, "make a global one"})
		}
	default:
		return tok, nil
	}
	return tok, filterSugg(all, tok)
}

// targetSuggestions are the targets for kind: what was blocked as it
// (by name for name/), then the groups that fit.
func (m Model) targetSuggestions(kind string) []sugg {
	var out []sugg
	seen := map[string]bool{}
	for _, t := range m.shownBlocks() {
		f := strings.Fields(t.Allow)
		if len(f) < 3 {
			continue
		}
		if f[1] != kind && !(strings.HasPrefix(kind, "name/") && strings.HasPrefix(f[1], "name/")) {
			continue
		}
		tgt, _, _ := strings.Cut(f[2], ":")
		if seen[tgt] {
			continue
		}
		seen[tgt] = true
		out = append(out, sugg{tgt, fmt.Sprintf("blocked %d×", t.Count)})
	}
	name := strings.HasPrefix(kind, "name/")
	for _, pass := range []egress.GroupKind{egress.GroupAddr, egress.GroupName} {
		if name && pass == egress.GroupAddr {
			continue
		}
		for _, g := range m.rs.Groups() {
			if g.Kind != pass || !name && g.Kind == egress.GroupName && len(g.Exclude) > 0 {
				continue
			}
			out = append(out, sugg{g.Name, m.groupDesc(g)})
		}
	}
	return out
}

// portSuggestions are the port groups, the kind's own first.
func (m Model) portSuggestions(kind string) []sugg {
	var out []sugg
	first := map[string]string{"name/https": "@https", "name/http": "@http"}[kind]
	for _, g := range m.rs.Groups() {
		if g.Kind != egress.GroupPort {
			continue
		}
		s := sugg{g.Name, m.groupDesc(g)}
		if g.Name == first {
			out = slices.Insert(out, 0, s)
		} else {
			out = append(out, s)
		}
	}
	return out
}

// groupDesc is what g holds, short.
func (m Model) groupDesc(g egress.Group) string {
	if g.Kind == egress.GroupAddr && g.Note != "" {
		return g.Note
	}
	if c, ok := m.rs.Content(g.Name, m.cfg.LAN); ok && len(c) > 0 {
		return strings.Join(c, ", ")
	}
	return g.Note
}

// accept puts the pick in place of the word at the cursor and goes on
// to the next part: a space after the action and the kind, a colon
// after a target (the port comes next). False: nothing to take.
func (m *Model) accept() bool {
	tok, items := m.suggestions()
	if len(items) == 0 {
		return false
	}
	c := items[min(m.sugSel, len(items)-1)]
	if c.text == newGroup {
		m.toNewGroup(tok)
		return true
	}
	v := m.edit.Value()
	pos := cursorAt(m.edit)
	idx, _, f := word(v, pos)
	before, after := v[:pos-len(tok)], v[pos:]
	ins := c.text
	switch {
	case idx < 2 && !strings.HasPrefix(after, " "):
		ins += " "
	case idx == 2 && !strings.Contains(v[:pos], ":") && len(f) > 1 && strings.ToLower(f[1]) != "ip/icmp" && !strings.HasPrefix(after, ":"):
		ins += ":"
	}
	m.edit.SetValue(before + ins + after)
	setCursorAt(&m.edit, len(before)+len(ins))
	m.sugSel = 0
	return true
}

// aligned lays out a rule being typed in the columns of the other rows
// (widths: action 5 wide, kind 10; an entry's word 7) and says where
// the cursor at pos shows.
func aligned(v string, pos int, widths []int) (string, int) {
	var b strings.Builder
	dpos := -1
	i := 0
	for t := 0; t <= len(widths); t++ {
		start := i
		for i < len(v) && v[i] == ' ' {
			i++
		}
		if dpos < 0 && pos >= start && pos < i {
			dpos = b.Len()
		}
		if i >= len(v) {
			break
		}
		j := i
		if t == len(widths) {
			j = len(v) // the rest as it is
		} else {
			for j < len(v) && v[j] != ' ' {
				j++
			}
		}
		if dpos < 0 && pos >= i && pos <= j && (pos < j || j == len(v) || t == len(widths)) {
			dpos = b.Len() + pos - i
		}
		b.WriteString(v[i:j])
		if t < len(widths) && j < len(v) {
			if dpos < 0 && pos == j {
				dpos = b.Len()
			}
			b.WriteString(strings.Repeat(" ", max(1, widths[t]+1-(j-i))))
		}
		i = j
	}
	if dpos < 0 {
		dpos = b.Len()
	}
	return b.String(), dpos
}
