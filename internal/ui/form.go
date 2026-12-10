package ui

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// Row is one line of a Form: a setting, what it is now and how it changes.
type Row struct {
	Label  string
	Value  func() string
	Note   func() string // dimmed after the value; nil: none
	Help   string        // below the rows while the row is chosen
	HelpFn func() string // Help computed when shown; takes the place of Help
	// Move changes the value with ← (-1), → (+1) and space (0): it
	// stops at the first and the last value, a yes/no row's ← is no, →
	// yes and space the other, any other row's space is →. nil: no
	// choice.
	Move func(d int)
	// Set takes what is typed on the row, on Enter or ↑↓; nil: no typing.
	Set func(typed string) error
	// Hidden leaves the row out while it says so (another row's value
	// makes it moot); nil: always shown.
	Hidden func() bool
	// Locked shows the row dimmed and keeps it as it is while it returns
	// why, which stands dimmed beside the value instead of Note: ←→ and
	// typing do nothing there, ↑↓ still stop on it for its Help. nil or "":
	// not locked.
	Locked func() string
	// Sub makes the row the way into a menu of rows of its own, for
	// more than fit among the others (the features): → or space opens
	// it, Enter or Esc there goes back. Move is not used then; Value
	// and Note sum Sub up.
	Sub []Row
	// Heading makes the row a heading of the rows below it (in a Sub):
	// it is never chosen, nothing else of it is used.
	Heading string
	// Open makes the row the way to something on the terminal of its
	// own (an editor): → or space leaves the form's screen, runs it
	// with the terminal as it was, and comes back. What it returns is
	// shown as the row's error. Move is not used then.
	Open func() error
}

func (r *Row) hidden() bool { return r.Hidden != nil && r.Hidden() }

// locked is why the row is locked, "" if it is not.
func (r *Row) locked() string {
	if r.Locked == nil {
		return ""
	}
	return r.Locked()
}

// Form shows rows on w, a terminal, and lets them change until Enter: ↑↓
// choose a row, ←→ change it, typing enters a value of its own (Esc drops
// it); → on a row with a Sub opens its menu, where the rows change the
// same way and Enter or Esc goes back. Rows more than the terminal has
// lines for scroll. The rows stay on w as they are at the end. Ctrl+C
// (ctx done) ends it with ctx's error. Keys come from r's buffer first,
// then from stdin.
func Form(ctx context.Context, r *bufio.Reader, w io.Writer, rows []Row) error {
	fd := int(os.Stdin.Fd())
	old, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		return err
	}
	raw := *old
	// ISIG stays: Ctrl+C is main's signal, as with every question.
	raw.Lflag &^= unix.ICANON | unix.ECHO
	// A read gives up after 0.1 s, so that a Ctrl+C (ctx) is seen.
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 0, 1
	if err := unix.IoctlSetTermios(fd, setTermios, &raw); err != nil {
		return err
	}
	defer unix.IoctlSetTermios(fd, setTermios, old)
	fmt.Fprint(w, "\033[?25l")
	defer fmt.Fprint(w, "\033[?25h")

	f := newForm(rows)
	drawn := 0
	draw := func(lines []string) {
		if drawn > 1 {
			fmt.Fprintf(w, "\033[%dA", drawn-1)
		}
		fmt.Fprint(w, "\r\033[J"+strings.Join(lines, "\n"))
		drawn = len(lines)
	}
	f.height = height()
	draw(f.frame(false))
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
		if n <= 0 {
			continue
		}
		for _, k := range keys(buf[:n]) {
			if f.key(k) {
				draw(f.frame(true))
				fmt.Fprintln(w)
				return nil
			}
			if open := f.open; open != nil {
				f.open = nil
				// Its own screen, the terminal as it was: the form goes,
				// and is drawn anew below what open left.
				draw(nil)
				drawn = 0
				fmt.Fprint(w, "\033[?25h")
				unix.IoctlSetTermios(fd, setTermios, old)
				err := open()
				if err := unix.IoctlSetTermios(fd, setTermios, &raw); err != nil {
					return err
				}
				fmt.Fprint(w, "\033[?25l")
				if err != nil {
					f.err = err.Error()
				}
				break // the rest of buf was typed before it
			}
		}
		f.height = height() // the terminal may have changed its size
		draw(f.frame(false))
	}
}

// menu is rows of a form with the one chosen: the form's own, or a
// row's Sub.
type menu struct {
	rows []Row
	sel  int
	top  int // the first of the rows' lines on screen, when they scroll
}

// newMenu is a menu of rows, the first that can be chosen chosen.
func newMenu(rows []Row) *menu {
	m := &menu{rows: rows, sel: -1}
	m.step(1)
	m.sel = max(m.sel, 0)
	return m
}

