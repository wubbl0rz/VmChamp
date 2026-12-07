package filtertui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// One accent colour, the mode's (as the machine's prompt has it), plus
// dim; deny red. The colours of the terminal's theme (ui.Light, as the
// prompt's), set by usePalette.
var (
	red, grey, warn, selBg lipgloss.Color

	bold                     = lipgloss.NewStyle().Bold(true)
	dim                      = lipgloss.NewStyle().Faint(true)
	keyS                     = lipgloss.NewStyle().Bold(true)
	warnS, denyS, selS, offS lipgloss.Style
)

// palette is the colours beside the mode's (accentColor), of a dark
// terminal or a light one.
type palette struct{ red, grey, warn, selBg lipgloss.Color }

var (
	// darkPalette: on a dark background.
	darkPalette = palette{red: "203", grey: "245", warn: "215", selBg: "237"}
	// lightPalette: on a light one, darker and stronger colours, a light
	// selection; like the prompt's light palette.
	lightPalette = palette{red: "160", grey: "243", warn: "166", selBg: "253"}
)

func init() { usePalette(false) }

// usePalette sets the colours of the dark terminal or the light one.
// Not concurrent with a View: before the program runs (Run).
func usePalette(light bool) {
	p := darkPalette
	if light {
		p = lightPalette
	}
	red, grey, warn, selBg = p.red, p.grey, p.warn, p.selBg
	warnS = lipgloss.NewStyle().Foreground(warn)
	denyS = lipgloss.NewStyle().Foreground(red)
	selS = lipgloss.NewStyle().Background(selBg)
	offS = lipgloss.NewStyle().Foreground(grey)
}

// accentColor is the colour of network mode mode (ui.ModeColor, of the
// terminal's theme), filtered's for an unknown one.
func accentColor(mode string) lipgloss.Color {
	if ui.ModeColor(mode, false) == "" {
		mode = "filtered"
	}
	return lipgloss.Color(ui.ModeColor(mode, ui.Light()))
}

func accentStyle(mode string) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(accentColor(mode))
}

func (m Model) accent() lipgloss.Style { return accentStyle(m.cfg.Mode) }

// timeLeft is a timed rule's time left, short: 8m, 45s.
func timeLeft(d time.Duration) string {
	if d >= time.Minute {
		return fmt.Sprintf("%dm", int((d + 30*time.Second).Minutes()))
	}
	return fmt.Sprintf("%ds", max(0, int(d.Seconds())))
}

// ago is how long ago, short: 13s, 4m, 2h, 3d.
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", max(0, int(d.Seconds())))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// cols are the action, the kind and the rest of a rule's text.
func cols(text string) (act, kind, rest string) {
	f := strings.SplitN(text, " ", 3)
	for len(f) < 3 {
		f = append(f, "")
	}
	return f[0], f[1], f[2]
}

func (m Model) ruleLine(i, w int, sel bool) string {
	it := m.items[i]
	num := "  "
	switch {
	case it.Timed:
		num = egress.TimedRef(slices.IndexFunc(m.items, func(o Item) bool { return o.Timed && o.Text == it.Text }))
	case i < len(m.num) && m.num[i] > 0:
		num = fmt.Sprintf("%2d", m.num[i])
	}
	act, kind, rest := cols(it.Text)
	actS := fmt.Sprintf("%-5s", act)
	if act == "deny" {
		actS = denyS.Render(actS)
	}
	mark := "  "
	if !it.Timed && it.changed() {
		mark = m.accent().Render("+ ")
	}
	cursor := " "
	if sel {
		cursor = m.accent().Render("▶")
	}
	left := fmt.Sprintf("%s%s%s  %s %-10s %s", cursor, mark, dim.Render(fmt.Sprintf("%2s", num)), actS, kind, rest)
	var right string
	s, shadowed := m.shadow[i]
	switch {
	case it.Err != "":
		right = denyS.Render("✘")
	case it.Off:
		right = "off"
	case it.Timed:
		right = dim.Render(timeLeft(it.Until.Sub(m.cfg.Now())))
	case shadowed:
		right = warnS.Render(fmt.Sprintf("⚠ %d", s.By.Num))
	case it.Note != "":
		right = dim.Render("# " + it.Note)
	}
	if it.Note != "" && (it.Off || it.Err != "") {
		right += dim.Render("  # " + it.Note)
	}
	line := pad(left, 44) + right
	if it.Off {
		line = offS.Faint(true).Render(ansiStrip(line))
	}
	return m.row(line, w, sel)
}

