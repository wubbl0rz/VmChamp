package filtertui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
)

const globalFile = `# my global groups

group @mirrors   # ours
  include mirror.example.org
  include *.cdn.example.org

group @npm
  include npm.example.com
`

// officeFile is globalFile with an address group.
const officeFile = globalFile + `
group @office
  include 10.10.0.0/16
`

// groupsModel is a model of sample and globalFile, on the groups.
func groupsModel(t *testing.T, env *fakeEnv) Model {
	t.Helper()
	m, err := New(Config{Name: "myproj", Mode: "filtered", Running: true, Template: "# template\n", GlobalHead: "# head\n",
		Fixed: srcs, Groups: true, Now: func() time.Time { return now }}, env)
	if err != nil {
		t.Fatal(err)
	}
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	return mm.(Model)
}

// cursorOn moves the cursor of the groups to the group name of origin.
func cursorOn(t *testing.T, m Model, origin, name string) Model {
	t.Helper()
	rows := m.rows()
	i := slices.IndexFunc(rows, func(g GroupRow) bool { return g.Origin == origin && g.Name == name })
	if i < 0 {
		t.Fatalf("no group %s %s", origin, name)
	}
	m.gview.cur = i
	return m
}

func typeText(m Model, s string) Model {
	for _, r := range s {
		mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = mm.(Model)
	}
	return m
}

// A group block is read with its entries and notes and written back
// as it was; a change rewrites only its block, a deleted one goes, a
// new one goes at the end.
func TestGroupBlocks(t *testing.T) {
	gs := readGroups([]byte(globalFile), egress.OriginGlobal)
	if len(gs) != 2 || gs[0].Name != "@mirrors" || len(gs[0].Entries) != 2 || gs[0].Entries[1].Value != "*.cdn.example.org" || gs[1].Name != "@npm" {
		t.Fatalf("groups %+v", gs)
	}
	if b := applyGroups([]byte(globalFile), egress.OriginGlobal, gs, gs); string(b) != globalFile {
		t.Errorf("unchanged:\n%s", b)
	}
	now := slices.Clone(gs)
	now[0].Entries = append(slices.Clone(now[0].Entries), Entry{Word: "exclude", Value: "old.cdn.example.org", Note: "gone"})
	now = slices.Delete(now, 1, 2)
	now = append(now, GroupRow{Name: "@db", Origin: egress.OriginGlobal, isNew: true, Entries: []Entry{{Word: "include", Value: "5432"}}})
	want := `# my global groups

group @mirrors   # ours
  include mirror.example.org
  include *.cdn.example.org
  exclude old.cdn.example.org  # gone

group @db
  include 5432
`
	if b := applyGroups([]byte(globalFile), egress.OriginGlobal, gs, now); string(b) != want {
		t.Errorf("changed:\n%s\nwant:\n%s", b, want)
	}
}

// The pane lists every group by origin: the global ones (with their
// users), the features', vmchamp's (dim, read-only); an own group of the
// name of one of vmchamp's hides it, marked.
func TestGroupsPane(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), global: []byte(officeFile), users: map[string][]string{"@mirrors": {"a", "b", "myproj"}}}
	m := groupsModel(t, env)
	rows := m.rows()
	if rows[0].Name != "@mirrors" || rows[0].Origin != "global" || rows[1].Name != "@npm" || rows[2].Name != "@office" || rows[3].Origin != "vmchamp" {
		t.Fatalf("rows %v", rows[:4])
	}
	v := m.View()
	for _, w := range []string{"groups", "@office            global           addresses 10.10.0.0/16", "@mirrors           global           names     mirror.example.org, *.cdn.example.org",
		"used by 2 projects", "hides", "@https             vmchamp          ports     443", "hidden"} {
		if !strings.Contains(v, w) {
			t.Errorf("view lacks %q:\n%s", w, v)
		}
	}
	m = cursorOn(t, m, "global", "@npm")
	if k, h := m.hint(); k != warnHint || !strings.Contains(h, "hides the vmchamp @npm") {
		t.Errorf("hint %v %q", k, h)
	}
	m = cursorOn(t, m, "vmchamp", "@npm")
	if k, h := m.hint(); k != infoHint || !strings.Contains(h, "hidden: the rules use yours (global)") {
		t.Errorf("hint of the hidden %v %q", k, h)
	}
	// vmchamp's cannot be changed: e shows it, d says c copies it.
	m, _ = press(m, "d")
	if m.flash != "a vmchamp group: c makes a copy you can change" || len(m.groups) != 3 {
		t.Errorf("d on vmchamp's: %q", m.flash)
	}
}

