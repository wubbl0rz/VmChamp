package filtertui

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/wubbl0rz/VmChamp/internal/asks"
	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Pane is one of the two lists.
type Pane int

const (
	RulesPane Pane = iota
	BlockedPane
)

// Env is what the view reads and writes: the project's files and its
// machine's record of blocks.
type Env interface {
	// ReadRules is the rules file, nil if there is none.
	ReadRules() ([]byte, error)
	// WriteRules replaces the rules file at once (as filter add does).
	WriteRules([]byte) error
	// Blocks are the targets refused that no rule allows by now, with
	// the rule that would allow each.
	Blocks() []blocks.Target
	// ReadGlobal is the global groups file, nil if there is none.
	ReadGlobal() ([]byte, error)
	// WriteGlobal replaces the global groups file at once.
	WriteGlobal([]byte) error
	// GroupUsers are, for each of the groups names (with @), the
	// projects whose rules files (as saved) use it.
	GroupUsers(names []string) map[string][]string
	// Asks are the machine's open asks for rules (askrule), oldest
	// first.
	Asks() []asks.Ask
	// DecideAsk records the user's answer to the open ask of rule asked
	// at asked.
	DecideAsk(rule string, asked time.Time, allow, untilStop bool) error
	// Recorded is how many targets the record of blocks holds, those
	// allowed by now included.
	Recorded() int
	// ClearBlocks empties the record of blocks (x, after a question).
	ClearBlocks() error
}

// Config is what the view shows besides the files.
type Config struct {
	Name string // the project
	Mode string // its network mode in force
	// After is the machine's own mode while Mode is a switch until it
	// stops (vmchamp setup network=all-until-stop); "" otherwise.
	After    string
	Running  bool   // its machine runs: blocks come in live
	Template string // what a new rules file starts as
	// Fixed are the levels of groups shown only: vmchamp's and the
	// features' (the global groups come from Env, staged here).
	Fixed      []egress.GroupSource
	GlobalHead string         // what a new global groups file starts as
	LAN        []netip.Prefix // what @lan holds now
	Focus      Pane           // the pane to start in
	Groups     bool           // start on the groups (filter groups)
	// Global: the groups alone (filter groups): the global, the
	// features' and vmchamp's groups, no rules.
	Global bool
	Now    func() time.Time
}

// BlocksChanged tells the model that the record of blocks changed.
type BlocksChanged struct{}

type tickMsg time.Time

// Model is the view's state.
type Model struct {
	cfg Config
	env Env

	disk  []byte // the rules file as read; nil: none
	base  []byte // disk, else the template
	read  []Item // the rows as read
	items []Item // the rows now (staged)
	blks  []blocks.Target

	gdisk      []byte              // the global groups file as read; nil: none
	gbase      []byte              // gdisk, else its head
	groupsRead []GroupRow          // the own groups as read
	groups     []GroupRow          // the own groups now (staged)
	fixed      []GroupRow          // vmchamp's and the features'
	users      map[string][]string // the projects using each global group (saved)
	srcs       []egress.GroupSource
	gview      groupsState

	// Of the staged rules: rs parsed, num the rule number of each row (0:
	// none), shadow and shared what to warn of a row.
	rs     *egress.Rules
	num    []int
	shadow map[int]egress.Shadow
	shared map[int]egress.SharedHost

	focus  Pane
	cur    [2]int
	top    [2]int
	search textinput.Model
	typing bool
	w, h   int
	lay    string // "" auto, else side, stacked or tabs (L)

	flash    string
	flashAt  time.Time
	errText  string // a save that failed
	warnText string // why a key did nothing, until the next key
	// movedAt: when the row under the blocked pane's cursor last changed
	// by itself (follow); Enter there waits enterGuard after it.
	movedAt time.Time

	choice choiceState // allow a blocked host's group or only it (Enter)

	asks    []asks.Ask  // the machine's open asks
	answers []askAnswer // the staged answers to them
	achoice askChoice   // an ask's choice (Enter on it)
	all     allChoice   // allow all asked (A)

	editing bool
	adding  bool
	editAt  int
	edit    textinput.Model
	editErr string
	sugSel  int

	confirm      bool   // the question on quit with changes
	clearing     int    // the question on x: clear the record of this many blocks
	conflict     bool   // the question on save when the file changed meanwhile
	conflictWhat string // which file: "The rules file"
	quitAfter    bool   // save from the quit question: quit after
	done         bool   // it quit
}

func (m Model) bye() (tea.Model, tea.Cmd) {
	m.done = true
	return m, tea.Quit
}

