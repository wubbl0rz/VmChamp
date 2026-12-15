package ui

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestKeys(t *testing.T) {
	got := keys([]byte("\x1b[A\x1b[B\x1bOC\x1b[D\x1b[3~a ü\r\x7f\t\x1b[Z"))
	want := []string{"up", "down", "right", "left", "a", " ", "ü", "enter", "back", "tab", "btab"}
	if !slices.Equal(got, want) {
		t.Errorf("keys = %q, want %q", got, want)
	}
	if got := keys([]byte{27}); !slices.Equal(got, []string{"esc"}) {
		t.Errorf("keys(Esc) = %q", got)
	}
}

func TestFormKeys(t *testing.T) {
	n, on := 5, false
	f := newForm([]Row{
		{Label: "n", Value: func() string { return strconv.Itoa(n) }, TypeHelp: "a number",
			Move: func(d int) { n += d },
			Set: func(a string) error {
				v, err := strconv.Atoi(a)
				if err != nil {
					return errors.New("not a number")
				}
				n = v
				return nil
			}},
		{Label: "on", Value: func() string { return strconv.FormatBool(on) }, Move: func(int) { on = !on }},
	})
	press := func(ks ...string) (done bool) {
		for _, k := range ks {
			done = f.key(k)
		}
		return done
	}
	press("right", "right", "left")
	if n != 6 {
		t.Errorf("after → → ←: %d", n)
	}
	// Typed: Enter takes it and goes to the next row; a bad one stays.
	if press("x", "enter"); f.err == "" || f.main.sel != 0 || n != 6 {
		t.Errorf("bad value: err %q, row %d, n %d", f.err, f.main.sel, n)
	}
	// ↓ drops a bad value instead of keeping the row.
	if press("down"); f.typing || f.main.sel != 1 || n != 6 {
		t.Errorf("↓ on a bad value: typing %v, row %d, n %d", f.typing, f.main.sel, n)
	}
	if press("up", "4", "2", "enter"); f.err != "" || f.main.sel != 1 || n != 42 {
		t.Errorf("typed 42: err %q, row %d, n %d", f.err, f.main.sel, n)
	}
	if press(" "); !on || f.main.sel != 1 {
		t.Errorf("space: on %v, row %d", on, f.main.sel)
	}
	if !strings.Contains(strings.Join(f.frame(false), "\n"), "Enter next") {
		t.Error("no keys line")
	}
	// Enter on the last row goes to the buttons, Enter there presses one.
	if press("enter") || !f.onButtons {
		t.Error("Enter on the last row does not go to the buttons")
	}
	if !press("enter") || f.btn != 0 {
		t.Error("Enter on Save does not end the form")
	}
	if fr := f.frame(true); len(fr) != 2 {
		t.Errorf("final frame %q", fr)
	}
}

func TestWrap(t *testing.T) {
	if got := wrap("aa bb cc dd", 5); !slices.Equal(got, []string{"aa bb", "cc dd"}) {
		t.Errorf("wrap = %q", got)
	}
}

// A locked row stays as it is, dimmed, its reason beside it; ↑↓ still
// stop on it.
func TestFormLocked(t *testing.T) {
	on := false
	f := newForm([]Row{
		{Label: "a", Value: func() string { return "x" }, Move: func(int) {}},
		{Label: "on", Value: func() string { return strconv.FormatBool(on) },
			Note:   func() string { return "a note" },
			Move:   func(int) { on = !on },
			Set:    func(string) error { on = true; return nil },
			Locked: func() string { return "why not" }},
	})
	for _, k := range []string{"down", "right", " ", "left", "t"} {
		f.key(k)
	}
	if on || f.main.sel != 1 || f.typing {
		t.Errorf("locked row changed: on %v, row %d, typing %v", on, f.main.sel, f.typing)
	}
	line := f.frame(false)[1]
	if !strings.Contains(line, "why not") || strings.Contains(line, "a note") || strings.Contains(line, "‹") {
		t.Errorf("locked row drawn as %q", line)
	}
	if f.key("up"); f.main.sel != 0 {
		t.Errorf("↑ from the locked row: row %d", f.main.sel)
	}
}

