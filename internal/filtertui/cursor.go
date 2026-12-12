package filtertui

import (
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textinput"
)

// cursorAt is where ti's cursor is in its value, in bytes (Position
// counts runes: they differ after ü or 日).
func cursorAt(ti textinput.Model) int {
	r := []rune(ti.Value())
	return len(string(r[:min(max(0, ti.Position()), len(r))]))
}

// setCursorAt puts ti's cursor at byte b of its value.
func setCursorAt(ti *textinput.Model, b int) {
	ti.SetCursor(utf8.RuneCountInString(ti.Value()[:min(b, len(ti.Value()))]))
}
