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
	if len(bl) > h {
		bl = bl[:h]
	}
	x, y := max(0, (w-bw)/2), max(0, (h-len(bl))/2)
	y = offRules(vl, y, len(bl), h)
	for i, b := range bl {
		b = ansi.Truncate(b, bw, "")
		vl[y+i] = splice(vl[y+i], b+strings.Repeat(" ", bw-ansi.StringWidth(b)), x, bw)
	}
	return strings.Join(vl, "\n")
}

// offRules moves a box of n lines at line y of vl (h lines) up or down
// by a line or two where its top or bottom edge would lie on a line of
// the view's frame (─), which would look like one line with it; y if no
// place near is free of that.
func offRules(vl []string, y, n, h int) int {
	rule := func(i int) bool {
		return i >= 0 && i < len(vl) && strings.Contains(ansi.Strip(vl[i]), "──")
	}
	for _, d := range []int{0, -1, 1, -2, 2} {
		t := y + d
		if t < 0 || t+n > h {
			continue
		}
		if !rule(t) && !rule(t+n-1) {
			return t
		}
	}
	return y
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
