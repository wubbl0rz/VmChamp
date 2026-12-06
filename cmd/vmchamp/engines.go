package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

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
	if !s.Container() || s.EngineHost == "" {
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
// or the only one that answers; of several, ask (a terminal) picks one,
// else the first (as ResolveEndpoint). It saves s if it changed it and
// makes the run use the engine (useEngine).
func recordEngine(ctx context.Context, p *project.Project, s *settings.Settings, path, where string, ask bool) error {
	if !s.Container() {
		return nil
	}
	if s.EngineHost == "" {
		ep, ok, err := chooseEngine(ctx, p, ask)
		if err != nil {
			return err
		}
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
func chooseEngine(ctx context.Context, p *project.Project, ask bool) (engine.Endpoint, bool, error) {
	registerSavedEngines()
	cs, _ := engine.DockerMachines(ctx)
	for _, m := range cs {
		if m.Name == p.VM() && takenBy(p, &m) == "" && m.Engine.Host != "" {
			ep := m.Engine
			ep.Kind = engine.EngineKind(ctx, ep)
			return ep, true, nil
		}
	}
	cands, _ := engine.EngineCandidates(ctx)
	switch {
	case len(cands) == 0:
		return engine.Endpoint{}, false, nil
	case len(cands) == 1 || !ask:
		return cands[0].Endpoint, true, nil
	}
	i, err := askEngine(ctx, stdin, os.Stdout, cands)
	if err != nil {
		return engine.Endpoint{}, false, err
	}
	return cands[i].Endpoint, true, nil
}

// askEngine asks which of cands (several) the machine goes on, by
// number; Enter takes the first.
func askEngine(ctx context.Context, r *bufio.Reader, w io.Writer, cands []engine.Candidate) (int, error) {
	fmt.Fprintln(w, "Several container engines answer here; the machine stays on the one you pick:")
	for i, c := range cands {
		fmt.Fprintf(w, "  %d  %s\n", i+1, c)
	}
	for {
		a, err := ui.Ask(ctx, r, w, "engine", "1")
		if err != nil {
			return 0, err
		}
		if n, err := strconv.Atoi(strings.TrimSpace(a)); err == nil && n >= 1 && n <= len(cands) {
			return n - 1, nil
		}
		ui.Invalid(w, fmt.Sprintf("a number from 1 to %d", len(cands)), "")
	}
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
