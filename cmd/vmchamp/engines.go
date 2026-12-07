package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// A container machine stays on the engine it was made on (F2): its
// settings record it (engine, engine_host), and every command for the
// project uses that engine (useSavedEngine), whatever DOCKER_HOST says.
// A DOCKER_HOST (or a docker context) naming another
// engine is not refused: the machine is where it is, a note says so.
// setup's engine row moves it: another engine there makes the machine
// anew on it, after a question (moveEngine).

// engineNoteOnce: the note about another engine named, once per run.
var engineNoteOnce sync.Once

// useSavedEngine makes this run use the engine p's settings record for
// its container machine, if they record one.
func useSavedEngine(p *project.Project) {
	path, err := p.SettingsFile()
	if err != nil {
		return
	}
	if s, err := settings.Load(path); err == nil && s != nil {
		useEngine(p, s, os.Stderr)
	}
}

// useEngine makes this run use the engine s records (a container's),
// telling w once if the user names another. restore (for tests) puts
// back the engine before.
func useEngine(p *project.Project, s *settings.Settings, w io.Writer) (restore func()) {
	if !s.OnEngine() || s.EngineHost == "" {
		return func() {}
	}
	ep := engine.RecordedEndpoint(s.Engine, s.EngineHost)
	restore = engine.UseEndpoint(ep)
	if named, ok := engine.NamedConflict(ep); ok {
		engineNoteOnce.Do(func() { ui.Warn(w, "%s", engineConflictNote(p, named, ep)) })
	}
	return restore
}

// engineConflictNote says that named, the engine the user names, is not
// rec, the one p's machine is on, which vmchamp uses.
func engineConflictNote(p *project.Project, named, rec engine.Endpoint) string {
	return fmt.Sprintf("%s names %s, but %s's machine is on %s (its settings): vmchamp uses that one",
		named.Source, named.Host, p.Name, engine.Describe(rec))
}

// recordEngine records in s, a container's settings saved at path, the
// engine its machine is on, if they have none yet: where p's machine
// already is (on any engine vmchamp knows), else the one the user names
// or the first that answers and takes it (as ResolveEndpoint). setup
// records the one its engine row shows; this is for start, also
// without a terminal. It saves s if it changed it and makes the run use
// the engine (useEngine).
func recordEngine(ctx context.Context, p *project.Project, s *settings.Settings, path, where string) error {
	if !s.OnEngine() {
		return nil
	}
	if s.EngineHost == "" {
		ep, ok := chooseEngine(ctx, p)
		if !ok {
			return nil // no engine answers: start says so
		}
		s.Engine, s.EngineHost = ep.Kind, ep.Host
		if err := s.Save(path, where); err != nil {
			return err
		}
	}
	useEngine(p, s, os.Stderr)
	return nil
}

// chooseEngine is the engine for p's container machine (recordEngine).
func chooseEngine(ctx context.Context, p *project.Project) (engine.Endpoint, bool) {
	registerSavedEngines()
	cs, _ := engine.DockerMachines(ctx)
	if ep, ok := machineEngine(p, cs); ok {
		ep.Kind = engine.EngineKind(ctx, ep)
		return ep, true
	}
	cands, _ := engine.EngineCandidates(ctx)
	if len(cands) == 0 {
		return engine.Endpoint{}, false
	}
	return cands[0].Endpoint, true
}

// machineEngine is the engine p's container machine is on, of ms.
func machineEngine(p *project.Project, ms []engine.Machine) (engine.Endpoint, bool) {
	for _, m := range ms {
		if m.Name == p.VM() && m.Caps().HostEngine && takenBy(p, &m) == "" && m.Engine.Host != "" {
			return m.Engine, true
		}
	}
	return engine.Endpoint{}, false
}

// proposeEngine is the engine setup's row proposes for p without one
// recorded, of the engines that answer here (choices,
// engine.EngineChoices): the one p's machine is on (of ms), else the
// first that takes a container machine, the one the user names
// ($DOCKER_HOST, a docker context) first. ok false: none.
func proposeEngine(p *project.Project, ms []engine.Machine, choices []engine.Candidate) (kind, host string, ok bool) {
	if ep, ok := machineEngine(p, ms); ok {
		if i := slices.IndexFunc(choices, func(c engine.Candidate) bool { return engine.SameHost(c.Host, ep.Host) }); i >= 0 {
			return choices[i].Kind, choices[i].Host, true
		}
		return engine.KindOf(ep), ep.Host, true
	}
	for _, c := range choices {
		if c.Refused == "" {
			return c.Kind, c.Host, true
		}
	}
	return "", "", false
}

