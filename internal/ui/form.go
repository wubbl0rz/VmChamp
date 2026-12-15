package ui

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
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
	// Values are the values Move and Set can give, or the widest of them:
	// the notes' column fits them all, so it stays where it is while a
	// value changes. nil: Value alone.
	Values func() []string
	// TypeHelp says, below the rows while a value is typed on the row,
	// what it takes: "256 MiB to 28 GiB, as 8 GiB or 512 MiB". A narrow
	// terminal cuts it.
	TypeHelp string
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
	// instead of Note; ←→ and space bring the reason up below the rows
	// for a while, typing does nothing, ↑↓ still stop on it.
	Locked func() string
	// Unusable, while it returns a reason, says the value can be chosen
	// but not saved (an engine that is not running): the value is dim,
	// the reason stands in yellow below the rows while the row is
	// chosen, and the buttons refuse with it until another value is.
	Unusable func() string
	// Warn, while it returns a warning, says the value can be saved but
	// lacks something to work yet (a login not made): the warning stands
	// in yellow instead of Note, and below the rows while the row is
	// chosen. Saving is not refused.
	Warn func() string
	// Sub makes the row open a menu of its own rows (the features), shown
	// with "…" after its label: Enter opens it (←→ and space do nothing),
	// Enter or Esc goes back. Move is unused; Value and
	// Note summarise Sub; Set takes what is typed on the row itself.
	Sub []Row
	// Heading makes the row a heading in a Sub, never chosen.
	Heading string
	// Open makes the row open something on the terminal of its own (an
	// editor), shown with "…" after its label: Enter leaves the form's
	// screen, runs it with the terminal as it was, and comes back. What
	// it returns is shown as the row's error. Move is unused.
	Open func() error
	// Find makes the row's Sub searchable: what is typed there (but a
	// space, which still toggles) keeps only the rows whose label, value
	// or note hold its letters in order, case aside (Fuzzy); headings go
	// while it does. Backspace takes a letter back, Esc the whole search
	// first. For a long list, as the host's USB devices.
	Find bool
	// Lead shows the value before the label, right-aligned in a column as
	// wide as the widest of Values, without ‹ ›: "yes" bold, "no" dim. For
	// a list of things to switch on, as the host's USB devices, where the
	// eye starts at the left.
	Lead bool
}

func (r *Row) hidden() bool { return r.Hidden != nil && r.Hidden() }

// locked is why the row is locked, "" if it is not.
func (r *Row) locked() string {
	if r.Locked == nil {
		return ""
	}
	return r.Locked()
}

// unusable is why the row's value cannot be saved, "" if it can.
func (r *Row) unusable() string {
	if r.Unusable == nil || r.hidden() {
		return ""
	}
	return r.Unusable()
}

// warning is the row's Warn, "" if none.
func (r *Row) warning() string {
	if r.Warn == nil || r.hidden() {
		return ""
	}
	return r.Warn()
}

// Button is one of the buttons below a Form's rows.
type Button struct {
	Label string // shown as [ Label ]
	// Does says on the keys line what Enter on it does: "saves and
	// starts it".
	Does string
	// First makes it the button chosen when ↓ reaches the buttons; none
	// First: the first.
	First bool
}

// saveButton is a Form's button without others.
var saveButton = []Button{{Label: "Save", Does: "saves"}}

// ErrCancelled is Form's error when Esc or Ctrl+C cancels it.
var ErrCancelled = errors.New("cancelled")

// flashFor is how long a locked row's reason stands as the help line.
const flashFor = 2 * time.Second

