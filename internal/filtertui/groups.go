package filtertui

// The groups of the view (@): every group the project's rules can use,
// by origin. The project's live in its rules file, the global ones in
// the global groups file, both as group blocks (group @x, its include
// lines, then its exclude lines); those are the user's own and can be
// changed here, staged as the rules are. vmchamp's and the features'
// are shown only (c copies one into an own group).

import (
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// Entry is a line of a group block: include or exclude, the entry,
// the comment after it.
type Entry struct {
	Word  string // include or exclude
	Value string // normalised (lower case)
	Note  string
}

// line is e as a line of a group block.
func (e Entry) line() string {
	s := "  " + e.Word + " " + e.Value
	if e.Note != "" {
		s += "  # " + e.Note
	}
	return s
}

// text is e as it is edited: "include 10.0.0.0/8  # note".
func (e Entry) text() string {
	s := e.Word + " " + e.Value
	if e.Note != "" {
		s += "  # " + e.Note
	}
	return s
}

// GroupRow is a row of the groups pane: an own group (the project's or
// a global one: its entries as written, staged) or one shown only (G as
// its source gives it).
type GroupRow struct {
	Name    string
	Origin  string // egress.OriginProject, OriginGlobal, a FeatureOrigin or OriginShipped
	Entries []Entry
	G       egress.Group // of a group shown only

	head  string           // own: its group line as written (keeps its comment)
	orig  []Entry          // own: as read
	raw   map[Entry]string // own: the lines of the entries as read
	isNew bool
}

// own tells whether g is the user's own, to change here.
func (g GroupRow) own() bool {
	return g.Origin == egress.OriginProject || g.Origin == egress.OriginGlobal
}

// global tells whether g is in the global groups file.
func (g GroupRow) global() bool { return g.Origin == egress.OriginGlobal }

// changed tells whether g is new or not as read.
func (g GroupRow) changed() bool { return g.own() && (g.isNew || !slices.Equal(g.Entries, g.orig)) }

// group is g as an egress.Group.
func (g GroupRow) group() egress.Group {
	if !g.own() {
		return g.G
	}
	eg := egress.Group{Name: g.Name, Origin: g.Origin}
	for _, e := range g.Entries {
		if e.Word == "exclude" {
			eg.Exclude = append(eg.Exclude, e.Value)
		} else {
			eg.Include = append(eg.Include, e.Value)
		}
	}
	return eg
}

// vmchamps tells whether g comes with vmchamp (one of the user's of its
// name hides it).
func (g GroupRow) vmchamps() bool { return !g.own() && g.G.Vmchamps() }

// words are the words of a line of a rules or groups file, lower case,
// without its comment; and the comment.
func words(l string) ([]string, string) {
	body, note, _ := strings.Cut(l, "#")
	return strings.Fields(strings.ToLower(body)), strings.TrimSpace(note)
}

// readGroups are the group blocks of a rules or groups file b, as own
// groups of origin. A block is its group line and the include and
// exclude lines right after it (a blank or comment line ends it, as
// egress reads it).
func readGroups(b []byte, origin string) []GroupRow {
	var out []GroupRow
	var cur *GroupRow
	for _, l := range splitLines(b) {
		f, note := words(l)
		if cur != nil && len(f) == 2 && (f[0] == "include" || f[0] == "exclude") {
			e := Entry{Word: f[0], Value: f[1], Note: note}
			cur.Entries = append(cur.Entries, e)
			cur.raw[e] = l
			continue
		}
		if cur != nil {
			out = append(out, *cur)
			cur = nil
		}
		if len(f) == 2 && f[0] == "group" && strings.HasPrefix(f[1], "@") {
			cur = &GroupRow{Name: f[1], Origin: origin, head: l, raw: map[Entry]string{}}
		}
	}
	if cur != nil {
		out = append(out, *cur)
	}
	for i := range out {
		out[i].orig = slices.Clone(out[i].Entries)
	}
	return out
}

// block finds the group name in lines: its group line and its last
// entry; at -1: none.
func block(lines []string, name string) (at, last int) {
	at, last = -1, -1
	for i, l := range lines {
		f, _ := words(l)
		if at < 0 {
			if len(f) == 2 && f[0] == "group" && f[1] == name {
				at, last = i, i
			}
			continue
		}
		if len(f) != 2 || f[0] != "include" && f[0] != "exclude" {
			break
		}
		last = i
	}
	return at, last
}

// blockLines are g's lines: its group line, includes, then excludes;
// those as read as they were written.
func blockLines(g GroupRow) []string {
	head := g.head
	if head == "" {
		head = "group " + g.Name
	}
	out := []string{head}
	for _, w := range []string{"include", "exclude"} {
		for _, e := range g.Entries {
			switch {
			case e.Word != w:
			case g.raw[e] != "":
				out = append(out, g.raw[e])
			default:
				out = append(out, e.line())
			}
		}
	}
	return out
}

// applyGroups is the file b with the own groups of origin as staged:
// read are those read from it, now those now. A changed group's block
// is written anew in its place, a deleted one goes (and a blank line it
// leaves twice), a new one goes at the end after a blank line. Every
// other line stays.
func applyGroups(b []byte, origin string, read, now []GroupRow) []byte {
	lines := splitLines(b)
	has := func(gs []GroupRow, name string) bool {
		return slices.ContainsFunc(gs, func(g GroupRow) bool { return g.Origin == origin && g.Name == name })
	}
	for _, g := range read {
		if g.Origin != origin || has(now, g.Name) {
			continue
		}
		at, last := block(lines, g.Name)
		if at < 0 {
			continue
		}
		lines = slices.Delete(lines, at, last+1)
		if at > 0 && at < len(lines) && strings.TrimSpace(lines[at-1]) == "" && strings.TrimSpace(lines[at]) == "" {
			lines = slices.Delete(lines, at, at+1)
		}
		if at > 0 && at == len(lines) && strings.TrimSpace(lines[at-1]) == "" {
			lines = lines[:at-1]
		}
	}
	for _, g := range now {
		if g.Origin != origin || !g.changed() || g.isNew && !has(read, g.Name) {
			continue
		}
		at, last := block(lines, g.Name)
		if at < 0 {
			continue
		}
		lines = slices.Concat(lines[:at], blockLines(g), lines[last+1:])
	}
	for _, g := range now {
		if g.Origin != origin || !g.isNew || has(read, g.Name) {
			continue
		}
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
			lines = append(lines, "")
		}
		lines = append(lines, blockLines(g)...)
	}
	text := strings.Join(lines, "\n")
	if len(lines) > 0 {
		text += "\n"
	}
	return []byte(text)
}

