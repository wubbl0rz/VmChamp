package filtertui

import (
	"bytes"
	"context"
	"io"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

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
	// Timed are the timed rules in force now.
	Timed() []egress.TimedRule
	// EndTimed ends the timed rules of these texts now.
	EndTimed(texts []string) error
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
}

// Config is what the view shows besides the files.
type Config struct {
	Name     string // the project
	Mode     string // its network mode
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
	// Modes are the network modes the machine can have (the backend's
	// on this host), for m; none: m says NoModes.
	Modes     []string
	ModeNotes map[string]string // what each mode reaches, short
	NoModes   string            // why m switches nothing here
	// SwitchMode switches the network mode as vmchamp network MODE does,
	// its lines to w (no spinner: the view stays); now the mode of the
	// settings after it ("" if unknown).
	SwitchMode func(mode string, w io.Writer) (now string, err error)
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

	pick   pickState   // the picker of the network mode (m)
	choice choiceState // allow a blocked host's group or only it (Enter)

	editing bool
	adding  bool
	editAt  int
	edit    textinput.Model
	editErr string
	sugSel  int

	confirm      bool   // the question on quit with changes
	conflict     bool   // the question on save when the file changed meanwhile
	conflictWhat string // which file: "The rules file"
	quitAfter    bool   // save from the quit question: quit after
	done         bool   // it quit
}

// bye quits.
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
	var ts []egress.TimedRule
	if !m.cfg.Global {
		ts = m.env.Timed()
	}
	m.read = load(m.base, m.srcs, ts)
	m.items = slices.Clone(m.read)
	m.analyze()
	m.blks = m.env.Blocks()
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
		if i, ok := byNum[s.Rule.Num]; ok && s.Rule.Timed == 0 {
			m.shared[i] = s
		}
	}
}

// changes: rows new or changed, rows gone, and whether the order of the
// rows kept changed.
func (m Model) changes() (changed, gone int, moved bool) {
	have := map[int]bool{}
	timed := map[string]bool{}
	var order []int
	for _, it := range m.items {
		switch {
		case it.Timed:
			timed[it.Text] = true
		case it.orig >= 0:
			have[it.orig] = true
			order = append(order, it.orig)
		}
		if !it.Timed && it.changed() {
			changed++
		}
	}
	for _, it := range m.read {
		if it.Timed && !timed[it.Text] || !it.Timed && !have[it.orig] {
			gone++
		}
	}
	gc, gg := m.groupChanges()
	return changed + gc, gone + gg, !slices.IsSorted(order)
}

// Dirty tells whether there are changes not saved.
func (m Model) Dirty() bool {
	c, g, mv := m.changes()
	return c+g > 0 || mv
}

// timedGone are the texts of the timed rules deleted.
func (m Model) timedGone() []string {
	var out []string
	for _, r := range m.read {
		if r.Timed && !slices.ContainsFunc(m.items, func(it Item) bool { return it.Timed && it.Text == r.Text }) {
			out = append(out, r.Text)
		}
	}
	return out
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
	if gone := m.timedGone(); len(gone) > 0 {
		if err := m.env.EndTimed(gone); err != nil {
			m.errText = err.Error()
			return false
		}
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

// Init starts the clock (time left, fresh blocks).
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
		m.expire()
		return m, tick()
	case BlocksChanged:
		m.blks = m.env.Blocks()
		m.clamp()
		return m, nil
	case modeSwitched:
		return m.switched(msg), nil
	case tea.KeyMsg:
		m.errText, m.warnText = "", ""
		switch {
		case m.conflict:
			return m.conflictKey(msg.String())
		case m.confirm:
			return m.confirmKey(msg.String())
		case m.pick.on:
			return m.pickKey(msg.String())
		case m.choice.on:
			return m.choiceKey(msg.String())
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
	return m, nil
}

// expire drops the timed rules that ended.
func (m *Model) expire() {
	now := m.cfg.Now()
	over := func(it Item) bool { return it.Timed && !it.Until.After(now) }
	if !slices.ContainsFunc(m.read, over) && !slices.ContainsFunc(m.items, over) {
		return
	}
	if m.editing {
		for i := range m.editAt {
			if over(m.items[i]) {
				m.editAt--
			}
		}
	}
	m.read = slices.DeleteFunc(m.read, over)
	m.items = slices.DeleteFunc(m.items, over)
	m.analyze()
	m.clamp()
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
	case "m":
		return m.modeKey()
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
		case !rules && k == "enter" && at >= 0 && m.shownBlocks()[at].GroupAllow != "":
			m.choice = choiceState{on: true, t: m.shownBlocks()[at]}
		case !rules && k == "enter" && at >= 0:
			m.allow(at)
		case rules && at >= 0 && m.items[at].Timed:
			m.say("timed: d ends it")
		case rules && at >= 0:
			return m, m.startEdit(at, false)
		}
	case "a":
		if !rules {
			break
		}
		i := at + 1
		for i < len(m.items) && m.items[i].Timed || i == 0 && len(m.items) > 0 && m.items[0].Timed {
			i++
		}
		m.items = slices.Insert(m.items, i, Item{orig: -1})
		m.analyze()
		m.search.SetValue("")
		m.focus = RulesPane
		m.cur[RulesPane] = i
		return m, m.startEdit(i, true)
	case "d", "delete":
		if !rules || at < 0 {
			break
		}
		m.items = slices.Delete(m.items, at, at+1)
		m.analyze()
		m.say("deleted")
	case "t":
		switch {
		case !rules || at < 0:
		case m.items[at].Timed:
			m.say("timed: d ends it")
		case m.items[at].Err != "":
			m.say("fix it first")
		default:
			m.items[at].Off = !m.items[at].Off
			m.analyze()
			m.say(map[bool]string{true: "off", false: "on"}[m.items[at].Off])
		}
	case "shift+up", "shift+down":
		d := map[string]int{"shift+up": -1, "shift+down": 1}[k]
		j := at + d
		if !rules || at < 0 || m.search.Value() != "" || j < 0 || j >= len(m.items) || m.items[at].Timed || m.items[j].Timed {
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
	if m.has(rule, -1) >= 0 {
		m.say("there already")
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
	m.items = slices.Insert(m.items, pos, Item{Text: r.Text, orig: -1})
	m.analyze()
	m.say("added")
}

// has is the row of the file (not skip) with the rule text, -1 if none.
func (m Model) has(text string, skip int) int {
	for i, it := range m.items {
		if i != skip && !it.Timed && it.Text == text {
			return i
		}
	}
	return -1
}

// clamp keeps the cursors on rows.
func (m *Model) clamp() {
	for p := range 2 {
		n := len(m.visible(Pane(p)))
		m.cur[p] = max(0, min(m.cur[p], n-1))
	}
}

// shownBlocks are the blocks to offer: with a rule that would allow
// them, not allowed by now, not staged already (nor their group's);
// newest first, those of a group together.
func (m Model) shownBlocks() []blocks.Target {
	var out []blocks.Target
	for _, t := range m.blks {
		if t.Allow == "" || t.AllowedNow() || m.has(t.Allow, -1) >= 0 || t.GroupAllow != "" && m.has(t.GroupAllow, -1) >= 0 {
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
	// The theme (it may ask the terminal) before the program reads the
	// terminal itself: the mode's colour and the name's.
	ui.Light()
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(ctx))
	go func() {
		for range changed {
			p.Send(BlocksChanged{})
		}
	}()
	_, err := p.Run()
	if err == tea.ErrProgramKilled && ctx.Err() != nil {
		return nil
	}
	return err
}