// choosable tells whether ↑↓ stop on row i.
func (m *menu) choosable(i int) bool {
	return m.rows[i].Heading == "" && !m.rows[i].hidden()
}

// step chooses the next row d (±1) away that can be chosen, if there is
// one.
func (m *menu) step(d int) {
	for i := m.sel + d; i >= 0 && i < len(m.rows); i += d {
		if m.choosable(i) {
			m.sel = i
			return
		}
	}
}

type form struct {
	open   func() error // a row's Open, to run (Form)
	main   *menu
	sub    *menu // the open Sub of main's chosen row; nil: none
	typing bool  // typed is the chosen row's value until Set takes it
	typed  string
	err    string // what Set said of typed
	height int    // the terminal's lines; 0: as many as it takes
}

func newForm(rows []Row) *form { return &form{main: newMenu(rows)} }

// cur is the menu on screen.
func (f *form) cur() *menu {
	if f.sub != nil {
		return f.sub
	}
	return f.main
}

// key handles one of keys' keys; true when Enter ends the form.
func (f *form) key(k string) bool {
	m := f.cur()
	r := &m.rows[m.sel]
	switch k {
	case "up", "down", "enter":
		if f.typing {
			// Enter insists on a value that does; ↑↓ drop one that does not.
			if err := r.Set(strings.TrimSpace(f.typed)); err != nil && k == "enter" {
				f.err = err.Error()
				return false
			}
			f.typing, f.typed = false, ""
			if k == "enter" {
				if f.sub != nil {
					f.err = "" // in a Sub the next Enter goes back
					return false
				}
				k = "down" // a value typed: on to the next row, the next Enter saves
			}
		} else if k == "enter" {
			if f.sub != nil {
				f.sub, f.err = nil, ""
				return false
			}
			return true
		}
		f.err = ""
		d := 1
		if k == "up" {
			d = -1
		}
		m.step(d)
	case "left", "right", " ":
		switch {
		case f.typing && k == " ":
			f.typed += k
		case f.typing || r.locked() != "":
		case r.Open != nil:
			if k != "left" {
				f.open, f.err = r.Open, ""
			}
		case r.Sub != nil:
			if k != "left" {
				f.sub, f.err = newMenu(r.Sub), ""
			}
		case r.Move != nil:
			r.Move(map[string]int{"left": -1, "right": 1, " ": 0}[k])
		}
	case "esc":
		if f.typing || f.err != "" {
			f.typing, f.typed, f.err = false, "", ""
		} else {
			f.sub = nil
		}
	case "back":
		if f.typing {
			_, size := utf8.DecodeLastRuneInString(f.typed)
			f.typed = f.typed[:len(f.typed)-size]
			f.typing = f.typed != ""
			f.err = ""
		}
	default:
		if r.Set != nil && r.locked() == "" {
			f.typing, f.typed, f.err = true, f.typed+k, ""
		}
	}
	return false
}

