package filtertui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// fakeSwitch is the shared switch (vmchamp network MODE) of a test:
// it records the modes asked, the settings then have the mode (or err).
type fakeSwitch struct {
	asked []string
	err   error
}

func (f *fakeSwitch) switchMode(mode string) (string, error) {
	f.asked = append(f.asked, mode)
	if f.err != nil {
		return "filtered", f.err
	}
	return mode, nil
}

// modeModel is the view of sample with m offering modes, the switch
// f's; execute runs the switch at once (no terminal).
func modeModel(t *testing.T, f *fakeSwitch, modes ...string) Model {
	t.Helper()
	old := execute
	execute = func(c tea.ExecCommand, fn tea.ExecCallback) tea.Cmd {
		return func() tea.Msg { return fn(c.Run()) }
	}
	t.Cleanup(func() { execute = old })
	m := newModel(t, &fakeEnv{file: []byte(sample)}, RulesPane)
	m.cfg.Modes, m.cfg.SwitchMode = modes, f.switchMode
	return m
}

// run sends the keys; the last command's message (the switch's) too.
func run(m Model, keys ...string) Model {
	for _, k := range keys {
		mm, cmd := m.Update(keyMsg(k))
		m = mm.(Model)
		if cmd != nil {
			if msg, ok := cmd().(modeSwitched); ok {
				mm, _ = m.Update(msg)
				m = mm.(Model)
			}
		}
	}
	return m
}

// m picks among the modes the backend has here only, * on the one in
// force; Enter switches through the shared switch, the header takes the
// new mode and its colour at once; Esc switches nothing.
func TestModePicker(t *testing.T) {
	f := &fakeSwitch{}
	m := run(modeModel(t, f, "all", "internet", "filtered"), "m")
	if !m.pick.on || m.cfg.Modes[m.pick.sel] != "filtered" {
		t.Fatalf("picker %+v", m.pick)
	}
	v := ansiStrip(m.View())
	for _, want := range []string{"* filtered", "  internet", "  all", "Enter switch", "the machine runs"} {
		if !strings.Contains(v, want) {
			t.Errorf("no %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "closed") {
		t.Errorf("closed, which the backend has not here:\n%s", v)
	}
	if m = run(m, "esc"); m.pick.on || len(f.asked) > 0 {
		t.Errorf("esc: %+v %v", m.pick, f.asked)
	}
	colored(t, false, "")
	m = run(m, "m", "up", "enter")
	if !slices.Equal(f.asked, []string{"internet"}) || m.pick.on {
		t.Fatalf("asked %v, pick %+v", f.asked, m.pick)
	}
	h, _, _ := strings.Cut(m.View(), "\n")
	if !strings.Contains(h, "38;5;"+ui.ModeColor("internet", false)+"minternet") || m.flash != "network internet" {
		t.Errorf("header %q, flash %q", h, m.flash)
	}
	if strings.Contains(m.View(), "38;5;"+ui.ModeColor("filtered", false)+"m") {
		t.Errorf("the frame keeps filtered's colour")
	}
}

// To all only after a y; anything else goes back to the picker.
func TestModeAllConfirm(t *testing.T) {
	f := &fakeSwitch{}
	m := run(modeModel(t, f, "all", "internet", "filtered", "closed"), "m", "home", "up", "up", "enter")
	if !m.pick.confirm || len(f.asked) > 0 {
		t.Fatalf("no question: %+v %v", m.pick, f.asked)
	}
	if v := ansiStrip(m.View()); !strings.Contains(v, "Switch to network all?") || !strings.Contains(v, "y switch") {
		t.Errorf("question:\n%s", v)
	}
	m = run(m, "enter") // N
	if m.pick.confirm || !m.pick.on || len(f.asked) > 0 {
		t.Fatalf("enter is no: %+v %v", m.pick, f.asked)
	}
	m = run(m, "enter", "y")
	if !slices.Equal(f.asked, []string{"all"}) || m.cfg.Mode != "all" {
		t.Errorf("asked %v, mode %s", f.asked, m.cfg.Mode)
	}
}

// With changes not saved m refuses (save first); without modes it says
// why; a failed switch says its error, the mode as the settings have it.
func TestModeRefused(t *testing.T) {
	f := &fakeSwitch{}
	m := run(modeModel(t, f, "all", "internet", "filtered"), "t", "m")
	if k, h := m.hint(); m.pick.on || k != warnHint || !strings.Contains(h, "save first (S)") {
		t.Errorf("unsaved: pick %t, hint %v %q", m.pick.on, k, h)
	}
	m = run(m, "t", "m", "esc")
	if len(f.asked) != 0 {
		t.Errorf("asked %v", f.asked)
	}
	m = modeModel(t, f)
	m.cfg.NoModes = "myproj has no settings yet: vmchamp setup"
	if m = run(m, "m"); m.pick.on || !strings.Contains(m.warnText, "no settings yet") {
		t.Errorf("no modes: %+v %q", m.pick, m.warnText)
	}
	f.err = errors.New("the backend docker has no network closed here")
	m = run(modeModel(t, f, "all", "internet", "filtered", "closed"), "m", "down", "enter")
	if k, h := m.hint(); k != errHint || !strings.Contains(h, "no network closed") || m.cfg.Mode != "filtered" {
		t.Errorf("error: %v %q, mode %s", k, h, m.cfg.Mode)
	}
}

// The selected row is reverse video, plain, no ▶ before it.
func TestReverseSelection(t *testing.T) {
	colored(t, false, "")
	m, _ := press(newModel(t, &fakeEnv{file: []byte(sample)}, RulesPane), "down")
	for _, l := range strings.Split(m.View(), "\n") {
		if strings.Contains(l, "@pypi:@https") && !strings.Contains(l, "\x1b[7m    2  allow name/https @pypi:@https") {
			t.Errorf("selected row: %q", l)
		}
	}
	if strings.Contains(m.View(), "▶") {
		t.Errorf("a ▶ cursor")
	}
}
