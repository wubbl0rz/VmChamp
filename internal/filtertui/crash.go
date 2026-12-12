package filtertui

import (
	"fmt"
	"runtime/debug"

	tea "github.com/charmbracelet/bubbletea"
)

// Crash is Run's error when the view panicked: a bug. Bubble Tea gives
// the terminal back and prints the panic; Crash keeps it, with the
// stack where it happened, for a report.
type Crash struct {
	Value any
	Stack []byte
}

func (c *Crash) Error() string { return fmt.Sprintf("the filter view crashed: %v", c.Value) }

// guard is a model that records a panic of the model it wraps (in
// Update or View) into crash, then panics on: Bubble Tea gives the
// terminal back.
type guard struct {
	tea.Model
	crash **Crash
}

func (g guard) catch() {
	if r := recover(); r != nil {
		if *g.crash == nil {
			*g.crash = &Crash{Value: r, Stack: debug.Stack()}
		}
		panic(r)
	}
}

func (g guard) Init() tea.Cmd {
	defer g.catch()
	return g.Model.Init()
}

func (g guard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	defer g.catch()
	m, cmd := g.Model.Update(msg)
	return guard{m, g.crash}, cmd
}

func (g guard) View() string {
	defer g.catch()
	return g.Model.View()
}
