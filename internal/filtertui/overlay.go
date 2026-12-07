package filtertui

// The questions are popups: the box over the view, which stays behind
// it as it is. lipgloss v1 has no layers, so overlay splices the box's
// lines into the view's by display width, the escape sequences of
// both kept (x/ansi, which lipgloss uses).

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
	for i, b := range bl {
		b = ansi.Truncate(b, bw, "")
		vl[y+i] = splice(vl[y+i], b+strings.Repeat(" ", bw-ansi.StringWidth(b)), x, bw)
	}
	return strings.Join(vl, "\n")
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
