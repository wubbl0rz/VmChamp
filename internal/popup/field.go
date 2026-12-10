package popup

import (
	"unicode"

	"golang.org/x/image/font"
)

// dot is what a hidden field shows for each rune typed.
const dot = '•'

// field is what the user typed into an Input: the runes, the cursor
// (before rune cur) and the first rune shown (the field scrolls to keep
// the cursor in view).
type field struct {
	r     []rune
	cur   int
	first int
}

// insert types r at the cursor (at most MaxInput runes; no control or
// format characters).
func (f *field) insert(r rune) bool {
	if len(f.r) >= MaxInput || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || blankRune(r) {
		return false
	}
	f.r = append(f.r[:f.cur], append([]rune{r}, f.r[f.cur:]...)...)
	f.cur++
	return true
}

// backspace takes the rune before the cursor, del the one after it.
func (f *field) backspace() bool {
	if f.cur == 0 {
		return false
	}
	f.r = append(f.r[:f.cur-1], f.r[f.cur:]...)
	f.cur--
	return true
}

func (f *field) del() bool {
	if f.cur == len(f.r) {
		return false
	}
	f.r = append(f.r[:f.cur], f.r[f.cur+1:]...)
	return true
}

// move puts the cursor before rune i (clamped); false if it stays.
func (f *field) move(i int) bool {
	i = max(0, min(i, len(f.r)))
	if i == f.cur {
		return false
	}
	f.cur = i
	return true
}

func (f *field) clear() bool {
	if len(f.r) == 0 {
		return false
	}
	f.r, f.cur, f.first = nil, 0, 0
	return true
}

// shown is what the field shows of its runes in face fc, at most w
// pixels wide: the runes from first on that fit (dots if hidden, "?"
// for runes fc lacks), and the cursor's x from the start. It moves first
// so the cursor is in view.
func (f *field) shown(fc font.Face, w int, hidden bool) (string, int) {
	d := make([]rune, len(f.r))
	adv := make([]int, len(f.r))
	for i, r := range f.r {
		if hidden {
			r = dot
		}
		a, ok := fc.GlyphAdvance(r)
		if !ok {
			r = '?'
			a, _ = fc.GlyphAdvance(r)
		}
		d[i], adv[i] = r, a.Round()
	}
	width := func(a, b int) int {
		n := 0
		for _, v := range adv[a:b] {
			n += v
		}
		return n
	}
	f.first = min(f.first, f.cur)
	for f.first < f.cur && width(f.first, f.cur) > w {
		f.first++
	}
	// Show as much as fits: back again when runes went at the end.
	for f.first > 0 && width(f.first-1, len(d)) <= w {
		f.first--
	}
	end, n := f.first, 0
	for end < len(d) && n+adv[end] <= w {
		n += adv[end]
		end++
	}
	return string(d[f.first:end]), width(f.first, f.cur)
}

// at is the rune index nearest to x pixels from the start of what the
// field shows (shown's first).
func (f *field) at(fc font.Face, x int, hidden bool) int {
	n := 0
	for i := f.first; i < len(f.r); i++ {
		r := f.r[i]
		if hidden {
			r = dot
		}
		a, ok := fc.GlyphAdvance(r)
		if !ok {
			a, _ = fc.GlyphAdvance('?')
		}
		if x < n+a.Round()/2 {
			return i
		}
		n += a.Round()
	}
	return len(f.r)
}

// keysymRune is the rune keysym ks types: Latin-1, the Unicode keysyms
// (0x01000000 + code point), the euro and the keypad's; ok false for
// the others (function keys, dead keys).
func keysymRune(ks uint32) (rune, bool) {
	switch {
	case ks >= 0x20 && ks <= 0x7e, ks >= 0xa0 && ks <= 0xff:
		return rune(ks), true
	case ks >= 0x01000100 && ks <= 0x0110ffff:
		return rune(ks - 0x01000000), true
	case ks == 0x20ac:
		return '€', true
	case ks >= 0xffb0 && ks <= 0xffb9:
		return rune('0' + ks - 0xffb0), true
	}
	switch ks {
	case 0xff80:
		return ' ', true
	case 0xffaa:
		return '*', true
	case 0xffab:
		return '+', true
	case 0xffac:
		return ',', true
	case 0xffad:
		return '-', true
	case 0xffae:
		return '.', true
	case 0xffaf:
		return '/', true
	case 0xffbd:
		return '=', true
	}
	return 0, false
}