// An unusable value can be chosen, dim, with its reason in yellow below
// the rows; Enter on a button does not end the form but goes back to the
// row and says why; another value ends it.
func TestFormUnusable(t *testing.T) {
	v := "ok"
	f := newForm([]Row{
		{Label: "a", Value: func() string { return "x" }, Move: func(int) {}},
		{Label: "e", Value: func() string { return v },
			Move: func(int) {
				if v == "ok" {
					v = "grey"
				} else {
					v = "ok"
				}
			},
			Unusable: func() string {
				if v == "grey" {
					return "grey is not running: start it"
				}
				return ""
			}},
	})
	f.width = 80
	f.key("down")
	f.key("right")
	if v != "grey" {
		t.Fatalf("unusable value not chosen: %q", v)
	}
	if fr := strings.Join(f.frame(false), "\n"); !strings.Contains(fr, "grey is not running: start it") {
		t.Errorf("no reason below the rows:\n%s", fr)
	}
	f.key("enter") // to the buttons
	if !f.onButtons {
		t.Fatal("not on the buttons")
	}
	if f.key("enter") || f.onButtons || f.main.sel != 1 || f.flash != "not saved: grey is not running: start it" {
		t.Errorf("saved an unusable value: buttons %v, row %d, flash %q", f.onButtons, f.main.sel, f.flash)
	}
	f.key("right")
	f.key("enter")
	if !f.key("enter") {
		t.Error("a usable value does not save")
	}
}

// subForm is a form of a row and one with a Sub of n rows, under the
// headings "a" (the first half) and "b"; on are those switched on.
func subForm(n int) (*form, map[string]bool) {
	on := map[string]bool{}
	sub := []Row{{Heading: "a"}}
	for i := range n {
		name := "f" + strconv.Itoa(i)
		if i == n/2 {
			sub = append(sub, Row{Heading: "b"})
		}
		sub = append(sub, Row{Label: name, Value: func() string { return strconv.FormatBool(on[name]) },
			Note: func() string { return "about " + name }, TypeHelp: "help of " + name,
			Move: func(int) { on[name] = !on[name] },
			Set: func(a string) error {
				if a != "none" {
					return errors.New("only none")
				}
				clear(on)
				return nil
			}})
	}
	count := func() string { return strconv.Itoa(len(on)) + " on" }
	return newForm([]Row{
		{Label: "x", Value: func() string { return "x" }, Move: func(int) {}},
		{Label: "features", Value: func() string { return "list" }, Note: count, TypeHelp: "none only", Sub: sub, Set: sub[1].Set},
	}), on
}

// A row's Sub: → or space opens it, ←→ there switch, Enter or Esc go
// back; headings are never chosen; the final frame is the form's own.
func TestFormSub(t *testing.T) {
	f, on := subForm(4)
	if f.key("down"); !strings.Contains(strings.Join(f.frame(false), "\n"), "Enter opens") {
		t.Errorf("no Enter opens on the Sub's row:\n%s", strings.Join(f.frame(false), "\n"))
	}
	if f.key("left"); f.sub != nil {
		t.Fatal("← opens the Sub")
	}
	if f.key("right"); f.sub != nil {
		t.Fatal("→ opens the Sub")
	}
	if f.key(" "); f.sub != nil {
		t.Fatal("space opens the Sub")
	}
	if fr := strings.Join(f.frame(false), "\n"); !strings.Contains(fr, "features …") || strings.Contains(fr, "list  0 on ›") {
		t.Errorf("the Sub's row not marked with …:\n%s", fr)
	}
	if f.key("enter"); f.sub == nil || f.sub.sel != 1 {
		t.Fatalf("Enter does not open the Sub at its first row: %+v", f.sub)
	}
	fr := strings.Join(f.frame(false), "\n")
	for _, want := range []string{"features ›", "    a\n", "› f0", "about f0", "Enter or Esc back"} {
		if !strings.Contains(fr, want) {
			t.Errorf("Sub frame without %q:\n%s", want, fr)
		}
	}
	f.key(" ")
	// The notes start in one column, whatever the values and ‹ ›.
	col := -1
	for _, l := range f.frame(false) {
		if i := strings.Index(l, "about "); i >= 0 {
			if n := utf8.RuneCountInString(l[:i]); col < 0 {
				col = n
			} else if n != col {
				t.Errorf("note at column %d, not %d: %q", n, col, l)
			}
		}
	}
	f.key("down")
	f.key("down") // over heading b
	if f.key("right"); !on["f0"] || !on["f2"] || on["f1"] || f.sub.sel != 4 {
		t.Errorf("toggled %v, row %d", on, f.sub.sel)
	}
	for range 4 {
		f.key("up")
	}
	if f.sub.sel != 1 {
		t.Errorf("↑ to the top: row %d", f.sub.sel)
	}
	// Typed: a bad value stays, Esc drops it, then Esc goes back.
	if f.key("x"); f.key("enter") || f.err == "" || f.sub == nil {
		t.Errorf("bad typed value: err %q, sub %v", f.err, f.sub != nil)
	}
	if f.key("esc"); f.typing || f.sub == nil {
		t.Error("Esc on a typed value leaves the Sub")
	}
	if f.key("esc"); f.sub != nil || f.main.sel != 1 {
		t.Error("Esc does not go back")
	}
	if fr := f.frame(false); !strings.Contains(fr[1], "features …") || !strings.Contains(fr[1], "2 on") {
		t.Errorf("Sub's row after: %q", fr[1])
	}
	// A good typed value in the Sub: taken, the Sub stays; Enter goes back.
	f.key("enter")
	for _, k := range "none" {
		f.key(string(k))
	}
	if f.key("enter"); len(on) != 0 || f.sub == nil || f.typing {
		t.Errorf("typed none: %v, sub %v", on, f.sub != nil)
	}
	if f.key("enter") || f.sub != nil {
		t.Error("Enter does not go back from the Sub")
	}
	if f.key("enter") || f.sub == nil {
		t.Error("Enter does not open the Sub")
	}
	f.key("esc")
	if f.key("down"); !f.onButtons || !f.key("enter") {
		t.Error("↓ and Enter do not save")
	}
	if fr := f.frame(true); len(fr) != 2 || strings.Contains(fr[1], "›") || !strings.Contains(fr[1], "list  0 on") {
		t.Errorf("final frame %q", fr)
	}
}