// New is the view of the files of env, read now.
func New(cfg Config, env Env) (Model, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	ti := textinput.New()
	ti.Prompt = "/ "
	ti.Placeholder = "find"
	m := Model{cfg: cfg, env: env, focus: cfg.Focus, search: ti}
	m.gview.on = cfg.Groups || cfg.Global
	m.search.PromptStyle = accentStyle(cfg.Mode)
	if err := m.reload(); err != nil {
		return Model{}, err
	}
	return m, nil
}

// reload reads the files anew; staged changes go.
func (m *Model) reload() error {
	b, err := m.env.ReadRules()
	if err != nil {
		return err
	}
	m.disk, m.base = b, b
	if b == nil {
		m.base = []byte(m.cfg.Template)
	}
	g, err := m.env.ReadGlobal()
	if err != nil {
		return err
	}
	m.gdisk, m.gbase = g, g
	if g == nil {
		m.gbase = []byte(m.cfg.GlobalHead)
	}
	m.groupsRead = readGroups(m.gbase, egress.OriginGlobal)
	m.groups = slices.Clone(m.groupsRead)
	m.fixed = fixedGroups(m.cfg.Fixed)
	var names []string
	for _, g := range m.groupsRead {
		if g.own() {
			names = append(names, g.Name)
		}
	}
	m.users = m.env.GroupUsers(names)
	m.gview.open, m.gview.armed = gkey{}, gkey{}
	m.srcs = m.sources()
	m.read = load(m.base, m.srcs)
	m.items = slices.Clone(m.read)
	m.analyze()
	m.blks = m.env.Blocks()
	m.answers = nil
	m.refreshAsk()
	m.clamp()
	return nil
}

// analyze parses the staged rules: numbers, rules that never match,
// shared hosts.
func (m *Model) analyze() {
	m.srcs = m.sources()
	rs, _ := egress.Parse(m.stagedRules(), m.srcs)
	m.rs = rs
	m.num = make([]int, len(m.items))
	byNum := map[int]int{}
	n := 0
	for i, it := range m.items {
		if it.active() {
			n++
			m.num[i] = n
			byNum[n] = i
		}
	}
	m.shadow, m.shared = map[int]egress.Shadow{}, map[int]egress.SharedHost{}
	for _, s := range rs.Shadowed() {
		if i, ok := byNum[s.Rule.Num]; ok {
			m.shadow[i] = s
		}
	}
	for _, s := range rs.SharedHosts() {
		if i, ok := byNum[s.Rule.Num]; ok {
			m.shared[i] = s
		}
	}
}

// changes: rows new or changed, rows gone, and whether the order of the
// rows kept changed.
func (m Model) changes() (changed, gone int, moved bool) {
	have := map[int]bool{}
	var order []int
	for _, it := range m.items {
		if it.orig >= 0 {
			have[it.orig] = true
			order = append(order, it.orig)
		}
		if it.changed() {
			changed++
		}
	}
	for _, it := range m.read {
		if !have[it.orig] {
			gone++
		}
	}
	gc, gg := m.groupChanges()
	changed += m.denials() // an allow's rule counts already
	return changed + gc, gone + gg, !slices.IsSorted(order)
}

// Dirty tells whether there are changes not saved.
func (m Model) Dirty() bool {
	c, g, mv := m.changes()
	return c+g > 0 || mv
}

// save writes the staged changes; force: also if the file changed on
// disk since it was read. False: not saved (a question, or an error).
func (m *Model) save(force bool) bool {
	cur, err := m.env.ReadRules()
	if err != nil {
		m.errText = err.Error()
		return false
	}
	gcur, err := m.env.ReadGlobal()
	if err != nil {
		m.errText = err.Error()
		return false
	}
	rules, glob := m.stagedRules(), m.stagedGlobal()
	rulesCh, globCh := !m.cfg.Global && !bytes.Equal(rules, m.base), !bytes.Equal(glob, m.gbase)
	if !force {
		switch {
		case rulesCh && !bytes.Equal(cur, m.disk):
			m.conflict, m.conflictWhat = true, "The rules file"
			return false
		case globCh && !bytes.Equal(gcur, m.gdisk):
			m.conflict, m.conflictWhat = true, "The global groups file"
			return false
		}
	}
	if globCh {
		if err := m.env.WriteGlobal(glob); err != nil {
			m.errText = err.Error()
			return false
		}
	}
	if rulesCh {
		if err := m.env.WriteRules(rules); err != nil {
			m.errText = err.Error()
			return false
		}
	}
	if err := m.saveAnswer(); err != nil {
		m.errText = err.Error()
		return false
	}
	open := m.gview.open
	if err := m.reload(); err != nil {
		m.errText = err.Error()
		return false
	}
	if m.ownIndex(open) >= 0 {
		m.gview.open = open
	}
	m.say("saved")
	return true
}