// e on an own group shows its entries; a, e, d change them, staged;
// S writes the group into the global groups file, nothing else.
func TestGroupsEditStaged(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), global: []byte(officeFile)}
	m := groupsModel(t, env)
	m = cursorOn(t, m, "global", "@office")
	m, _ = press(m, "e")
	if g, ok := m.openGroup(); !ok || g.Name != "@office" {
		t.Fatal("not open")
	}
	m, _ = press(m, "a")
	if !m.gview.editing || m.edit.Value() != "include " {
		t.Fatalf("add: %v %q", m.gview.editing, m.edit.Value())
	}
	m = typeText(m, "example.com")
	if m.editErr == "" {
		t.Error("a name in an address group: no error")
	}
	m, _ = press(m, "enter")
	if !m.gview.editing {
		t.Error("Enter took an entry with an error")
	}
	for range len("example.com") {
		m, _ = press(m, "backspace")
	}
	m = typeText(m, "10.20.0.0/16  # lab")
	m, _ = press(m, "enter")
	if m.gview.editing || m.editErr != "" {
		t.Fatalf("not taken: %q", m.editErr)
	}
	m, _ = press(m, "a")
	m = typeText(m, "\x08")
	m.edit.SetValue("exclude 10.10.5.0/24")
	m.edit.CursorEnd()
	m.checkEntry()
	m, _ = press(m, "enter")
	if env.writes != 0 || !m.Dirty() || !strings.Contains(m.header(), "+1") {
		t.Fatalf("staged: writes %d dirty %v %q", env.writes, m.Dirty(), m.header())
	}
	if !strings.Contains(m.View(), "@office · global") {
		t.Errorf("title:\n%s", m.View())
	}
	// The last include cannot go alone.
	m.gview.ecur = 0
	m, _ = press(m, "d")
	m.gview.ecur = 0
	m, _ = press(m, "d")
	if m.flash != "the last include: d on the group deletes it" {
		t.Errorf("last include: %q", m.flash)
	}
	m, _ = press(m, "ctrl+s", "y")
	if env.writes != 0 || env.gwrites != 1 {
		t.Fatalf("writes %d %d", env.writes, env.gwrites)
	}
	if !strings.HasSuffix(string(env.global), "\ngroup @office\n  include 10.20.0.0/16  # lab\n  exclude 10.10.5.0/24\n") {
		t.Errorf("global groups file:\n%s", env.global)
	}
}

// n asks for the name of a new global group (checked); its first entry
// is edited at once; Esc on it drops the group again.
func TestGroupsNew(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), global: nil}
	m := groupsModel(t, env)
	m, _ = press(m, "n")
	if !m.gview.naming || m.edit.Value() != "@" || !strings.Contains(m.questionLine(100), "new global group") {
		t.Fatalf("naming %v %q %q", m.gview.naming, m.edit.Value(), m.questionLine(100))
	}
	m = typeText(m, "Office")
	if !strings.Contains(m.editErr, "lower case") {
		t.Errorf("name check: %q", m.editErr)
	}
	m.edit.SetValue("@corp")
	m.checkName()
	m, _ = press(m, "enter")
	if !m.gview.editing || m.gview.open != (gkey{"global", "@corp"}) {
		t.Fatalf("not editing the first entry: %+v", m.gview)
	}
	m, _ = press(m, "esc")
	if m.ownIndex(gkey{"global", "@corp"}) >= 0 || m.Dirty() {
		t.Error("an empty new group stayed")
	}
	// Again, with an entry: S asks first (a global group), then writes
	// the global groups file (from its head).
	m, _ = press(m, "n")
	m.edit.SetValue("@corp")
	m.checkName()
	m, _ = press(m, "enter")
	m = typeText(m, "corp.example.com")
	m, _ = press(m, "enter", "esc")
	if m.gview.open != (gkey{}) {
		t.Fatal("still open")
	}
	if k, h := m.hint(); k != noHint && !strings.Contains(h, "") {
		t.Errorf("hint %v %q", k, h)
	}
	m, _ = press(m, "ctrl+s")
	if !m.gview.save || env.gwrites != 0 {
		t.Fatalf("no question before saving a global group")
	}
	if v := m.View(); !strings.Contains(v, "Save the changes?") || !strings.Contains(v, "@corp: global, used by no project yet") {
		t.Errorf("question:\n%s", v)
	}
	m, _ = press(m, "y")
	if env.gwrites != 1 || string(env.global) != "# head\n\ngroup @corp\n  include corp.example.com\n" || env.writes != 0 {
		t.Errorf("global file (%d writes):\n%s", env.gwrites, env.global)
	}
}

