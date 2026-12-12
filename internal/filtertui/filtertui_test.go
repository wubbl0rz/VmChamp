package filtertui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/wubbl0rz/VmChamp/internal/asks"
	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
)

var srcs = []egress.GroupSource{egress.Shipped(nil, "")}

const sample = `# my rules
allow name/https github.com:@https  # CI
allow name/https @pypi:@https # pip

deny ip/tcp @private:@allports
allow ip/tcp 10.0.0.5/32:8080
# allow name/https @npm:@https  # later
#   allow name/https example.com:@https   # an example, not a rule
allow bogus
`

// fakeEnv is an Env in memory.
type fakeEnv struct {
	file    []byte
	blks    []blocks.Target
	writes  int
	global  []byte
	gwrites int
	users   map[string][]string
	ask     *asks.Ask   // the first ask, nil if none
	more    []*asks.Ask // more asks
	decided int
	cleared int
}

func (e *fakeEnv) Recorded() int { return len(e.blks) }
func (e *fakeEnv) ClearBlocks() error {
	e.blks = nil
	e.cleared++
	return nil
}

func (e *fakeEnv) ReadGlobal() ([]byte, error) { return bytes.Clone(e.global), nil }
func (e *fakeEnv) WriteGlobal(b []byte) error {
	e.global = bytes.Clone(b)
	e.gwrites++
	return nil
}
func (e *fakeEnv) GroupUsers(names []string) map[string][]string {
	out := map[string][]string{}
	for _, n := range names {
		out[n] = e.users[n]
	}
	return out
}

func (e *fakeEnv) ReadRules() ([]byte, error) { return bytes.Clone(e.file), nil }
func (e *fakeEnv) WriteRules(b []byte) error {
	e.file = bytes.Clone(b)
	e.writes++
	return nil
}
func (e *fakeEnv) Blocks() []blocks.Target { return e.blks }

func (e *fakeEnv) all() []*asks.Ask {
	if e.ask == nil {
		return e.more
	}
	return append([]*asks.Ask{e.ask}, e.more...)
}

func (e *fakeEnv) Asks() []asks.Ask {
	var out []asks.Ask
	for _, a := range e.all() {
		if a.State == asks.Open {
			out = append(out, *a)
		}
	}
	return out
}

func (e *fakeEnv) DecideAsk(rule string, asked time.Time, allow, untilStop bool) error {
	for _, a := range e.all() {
		f := asks.File{Asks: []asks.Ask{*a}}
		if f.Decide(rule, asked, allow, untilStop, now) {
			*a = f.Asks[0]
			e.decided++
			return nil
		}
	}
	return errors.New("no such ask")
}

var now = time.Date(2026, 12, 5, 18, 0, 0, 0, time.UTC)

func newModel(t *testing.T, env *fakeEnv, focus Pane) Model {
	t.Helper()
	m, err := New(Config{Name: "myproj", Mode: "filtered", Running: true, Template: "# template\n", Fixed: srcs, Focus: focus, Now: func() time.Time { return now }}, env)
	if err != nil {
		t.Fatal(err)
	}
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	return mm.(Model)
}

