package ui

import (
	"testing"
	"unicode"
)

// The blank runes are what the usual checks let through: printable
// letters and marks, no spaces.
func TestBlank(t *testing.T) {
	for _, r := range []rune{0x3164, 0x115F, 0x1160, 0xFFA0, 0x2800, 0x034F} {
		if !Blank(r) {
			t.Errorf("%U is not blank", r)
		}
		if !unicode.IsPrint(r) || unicode.IsSpace(r) {
			t.Errorf("%U: not printable, or a space: no need to list it", r)
		}
	}
	// Letters, signs, a space, the zero width joiner and a variation
	// selector (emoji need both).
	for _, r := range []rune{'a', 0xE4, 0x2192, 0x2026, 0xB7, ' ', 0x200D, 0xFE0F} {
		if Blank(r) {
			t.Errorf("%U is blank", r)
		}
	}
}
