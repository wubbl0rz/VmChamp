package main

// vmchamp logs of several machines: -m more than once, or --all.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// machinePalette colours the machines' names, in their order (SGR
// parameters, readable on dark and light terminals). Not green or gold:
// those are network modes'.
var machinePalette = []string{
	"36",       // cyan
	"35",       // magenta
	"38;5;75",  // sky blue
	"38;5;209", // salmon
	"38;5;141", // lilac
	"38;5;37",  // teal
}

// machineColor is the colour of the i-th machine.
func machineColor(i int) string { return machinePalette[i%len(machinePalette)] }

// machineColumn is the i-th machine's name in its colour, padded to
// width, then a space: before each followed line's label.
func machineColumn(name string, i, width int) string {
	return ui.SGR(machineColor(i), fmt.Sprintf("%-*s", width, name)) + " "
}

// logsTarget is a machine whose logs logs shows.
type logsTarget struct {
	p       *project.Project
	m       *engine.Machine // nil: none (yet)
	backend string
	sources []logSource // those asked for, else all it has
}

// logsAll lists every machine for --all (vmchamp ls's, stopped ones too),
// sorted by name. Stubbed by tests.
var logsAll = func(ctx context.Context, list machineLister) ([]string, error) {
	mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
	ms, err, cerr := list(mctx)
	cancel()
	if err != nil {
		return nil, err
	}
	if cerr != nil && !errors.Is(cerr, engine.ErrDefaultEngineDown) {
		ui.Warn(os.Stderr, "the containers are missing: %v", cerr)
	}
	var names []string
	for _, m := range ms {
		if project.NameOf(m.Name) != m.Name && !isLoginMachine(&m) { // else of no project, or vmchamp's (logs --auth)
			names = append(names, project.NameOf(m.Name))
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// logsTargets are the machines of names (-m), or with all every machine,
// and of each the sources of picked it has (all it has without picked). A
// machine named twice counts once. With all, one that cannot be read, or
// has none of picked, is left out; named, it is an error.
func logsTargets(ctx context.Context, names []string, all bool, picked []logSource) ([]logsTarget, error) {
	if all {
		var err error
		if names, err = logsAll(ctx, installedMachines); err != nil {
			return nil, err
		}
	}
	var ts []logsTarget
	var own []string
	for _, n := range names {
		t, ok, err := logsTargetOf(ctx, n, all, picked)
		if err != nil {
			if all {
				ui.Warn(os.Stderr, "%s left out: %v", n, err)
				continue
			}
			return nil, err
		}
		if !ok || slices.ContainsFunc(ts, func(o logsTarget) bool { return o.p.VM() == t.p.VM() }) {
			continue
		}
		ts = append(ts, t)
		own = append(own, t.p.Name)
	}
	engine.SetLockOwner("logs " + strings.Join(own, " "))
	return ts, nil
}

// logsTargetOf is the machine of name with its sources (logsTargets); not
// ok if, of all (--all), it has none of the machine's logs of picked.
func logsTargetOf(ctx context.Context, name string, all bool, picked []logSource) (t logsTarget, ok bool, err error) {
	p, err := target(ctx, name)
	if err != nil {
		return t, false, err
	}
	m, backend := logsBackend(ctx, p)
	if !all {
		if err := checkSources(p, backend, picked); err != nil {
			return t, false, err
		}
	}
	sources := askedOf(backend, picked)
	if len(picked) == 0 {
		sources = sourcesOf(backend, logSources)
	} else if onlyBuilder(sources) && !onlyBuilder(picked) {
		return t, false, nil // it has none of the machine's logs asked for
	}
	return logsTarget{p: p, m: m, backend: backend, sources: withOutput(p, m, sources)}, true, nil
}

// noMachines is logs --all's line when there is no machine.
func noMachines() string {
	return fmt.Sprintf("no machines %s %s creates one", ui.Dim("·"), ui.Cyan("vmchamp start"))
}

// followGroups are the logs of ts to follow, each machine's under its
// name; the builder's logs, the same for all, once in a group without a
// name or machine (they do not end with one). list is asked whether the
// machines are there (nil: installedMachines, shared by all).
func followGroups(ts []logsTarget, list machineLister) ([]logGroup, error) {
	if list == nil {
		list = sharedMachines(installedMachines)
	}
	var shared logGroup
	var groups []logGroup
	for _, t := range ts {
		g, builder, err := followGroup(t, list)
		if err != nil {
			return nil, err
		}
		for _, f := range builder {
			if !slices.ContainsFunc(shared.files, func(s logFile) bool { return s.path == f.path }) {
				shared.files = append(shared.files, f)
			}
		}
		if len(g.files) > 0 {
			groups = append(groups, g)
		}
	}
	if len(shared.files) > 0 {
		groups = append(groups, shared)
	}
	return groups, nil
}

// followGroup is t's group to follow, and apart the builder's logs of it.
func followGroup(t logsTarget, list machineLister) (g logGroup, builder []logFile, err error) {
	files, err := followFiles(t.p, t.sources)
	if err != nil {
		return g, nil, err
	}
	g = logGroup{name: t.p.Name, there: machineThere(t.p, t.backend, list)}
	for _, f := range files {
		if f.builder {
			builder = append(builder, f)
		} else {
			g.files = append(g.files, f)
		}
	}
	return g, builder, nil
}

// moreOf finds, for logs --all --follow, the machines that came since the
// last look (logsAll), with their logs of picked (all without picked); the
// builder's are followed from the start already or not at all. One that
// cannot be read, or has none of picked, is left out for good.
func moreOf(picked []logSource, list machineLister) moreMachines {
	skip := map[string]bool{}
	return func(ctx context.Context, live []string) []logGroup {
		names, err := logsAll(ctx, list)
		if err != nil {
			return nil
		}
		var gs []logGroup
		for _, n := range names {
			if slices.Contains(live, n) || skip[n] {
				continue
			}
			t, ok, err := logsTargetOf(ctx, n, true, picked)
			if err != nil {
				ui.Warn(os.Stderr, "%s left out: %v", n, err)
			}
			if !ok || slices.Contains(live, t.p.Name) {
				skip[n] = true
				continue
			}
			g, _, err := followGroup(t, list)
			if err != nil || len(g.files) == 0 {
				skip[n] = true
				continue
			}
			gs = append(gs, g)
		}
		return gs
	}
}

// sharedMachines is list asked at most once per logsPoll: the machines of
// several followed logs are looked for in one listing.
func sharedMachines(list machineLister) machineLister {
	var (
		mu        sync.Mutex
		at        time.Time
		ms        []engine.Machine
		err, cerr error
	)
	return func(ctx context.Context) ([]engine.Machine, error, error) {
		mu.Lock()
		defer mu.Unlock()
		if at.IsZero() || time.Since(at) >= logsPoll {
			ms, err, cerr = list(ctx)
			at = time.Now()
		}
		return ms, err, cerr
	}
}

// printMachinesPaths is printLogPaths of several machines: each path once
// (the builder's are the same for all); a container's console, no file,
// named on stderr.
func printMachinesPaths(w, stderr io.Writer, ts []logsTarget) error {
	var seen []string
	for _, t := range ts {
		for _, s := range t.sources {
			if s.output {
				fmt.Fprintln(stderr, ui.Dim(t.p.Name+" "+s.name+": no file, the container's output: ")+ui.Cyan(outputCommand(t.p, t.m)))
				continue
			}
			file, err := s.file(t.p)
			if err != nil {
				return err
			}
			for _, part := range logParts(file, s.rotates) {
				if !slices.Contains(seen, part) {
					seen = append(seen, part)
					fmt.Fprintln(w, part)
				}
			}
		}
	}
	return nil
}

// showMachines shows the logs of ts one machine after another, each after
// a heading of its name (in its colour) and directory: asked (sources
// were asked for) in full through one pager, else the overview.
func showMachines(ctx context.Context, w io.Writer, ts []logsTarget, asked bool) error {
	if !asked {
		for i, t := range ts {
			if i > 0 {
				fmt.Fprintln(w)
			}
			fmt.Fprintln(w, machineHeading(t, i))
			if err := logsOverview(ctx, w, t.p, t.sources); err != nil {
				return err
			}
		}
		return nil
	}
	var ls []*loadedLogs
	for _, t := range ts {
		l, err := loadLogs(ctx, t.p, t.sources, false)
		if err != nil {
			return err
		}
		ls = append(ls, l)
	}
	return withPager(ctx, false, func(w io.Writer, head func(string)) error {
		for i, l := range ls {
			if i > 0 {
				fmt.Fprintln(w)
			}
			head(machineHeading(ts[i], i))
			if err := l.write(w, head, true); err != nil {
				return err
			}
		}
		return nil
	})
}

// machineHeading is the i-th machine's name, bold in its colour, and its
// directory dim.
func machineHeading(t logsTarget, i int) string {
	h := ui.Bold(ui.SGR(machineColor(i), t.p.Name))
	if t.p.Dir != "" {
		h += "  " + ui.Dim(t.p.Dir)
	}
	return h
}
