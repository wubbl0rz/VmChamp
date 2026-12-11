package filtertui

// m: the picker of the network mode, a popup over the view. It switches
// as vmchamp network MODE does (Config.SwitchMode), in the background
// with the view in place: "Switching…" in the popup meanwhile, then the
// command's lines in it. Never timed; only with no changes unsaved. To
// all only after a y.

import (
	"bytes"
	"io"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// pickState is the picker's state.
type pickState struct {
	on      bool
	sel     int    // into Config.Modes
	confirm bool   // the question before all
	busy    string // the mode it switches to now; keys wait
	result  string // what the switch said, until Enter or Esc
}

// modeSwitched: the switch to mode ran; now the mode of the settings
// after it ("" if unknown), out what it said (an error as the CLI's
// error: line at its end), err what failed.
type modeSwitched struct {
	mode, now, out string
	err            error
}

// modeKey is m: the picker, on the mode in force.
func (m Model) modeKey() (tea.Model, tea.Cmd) {
	switch {
	case len(m.cfg.Modes) == 0 || m.cfg.SwitchMode == nil:
		why := m.cfg.NoModes
		if why == "" {
			why = "no network mode to switch here"
		}
		m.warnText = why
	case m.Dirty():
		m.warnText = "changes not saved: save first (Ctrl+S), then m"
	default:
		m.pick = pickState{on: true, sel: max(0, slices.Index(m.cfg.Modes, m.cfg.Mode))}
	}
	return m, nil
}

// pickKey is a key in the picker.
func (m Model) pickKey(k string) (tea.Model, tea.Cmd) {
	mode := m.cfg.Modes[m.pick.sel]
	switch {
	case m.pick.busy != "":
		return m, nil // the switch runs: it does not stop half way
	case m.pick.result != "":
		if k == "enter" || k == "esc" || k == "q" {
			m.pick = pickState{}
		}
		return m, nil
	case m.pick.confirm:
		if k == "y" || k == "Y" {
			return m.switchTo(mode)
		}
		m.pick.confirm = false // N: back to the picker
		return m, nil
	}
	switch k {
	case "up", "k":
		m.pick.sel = max(0, m.pick.sel-1)
	case "down", "j":
		m.pick.sel = min(len(m.cfg.Modes)-1, m.pick.sel+1)
	case "esc", "q", "m":
		m.pick = pickState{}
	case "enter":
		if mode == "all" {
			m.pick.confirm = true
			return m, nil
		}
		return m.switchTo(mode)
	}
	return m, nil
}

// switchTo starts the switch to mode in the background: the popup says
// it switches until it is done (switched).
func (m Model) switchTo(mode string) (tea.Model, tea.Cmd) {
	m.pick = pickState{on: true, sel: m.pick.sel, busy: mode}
	return m, switchCmd(m.cfg.SwitchMode, mode)
}

// switchCmd runs fn, the shared switch, to mode: what it says collected,
// an error after it as the CLI says it (error:).
func switchCmd(fn func(mode string, w io.Writer) (string, error), mode string) tea.Cmd {
	return func() tea.Msg {
		var b bytes.Buffer
		now, err := fn(mode, &b)
		if err != nil {
			ui.Error(&b, err)
		}
		return modeSwitched{mode: mode, now: now, out: strings.Trim(b.String(), "\n"), err: err}
	}
}

// switched takes the outcome of a switch: the mode of the settings now
// in the header and the frames at once, what it said in the popup.
func (m Model) switched(s modeSwitched) Model {
	if s.now != "" {
		m.cfg.Mode = s.now
		m.search.PromptStyle = accentStyle(s.now)
	}
	out := s.out
	if out == "" {
		out = "network " + m.cfg.Mode
	}
	m.pick = pickState{on: true, sel: m.pick.sel, result: out}
	return m
}

// pickDialog is the picker: the modes the machine can have, each in
// its colour, * before the one in force; or the question before all;
// or the switch running, or what it said.
func (m Model) pickDialog() string {
	k := func(key, what string) string { return ui.Key(key) + " " + what }
	mode := m.cfg.Modes[m.pick.sel]
	switch {
	case m.pick.busy != "":
		return dialogS.Render(bold.Render("Switching the network to ") + accentStyle(m.pick.busy).Bold(true).Render(m.pick.busy) + bold.Render("…"))
	case m.pick.result != "":
		out := m.pick.result
		if inner := m.w - 10; inner > 10 && lipgloss.Width(out) > inner {
			// Long lines wrap in the frame (its border and padding: 6),
			// two columns of the view beside it.
			out = lipgloss.NewStyle().Width(inner).Render(out)
		}
		return dialogS.Render(out + "\n\n" + k("Enter", "close"))
	case m.pick.confirm:
		q := bold.Render("Switch to network ") + accentStyle(mode).Bold(true).Render(mode) + bold.Render("?")
		if n := m.cfg.ModeNotes[mode]; n != "" {
			q += "\n" + dim.Render("the machine reaches "+n)
		}
		return dialogS.Render(q + "\n\n" + strings.Join([]string{k("y", "switch"), k("n", "back")}, "   "))
	}
	when := "the machine does not run: its next start takes it"
	if m.cfg.Running {
		when = "the machine runs: it switches at once where it can"
	}
	lines := []string{bold.Render("Network mode") + "  " + dim.Render(when), ""}
	for i, md := range m.cfg.Modes {
		cur := "  "
		if md == m.cfg.Mode {
			cur = "* "
		}
		line := cur + accentStyle(md).Render(pad(md, 10)) + dim.Render(m.cfg.ModeNotes[md])
		if i == m.pick.sel {
			line = rev.Render(ansiStrip(cur + pad(md, 10) + m.cfg.ModeNotes[md]))
		}
		lines = append(lines, line)
	}
	lines = append(lines, "", strings.Join([]string{k("↑↓", "pick"), k("Enter", "switch"), k("Esc", "back")}, "   "))
	return dialogS.Render(strings.Join(lines, "\n"))
}