// Changing a global group says, before saving, to how many projects
// it applies.
func TestGroupsGlobalWarning(t *testing.T) {
	env := &fakeEnv{file: []byte(sample + "allow name/https @mirrors:@https\n"), global: []byte(globalFile), users: map[string][]string{"@mirrors": {"a", "b", "myproj"}}}
	m := groupsModel(t, env)
	m = cursorOn(t, m, "global", "@mirrors")
	m, _ = press(m, "enter", "a")
	m = typeText(m, "extra.example.org")
	m, _ = press(m, "enter")
	if k, h := m.hint(); k != warnHint || h != "global: saving applies it to 3 projects: a, b, myproj" {
		t.Errorf("hint %v %q", k, h)
	}
	m, _ = press(m, "ctrl+s")
	if v := m.View(); !strings.Contains(v, "@mirrors applies to 3 projects: a, b, myproj") {
		t.Errorf("question:\n%s", v)
	}
	m, _ = press(m, "esc")
	if env.gwrites != 0 || !m.Dirty() {
		t.Error("Esc saved")
	}
}

// d on a group rules use warns first; d again deletes it.
func TestGroupsDeleteInUse(t *testing.T) {
	env := &fakeEnv{file: []byte(sample + "allow ip/tcp @office:@ssh\n"), global: []byte(officeFile), users: map[string][]string{"@npm": {"a"}}}
	m := groupsModel(t, env)
	m = cursorOn(t, m, "global", "@office")
	m, _ = press(m, "d")
	if k, h := m.hint(); k != warnHint || !strings.Contains(h, "@office is used by rule 5: without it those rules are invalid; d again deletes it") {
		t.Fatalf("hint %v %q", k, h)
	}
	m, _ = press(m, "d")
	if m.ownIndex(gkey{"global", "@office"}) >= 0 || m.flash != "deleted" {
		t.Fatal("not deleted")
	}
	// A global one other projects use.
	m = cursorOn(t, m, "global", "@npm")
	m, _ = press(m, "d")
	if _, h := m.hint(); !strings.Contains(h, "@npm is used by an off rule and 1 other project") {
		t.Errorf("hint %q", h)
	}
	// An unused one goes at once.
	m = cursorOn(t, m, "global", "@mirrors")
	m, _ = press(m, "d")
	if m.ownIndex(gkey{"global", "@mirrors"}) >= 0 {
		t.Error("unused not deleted at once")
	}
	m, _ = press(m, "ctrl+s", "y")
	if strings.Contains(string(env.global), "@office") || strings.Contains(string(env.global), "@mirrors") {
		t.Errorf("files:\n%s\n%s", env.file, env.global)
	}
}

// c copies one of vmchamp's into a new own group (name suggested).
func TestGroupsCopy(t *testing.T) {
	env := &fakeEnv{file: []byte(sample)}
	m := groupsModel(t, env)
	m = cursorOn(t, m, "vmchamp", "@pypi")
	m, _ = press(m, "c")
	if !m.gview.naming || m.edit.Value() != "@pypi-extra" {
		t.Fatalf("naming %q", m.edit.Value())
	}
	m, _ = press(m, "enter")
	g, ok := m.openGroup()
	if !ok || g.Origin != "global" || len(g.Entries) != 2 || g.Entries[0].Value != "pypi.org" || m.flash != "copied" {
		t.Fatalf("copy %+v", g)
	}
	// A copy under vmchamp's name hides vmchamp's.
	m, _ = press(m, "esc")
	m = cursorOn(t, m, "vmchamp", "@npm")
	m, _ = press(m, "c")
	m.edit.SetValue("@npm")
	m.checkName()
	m, _ = press(m, "enter", "esc")
	m = cursorOn(t, m, "global", "@npm")
	cur, _ := m.curGroup()
	if _, ok := m.hides(cur); !ok {
		t.Errorf("%s hides nothing", cur.Name)
	}
	m = cursorOn(t, m, "vmchamp", "@lan")
	m, _ = press(m, "c")
	if m.flash != "nothing to copy" {
		t.Errorf("copy @lan: %q", m.flash)
	}
}

// @ on a rule with a group jumps to it (yours over vmchamp's); Esc
// goes back to the rules.
func TestGroupsJump(t *testing.T) {
	env := &fakeEnv{file: []byte(sample)}
	m := newModel(t, env, RulesPane)
	m.cur[RulesPane] = 1 // allow name/https @pypi:@https
	m, _ = press(m, "@")
	if g, ok := m.curGroup(); !m.gview.on || !ok || g.Name != "@pypi" {
		t.Fatalf("jump: %v %+v", m.gview.on, g)
	}
	m, _ = press(m, "esc")
	if m.gview.on {
		t.Error("Esc did not go back")
	}
	m.cur[RulesPane] = 3 // allow ip/tcp 10.0.0.5/32:8080: no group
	m, _ = press(m, "@")
	if g, _ := m.curGroup(); !m.gview.on || g.Name != "@pypi" {
		t.Errorf("@ on a rule without a group: not where it was: %v %q", m.gview.on, g.Name)
	}
}