// Form shows title (bold), rows and buttons below them on w, a
// terminal, and lets the rows change until Enter on a button: ↑↓ choose,
// ←→ change, typing sets a value (Esc drops it), Enter opens a Sub,
// Enter elsewhere goes to the next row, ↓ from the last to the buttons.
// buttons are asked anew at every frame (the rows may change them); nil:
// one Save. Form returns the index of the button pressed; the title and
// the final rows stay on w. Esc on the form's own rows or Ctrl+C (ctx
// done) erases it all and returns ErrCancelled. Keys come from r's
// buffer first, then from stdin.
func Form(ctx context.Context, r *bufio.Reader, w io.Writer, title string, rows []Row, buttons func() []Button) (int, error) {
	fd := int(os.Stdin.Fd())
	old, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		return 0, err
	}
	raw := *old
	// ISIG stays: Ctrl+C is main's signal, as with every question.
	raw.Lflag &^= unix.ICANON | unix.ECHO
	// A read gives up after 0.1 s, so that a Ctrl+C (ctx) is seen.
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 0, 1
	if err := unix.IoctlSetTermios(fd, setTermios, &raw); err != nil {
		return 0, err
	}
	defer unix.IoctlSetTermios(fd, setTermios, old)
	fmt.Fprint(w, "\033[?25l")
	defer fmt.Fprint(w, "\033[?25h")

	f := newForm(rows)
	f.title = title
	if buttons != nil {
		f.buttons = buttons
	}
	drawn := 0
	draw := func(lines []string) {
		if drawn > 1 {
			fmt.Fprintf(w, "\033[%dA", drawn-1)
		}
		fmt.Fprint(w, "\r\033[J"+strings.Join(lines, "\n"))
		drawn = len(lines)
	}
	f.height = height()
	wd := width()
	draw(f.frame(false))
	buf := make([]byte, 64)
	for {
		var n int
		if r.Buffered() > 0 {
			n, _ = r.Read(buf[:min(len(buf), r.Buffered())])
		} else if n, err = unix.Read(fd, buf); err != nil && err != unix.EINTR {
			return 0, err
		}
		if ctx.Err() != nil {
			draw(nil)
			return 0, ErrCancelled
		}
		if n <= 0 {
			if nw, nh := width(), height(); nw != wd || nh != f.height {
				// The terminal changed its size: drawn anew now, not at
				// the next key. A narrower one may have wrapped the
				// lines drawn, so how many to go back up is not known:
				// the form starts again at the top of a clean screen.
				if nw < wd {
					fmt.Fprint(w, "\033[H\033[J")
					drawn = 0
				}
				wd, f.height = nw, nh
				draw(f.frame(false))
				continue
			}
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
					return 0, ErrCancelled
				}
				draw(f.frame(true))
				fmt.Fprintln(w)
				return f.btn, nil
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
					return 0, err
				}
				fmt.Fprint(w, "\033[?25l")
				if err != nil {
					f.err = err.Error()
				}
				break // the rest of buf was typed before it
			}
		}
		f.height, wd = height(), width() // the terminal may have changed its size
		draw(f.frame(false))
	}
}

// menu is rows of a form with the one chosen: the form's own, or a
// row's Sub.
type menu struct {
	rows []Row
	sel  int
	top  int // the first of the rows' lines on screen, when they scroll
	// find: what is typed is a search (Row.Find); search is it.
	find   bool
	search string
}

// newMenu is a menu of rows, the first that can be chosen chosen.
func newMenu(rows []Row) *menu {
	m := &menu{rows: rows, sel: -1}
	m.step(1)
	m.sel = max(m.sel, 0)
	return m
}

// shown tells whether row i is on screen: not hidden, and while a search
// is typed, a row it finds (no heading).
func (m *menu) shown(i int) bool {
	r := &m.rows[i]
	if r.hidden() {
		return false
	}
	if m.search == "" {
		return true
	}
	if r.Heading != "" {
		return false
	}
	text := r.Label + " " + r.Value()
	if r.Note != nil {
		text += " " + r.Note()
	}
	_, ok := Fuzzy(m.search, text)
	return ok
}

// choosable tells whether ↑↓ stop on row i.
func (m *menu) choosable(i int) bool {
	return m.rows[i].Heading == "" && m.shown(i)
}

// setSearch makes q the search and chooses the first row it finds, if
// the chosen one is gone.
func (m *menu) setSearch(q string) {
	m.search, m.top = q, 0
	if m.sel >= 0 && m.sel < len(m.rows) && m.choosable(m.sel) {
		return
	}
	m.sel = -1
	m.step(1)
	m.sel = max(m.sel, 0)
}

