package filtertui

// lipgloss v1 has no layers, so overlay splices a popup's lines into
// the view's by display width, keeping the escape sequences of both.

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// reset ends the styles of what comes before it.
const reset = "\x1b[0m"

// overlay is view, w columns and h lines, with box over it, centred.
// A box larger than the view is cut to it (its top left kept). A wide
// rune of the view that the box's edge cuts in half gives way to a
// space.
func overlay(view, box string, w, h int) string {
	vl := strings.Split(view, "\n")
	for len(vl) < h {
		vl = append(vl, "")
	}
	bl := strings.Split(box, "\n")
	bw := 0
	for _, l := range bl {
		bw = max(bw, ansi.StringWidth(l))
	}
	bw = min(bw, w)
	bl = offRules(vl, bl, bw, h)
	if len(bl) > h {
		bl = bl[:h]
	}
	x, y := max(0, (w-bw)/2), max(0, (h-len(bl))/2)
	for i, b := range bl {
		b = ansi.Truncate(b, bw, "")
		vl[y+i] = splice(vl[y+i], b+strings.Repeat(" ", bw-ansi.StringWidth(b)), x, bw)
	}
	return strings.Join(vl, "\n")
}

// offRules is box bl (bw wide), centred in vl (h lines), a few lines
// higher (two frame lines can lie next to each other) where its top or bottom edge would lie on a line of the
// view's frame (─), which would look like one line with it: empty lines
// go in above its last line (the keys), which stays the last. bl as it
// is if that does not help.
func offRules(vl, bl []string, bw, h int) []string {
	rule := func(i int) bool {
		return i >= 0 && i < len(vl) && strings.Contains(ansi.Strip(vl[i]), "──")
	}
	if len(bl) < 3 {
		return bl
	}
	last := bl[len(bl)-2] // the last line inside the frame
	empty := ansi.Truncate(last, 1, "") + strings.Repeat(" ", max(0, bw-2)) + ansi.TruncateLeft(last, bw-1, "")
	for add := range 7 {
		n := len(bl) + add
		if n > h {
			break
		}
		y := (h - n) / 2
		if rule(y) || rule(y+n-1) {
			continue
		}
		out := append([]string{}, bl[:len(bl)-2]...)
		for range add {
			out = append(out, empty)
		}
		return append(out, bl[len(bl)-2:]...)
	}
	return bl
}

// splice is line with columns x to x+n replaced by b (n wide); line
// shorter than x is filled with spaces first.
func splice(line, b string, x, n int) string {
	lw := ansi.StringWidth(line)
	left := ansi.Truncate(line, x, "")
	left += strings.Repeat(" ", x-ansi.StringWidth(left)) // a wide rune cut, or a short line
	out := left + reset + b + reset
	if lw <= x+n {
		return out
	}
	want := lw - x - n
	right := ansi.TruncateLeft(line, x+n, "")
	if ansi.StringWidth(right) > want {
		// A wide rune under the box's right edge: its half is a space.
		right = ansi.TruncateLeft(line, x+n+1, "")
		right = strings.Repeat(" ", want-ansi.StringWidth(right)) + right
	}
	return out + right
}