// Rows more than the terminal has lines for scroll, the chosen one
// always shown, the frame never higher than the terminal.
func TestFormScroll(t *testing.T) {
	f, _ := subForm(30)
	f.height = 15
	f.key("down")
	f.key("enter")
	for i := range 30 {
		fr := f.frame(false)
		if len(fr) > f.height-1 {
			t.Fatalf("step %d: %d lines on a terminal of %d", i, len(fr), f.height)
		}
		name := f.sub.rows[f.sub.sel].Label
		if !strings.Contains(strings.Join(fr, "\n"), "› "+name+" ") {
			t.Fatalf("step %d: %s not shown:\n%s", i, name, strings.Join(fr, "\n"))
		}
		last := fr[len(fr)-1]
		up, down := regexp.MustCompile(`↑\d`).MatchString(last), regexp.MustCompile(`↓\d`).MatchString(last)
		if i == 0 && (!down || up) {
			t.Errorf("at the top: %q", last)
		}
		if i == 29 && (down || !up) {
			t.Errorf("at the bottom: %q", last)
		}
		f.key("down")
	}
	// Tall enough: no scrolling.
	f.height = 60
	if fr := f.frame(false); strings.Contains(fr[len(fr)-1], "more") {
		t.Errorf("scrolls on a tall terminal: %q", fr[len(fr)-1])
	}
}

// The main form's notes line up in a column made by the rows with a
// note only: a long value without a note (a version) does not push them.
func TestFormNoteColumn(t *testing.T) {
	note := func() string { return "a note" }
	f := newForm([]Row{
		{Label: "long", Value: func() string { return "a rather long value" }, Move: func(int) {}},
		{Label: "short", Value: func() string { return "x" }, Note: note, Move: func(int) {}},
		{Label: "longer", Value: func() string { return "xyz" }, Note: note, Move: func(int) {}},
	})
	fr := f.frame(false)
	a, b := strings.Index(fr[1], "a note"), strings.Index(fr[2], "a note")
	if a < 0 || a != b {
		t.Errorf("notes not in one column:\n%s\n%s", fr[1], fr[2])
	}
	if strings.Index(fr[1], "a note") > strings.Index(fr[0], "a rather long value")+len("a rather long value") {
		t.Errorf("the long value without a note made the column: %q", fr[1])
	}
}

