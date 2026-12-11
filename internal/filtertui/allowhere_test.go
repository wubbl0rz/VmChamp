package filtertui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// a on a group in a project's groups view adds the rule that allows it,
// last, and shows the rules with it chosen; Ctrl+S saves it.
func TestAllowGroupHere(t *testing.T) {
	for _, c := range []struct{ origin, group, rule string }{
		{"global", "@mirrors", "allow name/https @mirrors:@https"},
		{"global", "@office", "allow ip/tcp @office:@allports"},
	} {
		env := &fakeEnv{file: []byte(sample), global: []byte(officeFile)}
		m := groupsModel(t, env)
		n := len(m.items)
		m = cursorOn(t, m, c.origin, c.group)
		m, _ = press(m, "a")
		if m.gview.on || m.focus != RulesPane {
			t.Fatalf("%s: not back on the rules", c.group)
		}
		if len(m.items) != n+1 || m.items[n].Text != c.rule || m.items[n].Off {
			t.Fatalf("%s: rules %q", c.group, texts(m))
		}
		if m.cur[RulesPane] != n || !strings.Contains(m.flash, "added: "+c.rule) {
			t.Errorf("%s: cursor %d (want %d), flash %q", c.group, m.cur[RulesPane], n, m.flash)
		}
		if !m.Dirty() || env.writes != 0 {
			t.Errorf("%s: dirty %v, writes %d", c.group, m.Dirty(), env.writes)
		}
		m, _ = press(m, "ctrl+s")
		if !strings.HasSuffix(string(env.file), "\n"+c.rule+"\n") {
			t.Errorf("%s: rules file:\n%s", c.group, env.file)
		}
	}
}

// The rule there but off (a suggestion of the template): a turns it on
// where it is, with its note, and chooses it.
func TestAllowGroupHereOff(t *testing.T) {
	env := &fakeEnv{file: []byte(sample)}
	m := groupsModel(t, env)
	n := len(m.items)
	m = cursorOn(t, m, "vmchamp", "@npm")
	m, _ = press(m, "a")
	if len(m.items) != n || m.gview.on {
		t.Fatalf("rules %q, groups on %v", texts(m), m.gview.on)
	}
	it := m.items[m.cur[RulesPane]]
	if it.Off || it.Text != "allow name/https @npm:@https" || it.Note != "later" || !strings.Contains(m.flash, "turned on") {
		t.Fatalf("chosen %+v, flash %q", it, m.flash)
	}
	m, _ = press(m, "ctrl+s")
	if !strings.Contains(string(env.file), "\nallow name/https @npm:@https  # later\n") {
		t.Fatalf("rules file:\n%s", env.file)
	}
}

// Allowed already, or a port group: a says so and changes nothing.
func TestAllowGroupHereNot(t *testing.T) {
	for _, c := range []struct{ group, flash string }{
		{"@pypi", "@pypi is allowed already: rule 2"},
		{"@https", "a port group"},
	} {
		env := &fakeEnv{file: []byte(sample)}
		m := groupsModel(t, env)
		n := len(m.items)
		m = cursorOn(t, m, "vmchamp", c.group)
		m, _ = press(m, "a")
		if !m.gview.on || len(m.items) != n || m.Dirty() || !strings.Contains(m.flash, c.flash) {
			t.Errorf("%s: groups on %v, %d rules (want %d), dirty %v, flash %q", c.group, m.gview.on, len(m.items), n, m.Dirty(), m.flash)
		}
	}
}

// n makes a new group in a project's groups view; the global groups
// view has no rules: a makes a new group there, it allows nothing.
func TestGroupsNewKeys(t *testing.T) {
	m := groupsModel(t, &fakeEnv{file: []byte(sample)})
	m, _ = press(m, "n")
	if !m.gview.naming {
		t.Error("n: not naming a new group")
	}
	env := &fakeEnv{global: []byte(globalFile)}
	gl, err := New(Config{Global: true, Fixed: srcs, GlobalHead: "# head\n", Now: func() time.Time { return now }}, env)
	if err != nil {
		t.Fatal(err)
	}
	mm, _ := gl.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	gl = cursorOn(t, mm.(Model), "global", "@mirrors")
	gl, _ = press(gl, "a")
	if !gl.gview.naming || len(gl.items) != 0 {
		t.Errorf("global a: naming %v, rules %q", gl.gview.naming, texts(gl))
	}
}
