package filtertui

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// No palette of its own: the terminal's ANSI colours as the CLI uses
// them (internal/ui), faint for secondary, reverse for the selection.
// The only themed colour is the mode's accent (ui.Light).
var (
	bold = lipgloss.NewStyle().Bold(true)
	dim  = lipgloss.NewStyle().Faint(true)
	rev  = lipgloss.NewStyle().Reverse(true)
)

// dialogS is the frame of a question: ANSI yellow; no colour without
// colours (NO_COLOR).
func dialogS() lipgloss.Style {
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colour("3")).Padding(0, 2)
}

// colour is c, or no colour at all when vmchamp's output has none
// (NO_COLOR): the view then keeps reverse, bold and faint (keepAttributes)
// but must not colour anything itself.
func colour(c string) lipgloss.TerminalColor {
	if !ui.Color() {
		return lipgloss.NoColor{}
	}
	return lipgloss.Color(c)
}

// accentColor is the colour of network mode mode (ui.ModeColor, of the
// terminal's theme), filtered's for an unknown one.
func accentColor(mode string) lipgloss.TerminalColor {
	if ui.ModeColor(mode, false) == "" {
		mode = "filtered"
	}
	return colour(ui.ModeColor(mode, ui.Light()))
}

func accentStyle(mode string) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(accentColor(mode))
}

func (m Model) accent() lipgloss.Style { return accentStyle(m.cfg.Mode) }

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
	if i < len(m.num) && m.num[i] > 0 {
		num = fmt.Sprintf("%2d", m.num[i])
	}
	act, kind, rest := cols(it.Text)
	actS := fmt.Sprintf("%-5s", act)
	if act == "deny" {
		actS = ui.Red(actS)
	}
	mark := "  "
	if it.changed() {
		mark = m.accent().Render("+ ")
	}
	// No cursor: the selection's reverse bar marks the row.
	left := fmt.Sprintf(" %s%s  %s %-10s %s", mark, dim.Render(fmt.Sprintf("%2s", num)), actS, kind, rest)
	var right string
	s, shadowed := m.shadow[i]
	switch {
	case it.Err != "":
		right = ui.Red("invalid")
	case it.Off:
		right = "off"
	case shadowed:
		right = ui.Yellow(fmt.Sprintf("shadowed by %d", s.By.Num))
	case it.Note != "":
		right = dim.Render("# " + it.Note)
	}
	if it.Note != "" && (it.Off || it.Err != "") {
		right += dim.Render("  # " + it.Note)
	}
	line := pad(left, 44) + right
	if it.Off {
		line = dim.Render(ansiStrip(line))
	}
	return m.row(line, w, sel)
}

func (m Model) blockLine(i, w int, sel bool) string {
	shown := m.shownBlocks()
	t := shown[i]
	_, kind, _ := cols(t.Allow)
	// The columns: the target, its group (a tag, if any has one), the
	// kind; the count and when at the right.
	tw, gw := 0, 0
	for _, o := range shown {
		tw = max(tw, len([]rune(o.Target)))
		gw = max(gw, len([]rune(o.Group)))
	}
	if gw > 0 {
		gw += 2
	}
	lw := max(40, w-12)
	tw = max(12, min(tw, lw-4-gw-11))
	tgt := t.Target
	if len([]rune(tgt)) > tw {
		tgt = string([]rune(tgt)[:tw-1]) + "…"
	}
	left := "  " + pad(tgt, tw+2)
	if gw > 0 {
		left += m.accent().Render(fmt.Sprintf("%-*s", gw, t.Group))
	}
	left += kind
	d := m.cfg.Now().Sub(t.Last)
	right := dim.Render(fmt.Sprintf("%3d×  %s", t.Count, ago(d)))
	if d < 2*time.Second {
		right = m.accent().Render(fmt.Sprintf("%3d×  now", t.Count))
	}
	return m.row(pad(left, lw)+right, w, sel)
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

// row is s cut (ending in "…") or filled to w columns; the cursor's row
// plain in reverse video, readable on every theme.
func (m Model) row(s string, w int, sel bool) string {
	if lipgloss.Width(s) > w {
		s = ansi.Truncate(s, w, "…")
	}
	s = lipgloss.NewStyle().MaxWidth(w).Render(pad(s, w))
	if sel {
		return rev.Render(ansiStrip(s))
	}
	return s
}

// list is pane p in at most rows lines, scrolled so the cursor shows,
// and where it stands (for the scrollbar).
func (m *Model) list(p Pane, w, rows int) ([]string, scrolled) {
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
		return []string{dim.Render(empty)}, scrolled{}
	}
	c := m.cur[p]
	m.top[p] = scroll(c, m.top[p], len(vis), rows)
	var out []string
	shown := 0
	for k := m.top[p]; k < len(vis) && len(out) < rows; k++ {
		sel := k == c && m.focus == p
		switch {
		case p == RulesPane && m.editing && vis[k] == m.editAt:
			out = append(out, m.editLines(w)...)
		case p == RulesPane:
			out = append(out, m.ruleLine(vis[k], w, sel))
		case isAskRow(vis[k]):
			out = append(out, m.askLine(vis[k], w, sel))
		default:
			out = append(out, m.blockLine(vis[k], w, sel))
		}
		if len(out) <= rows {
			shown++
		}
	}
	return out, scrolled{n: len(vis), top: m.top[p], shown: max(1, shown)}
}