// The note column stays put while a value changes and while a row
// with the widest value is hidden: Values and hidden rows count.
func TestFormNoteColumnStays(t *testing.T) {
	note := func() string { return "a note" }
	b, hide := "container", false
	f := newForm([]Row{
		{Label: "backend", Value: func() string { return b }, Values: func() []string { return []string{"vm", "container"} }, Note: note, Move: func(int) {}},
		{Label: "extra", Value: func() string { return "a wider one" }, Note: note, Hidden: func() bool { return hide }},
		{Label: "network", Value: func() string { return "closed" }, Note: note, Move: func(int) {}},
	})
	at := func() int {
		for _, l := range f.frame(false) {
			if strings.Contains(l, "network") {
				return strings.Index(l, "a note")
			}
		}
		return -1
	}
	want := at()
	if want < 0 {
		t.Fatal("no note on the network row")
	}
	b = "vm"
	if got := at(); got != want {
		t.Errorf("backend vm moved the column: %d, was %d", got, want)
	}
	hide = true
	if got := at(); got != want {
		t.Errorf("hiding a row moved the column: %d, was %d", got, want)
	}
}

// ← → and space reach Move as -1, +1 and 0: a yes/no row tells space
// (the other value) from → (yes).
func TestFormMoveKeys(t *testing.T) {
	var got []int
	f := newForm([]Row{{Label: "a", Value: func() string { return "x" }, Move: func(d int) { got = append(got, d) }}})
	for _, k := range []string{"left", "right", " "} {
		f.key(k)
	}
	if !slices.Equal(got, []int{-1, 1, 0}) {
		t.Errorf("Move got %v", got)
	}
}

// A Sub row's value is cut at a space, without the separator before it;
// without a note it has the note's room too.
func TestCutWords(t *testing.T) {
	for _, tc := range []struct {
		s    string
		n    int
		want string
	}{
		{"default", 20, "default"},
		{"2 changed · nested yes, clipboard no", 30, "2 changed · nested yes…"},
		{"2 changed · nested yes, clipboard no", 14, "2 changed…"},
		{"docker build go", 10, "docker…"},
		{"abcdefghijkl", 6, "abcde…"},
	} {
		if got := cutWords(tc.s, tc.n); got != tc.want {
			t.Errorf("cutWords(%q, %d) = %q, want %q", tc.s, tc.n, got, tc.want)
		}
	}
	long := "3 changed · ssh_agent yes, nested yes, clipboard quiet"
	f := newForm([]Row{{Label: "advanced", Value: func() string { return long }, Sub: []Row{{Label: "x", Value: func() string { return "" }}}}})
	if l := f.frame(true)[0]; !strings.Contains(l, long) {
		t.Errorf("without a note, cut at 80 columns: %q", l)
	}
}

// The note of a row with a Sub (features, logins) stands in the notes'
// column as the other rows' (it stood right after the value); after a
// value longer than the column, two spaces on.
func TestSubNoteColumn(t *testing.T) {
	v := "none"
	str := func(s string) func() string { return func() string { return s } }
	sub := []Row{{Label: "x", Value: str("")}}
	f := newForm([]Row{
		{Label: "network", Value: str("internet"), Note: str("internet only")},
		{Label: "logins", Value: func() string { return v }, Note: str("0 of 2"), Sub: sub},
	})
	f.width = 80
	col := func(l, note string) int { return utf8.RuneCountInString(l[:strings.Index(l, note)]) }
	fr := f.frame(false)
	want := col(noColor(fr[0]), "internet only")
	if got := col(noColor(fr[1]), "0 of 2"); got != want {
		t.Errorf("note at column %d, want %d:\n%s", got, want, noColor(strings.Join(fr[:2], "\n")))
	}
	v = "claude ssh more"
	if l := noColor(f.frame(false)[1]); !strings.Contains(l, v+"  0 of 2") {
		t.Errorf("after a long value: %q", l)
	}
}

// noColor is s without its colours.
func noColor(s string) string { return regexp.MustCompile("\x1b\\[[0-9;]*m").ReplaceAllString(s, "") }

// helpLine is the line below the buttons, without colours.
func helpLine(f *form) string { fr := f.frame(false); return noColor(fr[len(fr)-3]) }

