package filtertui

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The box goes over the view, centred, column for column; what is left
// and right of it stays, colours too.
func TestOverlay(t *testing.T) {
	view := "aaaaaaaaaa\nbbbbbbbbbb\ncccccccccc"
	got := overlay(view, "XY\nZW", 10, 3)
	if want := "aaaaXYaaaa\nbbbbZWbbbb\ncccccccccc"; ansi.Strip(got) != want {
		t.Errorf("plain:\n%s\nwant\n%s", ansi.Strip(got), want)
	}
	// ANSI on both sides: widths by what shows, the right part red still.
	red := "\x1b[31m" + strings.Repeat("r", 10) // no reset: the row's style runs on
	got = overlay(red, "\x1b[1mXY\x1b[0m", 10, 1)
	if ansi.Strip(got) != "rrrrXYrrrr" || ansi.StringWidth(got) != 10 {
		t.Errorf("ansi: %q", got)
	}
	_, right, _ := strings.Cut(got, "XY")
	if !strings.Contains(right, "\x1b[31m") || !strings.HasSuffix(got, "rrrr") {
		t.Errorf("the right part lost its colour: %q", right)
	}
	if left, _, _ := strings.Cut(got, "\x1b[1mXY"); !strings.HasSuffix(left, reset) {
		t.Errorf("the left part's colour runs into the box: %q", got)
	}
}

// Wide runes the box's edges cut in half give way to a space: every
// line stays as wide as the view.
func TestOverlayWide(t *testing.T) {
	view := "漢字漢字漢字" // 12 columns
	for box, want := range map[string]string{
		"X":   "漢字 X字漢字",  // x 5: the left edge in a rune
		"XY":  "漢字 XY 漢字", // 5 and 6: both edges
		"字":   "漢字 字 漢字",  // a wide box, both edges in runes
		"XYZ": "漢字XYZ 漢字", // x 4: the right edge alone
	} {
		got := overlay(view, box, 12, 1)
		if ansi.Strip(got) != want || ansi.StringWidth(got) != 12 {
			t.Errorf("%q: %q (%d columns), want %q", box, ansi.Strip(got), ansi.StringWidth(got), want)
		}
	}
	// A wide box over a plain view.
	if got := ansi.Strip(overlay("..........", "漢字", 10, 1)); got != "...漢字..." {
		t.Errorf("wide box: %q", got)
	}
}

// A box larger than the view is cut to it, its top left kept; a view
// of fewer or shorter lines is filled up; odd sizes round down.
func TestOverlaySizes(t *testing.T) {
	box := "12345\n67890\nabcde\nfghij\nklmno"
	got := overlay("...\n...", box, 3, 2)
	if ansi.Strip(got) != "123\n678" {
		t.Errorf("larger: %q", ansi.Strip(got))
	}
	got = overlay("a", "XY", 7, 3) // x 2, y 1
	if want := "a\n  XY\n"; ansi.Strip(got) != want {
		t.Errorf("short view: %q, want %q", ansi.Strip(got), want)
	}
	got = overlay("1234567\n1234567\n1234567\n1234567", "X\nY", 7, 4) // x 3, y 1
	if want := "1234567\n123X567\n123Y567\n1234567"; ansi.Strip(got) != want {
		t.Errorf("odd: %q, want %q", ansi.Strip(got), want)
	}
	// Box lines of different widths: as wide as the widest, filled.
	got = overlay("--------\n--------", "XXXX\nY", 8, 2)
	if want := "--XXXX--\n--Y   --"; ansi.Strip(got) != want {
		t.Errorf("ragged: %q, want %q", ansi.Strip(got), want)
	}
}

