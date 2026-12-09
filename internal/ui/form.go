package ui

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// Row is one line of a Form: a setting, what it is now and how it changes.
type Row struct {
	Label string
	Value func() string
	// Note, dimmed after the value, says in a few words what the value
	// means; nil: none.
	Note func() string
	// Help is one line below the rows while the row is chosen: what the
	// row is for. A narrow terminal cuts it.
	Help   string
	HelpFn func() string // Help computed when shown; takes the place of Help
	// Move changes the value with ← (-1), → (+1) and space (0), stopping
	// at the ends; on a yes/no row space toggles, elsewhere it is →.
	// nil: no choice.
	Move func(d int)
	// Ends tells whether the value is the first (← does nothing) and the
	// last (→ does nothing) of Move's; the chosen row shows only the
	// arrows that go somewhere. nil: both arrows.
	Ends func() (first, last bool)
	// Set takes what is typed on the row, on Enter or ↑↓; nil: no typing.
	Set func(typed string) error
	// Hidden leaves the row out while true (another row makes it moot).
	Hidden func() bool
	// Locked, while it returns a reason, dims the row and shows the reason
	// instead of Note; ←→ and space bring the reason up as the help line
	// for a while, typing does nothing, ↑↓ still stop for Help.
	Locked func() string
	// Sub makes the row open a menu of its own rows (the features): → or
	// space opens it, Enter or Esc goes back. Move is unused; Value and
	// Note summarise Sub. With Set too, typing in the Sub sets them all:
	// it shows on a line of its own below the Sub's rows.
	Sub []Row
	// Heading makes the row a heading in a Sub, never chosen.
	Heading string
}

func (r *Row) hidden() bool { return r.Hidden != nil && r.Hidden() }

// locked is why the row is locked, "" if it is not.
func (r *Row) locked() string {
	if r.Locked == nil {
		return ""
	}
	return r.Locked()
}

// ErrCancelled is Form's error when Esc or Ctrl+C cancels it.
var ErrCancelled = errors.New("cancelled")

// flashFor is how long a locked row's reason stands as the help line.
const flashFor = 2 * time.Second

// Form shows title (bold) and rows on w, a terminal, and lets them change
// until Enter: ↑↓ choose, ←→ change, typing sets a value (Esc drops it),
// → opens a Sub. The title and the final rows stay on w. Esc on the
// form's own rows or Ctrl+C (ctx done) erases it all and returns
// ErrCancelled. Keys come from r's buffer first, then from stdin.
func Form(ctx context.Context, r *bufio.Reader, w io.Writer, title string, rows []Row) error {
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
	f.title = title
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
			return ErrCancelled
		}
		if n <= 0 {
			if f.flash != "" && time.Since(f.flashAt) > flashFor {
				f.flash = ""
				draw(f.frame(false))
			}
			continue
		}
		for _, k := range keys(buf[:n]) {
			if f.key(k) {
				if f.cancelled {
					draw(nil)
					return ErrCancelled
				}
				draw(f.frame(true))
				fmt.Fprintln(w)
				return nil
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
	title  string // bold above the rows; "": none
	main   *menu
	sub    *menu // the open Sub of main's chosen row; nil: none
	typing bool  // typed is the chosen row's value until Set takes it
	typed  string
	err    string // what Set said of typed
	height int    // the terminal's lines; 0: as many as it takes
	width  int    // the terminal's columns; 0: ask it (tests set them)
	// flash is a locked row's reason, the help line since ←→ or space
	// tried the row at flashAt; "": none.
	flash     string
	flashAt   time.Time
	cancelled bool // Esc or Ctrl+C ended the form: nothing stays
}

func newForm(rows []Row) *form { return &form{main: newMenu(rows)} }

// cur is the menu on screen.
func (f *form) cur() *menu {
	if f.sub != nil {
		return f.sub
	}
	return f.main
}

// key handles one of keys' keys; true when Enter ends the form, or Esc
// (cancelled).
func (f *form) key(k string) bool {
	m := f.cur()
	r := &m.rows[m.sel]
	f.flash = ""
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
		case f.typing:
		case r.locked() != "":
			f.flash, f.flashAt = r.locked(), time.Now()
		case r.Sub != nil:
			if k != "left" {
				f.sub, f.err = newMenu(r.Sub), ""
			}
		case r.Move != nil:
			r.Move(map[string]int{"left": -1, "right": 1, " ": 0}[k])
		}
	case "esc":
		switch {
		case f.typing || f.err != "":
			f.typing, f.typed, f.err = false, "", ""
		case f.sub != nil:
			f.sub = nil
		default:
			f.cancelled = true
			return true
		}
	case "back":
		if f.typing {
			_, size := utf8.DecodeLastRuneInString(f.typed)
			f.typed = f.typed[:len(f.typed)-size]
			f.typing = f.typed != ""
			f.err = ""
		}
	default:
		// Typing that sets a whole Sub (the features) is not the locked
		// row's own.
		all := f.sub != nil && f.main.rows[f.main.sel].Set != nil
		if r.Set != nil && (r.locked() == "" || all) {
			f.typing, f.typed, f.err = true, f.typed+k, ""
		}
	}
	return false
}

