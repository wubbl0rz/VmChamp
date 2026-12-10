package filtertui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// run sends the keys.
func run(m Model, keys ...string) Model {
	for _, k := range keys {
		mm, _ := m.Update(keyMsg(k))
		m = mm.(Model)
	}
	return m
}

// The view shows the mode and switches none (that is vmchamp setup's):
// m does nothing; outside filtered a hint says the rules wait for it.
func TestModeShownNotSwitched(t *testing.T) {
	m := newModel(t, &fakeEnv{file: []byte(sample)}, RulesPane)
	before := ansi.Strip(m.View())
	if m = run(m, "m"); ansi.Strip(m.View()) != before {
		t.Errorf("m changed the view:\n%s", ansi.Strip(m.View()))
	}
	if strings.Contains(before, "m network") {
		t.Errorf("m in the keys:\n%s", before)
	}
	if k, h := m.hint(); k == infoHint && strings.Contains(h, "apply only in filtered") {
		t.Errorf("filtered: %q", h)
	}
	m.cfg.Mode = "internet"
	if !strings.HasPrefix(ansi.Strip(m.View()), "myproj · internet") {
		t.Errorf("header:\n%s", ansi.Strip(m.View()))
	}
	m = run(m, "tab") // the blocked pane: no hint of its own
	if k, h := m.hint(); k != infoHint || h != "network internet: the rules apply only in filtered (vmchamp setup network=filtered)" {
		t.Errorf("internet: %v %q", k, h)
	}
}
