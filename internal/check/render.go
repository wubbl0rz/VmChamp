package check

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Render prints the problems of sections git-style, after a blank line
// if there are any (they follow a report's facts): "error:", then
// "warning:", then (verbose only) "hint:" for an Info or OK item with a
// hint, each with its fix indented below (ui.Problem). It returns how
// many items failed and warned.
func Render(w io.Writer, sections []Section, verbose bool) (fails, warns int) {
	ps := Problems(sections, verbose)
	for i, it := range ps {
		if i == 0 {
			fmt.Fprintln(w)
		}
		switch it.Status {
		case Fail:
			fails++
		case Warn:
			warns++
		}
		line := oneLine(it.Label)
		if d := oneLine(it.Detail); d != "" {
			line += ": " + d
		}
		ui.Problem(w, kind(it.Status), line, oneLine(it.Hint))
	}
	return fails, warns
}

// Problems are the items of sections that Render prints, errors first,
// then warnings, then (verbose) hints, each in the order of the report.
func Problems(sections []Section, verbose bool) []Item {
	var ps []Item
	for _, s := range sections {
		for _, it := range s.Items {
			if it.Status == Fail || it.Status == Warn || (verbose || it.Show) && it.Hint != "" {
				ps = append(ps, it)
			}
		}
	}
	rank := func(s Status) int {
		switch s {
		case Fail:
			return 0
		case Warn:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(ps, func(a, b Item) int { return cmp.Compare(rank(a.Status), rank(b.Status)) })
	return ps
}

// kind is the ui problem kind of an item's status.
func kind(s Status) string {
	switch s {
	case Fail:
		return ui.KindError
	case Warn:
		return ui.KindWarning
	}
	return ui.KindHint
}

func plural(n int, s string) string {
	if n == 1 {
		return "1 " + s
	}
	if stem, ok := strings.CutSuffix(s, "y"); ok && !strings.ContainsAny(stem[len(stem)-1:], "aeiou") {
		return fmt.Sprintf("%d %sies", n, stem) // 2 ssh entries
	}
	return fmt.Sprintf("%d %ss", n, s)
}

// oneLine makes s a single plain line: a Detail or Hint from an error, or
// with a name from a machine, may hold newlines or escape sequences.
func oneLine(s string) string {
	return strings.Join(strings.Fields(ui.Clean(s)), " ")
}

// Block is a titled block of self status --verbose: key/value lines.
type Block struct {
	Title string
	Lines []Line
}

// Line is one key/value line of a Block: the Briefs of the items placed
// on it, joined by " · ".
type Line struct {
	Key   string
	Parts []string
}

// Value is the line's value: its parts joined by " · ".
func (l Line) Value() string { return strings.Join(l.Parts, " · ") }

// Skip is the place of an item whose Brief self status --verbose shows
// elsewhere (the header, a table) or not at all.
const Skip = "-"

// places says where an item's Brief goes in self status --verbose, by
// its label: "block/key", or Skip. An item not in it goes to the block
// of its section's title, on a line of its label: a new check shows
// up without an entry here.
var places = map[string]string{
	"os":                 "host/system",
	"kernel":             "host/system",
	"cpus":               "host/system",
	"memory":             "host/system",
	"macos":              "host/system",
	"chip":               "host/system",
	"/dev/kvm":           "vm/kvm",
	"nested virt":        "vm/kvm",
	"hypervisor":         "vm/hypervisor", // macOS
	"virtiofsd sandbox":  "vm/sandbox",
	"qemu":               "vm/tools",
	"virtiofsd":          "vm/tools",
	"vm tools":           "vm/tools",
	"vhost-device-vsock": "vm/tools",
	"ping_group_range":   "vm/tools",
	"vmchamp binary":     "vm/tools",
	"emulator":           "vm/emulator",
	"qemu builder":       "vm/builder",
	"vm builder":         "vm/builder", // macOS
	"vm helper":          "vm/tools",   // macOS
	"builder data disk":  "vm/builder",
	"vm base disks":      "vm/builder",
	"old builder vm":     "vm/builder",
	"container engine":   "engine/engine",
	"container machines": "engine/machines",
	"base images":        Skip, // the bases table
	"machines":           Skip, // the machines table
	"project":            Skip,
	"vmchamp":            Skip, // the header's version
	"total":              "disk/used",
	"vm backend":         "disk/used",
	"free space":         "disk/free",
}

// blockOrder is the order of the blocks; others follow in the order
// they come.
var blockOrder = []string{"host", "vm", "engine", "disk"}

// Blocks are the Briefs of sections laid out in blocks for self status
// --verbose (places): only items that are fine (Info, OK) with a Brief;
// problems Render prints. The engine block takes the engine's name
// (docker, podman), the first word of its Brief.
func Blocks(sections []Section) []Block {
	var bs []Block
	at := func(title string) *Block {
		for i := range bs {
			if bs[i].Title == title {
				return &bs[i]
			}
		}
		bs = append(bs, Block{Title: title})
		return &bs[len(bs)-1]
	}
	for _, t := range blockOrder {
		at(t)
	}
	engineName := "engine"
	for _, s := range sections {
		for _, it := range s.Items {
			b := oneLine(it.Brief)
			if b == "" || it.Status == Fail || it.Status == Warn {
				continue
			}
			place := places[it.Label]
			if place == Skip {
				continue
			}
			if place == "" {
				place = s.Title + "/" + it.Label
			}
			title, key, _ := strings.Cut(place, "/")
			if it.Label == "container engine" {
				// "docker 29.10.1": the block's title and the version.
				if name, v, ok := strings.Cut(b, " "); ok {
					engineName, b = name, v
				}
			}
			blk := at(title)
			i := slices.IndexFunc(blk.Lines, func(l Line) bool { return l.Key == key })
			if i < 0 {
				blk.Lines = append(blk.Lines, Line{Key: key})
				i = len(blk.Lines) - 1
			}
			blk.Lines[i].Parts = append(blk.Lines[i].Parts, b)
		}
	}
	for i := range bs {
		if bs[i].Title == "engine" {
			bs[i].Title = engineName
		}
	}
	return slices.DeleteFunc(bs, func(b Block) bool { return len(b.Lines) == 0 })
}

// Brief is the Brief of the first item labelled label in sections that
// is fine (Info, OK), "" if there is none.
func Brief(sections []Section, label string) string {
	for _, s := range sections {
		for _, it := range s.Items {
			if it.Label == label && it.Status != Fail && it.Status != Warn {
				return oneLine(it.Brief)
			}
		}
	}
	return ""
}
