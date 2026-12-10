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

// logsAll lists the machines for --all, sorted by name: running only, the
// running ones. Stubbed by tests.
var logsAll = func(ctx context.Context, running bool) ([]string, error) {
	mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
	ms, err, cerr := installedMachines(mctx)
	cancel()
	if err != nil {
		return nil, err
	}
	if cerr != nil && !errors.Is(cerr, engine.ErrDefaultEngineDown) {
		ui.Warn(os.Stderr, "the containers are missing: %v", cerr)
	}
	var names []string
	for _, m := range ms {
		if project.NameOf(m.Name) == m.Name || running && !m.Running() {
			continue // of no project, or stopped
		}
		names = append(names, project.NameOf(m.Name))
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// logsTargets are the machines of names (-m), or with all every machine
// (with follow the running ones), and of each the sources of picked it
// has (all it has without picked). A machine named twice counts once.
// With all, one that cannot be read, or has none of picked, is left out;
// named, it is an error.
func logsTargets(ctx context.Context, names []string, all, follow bool, picked []logSource) ([]logsTarget, error) {
	if all {
		var err error
		if names, err = logsAll(ctx, follow); err != nil {
			return nil, err
		}
	}
	var ts []logsTarget
	for _, n := range names {
		p, err := target(ctx, n)
		if err != nil {
			if all {
				ui.Warn(os.Stderr, "%s left out: %v", n, err)
				continue
			}
			return nil, err
		}
		if slices.ContainsFunc(ts, func(t logsTarget) bool { return t.p.VM() == p.VM() }) {
			continue
		}
		m, backend := logsBackend(ctx, p)
		if !all {
			if err := checkSources(p, backend, picked); err != nil {
				return nil, err
			}
		}
		sources := askedOf(backend, picked)
		if len(picked) == 0 {
			sources = sourcesOf(backend, logSources)
		} else if onlyBuilder(sources) && !onlyBuilder(picked) {
			continue // --all: it has none of the machine's logs asked for
		}
		ts = append(ts, logsTarget{p: p, m: m, backend: backend, sources: withOutput(p, m, sources)})
	}
	var own []string
	for _, t := range ts {
		own = append(own, t.p.Name)
	}
	engine.SetLockOwner("logs " + strings.Join(own, " "))
	return ts, nil
}

// noMachines is logs --all's line when there is no machine.
func noMachines(follow bool) string {
	if follow {
		return fmt.Sprintf("no machine running %s %s starts one", ui.Dim("·"), ui.Cyan("vmchamp start"))
	}
	return fmt.Sprintf("no machines %s %s creates one", ui.Dim("·"), ui.Cyan("vmchamp start"))
}

// followGroups are the logs of ts to follow, each machine's after its name
// column. The builder's logs, the same for all, come once, after a blank
// column: they do not end with a machine.
func followGroups(ts []logsTarget) ([]logGroup, error) {
	width := 0
	for _, t := range ts {
		width = max(width, len(t.p.Name))
	}
	list := sharedMachines(installedMachines)
	shared := logGroup{prefix: strings.Repeat(" ", width+1)}
	var groups []logGroup
	for i, t := range ts {
		files, err := followFiles(t.p, t.sources)
		if err != nil {
			return nil, err
		}
		g := logGroup{prefix: machineColumn(t.p.Name, i, width), there: machineThere(t.p, t.backend, list)}
		for _, f := range files {
			if !f.builder {
				g.files = append(g.files, f)
			} else if !slices.ContainsFunc(shared.files, func(s logFile) bool { return s.path == f.path }) {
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
