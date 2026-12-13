package filtertui

import (
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// Esc out of a new entry at the end of a group, then e: the cursor was
// left past the last entry and e edited an entry that is not there
// (index out of range, the crash in the groups editor, 2026-12-12).
func TestGroupsEscNewEntryThenEdit(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), global: []byte(globalFile)}
	m := cursorOn(t, groupsModel(t, env), egress.OriginGlobal, "@npm")
	m, _ = press(m, "enter", "a", "esc")
	if m.gview.ecur != 0 {
		t.Errorf("cursor at %d after esc, want 0 (the entry it was on)", m.gview.ecur)
	}
	m, _ = press(m, "e")
	if !m.gview.editing || m.edit.Value() != "include npm.example.com" {
		t.Errorf("e edits %q (editing %v)", m.edit.Value(), m.gview.editing)
	}
}

// Tab after a word with ü takes the pick in place of the word: the
// cursor counts runes, the text was cut in bytes (it kept a stray ï).
func TestCompleteAfterUnicode(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), blks: []blocks.Target{
		{Target: "ünï.example.com:443", Count: 3, Last: now, Allow: "allow name/https ünï.example.com:@https"},
	}}
	m := newModel(t, env, RulesPane)
	m, _ = press(m, "a", "allow name/https ünï", "tab")
	if v := m.edit.Value(); v != "allow name/https ünï.example.com:" || cursorAt(m.edit) != len(v) {
		t.Errorf("tab: %q, cursor at byte %d", v, cursorAt(m.edit))
	}
	m, _ = press(m, "@https")
	if v := m.edit.Value(); v != "allow name/https ünï.example.com:@https" {
		t.Errorf("typed on: %q", v)
	}

	// The same in a group's entry.
	env = &fakeEnv{file: []byte(sample), global: []byte(globalFile), blks: env.blks}
	m = cursorOn(t, groupsModel(t, env), egress.OriginGlobal, "@npm")
	m, _ = press(m, "enter", "a", "ünï", "tab")
	if v := m.edit.Value(); v != "include ünï.example.com" || cursorAt(m.edit) != len(v) {
		t.Errorf("entry tab: %q, cursor at byte %d", v, cursorAt(m.edit))
	}
	_ = m.View()
}

// A typed rune that folds to a shorter one (K, the kelvin sign, is k)
// in front of a short pick: the ghost of the pick's rest was cut past
// its end (slice bounds out of range in View).
func TestGhostAfterFoldedRune(t *testing.T) {
	env := &fakeEnv{file: []byte(sample), blks: []blocks.Target{
		{Target: "kx:443", Count: 1, Last: now, Allow: "allow name/https kx:@https"},
	}}
	m := newModel(t, env, RulesPane)
	m, _ = press(m, "a", "allow name/https K")
	if _, items := m.suggestions(); len(items) == 0 || items[0].text != "kx" {
		t.Fatalf("suggestions %v", items)
	}
	_ = m.View()
}