// popup checks that v is the view with a question over it: as many
// lines as the terminal, none wider; the header, the panes and the keys
// behind it; the question's yellow frame and want in it.
func popup(t *testing.T, what, v string, want ...string) {
	t.Helper()
	lines := strings.Split(v, "\n")
	if len(lines) != 30 {
		t.Errorf("%s: %d lines", what, len(lines))
	}
	for _, l := range lines {
		if ansi.StringWidth(l) > 160 {
			t.Errorf("%s: a line of %d columns: %q", what, ansi.StringWidth(l), ansi.Strip(l))
		}
	}
	plain := ansi.Strip(v)
	for _, w := range append([]string{"myproj · ", "╭─ rules ", "╭─ blocked ", "S save", "╭─", "╰─"}, want...) {
		if !strings.Contains(plain, w) {
			t.Errorf("%s: no %q:\n%s", what, w, plain)
		}
	}
	if !strings.Contains(v, "\x1b[33m╭") {
		t.Errorf("%s: no yellow frame", what)
	}
	// The question is in the middle of a line of the panes: │ before
	// and after it.
	for _, l := range strings.Split(plain, "\n") {
		if i := strings.Index(l, want[0]); i >= 0 && (!strings.Contains(l[:i], "│") || !strings.Contains(l[i:], "│ ")) {
			t.Errorf("%s: not over the panes: %q", what, l)
		}
	}
}

// Every question is a popup over the view: the one on quit, the
// conflict, the global groups' save, the picker, the question before
// all, the switch running and what it said.
func TestDialogsArePopups(t *testing.T) {
	colored(t, false, "")
	m, _ := press(newModel(t, &fakeEnv{file: []byte(sample)}, RulesPane), "d", "q")
	popup(t, "quit", m.View(), "Save the changes?", "y save   n discard   Esc back")

	env := &fakeEnv{file: []byte(sample)}
	m, _ = press(newModel(t, env, RulesPane), "d")
	env.file = append(env.file, "allow name/https other.org:@https\n"...)
	m, _ = press(m, "S")
	popup(t, "conflict", m.View(), "The rules file changed meanwhile.", "y overwrite")

	m = newModel(t, &fakeEnv{file: []byte(sample)}, RulesPane)
	m.gview.save = true
	popup(t, "groups save", m.View(), "Save the changes?", "y save   Esc back")

	f := &fakeSwitch{}
	m = run(modeModel(t, f, "all", "internet", "filtered"), "m")
	popup(t, "picker", m.View(), "Network mode", "* filtered")
	m = run(m, "up", "up", "enter")
	popup(t, "all", m.View(), "Switch to network all?", "y switch   n back")
	mm, cmd := m.Update(keyMsg("y"))
	m = mm.(Model)
	popup(t, "switching", m.View(), "Switching the network to all…")
	mm, _ = m.Update(cmd())
	m = mm.(Model)
	popup(t, "result", m.View(), "myproj  network filtered → all, applied now", "Enter close")
}

// The switch runs in the view: a command (no tea.Exec, the view stays),
// the shared switch gets a writer, its lines show in the popup, the
// header takes the mode at once; keys wait while it runs; Enter closes.
func TestModeSwitchInView(t *testing.T) {
	colored(t, false, "")
	f := &fakeSwitch{}
	m := run(modeModel(t, f, "all", "internet", "filtered"), "m", "up")
	mm, cmd := m.Update(keyMsg("enter"))
	m = mm.(Model)
	if cmd == nil || m.pick.busy != "internet" || len(f.asked) > 0 {
		t.Fatalf("not started in the background: %+v %v", m.pick, f.asked)
	}
	for _, k := range []string{"q", "esc", "ctrl+c", "enter"} {
		mm, c := m.Update(keyMsg(k))
		if m2 := mm.(Model); m2.done || c != nil || m2.pick.busy != "internet" {
			t.Fatalf("%s while it switches: %+v", k, m2.pick)
		}
	}
	msg, ok := cmd().(modeSwitched)
	if !ok || !slices.Equal(f.asked, []string{"internet"}) {
		t.Fatalf("not the switch's message: %T, asked %v", msg, f.asked)
	}
	mm, _ = m.Update(msg)
	m = mm.(Model)
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "│  myproj  network filtered → internet, applied now") || m.cfg.Mode != "internet" || !strings.HasPrefix(v, "myproj · internet") {
		t.Errorf("result, mode %s:\n%s", m.cfg.Mode, v)
	}
	m = run(m, "enter")
	if m.pick.on || strings.Contains(ansi.Strip(m.View()), "applied now") {
		t.Errorf("enter did not close it: %+v", m.pick)
	}
	// An error: the CLI's error: line, its fix under it, after what it
	// said.
	f.err = errors.New("myproj has no settings yet: vmchamp setup")
	m = run(modeModel(t, f, "all", "internet", "filtered"), "m", "up", "enter")
	v = ansi.Strip(m.View())
	if !strings.Contains(v, "│  error: myproj has no settings yet") || !strings.Contains(v, "│    vmchamp setup") {
		t.Errorf("error:\n%s", v)
	}
	if m = run(m, "esc"); m.pick.on {
		t.Errorf("esc did not close it")
	}
}