// The line below the rows is blank unless a value is typed (what the
// row takes, cut on a narrow terminal, never wrapped), a typed value is
// wrong or a locked row was tried: the form keeps its height.
func TestFormHelpLine(t *testing.T) {
	long := strings.Repeat("a long help ", 20)
	set := func(a string) error {
		if a == "bad" {
			return errors.New("bad value")
		}
		return nil
	}
	f := newForm([]Row{
		{Label: "a", Value: func() string { return "x" }, TypeHelp: long, Move: func(int) {}, Set: set},
		{Label: "b", Value: func() string { return "y" }, TypeHelp: "short", Move: func(int) {}, Set: set},
		{Label: "c", Value: func() string { return "z" }, Move: func(int) {}},
	})
	for _, w := range []int{100, 70, 40} {
		f.width = w
		var heights []int
		for range 3 {
			fr := f.frame(false)
			heights = append(heights, len(fr))
			if h := helpLine(f); strings.TrimSpace(h) != "" {
				t.Errorf("width %d: help line %q, not blank", w, h)
			}
			for _, l := range fr {
				if n := utf8.RuneCountInString(noColor(l)); n > w-1 {
					t.Errorf("width %d: line of %d: %q", w, n, l)
				}
			}
			f.key("down")
		}
		if heights[0] != heights[1] || heights[1] != heights[2] {
			t.Errorf("width %d: heights %v", w, heights)
		}
		f.key("up") // from the buttons
		for range 3 {
			f.key("up")
		}
	}
	f.width = 70
	f.key("q")
	if h := helpLine(f); !strings.HasSuffix(h, "…") || !strings.Contains(h, "a long help") {
		t.Errorf("typing: long help not cut: %q", h)
	}
	f.key("esc")
	f.key("down")
	for _, k := range "bad" {
		f.key(string(k))
	}
	if h := helpLine(f); strings.TrimSpace(h) != "short" {
		t.Errorf("typing: %q", h)
	}
	f.key("enter")
	if h := helpLine(f); !strings.Contains(h, "error: bad value · short") {
		t.Errorf("error: %q", h)
	}
}

// Esc on the form's own rows cancels it; in a Sub it goes back, on a
// typed value it drops it.
func TestFormEscCancels(t *testing.T) {
	f, _ := subForm(2)
	f.key("down")
	f.key("enter")
	if f.key("esc") || f.sub != nil || f.cancelled {
		t.Fatal("Esc in the Sub does not go back")
	}
	f.key("up")
	f.main.rows[0].Set = func(string) error { return nil }
	f.key("q")
	if f.key("esc") || f.typing || f.cancelled {
		t.Fatal("Esc on a typed value does not drop it")
	}
	if !f.key("esc") || !f.cancelled {
		t.Error("Esc on the form does not cancel it")
	}
}

// The keys line says Esc cancels; on a narrow terminal a short one keeps
// what ends the form, in a Sub what goes back, instead of a cut one.
func TestFormKeyHint(t *testing.T) {
	f, _ := subForm(2)
	last := func() string { fr := f.frame(false); return noColor(fr[len(fr)-1]) }
	f.width = 100
	if l := last(); !strings.Contains(l, "↑↓ choose") || !strings.Contains(l, "Esc cancels") {
		t.Errorf("wide: %q", l)
	}
	f.width = 30
	if l := last(); strings.TrimSpace(l) != "Enter next · Esc cancels" {
		t.Errorf("narrow: %q", l)
	}
	f.key("down")
	f.key("enter")
	if l := last(); strings.TrimSpace(l) != "Enter/Esc back" {
		t.Errorf("narrow Sub: %q", l)
	}
	f.width = 100
	if l := last(); !strings.Contains(l, "Enter or Esc back") {
		t.Errorf("wide Sub: %q", l)
	}
}

// ←→ or space on a locked row bring its reason up as the help line,
// until the next key.
func TestFormLockedFlash(t *testing.T) {
	f := newForm([]Row{{Label: "docker", Value: func() string { return "no" },
		Move: func(int) {}, Locked: func() string { return "not with sudo no" }}})
	if h := helpLine(f); strings.TrimSpace(h) != "" {
		t.Errorf("before: %q", h)
	}
	f.key(" ")
	if h := helpLine(f); !strings.Contains(h, "locked: not with sudo no") {
		t.Errorf("after space: %q", h)
	}
	f.key("up")
	if h := helpLine(f); strings.TrimSpace(h) != "" {
		t.Errorf("after ↑: %q", h)
	}
}

// The title stays above the rows, also in the final frame.
func TestFormTitle(t *testing.T) {
	f := newForm([]Row{{Label: "a", Value: func() string { return "x" }}})
	f.title = "settings"
	if fr := f.frame(true); len(fr) != 3 || noColor(fr[0]) != "settings" {
		t.Errorf("final %q", fr)
	}
}

