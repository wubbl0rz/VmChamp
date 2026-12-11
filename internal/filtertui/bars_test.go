package filtertui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
)

func TestThumb(t *testing.T) {
	for _, c := range []struct {
		s        scrolled
		h        int
		at, size int
		ok       bool
	}{
		{scrolled{n: 5, top: 0, shown: 5}, 10, 0, 0, false},  // all in view
		{scrolled{n: 0, top: 0, shown: 0}, 10, 0, 0, false},  // empty
		{scrolled{n: 20, top: 0, shown: 10}, 10, 0, 5, true}, // half in view, on top
		{scrolled{n: 20, top: 10, shown: 10}, 10, 5, 5, true},
		{scrolled{n: 100, top: 0, shown: 10}, 10, 0, 1, true},
		{scrolled{n: 100, top: 90, shown: 10}, 10, 9, 1, true},
		{scrolled{n: 100, top: 1, shown: 10}, 10, 1, 1, true},  // not on top: not at the top
		{scrolled{n: 100, top: 89, shown: 10}, 10, 8, 1, true}, // not at the end: not at the bottom
		{scrolled{n: 1000, top: 500, shown: 10}, 10, 5, 1, true},
		{scrolled{n: 7, top: 1, shown: 6}, 6, 1, 5, true},
	} {
		at, size, ok := c.s.thumb(c.h)
		if at != c.at || size != c.size || ok != c.ok {
			t.Errorf("%+v on %d: at %d size %d ok %v, want %d %d %v", c.s, c.h, at, size, ok, c.at, c.size, c.ok)
		}
	}
}

func TestKeyRows(t *testing.T) {
	keys := []string{"aaaa", "bbbb", "cccc", "dddd"}
	if got := keyRows(keys, 80); got != " aaaa  bbbb  cccc  dddd" {
		t.Errorf("%q", got)
	}
	if got := keyRows(keys, 12); got != " aaaa  bbbb\n cccc  dddd" {
		t.Errorf("%q", got)
	}
}

// manyEnv has 30 rules, 20 blocks and a global group of 25 entries.
func manyEnv() *fakeEnv {
	var b, g strings.Builder
	for i := range 30 {
		fmt.Fprintf(&b, "allow name/https host%02d.example.org:@https\n", i)
	}
	g.WriteString("group @big\n")
	for i := range 25 {
		fmt.Fprintf(&g, "  include 10.%d.0.0/16\n", i)
	}
	var bl []blocks.Target
	for i := range 20 {
		h := fmt.Sprintf("b%02d.example.com", i)
		bl = append(bl, blocks.Target{Target: h + ":443", Count: 1, Last: now, Allow: "allow name/https " + h + ":@https"})
	}
	return &fakeEnv{file: []byte(b.String()), global: []byte(g.String()), blks: bl}
}

// boxBar is the right edge of the box titled title in view v (plain):
// a rune per line inside it, '│' or '┃'.
func boxBar(t *testing.T, v, title string) string {
	t.Helper()
	lines := strings.Split(v, "\n")
	for i, l := range lines {
		start := strings.Index(l, "╭─ "+title+" ")
		if start < 0 {
			continue
		}
		col := len([]rune(l[:start]))
		end := col
		for rl := []rune(l); end < len(rl) && rl[end] != '╮'; end++ {
		}
		var bar []rune
		for _, x := range lines[i+1:] {
			r := []rune(x)
			if end >= len(r) || r[col] == '╰' {
				break
			}
			bar = append(bar, r[end])
		}
		return string(bar)
	}
	t.Fatalf("no box %q in\n%s", title, v)
	return ""
}

func sized(m Model, w, h int) Model {
	mm, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return mm.(Model)
}

