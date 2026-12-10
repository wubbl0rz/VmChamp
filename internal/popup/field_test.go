package popup

import (
	"strings"
	"testing"
)

func typeIn(f *field, s string) {
	for _, r := range s {
		f.insert(r)
	}
}

// Typing, the cursor, deleting; no control or format characters, at
// most MaxInput runes.
func TestFieldEdit(t *testing.T) {
	var f field
	typeIn(&f, "hllo")
	f.move(1, false)
	f.insert('e')
	if string(f.r) != "hello" || f.cur != 2 {
		t.Fatalf("%q at %d", string(f.r), f.cur)
	}
	f.move(99, false)
	f.backspace()
	f.move(0, false)
	f.del()
	if string(f.r) != "ell" || f.cur != 0 {
		t.Errorf("%q at %d", string(f.r), f.cur)
	}
	if f.backspace() || f.move(-3, false) || f.left(false) {
		t.Error("backspace or a move at the start did something")
	}
	for _, r := range []rune{'\x1b', '\n', '‮', '​', 0x7f, 0x9b} {
		if f.insert(r) {
			t.Errorf("%U typed", r)
		}
	}
	f.clear()
	typeIn(&f, strings.Repeat("x", MaxInput+5))
	if len(f.r) != MaxInput {
		t.Errorf("%d runes, want %d", len(f.r), MaxInput)
	}
}

// Shift+End, Shift+Home and Shift+arrows select; typing, Backspace and
// Delete replace or take the selection; an arrow without Shift ends it
// at its side; Ctrl+A selects all; a double click the word.
func TestFieldSelect(t *testing.T) {
	var f field
	typeIn(&f, "hello world")
	f.move(6, false)
	f.move(len(f.r), true) // Shift+End
	if f.selected() != "world" {
		t.Fatalf("Shift+End: %q", f.selected())
	}
	f.insert('X')
	if string(f.r) != "hello X" || f.selected() != "" {
		t.Errorf("typed over: %q, selected %q", string(f.r), f.selected())
	}
	f.move(0, true) // Shift+Home from the end
	f.backspace()
	if len(f.r) != 0 || f.cur != 0 || f.anchor != 0 {
		t.Errorf("Shift+Home, Backspace: %q %d %d", string(f.r), f.cur, f.anchor)
	}
	typeIn(&f, "abcdef")
	f.move(2, false)
	f.right(true)
	f.right(true)
	if f.selected() != "cd" {
		t.Errorf("Shift+Right twice: %q", f.selected())
	}
	f.left(true)
	if f.selected() != "c" {
		t.Errorf("then Shift+Left: %q", f.selected())
	}
	f.right(true)
	f.left(false)
	if f.cur != 2 || f.selected() != "" {
		t.Errorf("Left ends the selection at its start: %d %q", f.cur, f.selected())
	}
	f.move(4, true)
	f.del()
	if string(f.r) != "abef" {
		t.Errorf("Delete: %q", string(f.r))
	}
	f.selectAll()
	if f.selected() != "abef" {
		t.Errorf("all: %q", f.selected())
	}
	f.clear()
	typeIn(&f, "git  switch main")
	f.selectWord(6)
	if f.selected() != "switch" {
		t.Errorf("word: %q", f.selected())
	}
	f.selectWord(3)
	if f.selected() != "  " {
		t.Errorf("spaces: %q", f.selected())
	}
}

// Paste: over the selection, one line (a line break at the end goes,
// others become spaces), nothing that is not typable, at most MaxInput.
func TestFieldPaste(t *testing.T) {
	var f field
	typeIn(&f, "token: xxx")
	f.move(7, false)
	f.move(len(f.r), true)
	f.paste("ghp_abc\n")
	if string(f.r) != "token: ghp_abc" || f.cur != len(f.r) {
		t.Errorf("%q at %d", string(f.r), f.cur)
	}
	f.clear()
	f.paste("a\r\nb\tc\x1b[1m‮d\xff")
	if string(f.r) != "a b c[1md�" {
		t.Errorf("%q", string(f.r))
	}
	if f.paste("\n") {
		t.Error("an empty paste changed something")
	}
	f.clear()
	typeIn(&f, strings.Repeat("x", MaxInput-3))
	f.paste("12345")
	if string(f.r[MaxInput-3:]) != "123" {
		t.Errorf("past MaxInput: %q", string(f.r[MaxInput-5:]))
	}
}