// The chosen row shows both arrows always; one toward an end the value
// is at is dim; the value stays in its column.
func TestFormEndArrows(t *testing.T) {
	vs := []string{"all", "internet", "closed"}
	i := 0
	f := newForm([]Row{{Label: "network", Value: func() string { return vs[i] },
		Move: func(d int) { i = min(max(i+d, 0), len(vs)-1) },
		Ends: func() (bool, bool) { return i == 0, i == len(vs)-1 }}})
	col := -1
	defer func(c bool) { color = c }(color)
	color = true
	dimL, dimR := paint(dim, "‹")+" ", paint(dim, "›")
	for n, want := range []string{" ‹ all ›", " ‹ internet ›", " ‹ closed ›"} {
		raw := f.frame(false)[0]
		l := noColor(raw)
		if !strings.HasSuffix(strings.TrimRight(l, " "), want) {
			t.Errorf("%q, want it to end in %q", l, want)
		}
		if got, want := strings.Contains(raw, dimL), n == 0; got != want {
			t.Errorf("%d: ‹ dim %v, want %v: %q", n, got, want, raw)
		}
		if got, want := strings.Contains(raw, dimR), n == 2; got != want {
			t.Errorf("%d: › dim %v, want %v: %q", n, got, want, raw)
		}
		if c := utf8.RuneCountInString(l[:strings.Index(l, vs[i])]); col < 0 {
			col = c
		} else if c != col {
			t.Errorf("%q: value at %d, not %d", l, c, col)
		}
		f.key("right")
	}
	if f.key("right"); i != 2 {
		t.Errorf("→ at the end: %d", i)
	}
}

// Typing in a Sub is the chosen row's own: none for a row without Set
// (a feature), whatever the Sub's row takes; nothing goes below the list.
func TestFormSubTyped(t *testing.T) {
	f, _ := subForm(2)
	f.key("down")
	f.key("enter")
	f.sub.rows[1].Set = nil
	f.key("d")
	if fr := noColor(strings.Join(f.frame(false), "\n")); f.typing || strings.Contains(fr, "features:") {
		t.Errorf("typed in a Sub row without Set:\n%s", fr)
	}
	f.key("down")
	f.key("7")
	if fr := noColor(strings.Join(f.frame(false), "\n")); !strings.Contains(fr, "7▏") || strings.Contains(fr, "features: 7") {
		t.Errorf("typed on a Sub row with Set:\n%s", fr)
	}
}

// A cut note shows one … even where it had one.
func TestCutOneEllipsis(t *testing.T) {
	if got := Cut("node, python, go, … more", 20); got != "node, python, go, …" {
		t.Errorf("Cut = %q", got)
	}
}

// buttonForm is a form of a plain row, a typed one and a Sub, with the
// buttons bs.
func buttonForm(bs ...Button) *form {
	f := newForm([]Row{
		{Label: "a", Value: func() string { return "x" }, Move: func(int) {}},
		{Label: "n", Value: func() string { return "1" }, Set: func(string) error { return nil }},
		{Label: "sub", Value: func() string { return "s" }, Sub: []Row{{Label: "f", Value: func() string { return "no" }}}},
	})
	f.buttons = func() []Button { return bs }
	return f
}