// Every list that scrolls has a scrollbar on its box's right border:
// its thumb as long as the share in view, where the view is; no "… N
// more" line any more.
func TestScrollbars(t *testing.T) {
	m := sized(newModel(t, manyEnv(), RulesPane), 80, 24)
	v := ansiStrip(m.View())
	if strings.Contains(v, "more") {
		t.Errorf("a more line:\n%s", v)
	}
	rb := boxBar(t, v, "rules")
	if !strings.HasPrefix(rb, "┃") || strings.Count(rb, "┃") >= len([]rune(rb)) || strings.HasSuffix(rb, "┃") {
		t.Errorf("rules on top: bar %q\n%s", rb, v)
	}
	// rows shown / 30 of the track, rounded
	rows := len([]rune(rb))
	if n, want := strings.Count(rb, "┃"), (rows*rows+15)/30; n != want {
		t.Errorf("thumb %d long, want %d: %q", n, want, rb)
	}
	if bb := boxBar(t, v, "blocked"); !strings.HasPrefix(bb, "┃") {
		t.Errorf("blocked: bar %q", bb)
	}
	// At the end: the thumb at the bottom.
	m, _ = press(m, "end")
	if rb := boxBar(t, ansiStrip(m.View()), "rules"); !strings.HasSuffix(rb, "┃") || strings.HasPrefix(rb, "┃") {
		t.Errorf("rules at the end: bar %q", rb)
	}
	// In the middle: neither.
	m, _ = press(m, "home")
	for range 15 {
		m, _ = press(m, "down")
	}
	if rb := boxBar(t, ansiStrip(m.View()), "rules"); strings.HasSuffix(rb, "┃") || strings.HasPrefix(rb, "┃") || !strings.Contains(rb, "┃") {
		t.Errorf("rules in the middle: bar %q", rb)
	}
	// A short list: no bar.
	short := sized(newModel(t, &fakeEnv{file: []byte(sample)}, RulesPane), 80, 24)
	if rb := boxBar(t, ansiStrip(short.View()), "rules"); strings.Contains(rb, "┃") {
		t.Errorf("short list: bar %q", rb)
	}

	// The groups, and a group's entries.
	g, _ := press(m, "@")
	g = sized(g, 80, 24)
	gv := ansiStrip(g.View())
	if strings.Contains(gv, "more") || !strings.HasPrefix(boxBar(t, gv, "groups"), "┃") {
		t.Errorf("groups:\n%s", gv)
	}
	g, _ = press(g, "/")
	g = typeText(g, "big")
	g, _ = press(g, "enter", "enter", "end")
	ev := ansiStrip(g.View())
	if eb := boxBar(t, ev, "groups ›"); !strings.HasSuffix(eb, "┃") || strings.Contains(ev, "more") {
		t.Errorf("entries at the end: bar %q\n%s", eb, ev)
	}
}

// The candidates under a rule being edited: more than 6 have a
// scrollbar at the list's right edge, that follows the pick.
func TestDropdownBar(t *testing.T) {
	m := sized(newModel(t, manyEnv(), RulesPane), 80, 24)
	m, _ = press(m, "a")
	m = typeText(m, "allow ip/tcp @")
	_, items := m.suggestions()
	if len(items) <= 6 {
		t.Fatalf("%d candidates", len(items))
	}
	bar := func(m Model) string {
		var out []rune
		for _, l := range m.editLines(78)[1:] {
			r := []rune(strings.TrimRight(ansiStrip(l), " "))
			out = append(out, r[len(r)-1])
		}
		return string(out)
	}
	if b := bar(m); len([]rune(b)) != 6 || !strings.HasPrefix(b, "┃") || strings.HasSuffix(b, "┃") || strings.Trim(b, "┃│") != "" {
		t.Errorf("on top: %q", b)
	}
	for range len(items) {
		m, _ = press(m, "down")
	}
	if b := bar(m); !strings.HasSuffix(b, "┃") || strings.HasPrefix(b, "┃") {
		t.Errorf("at the end: %q", b)
	}
	// The bar in one column on every line.
	col := -1
	for _, l := range m.editLines(78)[1:] {
		s := ansiStrip(l)
		c := len([]rune(s[:strings.LastIndexAny(s, "┃│")]))
		if col >= 0 && c != col {
			t.Errorf("bar in column %d and %d", col, c)
		}
		col = c
	}
	// Few candidates: no bar.
	m, _ = press(m, "esc", "a")
	m = typeText(m, "allow ip/tcp @priv")
	for _, l := range m.editLines(78)[1:] {
		if strings.ContainsAny(ansiStrip(l), "┃│") {
			t.Errorf("a bar with %d candidates: %q", len(m.dropdown(nil, 0, 78)), l)
		}
	}
}