// editLines are the row being edited, aligned in the columns, the
// rest of the pick grey after the cursor, and up to 6 candidates under
// the word.
func (m *Model) editLines(w int) []string {
	return m.editLinesWith(w, 7, []int{5, 10}, m.suggestions)
}

// withCursor is s with the character at byte at in style cur (a space
// after the end if at is there).
func withCursor(s string, at int, cur lipgloss.Style) string {
	if at >= len(s) {
		return s + cur.Render(" ")
	}
	_, n := utf8.DecodeRuneInString(s[at:])
	return s[:at] + cur.Render(s[at:at+n]) + s[at+n:]
}

// editLinesWith are editLines of a line whose text starts lead columns
// in, its words in columns widths wide, with the candidates of sf.
func (m *Model) editLinesWith(w, lead int, widths []int, sf func() (string, []sugg)) []string {
	m.edit.Width = w - 8
	col := ui.Key("›") // the CLI form's cursor
	tok, items := sf()
	v := m.edit.Value()
	pos := cursorAt(m.edit)
	disp, dpos := aligned(v, pos, widths)
	ghost := ""
	if len(items) > 0 && pos == len(v) {
		// The rest of the pick, if it starts with tok (as typed: case
		// folding may change a rune's length, as K, the kelvin sign).
		if c := items[min(m.sugSel, len(items)-1)]; c.text != newGroup && len(tok) <= len(c.text) && strings.EqualFold(c.text[:len(tok)], tok) {
			ghost = c.text[len(tok):]
		}
	}
	cur := lipgloss.NewStyle().Reverse(true)
	var view string
	if ghost != "" {
		_, n := utf8.DecodeRuneInString(ghost)
		view = disp + cur.Faint(true).Render(ghost[:n]) + dim.Render(ghost[n:])
	} else {
		view = withCursor(disp, dpos, cur)
	}
	out := []string{lipgloss.NewStyle().MaxWidth(w).Render(pad(col+strings.Repeat(" ", lead-1)+view, w))}
	indent := lead + ansi.StringWidth(disp[:min(dpos, len(disp))]) - ansi.StringWidth(tok)
	return append(out, m.dropdown(items, max(0, indent-1), w)...)
}

