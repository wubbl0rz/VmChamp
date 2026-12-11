package filtertui

// The keys under the panes and the scrollbars of the lists.

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// scrolled is where a list that scrolls stands: n rows, from top on,
// shown of them in view. n ≤ shown: it does not scroll (no bar).
type scrolled struct{ n, top, shown int }

// thumb is the scrollbar's thumb on a track of h lines: its first line
// and its length (the share of the rows in view); ok false if s does
// not scroll.
func (s scrolled) thumb(h int) (at, size int, ok bool) {
	if h <= 0 || s.shown <= 0 || s.n <= s.shown {
		return 0, 0, false
	}
	size = max(1, min(h, (h*s.shown+s.n/2)/s.n))
	at = 0
	if span := s.n - s.shown; span > 0 {
		at = ((h-size)*min(s.top, span) + span/2) / span
	}
	// Not on the very top or bottom unless the list is there.
	if s.top > 0 && at == 0 && h-size > 0 {
		at = 1
	}
	if s.top+s.shown < s.n && at+size == h && at > 0 {
		at--
	}
	return at, size, true
}

// barRunes are the scrollbar's track and thumb: the box's own line,
// and a heavy one (without colour the thumb still shows).
const (
	trackRune = "│"
	thumbRune = "┃"
)

// bar is the scrollbar's h lines for s (track and thumb), nil if s does
// not scroll; track drawn in tr, the thumb in th.
func bar(s scrolled, h int, tr, th lipgloss.Style) []string {
	at, size, ok := s.thumb(h)
	if !ok {
		return nil
	}
	out := make([]string, h)
	for i := range out {
		if i >= at && i < at+size {
			out[i] = th.Render(thumbRune)
		} else {
			out[i] = tr.Render(trackRune)
		}
	}
	return out
}

// dropRows are the candidates the dropdown shows at once: its page.
const dropRows = 6

// page is how many rows Page Up and Page Down move in the list shown:
// the rows of its box (pane p; the groups and their entries when they
// show), as View lays them out.
func (m Model) page(p Pane) int {
	_, H := boxesHeight(m.helpLine(m.w), m.h)
	rows := H - 2
	if !m.gview.on && m.layout() == "stacked" {
		rh := max(3, H*3/5)
		rows = rh - 2
		if p == BlockedPane {
			rows = H - rh - 2
		}
	}
	return max(1, rows)
}

// boxesHeight is how many lines go below the boxes (search, hint, the
// keys help, the status) and the boxes' height, borders included, in a
// terminal h lines high. The keys take two lines at least: the boxes
// keep their size while a row is edited.
func boxesHeight(help string, h int) (below, H int) {
	below = 1 + 1 + max(2, lipgloss.Height(help)) + 1
	return below, max(5, h-1-below)
}

// paged is cursor c moved a page (k: pgup or pgdown) in n rows.
func paged(k string, c, page, n int) int {
	if k == "pgup" {
		return max(0, c-page)
	}
	return max(0, min(n-1, c+page))
}

// keyRows lays out keys (each "key what") in rows of at most w columns,
// in their order, two spaces apart, each row led by a space: the first
// keys the most important.
func keyRows(keys []string, w int) string {
	var rows []string
	row := ""
	for _, k := range keys {
		switch {
		case row == "":
			row = " " + k
		case lipgloss.Width(row)+2+lipgloss.Width(k) <= w:
			row += "  " + k
		default:
			rows = append(rows, row)
			row = " " + k
		}
	}
	if row != "" {
		rows = append(rows, row)
	}
	return strings.Join(rows, "\n")
}
