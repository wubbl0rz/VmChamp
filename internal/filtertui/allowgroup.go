package filtertui

// Enter on a blocked host whose name is in a group (Target.Group): a
// small choice, the group (first, picked) or only the host. Without a
// group Enter allows the host at once.

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// choiceState is the choice's state.
type choiceState struct {
	on   bool
	t    blocks.Target // the blocked host
	only bool
}

// hostOf is the name or address of a blocked target, without its port.
func hostOf(t blocks.Target) string {
	h, _, _ := strings.Cut(t.Target, ":")
	return h
}

// groupHosts are what group holds (names, networks), "" if it does not
// say (a group netd fills in).
func (m Model) groupHosts(group string) []string {
	c, _ := m.rs.Content(group, m.cfg.LAN)
	return c
}

// groupCount is "2 hosts", "1 host", "" if the group does not say.
func (m Model) groupCount(group string) string {
	switch n := len(m.groupHosts(group)); n {
	case 0:
		return ""
	case 1:
		return "1 host"
	default:
		return fmt.Sprintf("%d hosts", n)
	}
}

func (m Model) choiceKey(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "up", "down", "tab", "shift+tab":
		m.choice.only = !m.choice.only
	case "enter":
		t := m.choice.t
		rule := t.GroupAllow
		if m.choice.only {
			rule = t.Allow
		}
		m.choice = choiceState{}
		m.allowRule(t, rule)
		m.clamp()
	case "esc", "q":
		m.choice = choiceState{}
	}
	return m, nil
}

// choiceDialog is the choice: allow the group (its hosts after it) or
// only the host. The pick in reverse video, a › before it (it shows
// without colour too).
func (m Model) choiceDialog() string {
	t := m.choice.t
	host := hostOf(t)
	hosts := strings.Join(m.groupHosts(t.Group), ", ")
	// The frame's border and padding take 6 columns, the view 2 beside.
	inner := max(20, min(70, m.w-10))
	opt := func(sel bool, s string) string {
		s = lipgloss.NewStyle().MaxWidth(inner - 2).Render(s)
		if sel {
			return ui.Key("›") + " " + rev.Render(pad(ansiStrip(s), inner-2))
		}
		return "  " + s
	}
	group := "allow " + t.Group
	if hosts != "" {
		room := inner - 2 - lipgloss.Width(group) - 2
		if len([]rune(hosts)) > room {
			hosts = string([]rune(hosts)[:max(0, room-1)]) + "…"
		}
		group += "  " + dim.Render(hosts)
	}
	k := func(key, what string) string { return ui.Key(key) + " " + what }
	lines := []string{
		bold.Render("Allow "+host) + "  " + dim.Render("part of "+t.Group),
		"",
		opt(!m.choice.only, group),
		opt(m.choice.only, "allow only "+host),
		"",
		strings.Join([]string{k("↑↓", "pick"), k("Enter", "allow"), k("Esc", "back")}, "   "),
	}
	return dialogS().Render(strings.Join(lines, "\n"))
}