// dropdown are the candidates items under the word, lead columns in,
// in a list w columns wide at most: up to 6, scrolled so the pick
// shows, with a scrollbar at its right edge when there are more.
func (m *Model) dropdown(items []sugg, lead, w int) []string {
	const show = dropRows
	if len(items) == 0 {
		return nil
	}
	// One width for all, the widest candidate's: the bar stays in place.
	dw := 0
	for _, c := range items {
		dw = max(dw, 1+lipgloss.Width(pad(c.text, 22))+lipgloss.Width(c.desc)+1)
	}
	sel := min(m.sugSel, len(items)-1)
	off := max(0, sel-show+1)
	n := min(show, len(items))
	sb := scrolled{n: len(items), top: off, shown: n}
	_, _, scrolls := sb.thumb(n)
	room := 0
	if scrolls {
		room = 1 // the bar's column
	}
	// Under the word; to the left only as far as a candidate's name
	// and some of what it is need.
	lead = max(0, min(lead, w-room-36))
	dw = min(dw, w-lead-room)
	bars := bar(sb, n, dim, bold)
	fit := lipgloss.NewStyle().MaxWidth(dw)
	var out []string
	for k := range n {
		c := items[off+k]
		line := fit.Render(pad(" "+pad(c.text, 22)+dim.Render(c.desc), dw))
		if off+k == sel {
			line = rev.Render(ansiStrip(fit.Render(pad(" "+pad(c.text, 22)+c.desc, dw))))
		}
		line = strings.Repeat(" ", lead) + line
		if bars != nil {
			line += bars[k]
		}
		out = append(out, lipgloss.NewStyle().MaxWidth(w).Render(pad(line, w)))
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
	k, text := m.paneHint()
	if k == noHint && !m.cfg.Global && m.cfg.Mode != "" && m.cfg.Mode != "filtered" {
		// The mode is setup's: the rules wait for filtered.
		return infoHint, "network " + m.cfg.Mode + ": the rules apply only in filtered (vmchamp setup network=filtered)"
	}
	return k, text
}

// paneHint is hint's for what has the focus.
func (m Model) paneHint() (hintKind, string) {
	if m.errText != "" {
		return errHint, m.errText
	}
	if m.warnText != "" {
		return warnHint, m.warnText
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
		if a := m.askOf(m.at(BlockedPane)); a != nil {
			return warnHint, m.askHint(a)
		}
		if i := m.at(BlockedPane); i >= 0 {
			if t := m.shownBlocks()[i]; t.GroupAllow != "" {
				n := ""
				if c := m.groupCount(t.Group); c != "" {
					n = " (" + c + ")"
				}
				return infoHint, fmt.Sprintf("part of %s: Enter allows the group%s, or only this one", t.Group, n)
			}
		}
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

// hintLine is the hint, cut to w columns: info faint, a warning and an
// error with the CLI's tags (warning:, error:).
func (m Model) hintLine(w int) string {
	k, text := m.hint()
	cut := lipgloss.NewStyle().MaxWidth(w)
	switch k {
	case noHint:
		return ""
	case infoHint:
		return dim.Render(cut.Render(text))
	case warnHint:
		return cut.Render(ui.Tag(ui.KindWarning) + " " + text)
	}
	return cut.Render(ui.Tag(ui.KindError) + " " + text)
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
		if it.active() {
			n++
		}
	}
	h := ui.Bold(m.cfg.Name) + dim.Render(" · ") + m.accent().Render(m.cfg.Mode)
	if m.cfg.After != "" {
		h += dim.Render(" (until stop, then ") + accentStyle(m.cfg.After).Render(m.cfg.After) + dim.Render(")")
	}
	h += dim.Render(fmt.Sprintf(" · %d %s", n, map[bool]string{true: "rule", false: "rules"}[n == 1]))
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
		parts = append(parts, ui.Red(fmt.Sprintf("−%d", g)))
	}
	if len(parts) == 0 && moved {
		parts = append(parts, m.accent().Render("~order"))
	}
	return strings.Join(parts, " ")
}

// minWidth is the least width the view draws its boxes in.
const minWidth = 40

// View is the whole terminal.
func (m Model) View() string {
	if m.w == 0 {
		return ""
	}
	w := m.w
	help := m.helpLine(w)
	below, H := boxesHeight(help, m.h)
	if m.w < minWidth {
		// The height needed at the least width: the keys wrap there.
		below, _ = boxesHeight(m.helpLine(minWidth), m.h)
	}
	if need := 1 + 5 + below; (m.w < minWidth || m.h < need) && m.dialog() == "" {
		// The boxes would break and the header scroll away.
		return dim.MaxWidth(m.w).Render(fmt.Sprintf("too small · at least %d×%d · q quits", minWidth, need))
	}
	box := func(title, tab string, p Pane, bw, bh int) string {
		return m.frame(title, tab, m.focus == p, bw, bh, func(w, rows int) ([]string, scrolled) { return (&m).list(p, w, rows) })
	}
	var boxes string
	switch {
	case m.gview.on:
		boxes = m.frame(m.groupsTitle(), "", true, w, H, (&m).groupsLines)
	default:
		boxes = m.rulesBoxes(box, w, H)
	}
	v := m.finish(boxes, help, w)
	if q := m.dialog(); q != "" {
		return overlay(v, q, m.w, m.h)
	}
	return v
}

// dialog is the question asked now, framed, "" if none: a popup over
// the view.
func (m Model) dialog() string {
	k := func(key, what string) string { return ui.Key(key) + " " + what }
	switch {
	case m.conflict:
		return dialogS().Render(bold.Render(m.conflictWhat+" changed on disk.") + "\n\n" +
			strings.Join([]string{k("y", "overwrite"), k("r", "reload, drop mine"), k("Esc", "back")}, "   "))
	case m.confirm || m.gview.save:
		keys := []string{k("y", "save"), k("n", "discard"), k("Esc", "back")}
		if m.gview.save {
			keys = []string{k("y", "save"), k("Esc", "back")}
		}
		notes := ""
		for _, l := range m.globalNote() {
			notes += "\n" + ui.Yellow(l)
		}
		return dialogS().Render(bold.Render("Save the changes?") + "  " + m.counts() + notes + "\n\n" + strings.Join(keys, "   "))
	case m.clearing > 0:
		return dialogS().Render(bold.Render(fmt.Sprintf("Clear the record of %d %s?", m.clearing, map[bool]string{true: "block", false: "blocks"}[m.clearing == 1])) +
			"\n" + dim.Render("what the machine was refused; the rules stay") + "\n\n" +
			strings.Join([]string{k("y", "clear"), k("n", "keep")}, "   "))
	case m.choice.on:
		return m.choiceDialog()
	case m.achoice.on:
		return m.askDialog()
	case m.all.on:
		return m.allDialog()
	case m.gview.wide != nil:
		return m.wideDialog()
	}
	return ""
}

// frame is a box bw wide and bh high, borders included, titled title
// (beside it tab, the name of the pane not shown, faint), around the
// lines of list: focused in the mode's colour, else faint (drawn here:
// lipgloss only colours a border). A list that scrolls has its
// scrollbar on the right border: the border the track, the thumb a
// heavy line.
func (m Model) frame(title, tab string, focused bool, bw, bh int, list func(w, rows int) ([]string, scrolled)) string {
	bs, ts := dim, dim
	if focused {
		bs, ts = m.accent(), m.accent().Bold(true)
	}
	inner, rows := bw-2, bh-2
	head := bs.Render("╭─") + " " + ts.Render(title) + " "
	if tab != "" {
		head += bs.Render("─") + " " + dim.Render(tab) + " "
	}
	head += bs.Render(strings.Repeat("─", max(0, bw-lipgloss.Width(head)-1)) + "╮")
	out := []string{head}
	ls, sb := list(inner, rows)
	lines := strings.Split(strings.Join(ls, "\n"), "\n")
	right := bar(sb, rows, bs, ts)
	cut := lipgloss.NewStyle().MaxWidth(inner)
	side := bs.Render(trackRune)
	for r := range rows {
		l := ""
		if r < len(lines) {
			l = cut.Render(lines[r])
		}
		rs := side
		if right != nil {
			rs = right[r]
		}
		out = append(out, side+l+strings.Repeat(" ", max(0, inner-lipgloss.Width(l)))+rs)
	}
	out = append(out, bs.Render("╰"+strings.Repeat("─", max(0, inner))+"╯"))
	return strings.Join(out, "\n")
}

// rulesBoxes are the rules and the blocked panes, laid out.
func (m Model) rulesBoxes(box func(title, tab string, p Pane, bw, bh int) string, w, H int) string {
	switch m.layout() {
	case "side":
		lw := w * 11 / 20
		return lipgloss.JoinHorizontal(lipgloss.Top, box("rules", "", RulesPane, lw, H), box("blocked", "", BlockedPane, w-lw, H))
	case "stacked":
		rh := max(3, H*3/5)
		return box("rules", "", RulesPane, w, rh) + "\n" + box("blocked", "", BlockedPane, w, H-rh)
	}
	// tabs: one pane, the other's name beside it
	on, off := "rules", "blocked"
	if m.focus == BlockedPane {
		on, off = off, on
	}
	return box(on, off, m.focus, w, H)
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
	if lipgloss.Height(help) < 2 {
		help += "\n"
	}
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

// helpLine are the keys of what shows now, all of them, the most
// important first, in rows w columns wide (two at 80 columns).
func (m Model) helpLine(w int) string {
	return keyRows(m.keys(), w)
}

// keys are the keys of what shows now, the most important first.
func (m Model) keys() []string {
	if m.gview.on {
		return m.groupsKeys()
	}
	k := keyHelp
	switch {
	case m.editing:
		return []string{k("Tab", "complete"), k("↑↓", "pick"), k("Enter", "take"), k("Esc", "cancel"), k("PgUp/PgDn", "page")}
	case m.typing:
		return []string{k("Enter", "done"), k("Esc", "clear")}
	}
	var own []string
	other := "blocked"
	if m.focus == RulesPane {
		own = []string{k("e", "edit"), k("a", "add"), k("d", "delete"), k("t", "on/off"), k("Shift+↑↓", "move")}
	} else {
		own = []string{k("Enter", "allow"), k("x", "clear")}
		if isAskRow(m.at(BlockedPane)) {
			own = []string{k("Enter", "decide"), k("d", "deny"), k("A", "allow all asked"), k("x", "clear")}
		}
		other = "rules"
	}
	// No / find: the search line under the boxes says it.
	return slices.Concat(own, []string{k("Ctrl+S", "save"), k("@", "groups"),
		k("Tab", other), k("L", "layout"), k("q/Esc", "quit"), k("↑↓", "select"), k("PgUp/PgDn", "page"), k("Home/End", "top/end")})
}

// keyHelp is a key of the help line, bold cyan (as the CLI's), and
// what it does, faint.
func keyHelp(key, what string) string { return ui.Key(key) + " " + dim.Render(what) }