// keyMsg is the key message of k: a name (tab, enter, esc, up, down,
// shift+up, shift+down, home, end, ctrl+c, ctrl+s, pgup, pgdown) or text typed.
func keyMsg(k string) tea.KeyMsg {
	named := map[string]tea.KeyType{"tab": tea.KeyTab, "enter": tea.KeyEnter, "esc": tea.KeyEsc, "up": tea.KeyUp, "down": tea.KeyDown,
		"shift+up": tea.KeyShiftUp, "shift+down": tea.KeyShiftDown, "home": tea.KeyHome, "end": tea.KeyEnd, "ctrl+c": tea.KeyCtrlC, "ctrl+s": tea.KeyCtrlS, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "backspace": tea.KeyBackspace}
	if t, ok := named[k]; ok {
		return tea.KeyMsg{Type: t}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

// press sends the keys to m; the last command's message tells whether
// it quit.
func press(m Model, keys ...string) (Model, bool) {
	quit := false
	for _, k := range keys {
		m.done = false
		mm, _ := m.Update(keyMsg(k))
		m = mm.(Model)
		quit = m.done
	}
	return m, quit
}

func texts(m Model) []string {
	var out []string
	for _, it := range m.items {
		s := it.Text
		if it.Off {
			s = "off " + s
		}
		out = append(out, s)
	}
	return out
}

// The rows of a file: rules, off rules (# allow …, not an example
// indented in a comment), broken lines; and back unchanged.
func TestLoadBuildRoundTrip(t *testing.T) {
	items := load([]byte(sample), srcs)
	got := texts(Model{items: items})
	want := []string{"allow name/https github.com:@https", "allow name/https @pypi:@https", "deny ip/tcp @private:@allports",
		"allow ip/tcp 10.0.0.5/32:8080", "off allow name/https @npm:@https", "allow bogus"}
	if !slices.Equal(got, want) {
		t.Fatalf("rows %q", got)
	}
	if items[0].Note != "CI" || items[4].Note != "later" || items[5].Err == "" {
		t.Errorf("notes/errors: %+v", items)
	}
	if b := build([]byte(sample), items, items); string(b) != sample {
		t.Errorf("round trip:\n%s", b)
	}
	// A file without a last newline gets one only where it changes.
	if b := build([]byte("allow ip/tcp 1.2.3.4/32:22"), nil, nil); string(b) != "allow ip/tcp 1.2.3.4/32:22\n" {
		t.Errorf("%q", b)
	}
}

// Edits keep every other line: a deleted rule loses its line, a changed
// one is written anew, a new one goes after the row above it, moved
// rows swap their lines, an off rule is written as a comment.
func TestBuildChanges(t *testing.T) {
	read := load([]byte(sample), srcs)
	items := slices.Clone(read)
	items[1].Note = "pip and uv"            // changed
	items[4].Off = false                    // on
	items = slices.Delete(items, 5, 6)      // bogus goes
	items[2], items[3] = items[3], items[2] // moved
	items = slices.Insert(items, 1, Item{Text: "allow name/https a.org:@https", orig: -1})
	items = slices.Insert(items, 0, Item{Text: "deny name/https ads.org:@https", Off: true, orig: -1})
	got := string(build([]byte(sample), read, items))
	want := `# my rules
# deny name/https ads.org:@https
allow name/https github.com:@https  # CI
allow name/https a.org:@https
allow name/https @pypi:@https  # pip and uv

allow ip/tcp 10.0.0.5/32:8080
deny ip/tcp @private:@allports
allow name/https @npm:@https  # later
#   allow name/https example.com:@https   # an example, not a rule
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	// Into a file without rules: at the end.
	b := []byte("# x\n")
	got = string(build(b, nil, []Item{{Text: "allow ip/tcp 10.0.0.0/8:22", orig: -1}}))
	if got != "# x\nallow ip/tcp 10.0.0.0/8:22\n" {
		t.Errorf("%q", got)
	}
}

// Nothing is written before Ctrl+S; the header counts; Ctrl+S writes as
// build does, comments kept.
func TestStagingAndSave(t *testing.T) {
	env := &fakeEnv{file: []byte(sample)}
	m := newModel(t, env, RulesPane)
	m, _ = press(m, "down", "d")
	if env.writes != 0 || !m.Dirty() || !strings.Contains(m.header(), "−1") {
		t.Fatalf("staged: writes %d, header %q", env.writes, m.header())
	}
	m, _ = press(m, "t") // the row now at the cursor: deny @private, off
	if !m.items[1].Off || !strings.Contains(ansiStrip(m.header()), "+1 −1") {
		t.Fatalf("toggle: %q %q", texts(m), ansiStrip(m.header()))
	}
	m, _ = press(m, "ctrl+s")
	if env.writes != 1 || m.Dirty() || m.flash != "saved" {
		t.Fatalf("save: writes %d dirty %v flash %q", env.writes, m.Dirty(), m.flash)
	}
	if !strings.Contains(string(env.file), "# my rules\n") || strings.Contains(string(env.file), "@pypi") || !strings.Contains(string(env.file), "# deny ip/tcp @private:@allports\n") {
		t.Errorf("file:\n%s", env.file)
	}
	// Nothing changed: no write.
	m, _ = press(m, "ctrl+s")
	if env.writes != 1 || m.flash != "nothing changed" {
		t.Errorf("again: %d %q", env.writes, m.flash)
	}
}

// Moving rows only: "~order"; Shift+↑ on the first row does nothing.
func TestMoveOrder(t *testing.T) {
	env := &fakeEnv{file: []byte(sample)}
	m := newModel(t, env, RulesPane)
	m, _ = press(m, "shift+up")
	if m.cur[RulesPane] != 0 || m.Dirty() {
		t.Fatalf("moved above the first row: %q", texts(m))
	}
	m, _ = press(m, "shift+down")
	if !strings.Contains(m.header(), "~order") || m.cur[RulesPane] != 1 {
		t.Fatalf("header %q cur %d", m.header(), m.cur[RulesPane])
	}
}

// a adds an empty row, typed with completion: Tab takes the pick,
// Enter too while the rule does not read; a rule that reads Enter takes
// as it is.
func TestAddWithCompletion(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), blks: []blocks.Target{{Target: "files.example.net", Allow: "allow name/https files.example.net:@https", Count: 41, Last: now.Add(-13 * time.Second)}}}
	m := newModel(t, env, RulesPane)
	m, _ = press(m, "a")
	if !m.editing || !m.adding || m.editAt != 1 {
		t.Fatalf("a: editing %v at %d", m.editing, m.editAt)
	}
	if k, h := m.hint(); k != infoHint || !strings.Contains(h, "allow|deny") {
		t.Errorf("empty hint %v %q", k, h)
	}
	_, items := m.suggestions()
	if len(items) != 2 || items[0].text != "allow" {
		t.Fatalf("first word: %+v", items)
	}
	m, _ = press(m, "tab") // allow + space
	m, _ = press(m, "n")
	if _, items := m.suggestions(); len(items) != 2 || items[0].text != "name/https" {
		t.Fatalf("kinds: %+v", items)
	}
	m, _ = press(m, "enter") // not a rule yet: Enter takes the pick
	if m.edit.Value() != "allow name/https " {
		t.Fatalf("after kind: %q", m.edit.Value())
	}
	// At the target the blocked names come first, then the groups.
	_, items = m.suggestions()
	if len(items) < 3 || items[0].text != "files.example.net" || items[0].desc != "blocked 41×" || !slices.ContainsFunc(items, func(s sugg) bool { return s.text == "@pypi" }) {
		t.Fatalf("targets: %+v", items[:min(3, len(items))])
	}
	if slices.ContainsFunc(items, func(s sugg) bool { return s.text == "@private" || s.text == "@https" }) {
		t.Errorf("an address or port group for name/: %+v", items)
	}
	m, _ = press(m, "enter") // the blocked name, and the colon
	if m.edit.Value() != "allow name/https files.example.net:" {
		t.Fatalf("after target: %q", m.edit.Value())
	}
	_, items = m.suggestions()
	if items[0].text != "@https" {
		t.Errorf("ports: %+v", items)
	}
	// ↓ picks the next one; Tab takes it.
	m, _ = press(m, "down", "tab")
	if m.edit.Value() != "allow name/https files.example.net:"+items[1].text {
		t.Fatalf("down+tab: %q", m.edit.Value())
	}
	m, _ = press(m, "backspace")
	for range len(items[1].text) - 1 {
		m, _ = press(m, "backspace")
	}
	m, _ = press(m, "@https  # docs")
	if m.editErr != "" {
		t.Fatalf("valid rule: %q", m.editErr)
	}
	m, _ = press(m, "enter") // reads: taken as it is
	if m.editing || m.items[1].Text != "allow name/https files.example.net:@https" || m.items[1].Note != "docs" || m.flash != "added" {
		t.Fatalf("taken: %+v", m.items[1])
	}
	// Staged: the blocked pane does not offer it any more.
	if len(m.shownBlocks()) != 0 || env.writes != 0 {
		t.Errorf("blocks %d writes %d", len(m.shownBlocks()), env.writes)
	}
}

// Errors are those of the rule parser; a rule already there is one.
func TestEditErrors(t *testing.T) {
	env := &fakeEnv{file: []byte(sample)}
	m := newModel(t, env, RulesPane)
	m, _ = press(m, "a", "allow name/https @pypy:@https")
	if !strings.Contains(m.editErr, "@pypy: no such group") {
		t.Errorf("group: %q", m.editErr)
	}
	m, _ = press(m, "esc")
	if m.editing || len(m.items) != 6 || m.Dirty() {
		t.Fatalf("esc drops the new row: %q", texts(m))
	}
	m, _ = press(m, "a", "allow name/https github.com:@https")
	if m.editErr != "already there: rule 1" {
		t.Errorf("dup: %q", m.editErr)
	}
	m, _ = press(m, "enter")
	if !m.editing {
		t.Errorf("a duplicate was taken")
	}
	m, _ = press(m, "esc", "home", "e") // edit rule 1 in place
	if !m.editing || m.edit.Value() != "allow name/https github.com:@https  # CI" {
		t.Fatalf("e: %q", m.edit.Value())
	}
	m, _ = press(m, "enter")
	if m.Dirty() {
		t.Errorf("unchanged edit is a change")
	}
}

// Enter on a block stages its rule above the rule that denied it.
func TestAllowBlock(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), blks: []blocks.Target{
		{Target: "10.0.0.9:22", Allow: "allow ip/tcp 10.0.0.9/32:22", Count: 3, Last: now.Add(-time.Minute), Rule: 3, RuleText: "deny ip/tcp @private:@allports"},
		{Target: "new.org", Allow: "allow name/https new.org:@https", Count: 1, Last: now.Add(-time.Second)},
	}}
	m, c := clockModel(t, env)
	if v := ansiStrip(m.View()); !strings.Contains(v, "new.org") || !strings.Contains(v, "1×  now") || !strings.Contains(v, "3×  1m") {
		t.Fatalf("blocked pane:\n%s", v)
	}
	m, _ = press(m, "down", "enter") // newest first: the second is 10.0.0.9
	if m.items[2].Text != "allow ip/tcp 10.0.0.9/32:22" || m.items[3].Text != "deny ip/tcp @private:@allports" {
		t.Fatalf("above the deny: %q", texts(m))
	}
	// new.org slid under the cursor: Enter waits a moment (FLT-1).
	c.t = c.t.Add(2 * enterGuard)
	m, _ = press(m, "enter")
	if m.items[len(m.items)-1].Text != "allow name/https new.org:@https" {
		t.Errorf("last: %q", texts(m))
	}
	if len(m.shownBlocks()) != 0 || env.writes != 0 {
		t.Errorf("blocks %d writes %d", len(m.shownBlocks()), env.writes)
	}
}

// Quit with changes asks: Esc back, n discards, y saves.
func TestQuitAsks(t *testing.T) {
	env := &fakeEnv{file: []byte(sample)}
	m := newModel(t, env, RulesPane)
	m, quit := press(m, "q")
	if !quit {
		t.Fatal("q without changes did not quit")
	}
	m, _ = press(m, "d")
	m, quit = press(m, "q")
	if quit || !m.confirm || !strings.Contains(ansiStrip(m.View()), "Save the changes?") {
		t.Fatalf("no question")
	}
	m, _ = press(m, "esc")
	if m.confirm {
		t.Fatal("esc")
	}
	_, quit = press(m, "q", "n")
	if !quit || env.writes != 0 {
		t.Fatalf("n: quit %v writes %d", quit, env.writes)
	}
	_, quit = press(m, "q", "y")
	if !quit || env.writes != 1 {
		t.Fatalf("y: quit %v writes %d", quit, env.writes)
	}
}

// The file changed on disk since it was read: save asks; r reloads, y
// overwrites.
func TestSaveConflict(t *testing.T) {
	env := &fakeEnv{file: []byte(sample)}
	m := newModel(t, env, RulesPane)
	m, _ = press(m, "d")
	env.file = append(env.file, "allow name/https other.org:@https\n"...)
	m, _ = press(m, "ctrl+s")
	if !m.conflict || env.writes != 0 || !strings.Contains(ansiStrip(m.View()), "changed on disk") {
		t.Fatalf("no question")
	}
	m, _ = press(m, "esc")
	m, _ = press(m, "ctrl+s", "r")
	if m.Dirty() || m.items[len(m.items)-1].Text != "allow name/https other.org:@https" || env.writes != 0 {
		t.Fatalf("reload: %q", texts(m))
	}
	m, _ = press(m, "d")
	env.file = []byte("# changed\n" + sample)
	m, _ = press(m, "ctrl+s", "y")
	if env.writes != 1 || strings.Contains(string(env.file), "# changed") || strings.Contains(string(env.file), "github.com") {
		t.Errorf("overwrite:\n%s", env.file)
	}
	// From the quit question: it quits once overwritten.
	m, _ = press(m, "d", "q")
	env.file = append(env.file, "# x\n"...)
	m, _ = press(m, "y")
	if !m.conflict {
		t.Fatal("no conflict from quit")
	}
	if _, quit := press(m, "y"); !quit {
		t.Error("did not quit after the overwrite")
	}
}

// Hints: warning: for a rule that never matches and a shared host, the groups
// written out dim, error: for a line that does not read; the rows say
// "shadowed by N" and "invalid", no symbols.
func TestHints(t *testing.T) {
	env := &fakeEnv{file: []byte(sample)}
	m := newModel(t, env, RulesPane)
	want := []struct {
		k    hintKind
		text string
	}{{warnHint, "shared host github.com"}, {infoHint, "@pypi = pypi.org"}, {infoHint, "@private = "}, {warnHint, "never matches: rule 3 above"}, {infoHint, "@npm"}, {errHint, "a rule is allow|deny"}}
	for i, w := range want {
		k, h := m.hint()
		if k != w.k || !strings.Contains(h, w.text) {
			t.Errorf("row %d: %v %q, want %v %q", i, k, h, w.k, w.text)
		}
		m, _ = press(m, "down")
	}
	if v := ansiStrip(m.View()); !strings.Contains(v, "10.0.0.5/32:8080    shadowed by 3") || !strings.Contains(v, "allow bogus                          invalid") || strings.ContainsAny(v, "▶✘⚠") {
		t.Errorf("not shadowed by 3, invalid:\n%s", v)
	}
}

// Search narrows both panes; Esc clears it.
func TestSearch(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), blks: []blocks.Target{{Target: "pypi.org", Allow: "allow name/https pypi.org:@https", Count: 1, Last: now}}}
	m := newModel(t, env, RulesPane)
	m, _ = press(m, "/", "pyp", "enter")
	if len(m.visible(RulesPane)) != 1 || len(m.visible(BlockedPane)) != 1 {
		t.Fatalf("rules %d blocks %d", len(m.visible(RulesPane)), len(m.visible(BlockedPane)))
	}
	m, _ = press(m, "esc")
	if m.search.Value() != "" || len(m.visible(RulesPane)) != 6 {
		t.Errorf("esc: %q", m.search.Value())
	}
}

// The layout by size, and L by hand.
func TestLayout(t *testing.T) {
	for _, c := range []struct {
		w, h int
		want string
	}{{170, 30, "side"}, {150, 12, "side"}, {120, 30, "stacked"}, {149, 20, "tabs"}, {60, 40, "tabs"}} {
		if got := autoLayout(c.w, c.h); got != c.want {
			t.Errorf("%dx%d: %s, want %s", c.w, c.h, got, c.want)
		}
	}
	m := newModel(t, &fakeEnv{file: []byte(sample)}, RulesPane)
	m, _ = press(m, "L")
	if m.layout() != "side" {
		t.Errorf("L: %s", m.layout())
	}
	m, _ = press(m, "L", "L")
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	v := ansiStrip(mm.(Model).View())
	if !strings.Contains(v, "╭─ rules ─ blocked ─") {
		t.Errorf("tabs:\n%s", v)
	}
	for _, l := range strings.Split(v, "\n") {
		if w := len([]rune(l)); w > 80 {
			t.Errorf("line of %d: %q", w, l)
		}
	}
	if n := strings.Count(v, "\n") + 1; n > 20 {
		t.Errorf("%d lines", n)
	}
}

// The texts are short: header, help line, flash.
func TestQuietTexts(t *testing.T) {
	m := newModel(t, &fakeEnv{file: []byte(sample)}, RulesPane)
	v := ansiStrip(m.View())
	for _, s := range []string{"myproj · filtered · 4 rules\n", "╭─ rules ─", "╭─ blocked ─", " e edit  a add  d delete  t on/off  Shift+↑↓ move  Ctrl+S save  @ groups", "/ find"} {
		if !strings.Contains(v, s) {
			t.Errorf("no %q in\n%s", s, v)
		}
	}
	m, _ = press(m, "tab")
	if v := ansiStrip(m.View()); !strings.Contains(v, " Enter allow  x clear  Ctrl+S save  @ groups") || !strings.Contains(v, "nothing blocked yet") {
		t.Errorf("blocked pane:\n%s", v)
	}
}

// keyLines are the key lines of m's view at w×h: the lines between the
// hint and the flash.
func keyLines(t *testing.T, m Model, w, h int) []string {
	t.Helper()
	mm, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	l := strings.Split(ansiStrip(mm.(Model).View()), "\n")
	if len(l) != h {
		t.Fatalf("%d lines, not %d:\n%s", len(l), h, strings.Join(l, "\n"))
	}
	return l[h-3 : h-1]
}

// Every key shows, always, on two lines at 80 columns, the most
// important first; no ? toggle, no S.
func TestKeyLines(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), global: []byte("group @db\n  include 5432\n")}
	m := newModel(t, env, RulesPane)
	gm, _ := press(m, "@")
	em, _ := press(cursorOn(t, gm, egress.OriginGlobal, "@db"), "enter")
	gl, err := New(Config{Name: "p", Mode: "filtered", Fixed: srcs, Global: true, Now: func() time.Time { return now }}, env)
	if err != nil {
		t.Fatal(err)
	}
	bm, _ := press(m, "tab")
	cases := []struct {
		what  string
		m     Model
		first string
		want  []string
		not   []string
	}{
		{"rules", m, "e edit", []string{"a add", "d delete", "t on/off", "Shift+↑↓ move", "Ctrl+S save", "@ groups", "Tab blocked", "L layout", "q/Esc quit", "↑↓ select", "PgUp/PgDn page", "Home/End top/end"}, []string{"m network"}},
		{"blocked", bm, "Enter allow", []string{"Ctrl+S save", "@ groups", "Tab rules", "q/Esc quit"}, []string{"e edit"}},
		{"groups", gm, "Enter entries", []string{"e edit", "a allow", "n new", "d delete", "c copy", "Ctrl+S save", "@ rules", "Esc rules", "q quit", "PgUp/PgDn page", "Home/End top/end"}, nil},
		{"entries", em, "e edit", []string{"a add", "d delete", "c copy", "Ctrl+S save", "Esc back", "@ rules", "q quit", "PgUp/PgDn page"}, nil},
		{"global", gl, "Enter entries", []string{"a new", "Ctrl+S save", "Esc quit", "q quit"}, []string{"@ rules", "@ groups", "a allow", "n new"}},
	}
	for _, c := range cases {
		kl := keyLines(t, c.m, 80, 24)
		all := strings.Join(kl, "\n")
		if !strings.HasPrefix(kl[0], " "+c.first+"  ") {
			t.Errorf("%s: first key not %q:\n%s", c.what, c.first, all)
		}
		for _, l := range kl {
			if len([]rune(l)) > 80 {
				t.Errorf("%s: line of %d: %q", c.what, len([]rune(l)), l)
			}
		}
		for _, s := range c.want {
			if !strings.Contains(all, s) {
				t.Errorf("%s: no %q in\n%s", c.what, s, all)
			}
		}
		for _, s := range append(c.not, "? keys", "S save\n", " S save", "/ find") {
			if strings.Contains(all, s) {
				t.Errorf("%s: %q in\n%s", c.what, s, all)
			}
		}
		// Wide: still all of them (on one line or two).
		if wide := strings.Join(keyLines(t, c.m, 160, 40), "\n"); !strings.Contains(wide, c.want[len(c.want)-1]) {
			t.Errorf("%s wide:\n%s", c.what, wide)
		}
	}
	// ? toggles nothing any more.
	if q, _ := press(m, "?"); strings.Join(keyLines(t, q, 80, 24), "\n") != strings.Join(keyLines(t, m, 80, 24), "\n") {
		t.Error("? changed the key lines")
	}
}

// Ctrl+S saves, in the rules and in the groups; S does nothing.
func TestCtrlSSaves(t *testing.T) {
	env := &fakeEnv{file: []byte(sample)}
	m := newModel(t, env, RulesPane)
	m, _ = press(m, "d", "S")
	if env.writes != 0 || !m.Dirty() {
		t.Fatalf("S wrote: %d", env.writes)
	}
	m, _ = press(m, "ctrl+s")
	if env.writes != 1 || m.Dirty() {
		t.Fatalf("Ctrl+S: writes %d dirty %v", env.writes, m.Dirty())
	}
	// In the quit question: S is no answer, Ctrl+S saves and quits.
	m, _ = press(m, "d", "q", "S")
	if !m.confirm || env.writes != 1 {
		t.Fatalf("S answered the question: confirm %v writes %d", m.confirm, env.writes)
	}
	if _, quit := press(m, "ctrl+s"); !quit || env.writes != 2 {
		t.Fatalf("Ctrl+S in the question: quit %v writes %d", quit, env.writes)
	}
}

// @ goes from the main view to the groups and back, also from a
// group's entries; on a rule with a group, to that group.
func TestAtToggles(t *testing.T) {
	env := &fakeEnv{file: []byte(sample)}
	m := newModel(t, env, RulesPane)
	m, _ = press(m, "end", "@") // allow bogus: no group
	if !m.gview.on || !strings.Contains(ansiStrip(m.View()), "╭─ groups ─") {
		t.Fatalf("@ did not show the groups")
	}
	m, _ = press(m, "down", "down")
	at := m.gview.cur
	m, _ = press(m, "@")
	if m.gview.on || !strings.Contains(ansiStrip(m.View()), "╭─ rules ─") {
		t.Fatal("@ did not go back to the rules")
	}
	// Back where it was.
	if m, _ = press(m, "@"); m.gview.cur != at {
		t.Errorf("cursor %d, was %d", m.gview.cur, at)
	}
	// From a group's entries straight to the rules.
	m, _ = press(m, "enter")
	if _, ok := m.openGroup(); !ok {
		t.Fatal("no group open")
	}
	if !strings.Contains(ansiStrip(m.View()), "╭─ groups › ") {
		t.Errorf("the entries' title names no view:\n%s", ansiStrip(m.View()))
	}
	m, _ = press(m, "@")
	if m.gview.on {
		t.Fatal("@ in the entries did not go to the rules")
	}
	// The blocked pane too.
	m, _ = press(m, "tab", "@")
	if !m.gview.on {
		t.Fatal("@ from blocked")
	}
	m, _ = press(m, "@")
	if m.gview.on || m.focus != BlockedPane {
		t.Fatalf("back: on %v focus %v", m.gview.on, m.focus)
	}
	// On rule 2 (@pypi): its group.
	m, _ = press(m, "tab", "home", "down", "@")
	if g, _ := m.curGroup(); !m.gview.on || g.Name != "@pypi" {
		t.Fatalf("on %v group %q", m.gview.on, g.Name)
	}
}

// A new file starts as the template; nothing saved, nothing written.
func TestNoFile(t *testing.T) {
	env := &fakeEnv{}
	m, err := New(Config{Name: "p", Mode: "filtered", Template: "# t\n# allow name/https @pypi:@https  # pip\n", Fixed: srcs, Now: func() time.Time { return now }}, env)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.items) != 1 || !m.items[0].Off {
		t.Fatalf("%q", texts(m))
	}
	m, _ = press(m, "ctrl+s")
	if env.writes != 0 {
		t.Error("wrote the template unchanged")
	}
	m, _ = press(m, "t", "ctrl+s")
	if string(env.file) != "# t\nallow name/https @pypi:@https  # pip\n" {
		t.Errorf("%q", env.file)
	}
}

// keysCounted is a model that sends the bytes of each key it handled to
// n.
type keysCounted struct {
	tea.Model
	n chan<- int
}

func (c keysCounted) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m, cmd := c.Model.Update(msg)
	if k, ok := msg.(tea.KeyMsg); ok {
		c.n <- max(len(string(k.Runes)), 1)
	}
	return keysCounted{m, c.n}, cmd
}

// The program on a pipe: keys in, the file written on Ctrl+S (0x13), quit on q. Each
// write waits until the keys before it are handled: two in one read
// would be one key.
func TestProgram(t *testing.T) {
	env := &fakeEnv{file: []byte(sample)}
	m := newModel(t, env, RulesPane)
	r, w := io.Pipe()
	handled := make(chan int, 100)
	go func() {
		sent, got := 0, 0
		for _, k := range []string{"a", "allow name/https new.org:@https", "\r", "\x13", "q"} {
			for got < sent {
				got += <-handled
			}
			w.Write([]byte(k))
			sent += len(k)
		}
	}()
	p := tea.NewProgram(keysCounted{m, handled}, tea.WithInput(r), tea.WithOutput(io.Discard), tea.WithContext(context.Background()))
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		p.Kill()
		t.Fatal("did not quit")
	}
	if !strings.Contains(string(env.file), "allow name/https github.com:@https  # CI\nallow name/https new.org:@https\n") {
		t.Errorf("file:\n%s", env.file)
	}
}

// On 80 columns the whole list of keys, on two lines, not cut after
// Home/End (q quit and L layout were gone); the groups' too.
func TestKeysWrap(t *testing.T) {
	m := newModel(t, &fakeEnv{file: []byte(sample)}, RulesPane)
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = mm.(Model)
	for _, c := range []struct {
		keys []string
		want []string
	}{
		{nil, []string{"q/Esc quit", "Home/End top/end", "L layout"}},
		{[]string{"@"}, []string{"q quit", "Home/End top/end", "@ rules"}},
	} {
		keys := c.keys
		m, _ = press(m, keys...)
		v := ansiStrip(m.View())
		for _, want := range c.want {
			if !strings.Contains(v, want) {
				t.Errorf("%v: no %q:\n%s", keys, want, v)
			}
		}
		for _, l := range strings.Split(v, "\n") {
			if n := len([]rune(l)); n > 80 {
				t.Errorf("%v: line of %d: %q", keys, n, l)
			}
		}
		if n := strings.Count(v, "\n") + 1; n > 24 {
			t.Errorf("%v: %d lines", keys, n)
		}
	}
}

// A switch until stop shows in the header as status says it (the header
// showed the setting's mode, not the one in force).
func TestHeaderUntilStop(t *testing.T) {
	m, err := New(Config{Name: "p", Mode: "all", After: "internet", Fixed: srcs, Now: func() time.Time { return now }}, &fakeEnv{file: []byte(sample)})
	if err != nil {
		t.Fatal(err)
	}
	if h := ansiStrip(m.header()); !strings.HasPrefix(h, "p · all (until stop, then internet) · ") {
		t.Errorf("header %q", h)
	}
	m.cfg.After = ""
	if h := ansiStrip(m.header()); strings.Contains(h, "until") {
		t.Errorf("header %q", h)
	}
}

// A row too long for its box ends in "…" (a rule's comment stopped at the
// border mid-word, as if that was all of it).
func TestRowCutMarked(t *testing.T) {
	var m Model
	if got := ansiStrip(m.row("allow name/https  # the package manager", 20, false)); got != "allow name/https  #…" {
		t.Errorf("%q", got)
	}
	if got := ansiStrip(m.row("short", 8, true)); got != "short   " {
		t.Errorf("%q", got)
	}
}

// A window too small for the boxes says so (they broke, the header
// scrolled away); a question still shows. All keys always show: two
// lines of them at 80 columns, more at 40.
func TestTooSmall(t *testing.T) {
	m := newModel(t, &fakeEnv{file: []byte(sample)}, RulesPane)
	for _, s := range []struct {
		w, h int
		want string
	}{{30, 24, "too small · at least 40×"}, {80, 8, "too small · at least 40×11 · q quits"}, {80, 10, "too small · at least 40×11 · q quits"}} {
		mm, _ := m.Update(tea.WindowSizeMsg{Width: s.w, Height: s.h})
		v := ansiStrip(mm.(Model).View())
		if !strings.HasPrefix(v, s.want) || strings.Contains(v, "\n") {
			t.Errorf("%v:\n%s", s, v)
		}
	}
	m, _ = press(m, "d", "q")
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 8})
	if v := ansiStrip(mm.(Model).View()); !strings.Contains(v, "Save the changes?") {
		t.Errorf("no question:\n%s", v)
	}
	mm, _ = newModel(t, &fakeEnv{file: []byte(sample)}, RulesPane).Update(tea.WindowSizeMsg{Width: 80, Height: 11})
	if v := ansiStrip(mm.(Model).View()); strings.Contains(v, "too small") {
		t.Errorf("80×11 is enough:\n%s", v)
	}
}

// Going down a long list, the row at the cursor shows (a "… N more"
// line once took its place; the scrollbar took that line's).
func TestScrollKeepsCursor(t *testing.T) {
	for _, c := range []struct{ c, top, n, rows, first int }{
		{0, 0, 3, 5, 0},  // all fit
		{4, 0, 5, 5, 0},  // just fit
		{4, 0, 10, 5, 0}, // the last row shown
		{5, 0, 10, 5, 1}, // a row further: scrolled one
		{9, 0, 10, 5, 5}, // at the end
	} {
		if first := scroll(c.c, c.top, c.n, c.rows); first != c.first || c.c < first || c.c >= first+c.rows {
			t.Errorf("scroll(%d, %d, %d, %d) = %d; want %d", c.c, c.top, c.n, c.rows, first, c.first)
		}
	}
	m := newModel(t, &fakeEnv{file: []byte(sample)}, RulesPane)
	all := m.visible(RulesPane)
	for i := range all {
		m.cur[RulesPane] = i
		lines, _ := (&m).list(RulesPane, 100, 3)
		out := strings.Join(strings.Fields(strings.Join(lines, "\n")), " ")
		if !strings.Contains(out, strings.Join(strings.Fields(m.items[all[i]].Text), " ")) {
			t.Errorf("cursor on %q, not shown:\n%s", m.items[all[i]].Text, out)
		}
	}
}