// frame is the form's lines; final: only the form's own rows, as they
// stay.
func (f *form) frame(final bool) []string {
	wd := width() - 1
	m, sub := f.main, f.sub != nil && !final
	var head []string
	if sub {
		m = f.sub
		head = []string{"  " + paint(bold, f.main.rows[f.main.sel].Label+" ›"), ""}
	}
	// The labels' column; in a Sub, a list of like rows, the values' too,
	// as wide as the widest with its ‹ ›, so that the notes all start in
	// one column (the form's own values differ too much for that).
	lw, vw := 10, 0
	for _, r := range m.rows {
		lw = max(lw, utf8.RuneCountInString(r.Label))
		if !sub || r.Heading != "" || r.Sub != nil || r.hidden() {
			continue
		}
		w := utf8.RuneCountInString(r.Value())
		if r.Move != nil {
			w += 4
		}
		vw = max(vw, w)
	}
	var lines []string
	selLine := 0
	for i, r := range m.rows {
		if r.hidden() {
			continue
		}
		if r.Heading != "" {
			lines = append(lines, "    "+paint(bold, Cut(r.Heading, wd-4)))
			continue
		}
		chosen := i == m.sel && !final
		if chosen {
			selLine = len(lines)
		}
		v, mark, why, more := r.Value(), " ", r.locked(), ""
		if (r.Sub != nil || r.Open != nil) && !final {
			more = " ›"
		}
		if r.Sub != nil {
			// Room for the note too, if there is one.
			room := wd - lw - 5 - 2
			if r.Note != nil {
				room -= 14
			}
			v = cutWords(v, max(room, 8))
		}
		if chosen {
			mark = Key("›")
			if f.typing {
				v = f.typed + "▏"
			} else if r.Move != nil && r.Sub == nil && why == "" {
				v = "‹ " + v + " ›"
			}
		}
		pad := ""
		if r.Sub == nil {
			pad = strings.Repeat(" ", max(vw-utf8.RuneCountInString(v), 0))
		}
		room := wd - lw - 5 - utf8.RuneCountInString(v+pad) - 2 - utf8.RuneCountInString(more)
		if why != "" {
			v = paint(dim, v)
		}
		line := fmt.Sprintf("  %s %s %s", mark, paint(dim, fmt.Sprintf("%-*s", lw, r.Label)), v)
		note := why
		if note == "" && r.Note != nil {
			note = r.Note()
		}
		if note != "" && room > 3 {
			line += pad + "  " + paint(dim, Cut(note, room))
		}
		lines = append(lines, line+Key(more))
	}
	if final {
		return lines
	}
	foot := []string{""}
	if f.err != "" {
		for _, l := range wrap("error: "+f.err, wd-4) {
			foot = append(foot, "    "+paint(red, l))
		}
	}
	help := m.rows[m.sel].Help
	if f := m.rows[m.sel].HelpFn; f != nil {
		help = f()
	}
	for _, l := range wrap(help, wd-4) {
		foot = append(foot, "    "+l)
	}
	foot = append(foot, "")
	// As many rows as fit on the terminal with the rest, the chosen one
	// among them; a line stays free, or the terminal scrolls.
	scroll := ""
	if n, room := len(lines), f.height-2-len(head)-len(foot); f.height > 0 && n > room {
		room = max(room, 3)
		m.top = max(0, min(m.top, n-room, selLine))
		if selLine >= m.top+room {
			m.top = selLine - room + 1
		}
		if m.top > 0 {
			scroll += fmt.Sprintf("↑%d ", m.top)
		}
		if below := n - m.top - room; below > 0 {
			scroll += fmt.Sprintf("↓%d ", below)
		}
		scroll += "more · "
		lines = lines[m.top : m.top+room]
	}
	keys := "↑↓ choose · ←→ change · or type a value · Enter saves · Ctrl+C cancels"
	switch {
	case sub:
		keys = "↑↓ choose · ←→ change · or type a value · Enter or Esc back · Ctrl+C cancels"
	case m.rows[m.sel].Sub != nil && m.rows[m.sel].Set != nil:
		keys = "↑↓ choose · → opens · or type a value · Enter saves · Ctrl+C cancels"
	case m.rows[m.sel].Sub != nil:
		keys = "↑↓ choose · → opens · Enter saves · Ctrl+C cancels"
	}
	lines = append(append(head, lines...), foot...)
	return append(lines, paint(dim, Cut("    "+scroll+keys, wd)))
}

// keys reads the keys in b: "up", "down", "left", "right" (other escape
// sequences are dropped), "enter", "back", "esc", or a typed character.
func keys(b []byte) []string {
	var ks []string
	for len(b) > 0 {
		switch c := b[0]; {
		case c == 27 && len(b) > 2 && (b[1] == '[' || b[1] == 'O'):
			i := 2
			for i < len(b)-1 && (b[i] < 0x40 || b[i] > 0x7e) {
				i++
			}
			if k, ok := map[byte]string{'A': "up", 'B': "down", 'C': "right", 'D': "left"}[b[i]]; ok {
				ks = append(ks, k)
			}
			b = b[i+1:]
		case c == 27 && len(b) == 1:
			// shortcut: Esc alone in a read; one that comes with other keys is dropped.
			ks, b = append(ks, "esc"), nil
		case c == '\r' || c == '\n':
			ks, b = append(ks, "enter"), b[1:]
		case c == '\t':
			ks, b = append(ks, "down"), b[1:]
		case c == 127 || c == 8:
			ks, b = append(ks, "back"), b[1:]
		case c < 32:
			b = b[1:]
		default:
			r, size := utf8.DecodeRune(b)
			ks, b = append(ks, string(r)), b[size:]
		}
	}
	return ks
}

// cutWords is s cut to n runes as Cut does, but at a space, without
// the separator before it: "2 changed · nested yes…".
func cutWords(s string, n int) string {
	r := []rune(s)
	if len(r) <= n || n <= 1 {
		return Cut(s, n)
	}
	t := string(r[:n-1])
	if i := strings.LastIndexByte(t, ' '); i > 0 {
		t = t[:i]
	}
	return strings.TrimRight(t, " ,·") + "…"
}

// wrap breaks s into lines of at most n runes, at spaces.
func wrap(s string, n int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(s) {
		if line != "" && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) > n {
			lines, line = append(lines, line), ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// height is the terminal's height, 24 if it cannot tell.
func height() int {
	if ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ); err == nil && ws.Row > 0 {
		return int(ws.Row)
	}
	return 24
}