// step chooses the next row d (±1) away that can be chosen, if there is
// one; false: there is none.
func (m *menu) step(d int) bool {
	for i := m.sel + d; i >= 0 && i < len(m.rows); i += d {
		if m.choosable(i) {
			m.sel = i
			return true
		}
	}
	return false
}

type form struct {
	title  string       // bold above the rows; "": none
	open   func() error // a row's Open, to run (Form)
	main   *menu
	sub    *menu // the open Sub of main's chosen row; nil: none
	typing bool  // typed is the chosen row's value until Set takes it
	typed  string
	err    string // what Set said of typed
	height int    // the terminal's lines; 0: as many as it takes
	width  int    // the terminal's columns; 0: ask it (tests set them)
	// flash is the help line since flashAt: a locked row's reason since
	// ←→ or space tried it, or why a button did not save (Unusable);
	// "": none.
	flash     string
	flashAt   time.Time
	cancelled bool // Esc or Ctrl+C ended the form: nothing stays
	buttons   func() []Button
	onButtons bool // a button is chosen, not a row
	btn       int  // the chosen button; the pressed one once Enter ends the form
}

func newForm(rows []Row) *form {
	return &form{main: newMenu(rows), buttons: func() []Button { return saveButton }}
}

// toButtons chooses the First button.
func (f *form) toButtons() {
	f.onButtons, f.btn = true, max(slices.IndexFunc(f.buttons(), func(b Button) bool { return b.First }), 0)
}

// buttonKey handles k while a button is chosen: ←→ (Tab, Shift+Tab)
// choose another, ↑ (Shift+Tab on the first) goes back to the rows, Enter
// presses it (true), Esc cancels.
func (f *form) buttonKey(k string) bool {
	n := len(f.buttons())
	f.btn = min(f.btn, n-1) // the rows may have changed them
	switch k {
	case "left", "btab":
		if f.btn == 0 && k == "btab" {
			f.onButtons = false
		}
		f.btn = max(f.btn-1, 0)
	case "right", "tab":
		f.btn = min(f.btn+1, n-1)
	case "up":
		f.onButtons = false
	case "enter":
		// A value that cannot be saved: back to its row, saying why.
		for i := range f.main.rows {
			if why := f.main.rows[i].unusable(); why != "" {
				f.onButtons, f.main.sel = false, i
				f.flash, f.flashAt = "not saved: "+why, time.Now()
				return false
			}
		}
		return true
	case "esc":
		f.cancelled = true
		return true
	}
	return false
}

// cur is the menu on screen.
func (f *form) cur() *menu {
	if f.sub != nil {
		return f.sub
	}
	return f.main
}

