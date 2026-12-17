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

// A container machine stays on the engine it was made on: its settings record
// it and every command uses that engine (useSavedEngine), whatever
// DOCKER_HOST says; a different DOCKER_HOST only gets a note. Setup's engine
// row moves it by recreating the machine after a question (moveEngine).

var engineNoteOnce sync.Once

func useSavedEngine(p *project.Project) {
	path, err := p.SettingsFile()
	if err != nil {
		return
	}
	if s, err := settings.Load(path); err == nil && s != nil {
		useEngine(p, s, os.Stderr)
	}
}

// useEngine switches this run to the engine s records, noting once on w if
// the user names another. restore is for tests.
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

func engineConflictNote(p *project.Project, named, rec engine.Endpoint) string {
	return fmt.Sprintf("%s names %s, but %s's machine is on %s (its settings): vmchamp uses that one",
		named.Source, named.Host, p.Name, engine.Describe(rec))
}

// recordEngine records the engine of a container's machine in s if none is
// recorded yet: where the machine already is, else the user's named engine or
// the first that answers (as ResolveEndpoint). setup records its row's
// choice; this is for start, also without a terminal. Saves s if changed.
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

// otherEngines is engine.OtherEngines; tests keep off the host's engines.
var otherEngines = engine.OtherEngines

// newEngineNoteOf is newEngineNote for p's new container machine on the
// engine its settings s record, on a Mac only.
// It asks the other engines before print (Task.Print) holds the progress line.
func newEngineNoteOf(ctx context.Context, print func(func(io.Writer)), p *project.Project, s *settings.Settings) {
	if !engine.OnMac() || !s.OnEngine() || s.EngineHost == "" {
		return
	}
	ep := engine.RecordedEndpoint(s.Engine, s.EngineHost)
	if cur, err := engine.UserEndpoint(); err == nil && engine.SameHost(cur.Host, ep.Host) {
		ep.Source = cur.Source // the docker context that named it
	}
	if others := otherEngines(ctx, ep); len(others) > 0 {
		print(func(w io.Writer) { newEngineNote(w, ep, others, engine.SwitchCommand, setupCommand(p)) })
	}
}

// newEngineNote names the engine a new machine goes to, once, when others
// answer too (a Mac's Colima, OrbStack, Docker Desktop), with how to
// switch: the docker context decides, which an install may have changed.
func newEngineNote(w io.Writer, ep engine.Endpoint, others []engine.Candidate, switchCmd func(engine.Endpoint) string, setup string) {
	if len(others) == 0 {
		return
	}
	what := "the new machine goes to " + cmp.Or(engine.Product(ep.Host), engine.Describe(ep))
	if ep.Named() {
		what += ", named by " + ep.Source
	}
	var names []string
	for _, c := range others {
		names = append(names, cmp.Or(engine.Product(c.Host), engine.Describe(c.Endpoint)))
	}
	what += "; " + strings.Join(names, ", ") + " answer"
	if len(others) == 1 {
		what += "s"
	}
	what += " too"
	ui.Problem(w, ui.KindNote, what, switchCmd(others[0].Endpoint)+" · for the next new machines; "+setup+" moves this one")
}

func machineEngine(p *project.Project, ms []engine.Machine) (engine.Endpoint, bool) {
	for _, m := range ms {
		if m.Name == p.VM() && m.Caps().HostEngine && takenBy(p, &m) == "" && m.Engine.Host != "" {
			return m.Engine, true
		}
	}
	return engine.Endpoint{}, false
}

// proposeEngine is setup's proposal without a recorded engine: the engine p's
// machine is on, else the user's named one ($DOCKER_HOST) if usable, else
// the first of choices that takes a container machine.
func proposeEngine(p *project.Project, ms []engine.Machine, choices []engine.Candidate) (kind, host string, ok bool) {
	if ep, ok := machineEngine(p, ms); ok {
		if i := slices.IndexFunc(choices, func(c engine.Candidate) bool { return c.Host != "" && engine.SameHost(c.Host, ep.Host) }); i >= 0 {
			return choices[i].Kind, choices[i].Host, true
		}
		return engine.KindOf(ep), ep.Host, true
	}
	i := slices.IndexFunc(choices, func(c engine.Candidate) bool { return c.Usable() && c.Named() })
	if i < 0 {
		i = slices.IndexFunc(choices, engine.Candidate.Usable)
	}
	if i < 0 {
		return "", "", false
	}
	return choices[i].Kind, choices[i].Host, true
}

// otherEngineMachine is p's machine if it is on another engine than s records
// (setup changed it); nil if none, or if p also has one on s's engine.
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
	// kind is engine.EngineKind.
	kind func(ep engine.Endpoint) string
	out  io.Writer
}

// moveEngine asks before recreating m on the engine s now records; all but
// /work and the home is lost. Yes removes m like rm (settings, host home and
// rules stay) and a start makes the new one. No records m's engine again.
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

// removeMachine removes m like rm (bridge, container and volumes) under p's
// machine lock; settings, host home and network rules stay.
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

var registerSavedOnce sync.Once

// registerSavedEngines tells engine.DockerMachines the engines all projects'
// settings record, so their machines are listed.
func registerSavedEngines() {
	registerSavedOnce.Do(func() {
		dir, err := project.SettingsDir()
		if err != nil {
			return
		}
		confs, _ := filepath.Glob(filepath.Join(dir, "*"+project.SettingsExt))
		if login, err := project.Login().SettingsFile(); err == nil {
			confs = append(confs, login)
		}
		var eps []engine.Endpoint
		for _, c := range confs {
			if ep, ok := savedEngine(c); ok && !slices.Contains(eps, ep) {
				eps = append(eps, ep)
			}
		}
		engine.AddKnownEndpoints(eps...)
	})
}

// savedEngine reads path line by line, so settings that do not load still
// name their engine.
func savedEngine(path string) (engine.Endpoint, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return engine.Endpoint{}, false
	}
	kind, host := settings.Peek(b, "engine"), settings.Peek(b, "engine_host")
	if !strings.HasPrefix(host, "unix:///") && !strings.HasPrefix(host, "tcp://") {
		return engine.Endpoint{}, false
	}
	return engine.Endpoint{Host: host, Source: engine.SettingsSource, Kind: kind}, true
}
