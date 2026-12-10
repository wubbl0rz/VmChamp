package popup

import (
	"image"
	"strings"
	"testing"
)

func testFaces(t *testing.T, scale float64) faces {
	t.Helper()
	fs, err := newFaces(scale)
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func TestWrap(t *testing.T) {
	fs := testFaces(t, 1)
	w := 200
	lines := wrap(fs.regular, []string{strings.Repeat("word ", 40), "", strings.Repeat("x", 200)}, w, 50)
	for _, l := range lines {
		if measure(fs.regular, l) > w {
			t.Errorf("line %q is %d px wide, more than %d", l, measure(fs.regular, l), w)
		}
	}
	if strings.Join(lines, "") != strings.Repeat("word", 40)+strings.Repeat("x", 200) &&
		strings.ReplaceAll(strings.Join(lines, " "), " ", "") != strings.Repeat("word", 40)+strings.Repeat("x", 200) {
		t.Errorf("text lost: %q", lines)
	}
	short := wrap(fs.regular, []string{strings.Repeat("word ", 400)}, w, 3)
	if len(short) != 3 || !strings.HasSuffix(short[2], "…") {
		t.Errorf("cut: %q", short)
	}
}

func TestCover(t *testing.T) {
	fs := testFaces(t, 1)
	if got := cover(fs.regular, "Aé日✓…"); !strings.HasPrefix(got, "Aé") || strings.ContainsRune(got, '日') {
		t.Errorf("cover = %q", got)
	}
	if _, ok := fs.regular.GlyphAdvance('…'); !ok {
		t.Error("the font has no …, which clip and wrap use")
	}
}

func TestLayout(t *testing.T) {
	q := Request{
		Machine: "myapp", Label: "gh-token",
		Text:    "The machine asks for gh-token.\n" + strings.Repeat("Very long text. ", 100),
		Buttons: []Button{{"once", "Allow once"}, {"10m", "Allow 10 min"}, {"stop", "Until it stops"}, {"deny", "Deny"}},
	}
	for _, scale := range []float64{1, 1.5, 2} {
		l := newLayout(q, testFaces(t, scale), scale)
		win := image.Rect(0, 0, l.W, l.H)
		if !l.Quote.In(win) || l.Quote.Empty() {
			t.Errorf("scale %v: quote %v outside %v", scale, l.Quote, win)
		}
		for i, b := range l.Buttons {
			if !b.In(win) {
				t.Errorf("scale %v: button %d %v outside %v", scale, i, b, win)
			}
			if i > 0 && b.Overlaps(l.Buttons[i-1]) {
				t.Errorf("scale %v: buttons %d and %d overlap", scale, i-1, i)
			}
			if b.Min.Y < l.Quote.Max.Y {
				t.Errorf("scale %v: button %d over the quote", scale, i)
			}
		}
		lines := 0
		for _, tx := range l.Texts {
			if tx.Y > l.Quote.Min.Y && tx.Y < l.Quote.Max.Y {
				lines++
				if tx.X+measure(tx.Face, tx.S) > l.Quote.Max.X {
					t.Errorf("scale %v: %q runs out of the quote", scale, tx.S)
				}
			}
		}
		if lines != MaxTextLine {
			t.Errorf("scale %v: %d lines of text, want %d", scale, lines, MaxTextLine)
		}
	}
	// Without text: no quote, no hint.
	q.Text = " \u200b "
	l := newLayout(q, testFaces(t, 1), 1)
	if !l.Quote.Empty() {
		t.Errorf("quote %v without text", l.Quote)
	}
	for _, tx := range l.Texts {
		if tx.S == hint {
			t.Error("hint without text")
		}
	}
}

func TestLayoutButtonsTooWide(t *testing.T) {
	long := strings.Repeat("W", MaxButton)
	q := Request{Machine: "m", Buttons: []Button{{"a", long}, {"b", long}, {"c", long}, {"d", long}}}
	fs := testFaces(t, 1)
	l := newLayout(q, fs, 1)
	for i, b := range l.Buttons {
		if b.Max.X > l.W {
			t.Errorf("button %d ends at %d, window %d", i, b.Max.X, l.W)
		}
		if lab := l.Labels[i]; lab.X+measure(fs.regular, lab.S) > b.Max.X {
			t.Errorf("label %d %q runs out of its button", i, lab.S)
		}
	}
}