// frame is the form's lines; final: only the form's own rows, as they
// stay.
func (f *form) frame(final bool) []string {
	wd := cmp.Or(f.width, width()) - 1
	m, sub := f.main, f.sub != nil && !final
	var head []string
	if f.title != "" {
		head = []string{paint(bold, Cut(f.title, wd)), ""}
	}
	if sub {
		m = f.sub
		head = append(head, "  "+paint(bold, f.main.rows[f.main.sel].Label+" ›"), "")
	}
	// In a Sub whose row takes typing too (the features) what is typed
	// sets them all: it goes on a line of its own below the rows.
	typedBelow := f.typing && sub && f.main.rows[f.main.sel].Set != nil
	// The values get a column, so the notes line up: in a Sub of all its
	// rows, in the main form of the rows with a note (its other values,
	// like a version, are too long for one).
	lw, vw := 10, 0
	for _, r := range m.rows {
		lw = max(lw, utf8.RuneCountInString(r.Label))
		if r.Heading != "" || r.Sub != nil || r.hidden() || (!sub && r.Note == nil) {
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
		if r.Sub != nil && !final {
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
			switch {
			case typedBelow:
				// The typed text goes on a line of its own below the list.
			case f.typing:
				v = f.typed + "▏"
			case r.Move != nil && r.Sub == nil && why == "":
				// Only the arrows that go somewhere; spaces keep the value
				// where it is.
				left, right := "‹ ", " ›"
				if r.Ends != nil {
					first, last := r.Ends()
					if first {
						left = "  "
					}
					if last {
						right = "  "
					}
				}
				v = left + v + right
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
			style := dim
			if chosen && why != "" && f.flash != "" {
				style = yellow // ←→ or space tried it: this is why not
			}
			line += pad + "  " + paint(style, Cut(note, room))
		}
		lines = append(lines, line+Key(more))
	}
	if final {
		return append(head, lines...)
	}
	foot := []string{""}
	if typedBelow {
		// A Sub's rows stay as they are: what is typed sets them all.
		in := f.main.rows[f.main.sel].Label + ": " + f.typed
		r := []rune(in)
		in = string(r[max(len(r)-(wd-5), 0):]) // its end, where the typing is
		foot = append(foot, "  "+Key("›")+" "+in+"▏", "")
	}
	if f.err != "" {
		for _, l := range wrap("error: "+f.err, wd-4) {
			foot = append(foot, "    "+paint(red, l))
		}
	}
	// One line of help, always: the rows above never move.
	help := m.rows[m.sel].Help
	if f := m.rows[m.sel].HelpFn; f != nil {
		help = f()
	}
	help = Cut(strings.Join(strings.Fields(help), " "), wd-4)
	if f.flash != "" {
		help = paint(yellow, Cut("locked: "+f.flash, wd-4))
	}
	foot = append(foot, "    "+help, "")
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
	lines = append(append(head, lines...), foot...)
	return append(lines, paint(dim, f.keyHint(scroll, wd)))
}

// keyHint is the line of keys below the form, after scroll ("↑2 more · "),
// in wd columns: the whole hint if it fits, else a short one with what
// ends the form or the Sub.
func (f *form) keyHint(scroll string, wd int) string {
	m := f.cur()
	r := &m.rows[m.sel]
	full, mid, short := "↑↓ choose · ←→ change · or type a value · Enter saves · Esc cancels", "↑↓ choose · ←→ change · Enter saves · Esc cancels", "Enter saves · Esc cancels"
	switch {
	case f.typing:
		full, mid, short = "Enter takes it · Esc drops it · ↑↓ choose", "Enter takes it · Esc drops it", "Enter takes it · Esc drops it"
	case f.sub != nil:
		full, mid, short = "↑↓ choose · ←→ change · or type a value · Enter or Esc back · Ctrl+C cancels", "↑↓ choose · ←→ change · Enter or Esc back", "Enter/Esc back"
	case r.Sub != nil && r.Set != nil:
		full, mid = "↑↓ choose · → opens · or type a value · Enter saves · Esc cancels", "↑↓ choose · → opens · Enter saves · Esc cancels"
	case r.Sub != nil:
		full, mid = "↑↓ choose · → opens · Enter saves · Esc cancels", "↑↓ choose · → opens · Enter saves · Esc cancels"
	}
	for _, k := range []string{full, mid, short} {
		if l := "    " + scroll + k; utf8.RuneCountInString(l) <= wd {
			return l
		}
	}
	return Cut("  "+scroll+short, wd)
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
	return strings.TrimRight(t, " ,·…") + "…"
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