// usesGroup tells whether the rule text names the group name (as its
// target or its ports).
func usesGroup(text, name string) bool {
	f := strings.Fields(strings.ToLower(text))
	if len(f) < 3 {
		return false
	}
	t, p, _ := strings.Cut(f[2], ":")
	return t == name || p == name
}

// ruleGroup is the group rule text names: its target's, else its
// ports'; "" if none.
func ruleGroup(text string) string {
	f := strings.Fields(strings.ToLower(text))
	if len(f) < 3 {
		return ""
	}
	t, p, _ := strings.Cut(f[2], ":")
	switch {
	case strings.HasPrefix(t, "@"):
		return t
	case strings.HasPrefix(p, "@"):
		return p
	}
	return ""
}

// originRank orders the groups: the project's, the global ones, the
// features', vmchamp's.
func originRank(g GroupRow) int {
	switch {
	case g.Origin == egress.OriginProject:
		return 0
	case g.Origin == egress.OriginGlobal:
		return 1
	case g.Origin == egress.OriginShipped:
		return 3
	}
	return 2
}

// sortGroups orders gs as the pane shows them: by origin, vmchamp's by
// kind (ports, addresses, names), the others by name.
func sortGroups(gs []GroupRow) {
	kindRank := map[egress.GroupKind]int{egress.GroupPort: 0, egress.GroupAddr: 1, egress.GroupName: 2}
	slices.SortStableFunc(gs, func(a, b GroupRow) int {
		if c := originRank(a) - originRank(b); c != 0 {
			return c
		}
		if a.Origin == egress.OriginShipped {
			if c := kindRank[a.G.Kind] - kindRank[b.G.Kind]; c != 0 {
				return c
			}
			return 0
		}
		if c := strings.Compare(a.Origin, b.Origin); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
}
