package main

// How vmchamp self status prints check's sections (docs/dev/output-style.md):
// a header line "vmchamp  <version>  all fine · …" that is never left
// out, with --verbose the blocks of check.Blocks (host, vm, the engine,
// disk) and tables of the bases and machines, then the problems
// git-style (check.Render).

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// selfTables are the tables of self status --verbose: rows of the bases
// (linux, for, age, used by) and of the machines (name, backend, state,
// linux).
type selfTables struct {
	bases, machines [][]string
}

// renderSelf prints self status of sections on w, with tables t when
// verbose; it returns how many items failed.
func renderSelf(w io.Writer, sections []check.Section, verbose bool, t selfTables) int {
	fails, warns := 0, 0
	for _, it := range check.Problems(sections, false) {
		if it.Status == check.Fail {
			fails++
		} else {
			warns++
		}
	}
	var state string
	switch {
	case fails > 0 && warns > 0:
		state = ui.Red(count(fails, "error")) + ui.Aside(count(warns, "warning"))
	case fails > 0:
		state = ui.Red(count(fails, "error"))
	case warns > 0:
		state = ui.Yellow(count(warns, "warning"))
	default:
		state = ui.Green("all fine")
	}
	head := ui.Bold("vmchamp") + "  " + version.String() + "  " + state
	if !verbose {
		head += ui.Aside(strings.Join(selfBrief(sections), " · "))
	}
	fmt.Fprintln(w, head)
	if verbose {
		tables := func() {
			if len(t.bases) > 0 {
				ui.Section(w, "bases")
				ui.Table(w, []string{"linux", "for", "age", "used by"}, t.bases)
			}
			if len(t.machines) > 0 {
				ui.Section(w, "machines")
				ui.Table(w, []string{"name", "backend", "state", "linux"}, t.machines)
			}
			t = selfTables{}
		}
		for _, b := range check.Blocks(sections) {
			if b.Title == "disk" {
				tables()
			}
			ui.Section(w, b.Title)
			var kv ui.KVList
			for _, l := range b.Lines {
				kv.Add(l.Key, "%s", l.Value())
			}
			kv.Write(w)
		}
		tables()
	}
	check.Render(w, sections, verbose)
	return fails
}

// selfBrief is the aside of the header of self status: the engine, kvm,
// the machines, the disk vmchamp uses and the free space.
func selfBrief(sections []check.Section) []string {
	var parts []string
	add := func(label, suffix string) {
		if b := check.Brief(sections, label); b != "" {
			parts = append(parts, b+suffix)
		}
	}
	add("container engine", "")
	add("/dev/kvm", "")
	add("machines", "")
	add("total", " used")
	add("free space", " free")
	return parts
}

// selfTablesOf are the tables of self status --verbose: the bases
// vmchamp recorded (engine.Bases) and which of the machines ms are made
// of them, and the machines of the projects in ms.
func selfTablesOf(ms []engine.Machine, now time.Time) selfTables {
	var t selfTables
	bases, _ := engine.Bases()
	// The newest record of each reference, of whichever engine.
	type rec struct {
		ref string
		b   engine.Base
	}
	newest := map[string]engine.Base{}
	for _, eng := range slices.Sorted(maps.Keys(bases)) {
		for ref, b := range bases[eng] {
			if o, ok := newest[ref]; !ok || b.Built > o.Built {
				newest[ref] = b
			}
		}
	}
	var recs []rec
	for ref, b := range newest {
		recs = append(recs, rec{ref, b})
	}
	slices.SortFunc(recs, func(a, b rec) int {
		return cmp.Or(strings.Compare(baseLinux(a.b), baseLinux(b.b)), strings.Compare(b.b.Built, a.b.Built))
	})
	ms = slices.DeleteFunc(slices.Clone(ms), func(m engine.Machine) bool { return project.NameOf(m.Name) == m.Name })
	slices.SortFunc(ms, func(a, b engine.Machine) int { return strings.Compare(a.Name, b.Name) })
	for _, r := range recs {
		var users []string
		for _, m := range ms {
			if m.Labels[refLabel] == r.ref {
				users = append(users, project.NameOf(m.Name))
			}
		}
		age := "-"
		if built, err := time.Parse(time.RFC3339, r.b.Built); err == nil {
			age = ui.AgoAt(built, now)
		}
		used := strings.Join(users, ", ")
		if used == "" {
			used = ui.Dim("-")
		}
		if _, due := staleSince(r.b, now); due {
			used += ui.Aside("start offers a rebuild")
		}
		t.bases = append(t.bases, []string{baseLinux(r.b), baseKind(r.b), age, used})
	}
	for _, m := range ms {
		state := m.State
		if m.Running() {
			state = ui.Green(state)
		}
		linux := ui.Dim("-")
		if b, ok := newest[m.Labels[refLabel]]; ok {
			linux = baseLinux(b)
		}
		t.machines = append(t.machines, []string{project.NameOf(m.Name), m.Backend, state, linux})
	}
	return t
}

// baseLinux is the Linux of base b, by its owner (baseOwner):
// "Debian 13".
func baseLinux(b engine.Base) string {
	parts := strings.Split(b.Owner, "/")
	if len(parts) < 2 {
		return "?"
	}
	d := plan.DistroByName(parts[1])
	if d == nil {
		return parts[1]
	}
	title, _, _ := strings.Cut(d.Title, " (")
	return title
}

// count is n and the word s for it: "1 error", "2 errors".
func count(n int, s string) string { return fmt.Sprintf("%d %s", n, plural(n, s)) }

// baseKind is what base b is for, by its owner (baseOwner): "vm" or
// "container".
func baseKind(b engine.Base) string {
	if parts := strings.Split(b.Owner, "/"); len(parts) > 2 && parts[2] == plan.BaseKindVM {
		return "vm"
	}
	return "container"
}