func (m Model) blockLine(i, w int, sel bool) string {
	t := m.shownBlocks()[i]
	cursor := " "
	if sel {
		cursor = m.accent().Render("▶")
	}
	_, kind, _ := cols(t.Allow)
	left := fmt.Sprintf("%s %-10s %s", cursor, kind, t.Target)
	d := m.cfg.Now().Sub(t.Last)
	right := dim.Render(fmt.Sprintf("%3d×  %s", t.Count, ago(d)))
	if d < 2*time.Second {
		right = m.accent().Render(fmt.Sprintf("%3d×  now", t.Count))
	}
	return m.row(pad(left, max(40, w-12))+right, w, sel)
}

// pad is s at least w columns wide (one space after it if wider).
func pad(s string, w int) string {
	if n := lipgloss.Width(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s + " "
}

// ansiStrip is s without its escape sequences.
func ansiStrip(s string) string {
	var b strings.Builder
	esc := false
	for _, r := range s {
		switch {
		case r == '\x1b':
			esc = true
		case esc && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'):
			esc = false
		case !esc:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// row is s cut or filled to w columns; the cursor's row plain on the
// cursor's background, readable everywhere.
func (m Model) row(s string, w int, sel bool) string {
	s = lipgloss.NewStyle().MaxWidth(w).Render(pad(s, w))
	if sel {
		return selS.Render(ansiStrip(s))
	}
	return s
}

// list is pane p in at most rows lines, scrolled so the cursor shows.
func (m *Model) list(p Pane, w, rows int) []string {
	vis := m.visible(p)
	if len(vis) == 0 {
		empty := "  no rules match"
		switch {
		case p == RulesPane && m.search.Value() == "":
			empty = "  no rules: nothing is reachable (a adds one)"
		case p == BlockedPane && m.search.Value() != "":
			empty = "  no blocks match"
		case p == BlockedPane && !m.cfg.Running:
			empty = "  blocks show here while the machine runs"
		case p == BlockedPane:
			empty = "  nothing blocked yet"
		}
		return []string{dim.Render(empty)}
	}
	c := m.cur[p]
	if c < m.top[p] {
		m.top[p] = c
	}
	if c >= m.top[p]+rows {
		m.top[p] = c - rows + 1
	}
	m.top[p] = max(0, min(m.top[p], len(vis)-rows))
	var out []string
	for k := m.top[p]; k < len(vis) && k < m.top[p]+rows; k++ {
		sel := k == c && m.focus == p
		switch {
		case p == RulesPane && m.editing && vis[k] == m.editAt:
			out = append(out, m.editLines(w)...)
		case p == RulesPane:
			out = append(out, m.ruleLine(vis[k], w, sel))
		default:
			out = append(out, m.blockLine(vis[k], w, sel))
		}
	}
	if more := len(vis) - (m.top[p] + rows); more > 0 && len(out) > 0 {
		out[len(out)-1] = dim.Render(fmt.Sprintf("  … %d more", more))
	}
	return out
}

// editLines are the row being edited, aligned in the columns, the
// rest of the pick grey after the cursor, and up to 6 candidates under
// the word.
func (m *Model) editLines(w int) []string {
	return m.editLinesWith(w, 7, []int{5, 10}, m.suggestions)
}

// editLinesWith are editLines of a line whose text starts lead columns
// in, its words in columns widths wide, with the candidates of sf.
func (m *Model) editLinesWith(w, lead int, widths []int, sf func() (string, []sugg)) []string {
	m.edit.Width = w - 8
	col := m.accent().Render("▶")
	tok, items := sf()
	v := m.edit.Value()
	pos := min(m.edit.Position(), len(v))
	disp, dpos := aligned(v, pos, widths)
	ghost := ""
	if len(items) > 0 && pos == len(v) {
		if c := items[min(m.sugSel, len(items)-1)]; c.text != newGroup && strings.HasPrefix(strings.ToLower(c.text), strings.ToLower(tok)) {
			ghost = c.text[len(tok):]
		}
	}
	cur := lipgloss.NewStyle().Reverse(true)
	var view string
	switch {
	case ghost != "":
		view = disp + cur.Faint(true).Render(ghost[:1]) + dim.Render(ghost[1:])
	case dpos < len(disp):
		view = disp[:dpos] + cur.Render(disp[dpos:dpos+1]) + disp[dpos+1:]
	default:
		view = disp + cur.Render(" ")
	}
	out := []string{lipgloss.NewStyle().MaxWidth(w).Render(pad(col+strings.Repeat(" ", lead-1)+view, w))}
	indent := lead + dpos - len(tok)
	const show = 6
	sel := min(m.sugSel, len(items)-1)
	off := max(0, sel-show+1)
	for n := off; n < len(items) && n < off+show; n++ {
		c := items[n]
		line := " " + pad(c.text, 22) + dim.Render(c.desc)
		if n == sel {
			line = lipgloss.NewStyle().Background(selBg).Foreground(accentColor(m.cfg.Mode)).Render(" " + pad(c.text, 22) + c.desc + " ")
		}
		out = append(out, lipgloss.NewStyle().MaxWidth(w).Render(pad(strings.Repeat(" ", max(0, indent-1))+line, w)))
	}
	return out
}

type hintKind int

const (
	noHint hintKind = iota
	infoHint
	warnHint
	errHint
)

// groupsHint are the groups rule text uses, written out: "@pypi =
// pypi.org, files.pythonhosted.org".
func (m Model) groupsHint(text string) string {
	r, err := m.rs.ParseLine(text)
	if err != nil {
		return ""
	}
	var parts []string
	for _, n := range []string{r.Target, r.Ports} {
		if !strings.HasPrefix(n, "@") {
			continue
		}
		g, _, ok := m.rs.Group(n)
		if !ok {
			continue
		}
		c, _ := m.rs.Content(n, m.cfg.LAN)
		what := strings.Join(c, ", ")
		if what == "" || g.Kind == egress.GroupAddr && len(c) > 4 {
			what = g.Note
		}
		parts = append(parts, n+" = "+what)
	}
	return strings.Join(parts, "  ·  ")
}

// hint is what the bar under the panes says now.
func (m Model) hint() (hintKind, string) {
	if m.errText != "" {
		return errHint, m.errText
	}
	if m.gview.on {
		return m.groupsPaneHint()
	}
	if m.editing {
		body, _, _ := strings.Cut(m.edit.Value(), "#")
		switch {
		case strings.TrimSpace(body) == "":
			return infoHint, "allow|deny  kind  target[:port]  [# note]"
		case m.editErr != "":
			return errHint, m.editErr
		}
		if g := m.groupsHint(body); g != "" {
			return infoHint, g
		}
		return noHint, ""
	}
	if m.focus == BlockedPane {
		return noHint, ""
	}
	i := m.at(RulesPane)
	if i < 0 {
		return noHint, ""
	}
	it := m.items[i]
	if it.Err != "" {
		return errHint, it.Err
	}
	if it.Timed {
		return infoHint, fmt.Sprintf("timed, ends by itself in %s; d ends it now (not editable)", timeLeft(it.Until.Sub(m.cfg.Now())))
	}
	if s, ok := m.shadow[i]; ok {
		switch {
		case s.Rule.Text == s.By.Text:
			return warnHint, fmt.Sprintf("rule %d again: it never matches", s.By.Num)
		case s.Redundant():
			return warnHint, fmt.Sprintf("redundant: rule %d above takes all it would", s.By.Num)
		}
		return warnHint, fmt.Sprintf("never matches: rule %d above takes all it would; move this one up (Shift+↑)", s.By.Num)
	}
	if s, ok := m.shared[i]; ok {
		if len(s.Hosts) == 1 {
			return warnHint, fmt.Sprintf("shared host %s: %s", s.Hosts[0].Host, s.Hosts[0].Sum)
		}
		if sum := s.Summary(); sum != "" {
			return warnHint, fmt.Sprintf("%d shared hosts: %s", len(s.Hosts), sum)
		}
		return warnHint, fmt.Sprintf("%d shared hosts (vmchamp filter --verbose)", len(s.Hosts))
	}
	if g := m.groupsHint(it.Text); g != "" {
		return infoHint, g
	}
	return noHint, ""
}

// hintLine is the hint, cut to w columns: a badge only for ! and ✘.
func (m Model) hintLine(w int) string {
	k, text := m.hint()
	cut := lipgloss.NewStyle().MaxWidth(w)
	switch k {
	case noHint:
		return ""
	case infoHint:
		return dim.Render(cut.Render(text))
	case warnHint:
		b := lipgloss.NewStyle().Background(warn).Foreground(lipgloss.Color("16")).Bold(true).Render(" ! ")
		return cut.Render(b + " " + warnS.Render(text))
	}
	b := lipgloss.NewStyle().Background(red).Foreground(lipgloss.Color("16")).Bold(true).Render(" ✘ ")
	return cut.Render(b + " " + denyS.Render(text))
}

// header is "myproj · filtered · 7 rules  +2 −1".
func (m Model) header() string {
	if m.cfg.Global {
		n := 0
		for _, g := range m.groups {
			if g.own() {
				n++
			}
		}
		h := bold.Render("global groups") + dim.Render(fmt.Sprintf(" · %d own", n))
		if d := m.counts(); d != "" {
			h += "  " + d
		}
		return h
	}
	n := 0
	for _, it := range m.items {
		if it.active() || it.Timed {
			n++
		}
	}
	h := bold.Render(m.cfg.Name) + dim.Render(" · ") + m.accent().Render(m.cfg.Mode) +
		dim.Render(fmt.Sprintf(" · %d %s", n, map[bool]string{true: "rule", false: "rules"}[n == 1]))
	if d := m.counts(); d != "" {
		h += "  " + d
	}
	return h
}

// counts are the changes not saved, short: "+2 −1", "~order", "".
func (m Model) counts() string {
	c, g, moved := m.changes()
	var parts []string
	if c > 0 {
		parts = append(parts, m.accent().Render(fmt.Sprintf("+%d", c)))
	}
	if g > 0 {
		parts = append(parts, denyS.Render(fmt.Sprintf("−%d", g)))
	}
	if len(parts) == 0 && moved {
		parts = append(parts, m.accent().Render("~order"))
	}
	return strings.Join(parts, " ")
}

// View is the whole terminal.
func (m Model) View() string {
	if m.w == 0 {
		return ""
	}
	w := m.w
	if m.conflict {
		q := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(warn).Padding(0, 2).Render(
			bold.Render(m.conflictWhat+" changed meanwhile.") + "\n\n" +
				keyS.Render("y") + " overwrite   " + keyS.Render("r") + " reload, drop mine   " + keyS.Render("Esc") + " back")
		return lipgloss.Place(m.w, m.h, lipgloss.Center, lipgloss.Center, q)
	}
	if m.confirm || m.gview.save {
		keys := keyS.Render("y") + " save   " + keyS.Render("n") + " discard   " + keyS.Render("Esc") + " back"
		if m.gview.save {
			keys = keyS.Render("y") + " save   " + keyS.Render("Esc") + " back"
		}
		notes := ""
		for _, l := range m.globalNote() {
			notes += "\n" + warnS.Render(l)
		}
		q := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(warn).Padding(0, 2).Render(
			bold.Render("Save the changes?") + "  " + m.counts() + notes + "\n\n" + keys)
		return lipgloss.Place(m.w, m.h, lipgloss.Center, lipgloss.Center, q)
	}
	help := m.helpLine()
	below := 1 + 1 + lipgloss.Height(help) + 1
	H := max(6, m.h-1-below) // the boxes' height, borders included
	acc := accentColor(m.cfg.Mode)
	boxOf := func(title string, focused bool, bw, bh int, list func(w, rows int) []string) string {
		col, ts := lipgloss.Color(grey), lipgloss.NewStyle().Foreground(grey)
		if focused {
			col, ts = acc, lipgloss.NewStyle().Foreground(acc).Bold(true)
		}
		inner := bw - 2
		lines := list(inner, bh-2)
		st := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(col).Width(inner).Height(bh - 2)
		body := st.Render(lipgloss.NewStyle().MaxHeight(bh - 2).Render(strings.Join(lines, "\n")))
		_, rest, _ := strings.Cut(body, "\n")
		t := " " + ts.Render(title) + " "
		bc := lipgloss.NewStyle().Foreground(col)
		top := bc.Render("╭─") + t + bc.Render(strings.Repeat("─", max(0, inner-lipgloss.Width(t)-1))+"╮")
		return top + "\n" + rest
	}
	box := func(title string, p Pane, bw, bh int) string {
		return boxOf(title, m.focus == p, bw, bh, func(w, rows int) []string { return (&m).list(p, w, rows) })
	}
	var boxes string
	switch {
	case m.gview.on:
		boxes = boxOf(m.groupsTitle(), true, w, H, (&m).groupsLines)
	default:
		boxes = m.rulesBoxes(box, w, H)
	}
	return m.finish(boxes, help, w)
}

// rulesBoxes are the rules and the blocked panes, laid out.
func (m Model) rulesBoxes(box func(title string, p Pane, bw, bh int) string, w, H int) string {
	var boxes string
	switch m.layout() {
	case "side":
		lw := w * 11 / 20
		boxes = lipgloss.JoinHorizontal(lipgloss.Top, box("rules", RulesPane, lw, H), box("blocked", BlockedPane, w-lw, H))
	case "stacked":
		rh := max(3, H*3/5)
		boxes = box("rules", RulesPane, w, rh) + "\n" + box("blocked", BlockedPane, w, H-rh)
	default: // tabs: one pane, the other's name beside it
		on, off := "rules", "blocked"
		if m.focus == BlockedPane {
			on, off = off, on
		}
		b := box(on, m.focus, w, H)
		top, rest, _ := strings.Cut(b, "\n")
		tab := lipgloss.NewStyle().Foreground(grey).Render(" " + off + " ")
		top = strings.Replace(top, strings.Repeat("─", lipgloss.Width(tab)+2), "─"+tab+"─", 1)
		boxes = top + "\n" + rest
	}
	return boxes
}

// finish is the view: the header, the boxes, the search, the hint, the
// keys and the flash.
func (m Model) finish(boxes, help string, w int) string {
	search := m.search.View()
	if !m.typing && m.search.Value() == "" {
		search = m.accent().Render("/") + dim.Render(" find")
	}
	flash := ""
	if m.flash != "" && m.cfg.Now().Sub(m.flashAt) < 4*time.Second {
		flash = dim.Render(m.flash)
	}
	help = lipgloss.NewStyle().MaxWidth(w).Render(help)
	hint := m.hintLine(w - 2)
	if q := m.questionLine(w - 2); q != "" {
		hint = q
	}
	return strings.Join([]string{m.header(), boxes, " " + search, " " + hint, help, " " + flash}, "\n")
}

// layout: side by side on a wide terminal, stacked on a middle one,
// one pane at a time (tabs) on a small one; L picks one by hand.
func (m Model) layout() string {
	if m.lay != "" {
		return m.lay
	}
	return autoLayout(m.w, m.h)
}

func autoLayout(w, h int) string {
	switch {
	case w >= 150 && h >= 12:
		return "side"
	case h >= 24 && w >= 70:
		return "stacked"
	}
	return "tabs"
}

func (m Model) helpLine() string {
	if m.gview.on {
		return m.groupsHelp()
	}
	k := func(key, what string) string { return keyS.Render(key) + " " + dim.Render(what) }
	if m.editing {
		return " " + strings.Join([]string{k("Tab", "complete"), k("Enter", "take"), k("Esc", "cancel")}, "  ")
	}
	if m.typing {
		return " " + strings.Join([]string{k("Enter", "done"), k("Esc", "clear")}, "  ")
	}
	var own []string
	if m.focus == RulesPane {
		own = []string{k("e", "edit"), k("a", "add"), k("d", "del")}
	} else {
		own = []string{k("Enter", "allow")}
	}
	line := " " + strings.Join(slices.Concat(own, []string{k("S", "save"), k("/", "find"), k("?", "keys")}), "  ")
	if !m.full {
		return line
	}
	all := []string{k("Tab", "pane"), k("@", "groups"), k("↑↓", "move"), k("t", "on/off"), k("Shift+↑↓", "move rule"), k("Home/End", "top/bottom"), k("L", "layout"), k("q", "quit")}
	return line + "\n " + strings.Join(all, "  ")
}
