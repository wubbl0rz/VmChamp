package ui

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// PickRow is a row of a Picker: Key tells it apart across refreshes,
// Cells are its columns, Help the line below the rows while it is
// chosen.
type PickRow struct {
	Key   string
	Cells []string
	Help  string
}

// Picker is a live list to act on with single keys: ↑↓ choose a row, a
// letter acts on it (Act), Esc or q goes back. The rows are asked for
// again every Every and after each act, so new rows come and old ones go.
type Picker struct {
	Title string           // bold above the rows
	Empty string           // instead of the rows when there are none
	Hints []string         // the key hint, longest first: the first that fits
	Rows  func() []PickRow // the rows, as now
	Act   func(row PickRow, key string) (msg string, err error)
	Every time.Duration    // 0: a second
	Now   func() time.Time // nil: time.Now
	width int              // the terminal's columns; 0: ask it (tests set it)
	sel   string           // the chosen row's Key
	msg   string           // the last act's outcome, below the help
	bad   bool             // msg is an error
}

// Run shows p on w, a terminal, with keys from r's buffer, then stdin,
// until Esc, q, or Ctrl+C (ctx). It erases itself when it ends.
func (p *Picker) Run(ctx context.Context, r *bufio.Reader, w io.Writer) error {
	fd := int(os.Stdin.Fd())
	old, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		return err
	}
	raw := *old
	raw.Lflag &^= unix.ICANON | unix.ECHO
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 0, 1
	if err := unix.IoctlSetTermios(fd, setTermios, &raw); err != nil {
		return err
	}
	defer unix.IoctlSetTermios(fd, setTermios, old)
	fmt.Fprint(w, "\033[?25l")
	defer fmt.Fprint(w, "\033[?25h")
	drawn := 0
	draw := func(lines []string) {
		if drawn > 1 {
			fmt.Fprintf(w, "\033[%dA", drawn-1)
		}
		fmt.Fprint(w, "\r\033[J"+strings.Join(lines, "\n"))
		drawn = len(lines)
	}
	every := cmp.Or(p.Every, time.Second)
	rows := p.Rows()
	draw(p.Frame(rows))
	last := time.Now()
	buf := make([]byte, 64)
	for {
		var n int
		if r.Buffered() > 0 {
			n, _ = r.Read(buf[:min(len(buf), r.Buffered())])
		} else if n, err = unix.Read(fd, buf); err != nil && err != unix.EINTR {
			return err
		}
		if ctx.Err() != nil {
			draw(nil)
			return ctx.Err()
		}
		acted := false
		for _, k := range keys(buf[:max(n, 0)]) {
			if p.Key(rows, k) {
				draw(nil)
				return nil
			}
			acted = acted || len(k) == 1
		}
		if acted || time.Since(last) >= every {
			rows = p.Rows()
			last = time.Now()
		}
		draw(p.Frame(rows))
	}
}

// Key handles one key on rows; true when it ends the picker.
func (p *Picker) Key(rows []PickRow, k string) bool {
	i := p.chosen(rows)
	switch k {
	case "esc", "q":
		return true
	case "up", "down":
		if len(rows) == 0 {
			return false
		}
		d := 1
		if k == "up" {
			d = -1
		}
		i = max(0, min(len(rows)-1, i+d))
		p.sel = rows[i].Key
	default:
		if len(k) != 1 || len(rows) == 0 || p.Act == nil {
			return false
		}
		msg, err := p.Act(rows[i], k)
		p.msg, p.bad = msg, err != nil
		if err != nil {
			p.msg = err.Error()
		}
	}
	return false
}

// chosen is the index of the chosen row: the one of p.sel, else the
// first (and it becomes p.sel).
func (p *Picker) chosen(rows []PickRow) int {
	for i, r := range rows {
		if r.Key == p.sel {
			return i
		}
	}
	if len(rows) > 0 {
		p.sel = rows[0].Key
	}
	return 0
}

// Frame is the picker's lines for rows.
func (p *Picker) Frame(rows []PickRow) []string {
	wd := cmp.Or(p.width, width()) - 1
	lines := []string{paint(bold, Cut(p.Title, wd)), ""}
	sel := p.chosen(rows)
	if len(rows) == 0 {
		lines = append(lines, "  "+paint(dim, Cut(p.Empty, wd-2)))
	}
	var widths []int
	for _, r := range rows {
		for j, c := range r.Cells {
			if j >= len(widths) {
				widths = append(widths, 0)
			}
			widths[j] = max(widths[j], utf8.RuneCountInString(c))
		}
	}
	for i, r := range rows {
		var b strings.Builder
		for j, c := range r.Cells {
			b.WriteString(c)
			if j < len(r.Cells)-1 {
				b.WriteString(strings.Repeat(" ", widths[j]-utf8.RuneCountInString(c)+2))
			}
		}
		text := Cut(strings.TrimRight(b.String(), " "), wd-4)
		if i == sel {
			lines = append(lines, "  "+Key("›")+" "+text)
		} else {
			lines = append(lines, "    "+text)
		}
	}
	lines = append(lines, "")
	if len(rows) > 0 {
		lines = append(lines, "    "+Cut(rows[sel].Help, wd-4))
	}
	if p.msg != "" {
		style := green
		if p.bad {
			style = red
		}
		lines = append(lines, "    "+paint(style, Cut(p.msg, wd-4)))
	}
	lines = append(lines, "")
	hint := ""
	for _, h := range p.Hints {
		if hint = "    " + h; utf8.RuneCountInString(hint) <= wd {
			break
		}
	}
	return append(lines, paint(dim, Cut(hint, wd)))
}

// SetWidth sets the columns Frame lays out in (tests).
func (p *Picker) SetWidth(n int) { p.width = n }