// key handles one of keys' keys; true when Enter on a button ends the
// form, or Esc (cancelled).
func (f *form) key(k string) bool {
	if f.onButtons {
		return f.buttonKey(k)
	}
	switch k {
	case "tab":
		k = "down"
	case "btab":
		k = "up"
	}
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
				k = "down" // a value typed: on to the next row
			}
		} else if k == "enter" {
			switch {
			case f.sub != nil:
				f.sub, f.err = nil, ""
				return false
			case r.Sub != nil && r.locked() == "":
				f.sub, f.err = newMenu(r.Sub), ""
				f.sub.find = r.Find
				return false
			case r.Open != nil && r.locked() == "":
				f.open, f.err = r.Open, ""
				return false
			}
			k = "down" // on to the next row, from the last to the buttons
		}
		f.err = ""
		if k == "up" {
			m.step(-1)
		} else if !m.step(1) && f.sub == nil {
			f.toButtons()
		}
	case "left", "right", " ":
		switch {
		case f.typing && k == " ":
			f.typed += k
		case f.typing:
		case !m.choosable(m.sel): // a search found nothing
		case r.locked() != "":
			f.flash, f.flashAt = "locked: "+r.locked(), time.Now()
		case r.Sub != nil, r.Open != nil: // only Enter opens it
		case r.Move != nil:
			r.Move(map[string]int{"left": -1, "right": 1, " ": 0}[k])
		}
	case "esc":
		switch {
		case f.typing || f.err != "":
			f.typing, f.typed, f.err = false, "", ""
		case m.search != "":
			m.setSearch("")
		case f.sub != nil:
			f.sub = nil
		default:
			f.cancelled = true
			return true
		}
	case "back":
		if !f.typing && m.find && m.search != "" {
			_, size := utf8.DecodeLastRuneInString(m.search)
			m.setSearch(m.search[:len(m.search)-size])
		}
		if f.typing {
			_, size := utf8.DecodeLastRuneInString(f.typed)
			f.typed = f.typed[:len(f.typed)-size]
			f.typing = f.typed != ""
			f.err = ""
		}
	default:
		switch {
		case m.find && !f.typing:
			m.setSearch(m.search + k)
		case r.Set != nil && r.locked() == "":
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
		title := "  " + paint(bold, f.main.rows[f.main.sel].Label+" ›")
		if m.find {
			if m.search != "" {
				title += " " + m.search + "▏"
			} else {
				title += paint(dim, " type to find")
			}
		}
		head = append(head, title, "")
	}
	// The values get a column, so the notes line up: in a Sub of all its
	// rows, in the main form of the rows with a note (its other values,
	// like a version, are too long for one).
	// Hidden rows and every value a row can take count too: the column
	// stays put when a value changes or another row shows.
	// Lead rows have their own column before the labels (fw).
	lw, vw, fw := 10, 0, 0
	for _, r := range m.rows {
		lw = max(lw, utf8.RuneCountInString(label(r, final)))
		if r.Heading != "" || r.Sub != nil || (!sub && r.Note == nil && !r.Lead) {
			continue
		}
		w := utf8.RuneCountInString(r.Value())
		if r.Values != nil {
			for _, v := range r.Values() {
				w = max(w, utf8.RuneCountInString(v))
			}
		}
		if r.Lead {
			fw = max(fw, w)
			continue
		}
		if r.Move != nil {
			w += 2 // " ›"; "‹ " goes in the gap before the values
		}
		vw = max(vw, w)
	}
	// gap is the room before the values while the form is open: the
	// chosen row's ‹ stands there, so its value stays where it is.
	gap := 2
	if final {
		gap = 0
	}
	var lines []string
	selLine := 0
	for i, r := range m.rows {
		if !m.shown(i) {
			continue
		}
		if r.Heading != "" {
			lines = append(lines, "    "+paint(bold, Cut(r.Heading, wd-4)))
			continue
		}
		chosen := i == m.sel && !final && !f.onButtons
		if i == m.sel {
			selLine = len(lines)
		}
		if r.Lead {
			lines = append(lines, leadLine(r, chosen, fw, lw, wd))
			continue
		}
		v, mark, why := r.Value(), " ", r.locked()
		if r.Sub != nil {
			// Room for the note too, if there is one.
			room := wd - lw - 5 - gap - 2
			if r.Note != nil {
				room -= 14
			}
			v = cutWords(v, max(room, 8))
		}
		lead := strings.Repeat(" ", gap)
		endL, endR := false, false // an arrow toward an end the value is at
		if chosen {
			mark = Key("›")
			switch {
			case f.typing:
				v = f.typed + "▏"
			case r.Set != nil && r.Move == nil && r.Sub == nil && why == "":
				// A row only typing changes (name): the cursor says so.
				v += "▏"
			case r.Move != nil && r.Sub == nil && why == "":
				// Both arrows always, so the value keeps its place; one
				// toward an end it is at is dim (painted after the padding).
				lead, v = "‹ ", v+" ›"
				if r.Ends != nil {
					endL, endR = r.Ends()
				}
			}
		}
		// A Sub's value (a list, of any length) is not of the column, but
		// its note stands in the notes' column too while the value fits.
		pad := strings.Repeat(" ", max(vw-utf8.RuneCountInString(v), 0))
		room := wd - lw - 5 - gap - utf8.RuneCountInString(v+pad) - 2
		if why != "" || r.unusable() != "" {
			// The value only: an unusable one's › stays as any.
			if s, ok := strings.CutSuffix(v, " ›"); ok {
				v = paint(dim, s) + " ›"
			} else {
				v = paint(dim, v)
			}
		}
		if endL {
			lead = paint(dim, "‹") + " "
		}
		if endR {
			v = strings.TrimSuffix(v, "›") + paint(dim, "›")
		}
		line := fmt.Sprintf("  %s %s %s%s", mark, paint(dim, fmt.Sprintf("%-*s", lw, label(r, final))), lead, v)
		note := cmp.Or(why, noteOf(r))
		warn := why == "" && r.warning() != ""
		if warn {
			note = r.warning()
		}
		if note != "" && room > 3 {
			style := dim
			if chosen && why != "" && f.flash != "" || warn {
				style = yellow // ←→ or space tried it: this is why not; or a warning
			}
			line += pad + "  " + paint(style, Cut(note, room))
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 && m.search != "" {
		lines = append(lines, "    "+paint(dim, "nothing found · Backspace or Esc"))
	}
	if final {
		return append(head, lines...)
	}
	foot := []string{"", f.buttonLine(sub, wd), ""}
	// One line below, always, blank unless it says why a row is locked
	// or its value cannot be saved,
	// what was wrong with a typed value, or what the row takes while
	// typing: the rows above never move.
	r := &m.rows[m.sel]
	switch {
	case f.flash != "":
		foot = append(foot, "    "+paint(yellow, Cut(f.flash, wd-4)))
	case f.err != "":
		e := "error: " + f.err
		if f.typing && r.TypeHelp != "" {
			e += " · " + r.TypeHelp
		}
		for _, l := range wrap(e, wd-4) {
			foot = append(foot, "    "+paint(red, l))
		}
	case f.typing:
		foot = append(foot, "    "+Cut(strings.Join(strings.Fields(r.TypeHelp), " "), wd-4))
	case !f.onButtons && r.unusable() != "":
		foot = append(foot, "    "+paint(yellow, Cut(r.unusable(), wd-4)))
	case !f.onButtons && r.warning() != "":
		foot = append(foot, "    "+paint(yellow, Cut(r.warning(), wd-4)))
	default:
		foot = append(foot, "")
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
	lines = append(append(head, lines...), foot...)
	hint := paint(dim, f.keyHint(scroll, wd))
	if color {
		// Typing is easily missed: its hint stands out.
		hint = strings.Replace(hint, typeHint, reset+paint(cyan, typeHint)+dim, 1)
	}
	return append(lines, hint)
}

// leadLine is Lead row r's line: the mark, its value right-aligned in fw
// columns (yes bold, no dim), the label in lw, the note in what is left
// of wd.
func leadLine(r Row, chosen bool, fw, lw, wd int) string {
	mark := " "
	if chosen {
		mark = Key("›")
	}
	v := r.Value()
	pv := strings.Repeat(" ", max(fw-utf8.RuneCountInString(v), 0)) + v
	switch {
	case r.locked() != "", v == "no":
		pv = paint(dim, pv)
	case v == "yes":
		pv = paint(bold, pv)
	}
	line := fmt.Sprintf("  %s %s  %-*s", mark, pv, lw, Cut(r.Label, max(wd-4-fw-2, 8)))
	note := r.locked()
	if note == "" && r.Note != nil {
		note = r.Note()
	}
	if room := wd - 4 - fw - 2 - lw - 2; note != "" && room > 3 {
		line += "  " + paint(dim, Cut(note, room))
	}
	return strings.TrimRight(line, " ")
}

// typeHint is the keys line's part that says a row takes typing.
const typeHint = "type a value"

// buttonLine is the line of the buttons, the chosen one marked and
// reversed while chosen; blank in a Sub (sub), which they are not of.
func (f *form) buttonLine(sub bool, wd int) string {
	if sub {
		return ""
	}
	bs := f.buttons()
	f.btn = min(f.btn, len(bs)-1)
	l, n := "  ", 2
	for i, b := range bs {
		label := "[ " + b.Label + " ]"
		if n += 2 + utf8.RuneCountInString(label) + 1; n > wd {
			break
		}
		if f.onButtons && i == f.btn {
			l += Key("›") + " " + paint(reverseVideo+bold+cyan, label) + " "
		} else {
			l += "  " + label + " "
		}
	}
	return strings.TrimRight(l, " ")
}

// reverseVideo swaps a text's colour and background.
const reverseVideo = "\033[7m"

// keyHint is the line of keys below the form, after scroll ("↑2 more · "),
// in wd columns: the whole hint if it fits, else a shorter one with what
// Enter does and what ends the form or the Sub. On a row that takes
// typing it says so (typeHint).
func (f *form) keyHint(scroll string, wd int) string {
	m := f.cur()
	r := &m.rows[m.sel]
	typed := ""
	if r.Set != nil && r.locked() == "" {
		typed = " · " + typeHint
	}
	change := typed
	if r.Move != nil && r.locked() == "" {
		change = " · ←→ change" + typed
		if v := r.Value(); v == "yes" || v == "no" {
			change = " · space toggles" + typed
		}
	}
	var full, mid, short string
	switch {
	case f.onButtons:
		bs := f.buttons()
		does := "Enter " + bs[min(f.btn, len(bs)-1)].Does
		full, mid, short = "←→ choose · "+does+" · ↑ back · Esc cancels", "←→ choose · "+does+" · Esc cancels", "←→ choose · Enter · Esc cancels"
	case f.typing:
		full, mid, short = "Enter takes it · Esc drops it · ↑↓ choose", "Enter takes it · Esc drops it", "Enter takes it · Esc drops it"
	case f.sub != nil:
		full, mid, short = "↑↓ choose"+change+" · Enter or Esc back · Ctrl+C cancels", "↑↓ choose"+change+" · Enter or Esc back", "Enter/Esc back"
	case (r.Sub != nil || r.Open != nil) && r.locked() == "":
		full, mid, short = "↑↓ choose · Enter opens"+typed+" · Esc cancels", "↑↓ choose · Enter opens · Esc cancels", "Enter opens · Esc cancels"
	default:
		full, mid, short = "↑↓ choose"+change+" · Enter next · Esc cancels", "↑↓ choose"+change+" · Enter next", "Enter next · Esc cancels"
	}
	for _, k := range []string{full, mid, short} {
		if l := "    " + scroll + k; utf8.RuneCountInString(l) <= wd {
			return l
		}
	}
	return Cut("  "+scroll+short, wd)
}

// keys reads the keys in b: "up", "down", "left", "right", "btab"
// (Shift+Tab; other escape sequences are dropped), "enter", "tab",
// "back", "esc", or a typed character.
func keys(b []byte) []string {
	var ks []string
	for len(b) > 0 {
		switch c := b[0]; {
		case c == 27 && len(b) > 2 && (b[1] == '[' || b[1] == 'O'):
			i := 2
			for i < len(b)-1 && (b[i] < 0x40 || b[i] > 0x7e) {
				i++
			}
			if k, ok := map[byte]string{'A': "up", 'B': "down", 'C': "right", 'D': "left", 'Z': "btab"}[b[i]]; ok {
				ks = append(ks, k)
			}
			b = b[i+1:]
		case c == 27 && len(b) == 1:
			// shortcut: Esc alone in a read; one that comes with other keys is dropped.
			ks, b = append(ks, "esc"), nil
		case c == '\r' || c == '\n':
			ks, b = append(ks, "enter"), b[1:]
		case c == '\t':
			ks, b = append(ks, "tab"), b[1:]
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

// noteOf is r's note, "" without one.
func noteOf(r Row) string {
	if r.Note == nil {
		return ""
	}
	return r.Note()
}

// height is the terminal's height, 24 if it cannot tell.
func height() int {
	if ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ); err == nil && ws.Row > 0 {
		return int(ws.Row)
	}
	return 24
}

// label is r's label as the form shows it: a Sub's with " …" (it opens a
// menu) until the form is done.
func label(r Row, final bool) string {
	if (r.Sub != nil || r.Open != nil) && !final {
		return r.Label + " …"
	}
	return r.Label
}