// At a rule's target the last completion is + new group…: it makes a
// global group (its name, its entries) and comes back to the rule with
// its name there.
func TestGroupsNewFromRule(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), blks: []blocks.Target{{Target: "pkg.example.net", Allow: "allow name/https pkg.example.net:@https", Count: 3, Last: now}}}
	m := newModel(t, env, RulesPane)
	m, _ = press(m, "a")
	m = typeText(m, "allow name/https @pk")
	_, items := m.suggestions()
	if len(items) == 0 || items[len(items)-1].text != newGroup {
		t.Fatalf("suggestions %v", items)
	}
	m.sugSel = len(items) - 1
	m, _ = press(m, "tab")
	if !m.gview.on || !m.gview.naming {
		t.Fatalf("no question: %+v", m.gview)
	}
	if m.edit.Value() != "@pk" {
		t.Errorf("name %q", m.edit.Value())
	}
	m = typeText(m, "gs")
	m, _ = press(m, "enter")
	// The entry: what was blocked completes.
	m = typeText(m, "pkg")
	if _, items := m.entrySuggestions(); len(items) == 0 || items[0].text != "pkg.example.net" {
		t.Errorf("entry suggestions %v", items)
	}
	m, _ = press(m, "tab", "enter", "esc")
	if m.gview.on || !m.editing || m.edit.Value() != "allow name/https @pkgs:" {
		t.Fatalf("back: %v %v %q", m.gview.on, m.editing, m.edit.Value())
	}
	m = typeText(m, "@https")
	m, _ = press(m, "enter")
	if m.editing {
		t.Fatalf("rule not taken: %q", m.editErr)
	}
	m, _ = press(m, "ctrl+s", "y")
	if !strings.Contains(string(env.file), "\nallow name/https @pkgs:@https\n") || string(env.global) != "group @pkgs\n  include pkg.example.net\n" {
		t.Errorf("rules file:\n%s\nglobal groups file:\n%s", env.file, env.global)
	}
	// Cancelled: back to the rule as it was.
	m, _ = press(m, "a")
	m = typeText(m, "allow name/https ")
	_, items = m.suggestions()
	m.sugSel = len(items) - 1
	m, _ = press(m, "tab", "esc")
	if m.gview.on || !m.editing || m.edit.Value() != "allow name/https " {
		t.Errorf("cancel: %v %v %q", m.gview.on, m.editing, m.edit.Value())
	}
}

// The groups alone (filter groups): the global, the features' and
// vmchamp's groups, no rules; a name of a global group is taken; Esc
// quits.
func TestGroupsGlobalOnly(t *testing.T) {
	env := &fakeEnv{global: []byte(globalFile)}
	m, err := New(Config{Name: "", Fixed: srcs, Global: true, GlobalHead: "# head\n", Now: func() time.Time { return now }}, env)
	if err != nil {
		t.Fatal(err)
	}
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	m = mm.(Model)
	if !m.gview.on {
		t.Fatal("not on the groups")
	}
	if !strings.Contains(m.View(), "global groups · 2 own") {
		t.Errorf("header:\n%s", m.View())
	}
	m, _ = press(m, "a")
	m.edit.SetValue("@mirrors")
	m.checkName()
	if !m.gview.naming || m.editErr != "@mirrors is a global group already: a name means the same everywhere" {
		t.Errorf("naming %v %q", m.gview.naming, m.editErr)
	}
	m, _ = press(m, "esc", "@")
	if !m.gview.on {
		t.Error("@ left the groups in --global")
	}
	if _, quit := press(m, "esc"); !quit {
		t.Error("Esc did not quit")
	}
}

// d on the last entry moves the cursor up: a second d deletes the new
// last one, no index past the end (a panic before, user 2026-12-11).
func TestGroupsDeleteLastTwice(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), global: []byte(officeFile)}
	m := groupsModel(t, env)
	m = cursorOn(t, m, "global", "@office")
	m, _ = press(m, "e")
	for _, a := range []string{"10.20.0.0/16", "10.30.0.0/16", "10.40.0.0/16"} {
		m, _ = press(m, "end", "a")
		m = typeText(m, a)
		m, _ = press(m, "enter")
	}
	g, _ := m.openGroup()
	if len(g.Entries) != 4 {
		t.Fatalf("entries %v", g.Entries)
	}
	m, _ = press(m, "end", "d", "d")
	g, _ = m.openGroup()
	if len(g.Entries) != 2 || m.gview.ecur != 1 {
		t.Errorf("after d d on the last: entries %v cursor %d", g.Entries, m.gview.ecur)
	}
}