// Enter on a plain row goes to the next, on a Sub's row opens it; ↓ or
// Enter from the last row reach the buttons at the First one, ←→ (Tab,
// Shift+Tab) choose, ↑ goes back, Enter presses.
func TestFormButtons(t *testing.T) {
	f := buttonForm(Button{Label: "Save and start", Does: "saves and starts it", First: true}, Button{Label: "Save", Does: "saves"})
	if f.key("enter"); f.main.sel != 1 || f.sub != nil {
		t.Fatalf("Enter on a plain row: row %d", f.main.sel)
	}
	if f.key("enter"); f.main.sel != 2 {
		t.Fatalf("Enter on a typed row: row %d", f.main.sel)
	}
	if f.key("enter"); f.sub == nil {
		t.Fatal("Enter does not open the Sub")
	}
	if l := helpLine(f); strings.Contains(l, "[ Save") {
		t.Errorf("buttons in the Sub: %q", l)
	}
	f.key("enter")
	if f.key("down"); !f.onButtons || f.btn != 0 {
		t.Fatalf("↓ from the last row: buttons %v, %d", f.onButtons, f.btn)
	}
	fr := f.frame(false)
	for _, l := range fr[:3] {
		if strings.HasPrefix(noColor(l), "  ›") {
			t.Errorf("a row chosen beside the buttons: %q", l)
		}
	}
	if l := noColor(fr[len(fr)-5]); !strings.Contains(l, "› [ Save and start ]") || !strings.Contains(l, "  [ Save ]") {
		t.Errorf("buttons %q", l)
	}
	if l := noColor(fr[len(fr)-1]); !strings.Contains(l, "←→ choose · Enter saves and starts it") {
		t.Errorf("keys on the buttons %q", l)
	}
	if f.key("right"); f.btn != 1 {
		t.Errorf("→: %d", f.btn)
	}
	if f.key("right"); f.btn != 1 {
		t.Errorf("→ at the last: %d", f.btn)
	}
	if f.key("left"); f.btn != 0 {
		t.Errorf("←: %d", f.btn)
	}
	if f.key("tab"); f.btn != 1 {
		t.Errorf("Tab: %d", f.btn)
	}
	f.key("btab")
	if f.key("btab"); f.onButtons || f.main.sel != 2 {
		t.Errorf("Shift+Tab from the first: buttons %v, row %d", f.onButtons, f.main.sel)
	}
	f.key("down")
	f.key("right")
	if f.key("up"); f.onButtons || f.main.sel != 2 {
		t.Errorf("↑ from the buttons: row %d", f.main.sel)
	}
	for _, k := range []string{"down", "right", "x", " "} {
		if f.key(k) {
			t.Fatalf("%q ends the form", k)
		}
	}
	if !f.key("enter") || f.btn != 1 || f.cancelled {
		t.Errorf("Enter on Save: %d, cancelled %v", f.btn, f.cancelled)
	}
	// A First that is not the first one is chosen first; Esc cancels.
	f = buttonForm(Button{Label: "Save and restart"}, Button{Label: "Save", First: true})
	f.key("tab")
	f.key("tab")
	if f.key("tab"); !f.onButtons || f.btn != 1 {
		t.Errorf("First: %v %d", f.onButtons, f.btn)
	}
	if !f.key("esc") || !f.cancelled {
		t.Error("Esc on the buttons does not cancel")
	}
	// One button: nothing to choose.
	f = buttonForm(Button{Label: "Save"})
	f.key("down")
	f.key("down")
	f.key("down")
	if f.key("right"); f.btn != 0 || !f.key("enter") {
		t.Errorf("one button: %d", f.btn)
	}
}

// The keys line says where typing works: on a row with Set that is not
// locked, also one with a Sub.
func TestFormKeyHintTyping(t *testing.T) {
	f := buttonForm(Button{Label: "Save"})
	f.width = 100
	last := func() string { fr := f.frame(false); return noColor(fr[len(fr)-1]) }
	if l := last(); strings.Contains(l, typeHint) || !strings.Contains(l, "←→ change · Enter next") {
		t.Errorf("plain row: %q", l)
	}
	f.key("down")
	if l := last(); !strings.Contains(l, "↑↓ choose · type a value · Enter next") {
		t.Errorf("typed row: %q", l)
	}
	f.main.rows[1].Locked = func() string { return "no" }
	if l := last(); strings.Contains(l, typeHint) {
		t.Errorf("locked typed row: %q", l)
	}
	f.main.rows[1].Locked = nil
	f.key("down")
	f.main.rows[2].Set = func(string) error { return nil }
	if l := last(); !strings.Contains(l, "Enter opens · type a value") {
		t.Errorf("Sub row with Set: %q", l)
	}
}

// A yes/no row says space toggles it, other rows ←→ change.
func TestFormKeyHintToggle(t *testing.T) {
	on := false
	f := newForm([]Row{
		{Label: "sudo", Value: func() string { return map[bool]string{true: "yes", false: "no"}[on] }, Move: func(int) { on = !on }},
		{Label: "size", Value: func() string { return "medium" }, Move: func(int) {}},
	})
	if h := f.keyHint("", 200); !strings.Contains(h, "space toggles") || strings.Contains(h, "←→ change") {
		t.Errorf("yes/no row: %q", h)
	}
	f.key("down")
	if h := f.keyHint("", 200); !strings.Contains(h, "←→ change") || strings.Contains(h, "toggles") {
		t.Errorf("other row: %q", h)
	}
}

