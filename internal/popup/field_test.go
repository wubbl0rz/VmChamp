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
	f.move(1)
	f.insert('e')
	if string(f.r) != "hello" || f.cur != 2 {
		t.Fatalf("%q at %d", string(f.r), f.cur)
	}
	f.move(99)
	f.backspace()
	f.move(0)
	f.del()
	if string(f.r) != "ell" || f.cur != 0 {
		t.Errorf("%q at %d", string(f.r), f.cur)
	}
	if f.backspace() || f.move(-3) {
		t.Error("backspace or move at the start did something")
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

// What the field shows: as much as fits, the cursor in view; dots when
// hidden, the typed runes never; "?" for runes the font lacks.
func TestFieldShown(t *testing.T) {
	fc := testFaces(t, 1).regular
	var f field
	typeIn(&f, "secret")
	s, cx := f.shown(fc, 400, true)
	if s != strings.Repeat("•", 6) || cx != measure(fc, s) {
		t.Errorf("hidden: %q %d", s, cx)
	}
	f.clear()
	typeIn(&f, "a\U0001F600b")
	if s, _ := f.shown(fc, 400, false); s != "a?b" {
		t.Errorf("unknown rune: %q", s)
	}
	f.clear()
	long := strings.Repeat("abcdefghij", 20)
	typeIn(&f, long)
	w := 100
	s, cx = f.shown(fc, w, false)
	if !strings.HasSuffix(long, s) || measure(fc, s) > w || cx > w || f.first == 0 {
		t.Errorf("end: %q cursor %d first %d", s, cx, f.first)
	}
	f.move(0)
	s, cx = f.shown(fc, w, false)
	if !strings.HasPrefix(long, s) || cx != 0 || f.first != 0 {
		t.Errorf("start: %q cursor %d first %d", s, cx, f.first)
	}
	// Deleting at the end scrolls back: nothing blank while runes are
	// left of it.
	f.move(len(f.r))
	f.shown(fc, w, false)
	for range 195 {
		f.backspace()
	}
	if s, _ := f.shown(fc, w, false); s != "abcde" || f.first != 0 {
		t.Errorf("after deleting: %q first %d", s, f.first)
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
