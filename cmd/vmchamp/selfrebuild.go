package main

// vmchamp self rebuild rebuilds the bases of projects with a machine
// using today's packages, without touching any machine; each next start
// then offers the newer base (newerbase.go).

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func selfRebuildFlags() *flag.FlagSet {
	fl := newFlags("self rebuild")
	fl.BoolVar(&verbose, "verbose", false, "show the full build output")
	return fl
}

// rebuildDistros dedups the named distros; none means all (nil).
func rebuildDistros(words []string) ([]string, error) {
	var ds []string
	for _, w := range words {
		if plan.DistroByName(w) == nil {
			return nil, fmt.Errorf("no Linux %q, one of %s", w, strings.Join(distroNames(), ", "))
		}
		if !slices.Contains(ds, w) {
			ds = append(ds, w)
		}
	}
	return ds, nil
}

type rebuildEntry struct {
	p *project.Project
	s *settings.Settings
	m *engine.Machine
}

// rebuildTarget is one base to rebuild; the first project using it gets
// the build log.
type rebuildTarget struct {
	p        *project.Project
	s        *settings.Settings
	ref      string
	endpoint *engine.Endpoint // a container's engine its settings record; nil: the one this run would use
	names    []string
}

func (t rebuildTarget) title() string {
	return t.s.Linux().Name + ", " + t.s.Backend
}

// rebuildTargets groups es by the base their next start would use. Bases
// never built are skipped: start builds them anyway.
func rebuildTargets(es []rebuildEntry, distros []string, recorded func(ref string) bool) (ts []rebuildTarget, skipped []string) {
	index := map[string]int{}
	for _, e := range es {
		if len(distros) > 0 && !slices.Contains(distros, e.s.Linux().Name) {
			continue
		}
		ref := baseRef(e.p, e.s)
		if !recorded(ref) {
			skipped = append(skipped, e.p.Name+" (its base was not built yet)")
			continue
		}
		var ep *engine.Endpoint
		if e.s.OnEngine() && e.s.EngineHost != "" {
			r := engine.RecordedEndpoint(e.s.Engine, e.s.EngineHost)
			ep = &r
		}
		key := e.s.Backend + "\x00" + ref
		if ep != nil {
			key += "\x00" + ep.Host
		}
		if i, ok := index[key]; ok {
			ts[i].names = append(ts[i].names, e.p.Name)
			continue
		}
		index[key] = len(ts)
		ts = append(ts, rebuildTarget{p: e.p, s: e.s, ref: ref, endpoint: ep, names: []string{e.p.Name}})
	}
	return ts, skipped
}

// rebuildEntries are the projects of ms with saved settings, resolved as
// start would (host timezone and locale); containers only of this setup.
func rebuildEntries(ms []engine.Machine) (es []rebuildEntry, skipped []string) {
	h := settings.DetectHost()
	settingsDir, _ := project.SettingsDir()
	seen := map[string]bool{}
	for i := range ms {
		m := &ms[i]
		if project.NameOf(m.Name) == m.Name {
			continue // not a project's
		}
		if !engine.OwnMachine(m, settingsDir) {
			continue // another setup's (VMCHAMP_DIR), another user's
		}
		var p *project.Project
		switch dir := m.Labels[engine.ProjectLabel]; {
		case dir != "":
			if project.NotOurs(dir) {
				continue // another user's on a shared engine
			}
			if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
				skipped = append(skipped, project.NameOf(m.Name)+" (its directory is gone)")
				continue
			}
			var err error
			if p, err = findProject(dir); err != nil {
				skipped = append(skipped, fmt.Sprintf("%s (%v)", project.NameOf(m.Name), err))
				continue
			}
		case m.Labels[engine.ScratchLabel] == "true":
			p = project.Scratch(project.NameOf(m.Name))
		default:
			continue
		}
		if seen[p.VM()] {
			continue // one project, also on two engines
		}
		seen[p.VM()] = true
		path, err := p.SettingsFile()
		if err != nil {
			continue
		}
		s, err := settings.Load(path)
		if err != nil || s == nil {
			skipped = append(skipped, p.Name+" (no settings it can read)")
			continue
		}
		s.TakeHost(h)
		es = append(es, rebuildEntry{p: p, s: s, m: m})
	}
	return es, skipped
}

func selfRebuild(ctx context.Context, args []string) error {
	fl := selfRebuildFlags()
	distros, err := rebuildDistros(parseInterspersed(fl, args))
	if err != nil {
		commandError(fl.Name(), "%v", err)
	}
	engine.SetLockOwner("self rebuild")
	mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
	ms, msErr, cErr := installedMachines(mctx)
	cancel()
	if msErr != nil {
		return msErr
	}
	if cErr != nil && !errors.Is(cErr, engine.ErrNoEngine) {
		ui.Warn(os.Stderr, "the containers: %v (their bases are left out)", cErr)
	}
	es, skipped := rebuildEntries(ms)
	ts, more := rebuildTargets(es, distros, func(ref string) bool { return len(engine.BasesOf(ref)) > 0 })
	skipped = append(skipped, more...)
	for _, s := range skipped {
		fmt.Println(ui.Dim("left out: " + s))
	}
	if len(ts) == 0 {
		what := "no base to rebuild: no project has a machine"
		if len(distros) > 0 {
			what += " of " + strings.Join(distros, " or ")
		}
		fmt.Println(what)
		return nil
	}
	var failed int
	for _, t := range ts {
		if err := rebuildOne(ctx, t); err != nil {
			if ctx.Err() != nil {
				return err
			}
			ui.Error(os.Stderr, fmt.Errorf("%s: %w", t.title(), err))
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d %s not rebuilt", failed, len(ts), plural(len(ts), "base"))
	}
	fmt.Printf("Each project's next %s asks to rebuild its machine on the new base.\n", ui.Cyan("vmchamp start"))
	return nil
}

// rebuildOne rebuilds t's base as start would (buildBase), under its lock.
func rebuildOne(ctx context.Context, t rebuildTarget) error {
	if t.endpoint != nil {
		defer engine.UseEndpoint(*t.endpoint)()
	}
	task := ui.NewTask(t.title(), time.Now())
	defer task.Stop()
	unlock, err := engine.LockBase(ctx, task.Log(), baseOwner(t.p, t.s), t.s.Linux().Name)
	if err != nil {
		return err
	}
	defer unlock()
	c, done, err := rebuildConnect(ctx, task, t.s.Backend)
	if err != nil {
		return err
	}
	defer done()
	task.Phase("building the image")
	b, err := rebuildBuild(ctx, task, c, t.p, t.s)
	if err != nil {
		return err
	}
	task.Stop()
	fmt.Printf("rebuilt %s%s\n", ui.Bold(t.title()), ui.Aside(fmt.Sprintf("in %s · %s · for %s", ui.Dur(task.Elapsed()), shortID(b.ID), strings.Join(t.names, ", "))))
	return nil
}

func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		id = id[:12]
	}
	return id
}

func rebuildCommand(s *settings.Settings) string {
	return "vmchamp self rebuild " + s.Linux().Name
}

func distroNames() []string {
	var names []string
	for _, d := range slices.Concat(plan.Distros, plan.MoreDistros) {
		names = append(names, d.Name)
	}
	return names
}
