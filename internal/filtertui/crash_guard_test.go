package filtertui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

type panicky struct{ in string }

func (p panicky) Init() tea.Cmd { return nil }
func (p panicky) Update(tea.Msg) (tea.Model, tea.Cmd) {
	if p.in == "update" {
		panic("boom in update")
	}
	return p, nil
}
func (p panicky) View() string {
	if p.in == "view" {
		panic("boom in view")
	}
	return ""
}

// A panic in the view's Update or View is kept, with the stack where it
// happened, and passed on (Bubble Tea gives the terminal back).
func TestGuardKeepsPanic(t *testing.T) {
	for _, in := range []string{"update", "view"} {
		var crash *Crash
		g := guard{panicky{in}, &crash}
		func() {
			defer func() {
				if r := recover(); r != "boom in "+in {
					t.Errorf("%s: passed on %v", in, r)
				}
			}()
			m, _ := g.Update(nil)
			_ = m.View()
		}()
		if crash == nil || crash.Value != "boom in "+in || !strings.Contains(string(crash.Stack), "panicky") {
			t.Fatalf("%s: crash %+v", in, crash)
		}
		if crash.Error() != "the filter view crashed: boom in "+in {
			t.Errorf("%s: %q", in, crash.Error())
		}
	}
}