func (m *Model) say(s string) { m.flash, m.flashAt, m.errText = s, m.cfg.Now(), "" }

// Init starts the clock (ages, fresh blocks).
func (m Model) Init() tea.Cmd { return tick() }

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// Update is the model after msg.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil
	case tickMsg:
		id := m.blockedID()
		m.refreshAsk()
		m.follow(id)
		return m, tick()
	case BlocksChanged:
		id := m.blockedID()
		m.blks = m.env.Blocks()
		m.follow(id)
		return m, nil
	case tea.KeyMsg:
		id, typing := m.blockedID(), m.typing
		mm, cmd := m.keyMsg(msg)
		if n, ok := mm.(Model); ok && !typing && !n.typing && !navKey(msg.String()) {
			n.follow(id)
			mm = n
		}
		return mm, cmd
	}
	return m, nil
}

// keyMsg is the model after the key msg.
func (m Model) keyMsg(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.errText, m.warnText = "", ""
	switch {
	case m.conflict:
		return m.conflictKey(msg.String())
	case m.confirm:
		return m.confirmKey(msg.String())
	case m.clearing > 0:
		return m.clearKey(msg.String())
	case m.choice.on:
		return m.choiceKey(msg.String())
	case m.achoice.on:
		return m.askKey(msg.String())
	case m.all.on:
		return m.allKey(msg.String())
	case m.gview.wide != nil:
		return m.wideKey(msg.String())
	case m.gview.save:
		return m.saveAskKey(msg.String())
	case m.gview.naming:
		return m.nameKey(msg)
	case m.gview.editing:
		return m.entryKey(msg)
	case m.editing:
		return m.editKey(msg)
	case m.typing:
		return m.searchKey(msg)
	case m.gview.on:
		return m.groupsKey(msg.String())
	}
	return m.key(msg.String())
}

func (m Model) conflictKey(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "y":
		m.conflict = false
		if m.save(true) && m.quitAfter {
			return m.bye()
		}
	case "r":
		m.conflict, m.quitAfter = false, false
		if err := m.reload(); err != nil {
			m.errText = err.Error()
		} else {
			m.say("reloaded")
		}
	case "esc", "n", "q":
		m.conflict, m.quitAfter = false, false
	}
	return m, nil
}

func (m Model) confirmKey(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "y", "ctrl+s", "enter":
		m.confirm = false
		if m.save(false) {
			return m.bye()
		}
		m.quitAfter = m.conflict
	case "n", "d", "ctrl+c":
		return m.bye()
	case "esc", "c", "q":
		m.confirm = false
	}
	return m, nil
}

// clearKey answers the question on x: y clears the record at once (it
// is not staged: only a record of what was refused).
func (m Model) clearKey(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "y", "enter":
		m.clearing = 0
		if err := m.env.ClearBlocks(); err != nil {
			m.errText = err.Error()
			break
		}
		m.blks = m.env.Blocks()
		m.clamp()
		m.say("cleared")
	case "n", "esc", "q", "ctrl+c":
		m.clearing = 0
	}
	return m, nil
}

func (m Model) quit() (tea.Model, tea.Cmd) {
	if m.Dirty() {
		m.confirm = true
		return m, nil
	}
	return m.bye()
}

func (m Model) searchKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.typing = false
		m.search.SetValue("")
		m.search.Blur()
	case "enter", "down", "up", "tab":
		m.typing = false
		m.search.Blur()
	default:
		var cmd tea.Cmd
		m.search, cmd = m.search.Update(msg)
		m.cur = [2]int{}
		m.gview.cur = 0
		m.clamp()
		m.clampGroups()
		return m, cmd
	}
	m.clamp()
	return m, nil
}

// at is the index of the row at the cursor of pane p (into items or
// shown blocks), -1 if none.
func (m Model) at(p Pane) int {
	vis := m.visible(p)
	if len(vis) == 0 {
		return -1
	}
	return vis[min(m.cur[p], len(vis)-1)]
}