// What the switch said wraps in a popup wider than a small terminal:
// all of it shows, the frame whole.
func TestResultWraps(t *testing.T) {
	m := modeModel(t, &fakeSwitch{}, "internet", "filtered")
	m.cfg.SwitchMode = func(mode string, w io.Writer) (string, error) {
		io.WriteString(w, "myproj  network filtered → internet saved · applies at the next start\n\nhint: not at once: network closed has no netd\n  vmchamp stop && vmchamp start\n")
		return mode, nil
	}
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 50, Height: 24})
	m = run(mm.(Model), "m", "up", "enter")
	v := ansi.Strip(m.View())
	for _, l := range strings.Split(v, "\n") {
		if ansi.StringWidth(l) > 50 {
			t.Errorf("%d columns: %q", ansi.StringWidth(l), l)
		}
	}
	for _, want := range []string{
		"│ ╭────────────────────────────────────────────╮",
		"│ │  myproj  network filtered → internet       │ │",
		"│ │  saved · applies at the next start         │ │",
		"│ │    vmchamp stop && vmchamp start           │ │",
		"│ ╰────────────────────────────────────────────╯ │",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("no %q:\n%s", want, v)
		}
	}
}

// With VMCHAMP_TUI_PREVIEW a directory: the popups as the terminal gets
// them (picker, save, result; dark and light), for pictures.
func TestPopupPreview(t *testing.T) {
	dir := os.Getenv("VMCHAMP_TUI_PREVIEW")
	if dir == "" {
		t.Skip("VMCHAMP_TUI_PREVIEW not set")
	}
	for _, light := range []bool{false, true} {
		theme := map[bool]string{true: "light", false: "dark"}[light]
		colored(t, light, "")
		m := modeModel(t, &fakeSwitch{}, "all", "internet", "filtered", "closed")
		m.cfg.ModeNotes = map[string]string{"all": "the internet, the LAN and the host", "internet": "the internet, not the LAN or the host",
			"filtered": "only what the network rules allow", "closed": "no network"}
		pick := run(m, "down", "m", "up")
		views := map[string]string{"pick": pick.View(), "result": run(pick, "enter").View()}
		save, _ := press(m, "d", "q")
		views["save"] = save.View()
		for name, v := range views {
			if err := os.WriteFile(filepath.Join(dir, theme+"-"+name+".ans"), []byte(v), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// At any terminal height, in both layouts, no popup's top or bottom
// edge lies on a line of the view's frame behind it (two frame lines
// lie next to each other where the panes are stacked).
func TestPopupOffFrameLines(t *testing.T) {
	colored(t, false, "")
	for _, w := range []int{100, 160} {
		for h := 16; h <= 60; h++ {
			m := modeModel(t, &fakeSwitch{}, "all", "internet", "filtered")
			mm, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
			m = mm.(Model)
			base := strings.Split(ansi.Strip(m.View()), "\n")
			check := func(what, first, last string, v string) {
				t.Helper()
				lines := strings.Split(ansi.Strip(v), "\n")
				top, bottom := -1, -1
				for i, l := range lines {
					if top < 0 && strings.Contains(l, first) {
						top = i - 1
					}
					if strings.Contains(l, last) {
						bottom = i + 1
					}
				}
				if top < 0 || bottom < 0 || bottom >= len(base) {
					t.Fatalf("%dx%d %s: popup not found:\n%s", w, h, what, ansi.Strip(v))
				}
				for _, e := range []int{top, bottom} {
					if strings.Contains(base[e], "──") {
						t.Errorf("%dx%d %s: edge on frame line %d:\n%s", w, h, what, e, ansi.Strip(v))
					}
				}
				if !strings.Contains(lines[bottom-1], last) {
					t.Errorf("%dx%d %s: the keys are not the last line", w, h, what)
				}
			}
			m = run(m, "m")
			check("picker", "Network mode", "Enter switch", m.View())
			m = run(m, "enter")
			check("result", "applied now", "Enter close", m.View())
		}
	}
}
