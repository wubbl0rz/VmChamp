package popup

import (
	"image"
	"math"
	"strings"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// Colours, 0xRRGGBB.
const (
	colBG        = 0xf6f6f8
	colText      = 0x1d1d22
	colMuted     = 0x66666f
	colQuoteBG   = 0xffffff
	colQuoteLine = 0xd8d8de
	colAccent    = 0x5b4bd6
	colButton    = 0xe6e6ec
	colHover     = 0xd9d9e2
	colPress     = 0xc9c9d6
	colSelect    = 0xd6d1fa // selected text in the field
)

// hint is the line under the machine's text.
const hint = "Written by the machine, not by vmchamp."

// faces are the fonts of a window at one scale.
type faces struct {
	bold, regular, small font.Face
}

func newFaces(scale float64) (faces, error) {
	reg, err := opentype.Parse(goregular.TTF)
	if err != nil {
		return faces{}, err
	}
	bold, err := opentype.Parse(gobold.TTF)
	if err != nil {
		return faces{}, err
	}
	mk := func(f *opentype.Font, pt float64) (font.Face, error) {
		return opentype.NewFace(f, &opentype.FaceOptions{Size: pt, DPI: 96 * scale, Hinting: font.HintingFull})
	}
	var fs faces
	if fs.bold, err = mk(bold, 11); err != nil {
		return fs, err
	}
	if fs.regular, err = mk(reg, 10.5); err != nil {
		return fs, err
	}
	if fs.small, err = mk(reg, 9); err != nil {
		return fs, err
	}
	return fs, nil
}

// text is one line of text to draw: the baseline starts at X, Y.
type text struct {
	Face   font.Face
	Colour uint32
	X, Y   int
	S      string
}

// layout is where everything of a window goes.
type layout struct {
	W, H    int
	Radius  int // of the quote box and the buttons
	Accent  image.Rectangle
	Quote   image.Rectangle // empty: no text from the machine
	Texts   []text          // all but the buttons'
	Buttons []image.Rectangle
	Labels  []text // of the buttons, by index

	// Field is the Input's box (empty: none); Typed is where its text
	// starts (S: the placeholder), TypedW how wide it may be.
	Field  image.Rectangle
	Typed  text
	TypedW int
}

// newLayout lays out q at scale (1 at 96 dpi).
func newLayout(q Request, fs faces, scale float64) layout {
	px := func(v float64) int { return int(math.Round(v * scale)) }
	pad, width := px(20), px(460)
	inner := width - 2*pad
	l := layout{W: width, Radius: px(7)}
	y := pad

	// The frame: the host's words.
	bm := fs.bold.Metrics()
	head := "Question from machine "
	name := fit(fs.bold, cover(fs.bold, Line(q.Machine, MaxName)), inner-px(10)-measure(fs.bold, head))
	l.Accent = image.Rect(pad, y, pad+px(3), y+bm.Height.Ceil())
	l.Texts = append(l.Texts, text{fs.bold, colText, pad + px(10), y + bm.Ascent.Ceil(), head + name})
	y += bm.Height.Ceil()
	rm := fs.regular.Metrics()
	if lab := cover(fs.regular, Line(q.Label, MaxName)); lab != "" {
		y += px(2)
		l.Texts = append(l.Texts, text{fs.regular, colMuted, pad + px(10), y + rm.Ascent.Ceil(), fit(fs.regular, lab, inner-px(10))})
		y += rm.Height.Ceil()
	}
	y += px(14)

	// The machine's words, as a quote.
	paras := Paragraphs(q.Text)
	for i, p := range paras {
		paras[i] = cover(fs.regular, p)
	}
	if lines := wrap(fs.regular, paras, inner-px(28), MaxTextLine); len(lines) > 0 {
		qp := px(12)
		h := 2*qp + len(lines)*rm.Height.Ceil()
		l.Quote = image.Rect(pad, y, pad+inner, y+h)
		for i, s := range lines {
			l.Texts = append(l.Texts, text{fs.regular, colText, pad + px(14), y + qp + i*rm.Height.Ceil() + rm.Ascent.Ceil(), s})
		}
		y += h + px(6)
		sm := fs.small.Metrics()
		l.Texts = append(l.Texts, text{fs.small, colMuted, pad + px(2), y + sm.Ascent.Ceil(), hint})
		y += sm.Height.Ceil() + px(16)
	}

	// The Input's field.
	if q.Input != nil {
		fh, fp := px(34), px(10)
		l.Field = image.Rect(pad, y, pad+inner, y+fh)
		l.TypedW = inner - 2*fp
		ph := fit(fs.regular, cover(fs.regular, Line(q.Input.Placeholder, MaxName)), l.TypedW)
		l.Typed = text{fs.regular, colMuted, pad + fp, y + (fh-rm.Height.Ceil())/2 + rm.Ascent.Ceil(), ph}
		y += fh + px(16)
	}

	// The buttons, right-aligned; all of one width if they do not fit.
	bh, gap, bpad, minW := px(34), px(8), px(16), px(84)
	ws := make([]int, len(q.Buttons))
	total := gap * (len(ws) - 1)
	for i, b := range q.Buttons {
		ws[i] = max(minW, measure(fs.regular, cover(fs.regular, Line(b.Label, MaxButton)))+2*bpad)
		total += ws[i]
	}
	if total > inner {
		w := (inner - gap*(len(ws)-1)) / len(ws)
		for i := range ws {
			ws[i] = w
		}
		total = inner
	}
	x := pad + inner - total
	for i, b := range q.Buttons {
		r := image.Rect(x, y, x+ws[i], y+bh)
		s := fit(fs.regular, cover(fs.regular, Line(b.Label, MaxButton)), ws[i]-2*px(8))
		tx := x + (ws[i]-measure(fs.regular, s))/2
		ty := y + (bh-rm.Height.Ceil())/2 + rm.Ascent.Ceil()
		l.Buttons = append(l.Buttons, r)
		l.Labels = append(l.Labels, text{fs.regular, colText, tx, ty, s})
		x += ws[i] + gap
	}
	l.H = y + bh + pad
	return l
}

// cover is s with each rune f has no glyph for as "?": nothing of a
// machine's text may vanish unseen.
func cover(f font.Face, s string) string {
	return strings.Map(func(r rune) rune {
		if _, ok := f.GlyphAdvance(r); ok {
			return r
		}
		return '?'
	}, s)
}

// measure is the width of s in f, in pixels.
func measure(f font.Face, s string) int {
	return font.MeasureString(f, s).Ceil()
}

// fit cuts s ("…" at the end) until it is at most w pixels wide in f.
func fit(f font.Face, s string, w int) string {
	if measure(f, s) <= w {
		return s
	}
	for n := utf8.RuneCountInString(s); n > 1; n-- {
		if c := clip(s, n); measure(f, c) <= w {
			return c
		}
	}
	return "…"
}

// wrap breaks paragraphs into lines at most w pixels wide in f, at
// spaces (inside a word too long for a line), at most n lines: the last
// one ends in "…" if there is more. An empty paragraph is an empty line.
func wrap(f font.Face, paras []string, w, n int) []string {
	var out []string
	more := false
	for _, p := range paras {
		if len(out) >= n {
			more = true
			break
		}
		if p == "" {
			out = append(out, "")
			continue
		}
		line := ""
		for _, word := range strings.Split(p, " ") {
			cand := word
			if line != "" {
				cand = line + " " + word
			}
			if measure(f, cand) <= w {
				line = cand
				continue
			}
			if line != "" {
				out = append(out, line)
				line = ""
			}
			// The word alone: break it where it must.
			for measure(f, word) > w {
				k := runesFitting(f, word, w)
				out = append(out, word[:k])
				word = word[k:]
			}
			line = word
		}
		if line != "" {
			out = append(out, line)
		}
	}
	if len(out) > n {
		out, more = out[:n], true
	}
	if more {
		last := out[n-1]
		out[n-1] = fit(f, last+" …", w)
		if !strings.HasSuffix(out[n-1], "…") {
			out[n-1] += "…"
		}
	}
	return out
}

// runesFitting is the byte length of the longest start of s (one rune at
// least) at most w pixels wide in f.
func runesFitting(f font.Face, s string, w int) int {
	k := 0
	var adv fixed.Int26_6
	for i, r := range s {
		a, _ := f.GlyphAdvance(r)
		if (adv+a).Ceil() > w && i > 0 {
			return i
		}
		adv += a
		k = i + utf8.RuneLen(r)
	}
	return k
}