func (m Model) key(k string) (tea.Model, tea.Cmd) {
	vis := m.visible(m.focus)
	c := &m.cur[m.focus]
	at := m.at(m.focus)
	rules := m.focus == RulesPane
	switch k {
	case "q", "ctrl+c":
		return m.quit()
	case "ctrl+s":
		return m.saveKey()
	case "@":
		name := ""
		if rules && at >= 0 {
			name = ruleGroup(m.items[at].Text)
		}
		m.jumpTo(name)
		m.clampGroups()
		return m, nil
	case "esc":
		if m.search.Value() != "" {
			m.search.SetValue("")
		} else {
			return m.quit()
		}
	case "/":
		m.typing = true
		return m, m.search.Focus()
	case "L":
		order := []string{"", "side", "stacked", "tabs"}
		m.lay = order[(slices.Index(order, m.lay)+1)%len(order)]
		name := m.lay
		if name == "" {
			name = "auto"
		}
		m.say("layout " + name)
	case "tab", "shift+tab":
		m.focus = 1 - m.focus
	case "up":
		*c = max(0, *c-1)
	case "down":
		*c = min(len(vis)-1, *c+1)
	case "pgup", "pgdown":
		*c = paged(k, *c, m.page(m.focus), len(vis))
	case "home":
		*c = 0
	case "end":
		*c = max(0, len(vis)-1)
	case "e", "enter":
		switch {
		case !rules && k == "enter" && m.cfg.Now().Sub(m.movedAt) < enterGuard:
			m.warnText = "the row under the cursor just changed: look again, then Enter"
		case !rules && k == "enter" && isAskRow(at):
			a := m.askOf(at)
			m.achoice = askChoice{on: true, rule: a.Rule, asked: a.Asked}
		case !rules && k == "enter" && at >= 0 && m.shownBlocks()[at].GroupAllow != "":
			m.choice = choiceState{on: true, t: m.shownBlocks()[at]}
		case !rules && k == "enter" && at >= 0:
			m.allow(at)
		case rules && at >= 0:
			return m, m.startEdit(at, false)
		}
	case "a":
		if !rules {
			break
		}
		i := at + 1
		m.items = slices.Insert(m.items, i, Item{orig: -1})
		m.analyze()
		m.search.SetValue("")
		m.focus = RulesPane
		m.cur[RulesPane] = i
		return m, m.startEdit(i, true)
	case "A":
		if !rules {
			m.openAll()
		}
	case "x":
		if rules {
			break
		}
		if m.clearing = m.env.Recorded(); m.clearing == 0 {
			m.say("nothing recorded")
		}
	case "d", "delete":
		if !rules && isAskRow(at) {
			m.answerAsk(*m.askOf(at), false, false)
			break
		}
		if !rules || at < 0 {
			break
		}
		m.items = slices.Delete(m.items, at, at+1)
		m.analyze()
		m.say("deleted")
	case "t":
		switch {
		case !rules || at < 0:
		case m.items[at].Err != "":
			m.say("fix the rule first (e)")
		default:
			m.items[at].Off = !m.items[at].Off
			m.analyze()
			m.say(map[bool]string{true: "off", false: "on"}[m.items[at].Off])
		}
	case "shift+up", "shift+down":
		d := map[string]int{"shift+up": -1, "shift+down": 1}[k]
		j := at + d
		if !rules || at < 0 || m.search.Value() != "" || j < 0 || j >= len(m.items) {
			break
		}
		m.items[at], m.items[j] = m.items[j], m.items[at]
		*c += d
		m.analyze()
	}
	m.clamp()
	return m, nil
}

// allow stages the rule of the shown block i: above the rule that
// denied it, else last.
func (m *Model) allow(i int) {
	t := m.shownBlocks()[i]
	m.allowRule(t, t.Allow)
}

// allowRule stages rule, to allow block t: above the rule that denied
// t, else last.
func (m *Model) allowRule(t blocks.Target, rule string) {
	if m.hasOn(rule) >= 0 {
		m.say("already there")
		return
	}
	r, err := m.rs.ParseLine(rule)
	if err != nil {
		m.errText = err.Error()
		return
	}
	pos := len(m.items)
	if t.RuleText != "" {
		if j := slices.IndexFunc(m.items, func(it Item) bool { return it.active() && it.Text == t.RuleText }); j >= 0 {
			pos = j
		}
	}
	// The rule there but off (a suggestion of the template): on, where
	// it is if that is above the rule that denied t, else moved there.
	if j := m.has(r.Text, -1); j >= 0 {
		it := m.items[j]
		it.Off = false
		if j < pos {
			m.items[j] = it
		} else {
			m.items = slices.Insert(slices.Delete(m.items, j, j+1), pos, it)
		}
		m.analyze()
		m.say("on: " + r.Text)
		return
	}
	m.items = slices.Insert(m.items, pos, Item{Text: r.Text, orig: -1})
	m.analyze()
	m.say("added: " + r.Text)
}

// has is the row of the file (not skip) with the rule text, on or off;
// -1 if none.
func (m Model) has(text string, skip int) int {
	for i, it := range m.items {
		if i != skip && it.Text == text {
			return i
		}
	}
	return -1
}