// Page Up and Page Down move a page (the rows of the box) in every
// list: rules, blocked, the groups, a group's entries, the candidates.
func TestPageKeys(t *testing.T) {
	m := sized(newModel(t, manyEnv(), RulesPane), 80, 24)
	page := m.page(RulesPane)
	if page < 3 || page > 20 {
		t.Fatalf("page %d", page)
	}
	m, _ = press(m, "pgdown")
	if m.cur[RulesPane] != page {
		t.Errorf("rules: pgdown to %d, want %d", m.cur[RulesPane], page)
	}
	// The row at the cursor shows (the view scrolled with it).
	if v := ansiStrip(m.View()); !strings.Contains(v, fmt.Sprintf("host%02d.example.org", page)) {
		t.Errorf("row %d not shown:\n%s", page, v)
	}
	m, _ = press(m, "pgdown", "pgdown", "pgdown", "pgdown", "pgdown")
	if m.cur[RulesPane] != 29 {
		t.Errorf("rules: at the end %d", m.cur[RulesPane])
	}
	m, _ = press(m, "pgup")
	if m.cur[RulesPane] != 29-page {
		t.Errorf("rules: pgup to %d, want %d", m.cur[RulesPane], 29-page)
	}
	m, _ = press(m, "pgup", "pgup", "pgup", "pgup", "pgup", "pgup")
	if m.cur[RulesPane] != 0 {
		t.Errorf("rules: at the top %d", m.cur[RulesPane])
	}
	// Blocked: its own box (smaller, stacked).
	b, _ := press(m, "tab", "pgdown")
	if bp := b.page(BlockedPane); b.cur[BlockedPane] != bp || bp >= page {
		t.Errorf("blocked: pgdown to %d, page %d (rules %d)", b.cur[BlockedPane], bp, page)
	}
	// The groups list.
	g, _ := press(m, "@", "home", "pgdown")
	gp := g.page(RulesPane)
	if g.gview.cur != gp {
		t.Errorf("groups: pgdown to %d, want %d", g.gview.cur, gp)
	}
	g, _ = press(g, "pgup")
	if g.gview.cur != 0 {
		t.Errorf("groups: pgup to %d", g.gview.cur)
	}
	// A group's entries.
	e := cursorOn(t, g, "global", "@big")
	e, _ = press(e, "enter", "pgdown")
	if e.gview.ecur != gp {
		t.Errorf("entries: pgdown to %d, want %d", e.gview.ecur, gp)
	}
	e, _ = press(e, "pgdown", "pgdown", "pgdown")
	if e.gview.ecur != 24 {
		t.Errorf("entries: at the end %d", e.gview.ecur)
	}
	// The candidates: a page of 6.
	d, _ := press(m, "a")
	d = typeText(d, "allow ip/tcp @")
	d, _ = press(d, "pgdown")
	if d.sugSel != dropRows || !d.editing {
		t.Errorf("dropdown: pgdown to %d (editing %v)", d.sugSel, d.editing)
	}
	d, _ = press(d, "pgup")
	if d.sugSel != 0 || !d.editing {
		t.Errorf("dropdown: pgup to %d (editing %v)", d.sugSel, d.editing)
	}
	// An entry's candidates: pgdown stays in the entry.
	ee, _ := press(e, "a")
	if !ee.gview.editing {
		t.Fatal("no entry edited")
	}
	if ee, _ = press(ee, "pgdown"); !ee.gview.editing {
		t.Error("pgdown left the entry")
	}
}