// What the field shows: as much as fits, the cursor in view; dots when
// hidden, the typed runes never; "?" for runes the font lacks; where the
// selection is.
func TestFieldShown(t *testing.T) {
	fc := testFaces(t, 1).regular
	var f field
	typeIn(&f, "secret")
	v := f.shown(fc, 400, true)
	if v.S != strings.Repeat("•", 6) || v.Cursor != measure(fc, v.S) {
		t.Errorf("hidden: %+v", v)
	}
	f.move(2, true)
	if v := f.shown(fc, 400, true); v.SelA != measure(fc, "••") || v.SelB != v.Cursor+measure(fc, "••••") {
		t.Errorf("hidden selection: %+v", v)
	}
	f.clear()
	typeIn(&f, "a\U0001F600b")
	if v := f.shown(fc, 400, false); v.S != "a?b" || v.SelA != v.SelB {
		t.Errorf("unknown rune: %+v", v)
	}
	f.clear()
	long := strings.Repeat("abcdefghij", 20)
	typeIn(&f, long)
	w := 100
	v = f.shown(fc, w, false)
	if !strings.HasSuffix(long, v.S) || measure(fc, v.S) > w || v.Cursor > w || f.first == 0 {
		t.Errorf("end: %+v first %d", v, f.first)
	}
	// Select all from the end: the selection is clipped to the view.
	f.selectAll()
	if v := f.shown(fc, w, false); v.SelA != 0 || v.SelB != v.Cursor {
		t.Errorf("all, at the end: %+v", v)
	}
	f.move(0, false)
	v = f.shown(fc, w, false)
	if !strings.HasPrefix(long, v.S) || v.Cursor != 0 || f.first != 0 {
		t.Errorf("start: %+v first %d", v, f.first)
	}
	// Deleting at the end scrolls back: nothing blank while runes are
	// left of it.
	f.move(len(f.r), false)
	f.shown(fc, w, false)
	for range 195 {
		f.backspace()
	}
	if v := f.shown(fc, w, false); v.S != "abcde" || f.first != 0 {
		t.Errorf("after deleting: %+v first %d", v, f.first)
	}
	// A click: the nearest rune boundary.
	if i := f.at(fc, measure(fc, "ab")+1, false); i != 2 {
		t.Errorf("at: %d", i)
	}
	if i := f.at(fc, 9999, false); i != 5 {
		t.Errorf("at the end: %d", i)
	}
}

func TestKeysymRune(t *testing.T) {
	for ks, want := range map[uint32]rune{
		'a': 'a', '@': '@', 0xe4: 'ä', 0xdf: 'ß', 0x20ac: '€', 0x1001e9e: 'ẞ', 0xffb7: '7', 0xffae: '.',
	} {
		if r, ok := keysymRune(ks); !ok || r != want {
			t.Errorf("%#x: %q %v, want %q", ks, r, ok, want)
		}
	}
	for _, ks := range []uint32{0xff0d, 0xfe52, 0xffbe, 0x1f, 0x7f, 0x9b, 0x0100001b} {
		if r, ok := keysymRune(ks); ok {
			t.Errorf("%#x typed %q", ks, r)
		}
	}
}

// The field goes between the machine's text and the buttons; the
// placeholder is the host's muted text, on one line.
func TestLayoutInput(t *testing.T) {
	q := Request{Machine: "m", Text: "Token for gh?", Buttons: []Button{{"ok", "OK"}},
		Input: &Input{Hidden: true, Placeholder: "token\nfor gh"}}
	l := newLayout(q, testFaces(t, 1), 1)
	if l.Field.Empty() || l.Field.Min.Y < l.Quote.Max.Y || l.Field.Max.Y > l.Buttons[0].Min.Y {
		t.Errorf("field %v, quote %v, button %v", l.Field, l.Quote, l.Buttons[0])
	}
	if l.Typed.S != "token for gh" || l.Typed.Colour != colMuted || l.TypedW <= 0 {
		t.Errorf("typed %+v, width %d", l.Typed, l.TypedW)
	}
	q.Input = nil
	if l := newLayout(q, testFaces(t, 1), 1); !l.Field.Empty() {
		t.Errorf("a field without Input: %v", l.Field)
	}
	if err := (Request{Machine: "m", Buttons: q.Buttons, Input: &Input{Placeholder: strings.Repeat("p", MaxText+1)}}).Check(); err == nil {
		t.Error("a placeholder too long taken")
	}
}
