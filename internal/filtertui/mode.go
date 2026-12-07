package filtertui

// m: the picker of the network mode. It switches as vmchamp network
// MODE does (Config.SwitchMode, run on the terminal with the view away
// meanwhile: its messages are the command's), never timed; only with
// no changes unsaved. To all only after a y.

import (
	"bufio"
	"io"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// pickState is the picker's state.
type pickState struct {
	on      bool
	sel     int  // into Config.Modes
	confirm bool // the question before all
}

// modeSwitched: the switch to mode ran; now the mode of the settings
// after it ("" if unknown), err what failed.
type modeSwitched struct {
	mode, now string
	err       error
}

// execute runs c on the terminal, the view away meanwhile (tea.Exec);
// a test's fake runs it at once.
var execute = tea.Exec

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
		m.warnText = "changes not saved: save first (S), then m"
	default:
		m.pick = pickState{on: true, sel: max(0, slices.Index(m.cfg.Modes, m.cfg.Mode))}
	}
	return m, nil
}

// pickKey is a key in the picker.
func (m Model) pickKey(k string) (tea.Model, tea.Cmd) {
	mode := m.cfg.Modes[m.pick.sel]
	if m.pick.confirm {
		if k == "y" || k == "Y" {
			m.pick = pickState{}
			return m, m.switchTo(mode)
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
		m.pick = pickState{}
		return m, m.switchTo(mode)
	}
	return m, nil
}

// switchTo runs the switch to mode on the terminal.
func (m Model) switchTo(mode string) tea.Cmd {
	r := &switchRun{fn: m.cfg.SwitchMode, mode: mode}
	return execute(r, func(err error) tea.Msg { return modeSwitched{mode: mode, now: r.now, err: err} })
}

// switched takes the outcome of a switch: the mode of the settings now
// in the header and the frames at once, an error in the hint.
func (m Model) switched(s modeSwitched) Model {
	if s.now != "" {
		m.cfg.Mode = s.now
		m.search.PromptStyle = accentStyle(s.now)
	}
	if s.err != nil {
		m.errText = s.err.Error()
		return m
	}
	m.say("network " + m.cfg.Mode)
	return m
}

// switchRun is the switch as tea.Exec runs it: the command's messages
// on the terminal, then Enter back to the view.
type switchRun struct {
	fn       func(mode string) (string, error)
	mode     string
	now      string
	in       io.Reader
	out, err io.Writer
}

func (r *switchRun) SetStdin(in io.Reader)   { r.in = in }
func (r *switchRun) SetStdout(out io.Writer) { r.out = out }
func (r *switchRun) SetStderr(w io.Writer)   { r.err = w }

func (r *switchRun) Run() error {
	now, err := r.fn(r.mode)
	r.now = now
	if err != nil && r.err != nil {
		ui.Error(r.err, err)
	}
	if r.out != nil && r.in != nil {
		io.WriteString(r.out, "\n"+ui.Dim("Enter: back to the filter view")+" ")
		bufio.NewReader(r.in).ReadString('\n')
	}
	return err
}

// pickDialog is the picker: the modes the machine can have, each in
// its colour, * before the one in force; or the question before all.
func (m Model) pickDialog() string {
	k := func(key, what string) string { return ui.Key(key) + " " + what }
	mode := m.cfg.Modes[m.pick.sel]
	if m.pick.confirm {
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