// hasOn is the row with the rule text that is on (not off), -1 if none:
// a rule staged or in the file, not a suggestion left off.
func (m Model) hasOn(text string) int {
	for i, it := range m.items {
		if !it.Off && it.Text == text {
			return i
		}
	}
	return -1
}

// enterGuard is how long Enter in the blocked pane does nothing after
// the row under the cursor changed by itself (the machine's blocks and
// asks come in; it controls their order).
const enterGuard = time.Second

// blockedID is the row at the blocked pane's cursor, whatever its
// place: the ask's rule, a block's target and rule; "" if none.
func (m Model) blockedID() string {
	return m.blockedIDAt(m.at(BlockedPane))
}

// blockedIDAt is blockedID of the shown row i (askRow, or into
// shownBlocks).
func (m Model) blockedIDAt(i int) string {
	switch {
	case m.askOf(i) != nil:
		a := m.askOf(i)
		return "ask " + a.Rule + " " + a.Asked.String()
	case i >= 0:
		t := m.shownBlocks()[i]
		return "block " + t.Target + " " + t.Allow
	}
	return ""
}

// follow keeps the blocked pane's cursor on the row id after the rows
// changed under it: if that row is gone and another one is at the
// cursor now, Enter waits enterGuard (the user did not see it).
func (m *Model) follow(id string) {
	m.clamp()
	if id == "" {
		if m.blockedID() != "" {
			m.movedAt = m.cfg.Now()
		}
		return
	}
	for k, i := range m.visible(BlockedPane) {
		if m.blockedIDAt(i) == id {
			m.cur[BlockedPane] = k
			return
		}
	}
	if m.blockedID() != "" {
		m.movedAt = m.cfg.Now()
	}
}

// navKey tells whether k moves a cursor (the user picks another row).
func navKey(k string) bool {
	switch k {
	case "up", "down", "pgup", "pgdown", "home", "end":
		return true
	}
	return false
}

// clamp keeps the cursors on rows.
func (m *Model) clamp() {
	for p := range 2 {
		n := len(m.visible(Pane(p)))
		m.cur[p] = max(0, min(m.cur[p], n-1))
	}
}

// shownBlocks are the blocks to offer: with a rule that would allow
// them, not allowed by now, not staged already (nor their group's; a
// rule there but off does not count); newest first, those of a group
// together.
func (m Model) shownBlocks() []blocks.Target {
	var out []blocks.Target
	for _, t := range m.blks {
		if t.Allow == "" || t.AllowedNow() || m.hasOn(t.Allow) >= 0 || t.GroupAllow != "" && m.hasOn(t.GroupAllow) >= 0 {
			continue
		}
		out = append(out, t)
	}
	slices.SortStableFunc(out, func(a, b blocks.Target) int { return b.Last.Compare(a.Last) })
	return blocks.Together(out)
}

// visible are the indexes of the rows of p the search keeps.
func (m Model) visible(p Pane) []int {
	q := strings.ToLower(m.search.Value())
	var out []int
	if p == RulesPane {
		for i, it := range m.items {
			if m.editing && i == m.editAt || fuzzy(strings.ToLower(it.Text+" "+it.Note), q) {
				out = append(out, i)
			}
		}
		return out
	}
	for k, a := range m.shownAsks() {
		if fuzzy(strings.ToLower(a.Rule), q) {
			out = append(out, askRow(k))
		}
	}
	for i, t := range m.shownBlocks() {
		if fuzzy(strings.ToLower(t.Target+" "+t.Allow), q) {
			out = append(out, i)
		}
	}
	return out
}

// fuzzy tells whether q's letters are in s, in order.
func fuzzy(s, q string) bool {
	for _, c := range q {
		i := strings.IndexRune(s, c)
		if i < 0 {
			return false
		}
		s = s[i+len(string(c)):]
	}
	return true
}

// Run shows m on the terminal until it quits; each value on changed
// (the record of blocks changed) refreshes the blocks.
func Run(ctx context.Context, m Model, changed <-chan struct{}) error {
	// Detect the theme (it may query the terminal) before Bubble Tea
	// starts reading the terminal itself.
	ui.Light()
	keepAttributes(os.Getenv)
	var crash *Crash
	p := tea.NewProgram(guard{m, &crash}, tea.WithAltScreen(), tea.WithContext(ctx))
	go func() {
		for range changed {
			p.Send(BlocksChanged{})
		}
	}()
	_, err := p.Run()
	switch {
	case crash != nil:
		return crash
	case errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil:
		return nil // Bubble Tea wraps the context's error in it
	}
	return err
}