// otherEngineMachine is p's container machine of ms if it is on another
// engine than s records (setup changed it), nil if there is none: also
// if p has one on s's engine already.
func otherEngineMachine(p *project.Project, s *settings.Settings, ms []engine.Machine) *engine.Machine {
	if !s.OnEngine() || s.EngineHost == "" {
		return nil
	}
	var other *engine.Machine
	for i := range ms {
		m := &ms[i]
		if m.Name != p.VM() || !m.Caps().HostEngine || takenBy(p, m) != "" || m.Engine.Host == "" {
			continue
		}
		if engine.SameHost(m.Engine.Host, s.EngineHost) {
			return nil
		}
		if other == nil {
			other = m
		}
	}
	return other
}

// engineMove is what moveEngine does to the machine and the user.
type engineMove struct {
	// confirm asks q (ui.Confirm, default no).
	confirm func(q string) (bool, error)
	// remove removes the machine m on its engine (removeMachine).
	remove func(m *engine.Machine) error
	// kind is the kind of the engine at ep (engine.EngineKind).
	kind func(ep engine.Endpoint) string
	out  io.Writer
}

// moveEngine is setup's question when the engine s records (saved at
// path) is another than the one p's container machine m is on
// (otherEngineMachine): the machine is made anew on the new engine, all
// but /work and the home lost, as with another Linux. Yes: m goes as rm
// removes a machine, on its engine; the settings, the home on the host
// and the network rules stay. moved: it went, a start makes the new
// one. No: s records m's engine again, saved, and the machine stays.
func moveEngine(p *project.Project, s *settings.Settings, m *engine.Machine, path, where string, a engineMove) (moved bool, err error) {
	from, to := engine.Describe(m.Engine), engine.Describe(engine.RecordedEndpoint(s.Engine, s.EngineHost))
	verb := "is"
	if m.Running() {
		verb = "runs"
	}
	q := fmt.Sprintf("%s %s on %s. Recreate it on %s now? %s", p.Name, verb, from, to, replaceLoss(p, m))
	ok, err := a.confirm(q)
	if err != nil {
		return false, err
	}
	if ok {
		if err := a.remove(m); err != nil {
			return false, err
		}
		fmt.Fprintf(a.out, "%s  removed its machine on %s\n", ui.Bold(p.Name), from)
		return true, nil
	}
	s.Engine, s.EngineHost = cmp.Or(m.Engine.Kind, a.kind(m.Engine)), m.Engine.Host
	if err := s.Save(path, where); err != nil {
		return false, err
	}
	useEngine(p, s, io.Discard)
	fmt.Fprintf(a.out, "%s  stays on %s with its machine %s %s moves it\n", ui.Bold(p.Name), from, ui.Dim("·"), ui.Cyan(setupCommand(p)))
	return false, nil
}

// removeMachine removes p's machine m as rm does (its bridge stopped,
// its container with its volumes on its engine), under p's machine
// lock; nothing else of p: the settings, the home on the host and the
// network rules stay.
func removeMachine(ctx context.Context, p *project.Project, m *engine.Machine) error {
	task := ui.NewTask(p.Name, time.Now())
	defer task.Stop()
	unlock, err := lockMachine(ctx, task, p)
	if err != nil {
		return err
	}
	defer unlock()
	task.Phase("removing the machine on %s", engine.Describe(m.Engine))
	stopBridge(task, p)
	return engine.BackendOf(m).Down(ctx, task.Log(), m.Name)
}

// registerSavedOnce: registerSavedEngines reads the settings once a run.
var registerSavedOnce sync.Once

// registerSavedEngines tells engine.DockerMachines the engines the
// projects' settings record, for listing the machines of all of them.
func registerSavedEngines() {
	registerSavedOnce.Do(func() {
		dir, err := project.SettingsDir()
		if err != nil {
			return
		}
		confs, _ := filepath.Glob(filepath.Join(dir, "*.conf"))
		var eps []engine.Endpoint
		for _, c := range confs {
			if ep, ok := savedEngine(c); ok && !slices.Contains(eps, ep) {
				eps = append(eps, ep)
			}
		}
		engine.AddKnownEndpoints(eps...)
	})
}

// savedEngine is the engine the settings file path records, read line
// by line (settings that do not load still name it).
func savedEngine(path string) (engine.Endpoint, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return engine.Endpoint{}, false
	}
	var kind, host string
	for l := range strings.Lines(string(b)) {
		l = strings.TrimSpace(l)
		if v, ok := strings.CutPrefix(l, "engine="); ok {
			kind = v
		}
		if v, ok := strings.CutPrefix(l, "engine_host="); ok {
			host = v
		}
	}
	if !strings.HasPrefix(host, "unix:///") && !strings.HasPrefix(host, "tcp://") {
		return engine.Endpoint{}, false
	}
	return engine.Endpoint{Host: host, Source: engine.SettingsSource, Kind: kind}, true
}
