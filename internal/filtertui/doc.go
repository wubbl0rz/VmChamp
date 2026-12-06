// Package filtertui is vmchamp filter's full-screen view (Bubble Tea):
// the rules of a project's rules file on one side, what its machine's
// network refused (live) on the other. Changes are staged and written
// only on Shift+S, as filter add, rm and edit write the file: every
// other line (comments, groups, blank lines) stays as it is.
//
// The model (Model) is plain data driven by messages: it needs no
// terminal, the tests drive it with key messages. The command's glue
// (cmd/vmchamp) hands it an Env: how to read and write the files and
// where the blocks come from.
package filtertui

import (
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// Item is one row of the rules pane: a rule of the file (in force, off,
// or a line that does not read) or a timed rule.
type Item struct {
	Text  string // the rule as ParseLine writes it; for a broken line as written
	Note  string // the comment after it, without its #
	Off   bool   // written as a comment: "# allow …"
	Err   string // the line does not read: why
	Timed bool   // a timed rule (filter add --for): not in the file
	Until time.Time

	orig    int    // its line in the file as read (from 0); -1: new
	origRaw string // that line as written
	o       struct {
		text, note string
		off        bool
	}
}

// line is it as a line of the rules file.
func (it Item) line() string {
	s := it.Text
	if it.Note != "" {
		s += "  # " + it.Note
	}
	if it.Off {
		s = "# " + s
	}
	return s
}

// changed tells whether it is new or not as read.
func (it Item) changed() bool {
	return it.orig < 0 || it.Text != it.o.text || it.Note != it.o.note || it.Off != it.o.off
}

// active tells whether it is a rule of the file in force.
func (it Item) active() bool { return !it.Timed && !it.Off && it.Err == "" && it.Text != "" }

// ruleWord tells whether s starts with allow or deny and a space.
func ruleWord(s string) bool {
	l := strings.ToLower(s)
	return strings.HasPrefix(l, "allow ") || strings.HasPrefix(l, "deny ")
}

// load reads the items of a rules file b (srcs: the groups besides its
// own) and the timed rules ts. A line "# allow …" whose rule reads is an
// off rule (as the suggestions of a new file are written); a line
// starting with allow or deny that does not read stays, with its error.
func load(b []byte, srcs []egress.GroupSource, ts []egress.TimedRule) []Item {
	rs, errs := egress.Parse(b, srcs)
	byLine := map[int]egress.Rule{}
	for _, r := range rs.List() {
		byLine[r.Line] = r
	}
	errOf := map[int]string{}
	for _, e := range errs {
		if le, ok := e.(*egress.LineError); ok && le.Line > 0 {
			if _, had := errOf[le.Line]; !had {
				errOf[le.Line] = le.Msg
			}
		}
	}
	var items []Item
	for _, t := range ts {
		items = append(items, Item{Text: t.Text, Timed: true, Until: t.Until, orig: -2})
	}
	for i, raw := range splitLines(b) {
		body, note, _ := strings.Cut(raw, "#")
		var it Item
		switch {
		case ruleWord(strings.TrimSpace(body) + " "):
			it.Text, it.Note = strings.TrimSpace(body), strings.TrimSpace(note)
			if r, ok := byLine[i+1]; ok {
				it.Text = r.Text
			} else {
				it.Err = errOf[i+1]
				if it.Err == "" {
					it.Err = "does not read"
				}
			}
		case strings.HasPrefix(raw, "# ") && ruleWord(raw[2:]):
			body, note, _ := strings.Cut(raw[2:], "#")
			r, err := rs.ParseLine(body)
			if err != nil {
				continue
			}
			it.Text, it.Note, it.Off = r.Text, strings.TrimSpace(note), true
		default:
			continue
		}
		it.orig, it.origRaw = i, raw
		it.o.text, it.o.note, it.o.off = it.Text, it.Note, it.Off
		items = append(items, it)
	}
	return items
}

// splitLines are the lines of b, without the empty one after a last
// newline.
func splitLines(b []byte) []string {
	s := strings.TrimSuffix(string(b), "\n")
	if s == "" && len(b) <= 1 {
		return nil
	}
	return strings.Split(s, "\n")
}

// build is the rules file b (as read) with the rows items instead of the
// rows it had: a row that stays keeps its line (written anew only if it
// changed), rows that went lose theirs, rows moved fill the lines of the
// rows kept in their new order, a new row goes right after the row above
// it (before the first if it is on top; at the end of the file if there
// is none). Every other line stays as it is. read are the rows as read
// from b.
func build(b []byte, read, items []Item) []byte {
	lines := splitLines(b)
	var file []Item
	for _, it := range items {
		if !it.Timed {
			file = append(file, it)
		}
	}
	var slots []int
	for _, it := range file {
		if it.orig >= 0 {
			slots = append(slots, it.orig)
		}
	}
	slices.Sort(slots)
	inSlot := map[int]string{}
	after := map[int][]string{}
	var before []string
	k, prev := 0, -1
	for _, it := range file {
		if it.orig < 0 {
			if prev >= 0 {
				after[prev] = append(after[prev], it.line())
			} else {
				before = append(before, it.line())
			}
			continue
		}
		s := slots[k]
		k++
		if s == it.orig && !it.changed() {
			inSlot[s] = it.origRaw
		} else {
			inSlot[s] = it.line()
		}
		prev = s
	}
	// The lines of rows that went.
	gone := map[int]bool{}
	for _, it := range read {
		if it.orig >= 0 {
			gone[it.orig] = true
		}
	}
	var out []string
	for i, l := range lines {
		if s, ok := inSlot[i]; ok {
			if i == slots[0] {
				out = append(out, before...)
				before = nil
			}
			out = append(out, s)
			out = append(out, after[i]...)
			continue
		}
		if gone[i] {
			continue
		}
		out = append(out, l)
	}
	text := strings.Join(out, "\n")
	if len(out) > 0 {
		text += "\n"
	}
	if len(before) > 0 {
		if endsInGroup(text) {
			text += "\n" // the rule ends the group anyway; a blank line shows it
		}
		text += strings.Join(before, "\n") + "\n"
	}
	return []byte(text)
}

// endsInGroup tells whether the last line of s (a rules file) is of a
// group block (group, include or exclude).
func endsInGroup(s string) bool {
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	last, _, _ := strings.Cut(lines[len(lines)-1], "#")
	w, _, _ := strings.Cut(strings.TrimSpace(strings.ToLower(last)), " ")
	return w == "group" || w == "include" || w == "exclude"
}