// A row with Open: Enter asks Form to run it (f.open), ←→ and space do
// nothing; its label has "…" as a Sub's.
func TestFormOpenRow(t *testing.T) {
	opened := 0
	f := newForm([]Row{{Label: "custom setup", Value: func() string { return "empty" }, Open: func() error { opened++; return nil }}})
	f.width = 100
	// The keys line said "Enter next" on it, and Enter opened the editor.
	if l := f.keyHint("", 99); !strings.Contains(l, "Enter opens") {
		t.Errorf("keys line %q, not Enter opens", l)
	}
	for _, k := range []string{"left", "right", " "} {
		if f.key(k); f.open != nil {
			t.Fatalf("%q set open", k)
		}
	}
	if f.key("enter") || f.open == nil {
		t.Fatal("enter did not set open")
	}
	if f.open(); opened != 1 {
		t.Fatal("not the row's Open")
	}
	if got := label(f.main.rows[0], false); got != "custom setup …" {
		t.Errorf("label %q", got)
	}
}

// Lead rows: yes or no at the left, in a column of their own, and
// nothing moves when one is switched (it did: the notes' column took the
// width of the values there were).
func TestFormLead(t *testing.T) {
	on := map[int]bool{}
	var sub []Row
	for i, l := range []string{"Dynastream Innovations, Inc. ANT USB-m Stick", "YubiKey"} {
		sub = append(sub, Row{Label: l, Lead: true, Values: func() []string { return []string{"yes", "no"} },
			Value: func() string {
				if on[i] {
					return "yes"
				}
				return "no"
			},
			Note: func() string { return "0fcf:1009  serial" },
			Move: func(int) { on[i] = !on[i] }})
	}
	f := newForm([]Row{{Label: "devices", Value: func() string { return "none" }, Sub: sub}})
	f.width = 80
	f.key("enter")
	rows := func() []string {
		var ls []string
		for _, l := range f.frame(false) {
			if l := noColor(l); strings.Contains(l, "0fcf:1009") {
				ls = append(ls, l)
			}
		}
		return ls
	}
	before := rows()
	if len(before) != 2 || !strings.HasPrefix(before[0], "  ›  no  Dynastream") || !strings.HasPrefix(before[1], "     no  YubiKey") {
		t.Fatalf("lines %q", before)
	}
	f.key(" ")
	after := rows()
	if !strings.HasPrefix(after[0], "  › yes  Dynastream") {
		t.Errorf("toggled: %q", after[0])
	}
	for i := range before {
		if a, b := strings.Index(after[i], "0fcf"), strings.Index(before[i], "0fcf"); a != b {
			t.Errorf("row %d: the note moved from %d to %d", i, b, a)
		}
	}
	if h := helpLine(f); strings.TrimSpace(h) != "" {
		t.Errorf("help line %q", h)
	}
	if k := f.keyHint("", 79); !strings.Contains(k, "space toggles") {
		t.Errorf("keys %q", k)
	}
}

// The chosen row's value stays in its column: ‹ goes in the gap before
// it (the value moved two columns right when the cursor came).
func TestFormValueStays(t *testing.T) {
	n := 1
	rows := []Row{
		{Label: "name", Value: func() string { return "proj" }, Set: func(string) error { return nil }},
		{Label: "cpus", Value: func() string { return strconv.Itoa(n) }, Move: func(d int) { n += d }, Note: func() string { return "cores" }},
	}
	f := newForm(rows)
	f.width = 80
	col := func(sel int) int {
		f.main.sel = sel
		l := plainText(f.frame(false)[1])
		return utf8.RuneCountInString(l[:max(strings.Index(l, "1"), 0)])
	}
	if a, b := col(0), col(1); a != b || a < 0 {
		t.Errorf("value at %d, chosen at %d", a, b)
	}
	if l := plainText(f.frame(false)[1]); !strings.Contains(l, "‹ 1 ›") {
		t.Errorf("no arrows: %q", l)
	}
}

func plainText(s string) string { return escape.ReplaceAllString(s, "") }

// A chosen row only typing changes shows a cursor after its value; a
// row with ←→ does not, nor one not chosen.
func TestFormTypeCursor(t *testing.T) {
	f := newForm([]Row{
		{Label: "name", Value: func() string { return "app" }, Set: func(string) error { return nil }},
		{Label: "sudo", Value: func() string { return "yes" }, Move: func(int) {}},
	})
	fr := f.frame(false)
	if l := noColor(fr[0]); !strings.Contains(l, "app▏") {
		t.Errorf("chosen name row %q: no cursor", l)
	}
	if l := noColor(fr[1]); strings.Contains(l, "▏") {
		t.Errorf("sudo row %q: a cursor", l)
	}
	f.key("down")
	if l := noColor(f.frame(false)[0]); strings.Contains(l, "▏") {
		t.Errorf("name row not chosen %q: a cursor", l)
	}
}
