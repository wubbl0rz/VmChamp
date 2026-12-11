package popup

import (
	"strings"
	"unicode"

	"golang.org/x/image/font"
)

// dot is what a hidden field shows for each rune typed.
const dot = '•'

// field is what the user typed into an Input: the runes, the cursor
// (before rune cur), the other end of the selection (anchor; anchor ==
// cur: none) and the first rune shown (the field scrolls to keep the
// cursor in view).
type field struct {
	r      []rune
	cur    int
	anchor int
	first  int
}

// sel is the selection, a <= b; a == b: none.
func (f *field) sel() (a, b int) {
	return min(f.cur, f.anchor), max(f.cur, f.anchor)
}

func (f *field) selected() string {
	a, b := f.sel()
	return string(f.r[a:b])
}

// cut takes the selection out; false if there is none.
func (f *field) cut() bool {
	a, b := f.sel()
	if a == b {
		return false
	}
	f.r = append(f.r[:a], f.r[b:]...)
	f.cur, f.anchor = a, a
	return true
}

// typable: a rune the field takes (no control or format characters).
func typable(r rune) bool {
	return !unicode.IsControl(r) && !unicode.Is(unicode.Cf, r) && !blankRune(r)
}

// insert types r at the cursor, over the selection (at most MaxInput
// runes; no control or format characters).
func (f *field) insert(r rune) bool {
	if !typable(r) {
		return false
	}
	changed := f.cut()
	if len(f.r) >= MaxInput {
		return changed
	}
	f.r = append(f.r[:f.cur], append([]rune{r}, f.r[f.cur:]...)...)
	f.cur++
	f.anchor = f.cur
	return true
}

// paste puts s at the cursor, over the selection, as one line: a line
// break at the end goes, the others and tabs become spaces; what is not
// typable goes; at most up to MaxInput runes in all.
func (f *field) paste(s string) bool {
	s = strings.TrimRight(s, "\r\n")
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(strings.ToValidUTF8(s, "�"))
	var in []rune
	for _, r := range s {
		if typable(r) {
			in = append(in, r)
		}
	}
	if len(in) == 0 {
		return false
	}
	f.cut()
	in = in[:min(len(in), MaxInput-len(f.r))]
	f.r = append(f.r[:f.cur], append(in, f.r[f.cur:]...)...)
	f.cur += len(in)
	f.anchor = f.cur
	return true
}

// backspace takes the selection, else the rune before the cursor; del
// the selection, else the rune after it.
func (f *field) backspace() bool {
	if f.cut() {
		return true
	}
	if f.cur == 0 {
		return false
	}
	f.r = append(f.r[:f.cur-1], f.r[f.cur:]...)
	f.cur--
	f.anchor = f.cur
	return true
}

func (f *field) del() bool {
	if f.cut() {
		return true
	}
	if f.cur == len(f.r) {
		return false
	}
	f.r = append(f.r[:f.cur], f.r[f.cur+1:]...)
	return true
}

// move puts the cursor before rune i (clamped); extend keeps the anchor
// (a selection grows or shrinks), else the selection goes. False if
// nothing changes.
func (f *field) move(i int, extend bool) bool {
	i = max(0, min(i, len(f.r)))
	cur, anchor := f.cur, f.anchor
	f.cur = i
	if !extend {
		f.anchor = i
	}
	return f.cur != cur || f.anchor != anchor
}

// left and right move by a rune; without extend a selection collapses
// to its end on that side first.
func (f *field) left(extend bool) bool {
	if a, b := f.sel(); a != b && !extend {
		return f.move(a, false)
	}
	return f.move(f.cur-1, extend)
}

func (f *field) right(extend bool) bool {
	if a, b := f.sel(); a != b && !extend {
		return f.move(b, false)
	}
	return f.move(f.cur+1, extend)
}

func (f *field) selectAll() bool {
	cur, anchor := f.cur, f.anchor
	f.anchor, f.cur = 0, len(f.r)
	return f.cur != cur || f.anchor != anchor
}

// selectWord selects the word (or the run of spaces) at rune i.
func (f *field) selectWord(i int) bool {
	if len(f.r) == 0 {
		return false
	}
	i = max(0, min(i, len(f.r)-1))
	sp := unicode.IsSpace(f.r[i])
	a, b := i, i
	for a > 0 && unicode.IsSpace(f.r[a-1]) == sp {
		a--
	}
	for b < len(f.r) && unicode.IsSpace(f.r[b]) == sp {
		b++
	}
	cur, anchor := f.cur, f.anchor
	f.anchor, f.cur = a, b
	return f.cur != cur || f.anchor != anchor
}

func (f *field) clear() bool {
	if len(f.r) == 0 {
		return false
	}
	f.r, f.cur, f.anchor, f.first = nil, 0, 0, 0
	return true
}

// view is what the field shows: S, the runes from first on that fit
// (dots if hidden, "?" for runes the face lacks); Cursor the cursor's x
// from the start; SelA, SelB the selection's (equal: none in view).
type view struct {
	S                  string
	Cursor, SelA, SelB int
}

// shown is the view of the field in face fc, at most w pixels wide. It
// moves first so the cursor is in view.
func (f *field) shown(fc font.Face, w int, hidden bool) view {
	adv := f.advances(fc, hidden)
	d := f.display(fc, hidden)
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
	clamp := func(i int) int { return max(f.first, min(i, end)) }
	a, b := f.sel()
	return view{
		S:      string(d[f.first:end]),
		Cursor: width(f.first, f.cur),
		SelA:   width(f.first, clamp(a)),
		SelB:   width(f.first, clamp(b)),
	}
}

// display is the runes as shown: dots if hidden, "?" for runes fc lacks.
func (f *field) display(fc font.Face, hidden bool) []rune {
	d := make([]rune, len(f.r))
	for i, r := range f.r {
		if hidden {
			r = dot
		}
		if _, ok := fc.GlyphAdvance(r); !ok {
			r = '?'
		}
		d[i] = r
	}
	return d
}

// advances are the rounded widths of the runes as shown (as the display
// places glyphs: no kerning).
func (f *field) advances(fc font.Face, hidden bool) []int {
	d := f.display(fc, hidden)
	adv := make([]int, len(d))
	for i, r := range d {
		a, _ := fc.GlyphAdvance(r)
		adv[i] = a.Round()
	}
	return adv
}

// at is the rune index nearest to x pixels from the start of what the
// field shows (shown's first).
func (f *field) at(fc font.Face, x int, hidden bool) int {
	adv := f.advances(fc, hidden)
	if x < 0 {
		// Left of the field while dragging: scroll back a rune.
		return max(0, f.first-1)
	}
	n := 0
	for i := f.first; i < len(f.r); i++ {
		if x < n+adv[i]/2 {
			return i
		}
		n += adv[i]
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
