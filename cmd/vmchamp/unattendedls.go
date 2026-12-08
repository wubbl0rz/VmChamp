package main

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// unattendedLsOut is what vmchamp unattended ls prints, as JSON. Fields
// are only added, none renamed or removed.
type unattendedLsOut struct {
	Machines []lsMachine `json:"machines"`
	// Error: an engine that does not answer, whose containers are
	// missing from Machines; else none.
	Error *stateError `json:"error,omitempty"`
}

// lsMachine is one machine of unattended ls.
type lsMachine struct {
	Name      string `json:"name"`          // the machine name, its ssh alias
	Machine   string `json:"machine"`       // the machine's own name (vmchamp-<name>)
	Scratch   bool   `json:"scratch"`       // a scratch machine
	Dir       string `json:"dir,omitempty"` // the project dir; none for a scratch machine
	State     string `json:"state"`         // running or stopped
	Backend   string `json:"backend"`       // vm or container
	OtherUser bool   `json:"other_user,omitempty"`
}

// lsMachines are the machines of ms that ls lists (only the scratch
// ones: scratch), sorted by name.
func lsMachines(ms []engine.Machine, scratch bool) []lsMachine {
	out := []lsMachine{}
	for _, m := range ms {
		name := project.NameOf(m.Name)
		sc := m.Labels[engine.ScratchLabel] == "true"
		if name == m.Name || scratch && !sc {
			continue
		}
		state := "stopped"
		if m.Running() {
			state = "running"
		}
		dir := m.Labels[engine.ProjectLabel]
		out = append(out, lsMachine{Name: name, Machine: m.Name, Scratch: sc, Dir: dir, State: state,
			Backend: m.Backend, OtherUser: dir != "" && project.NotOurs(dir)})
	}
	slices.SortFunc(out, func(a, b lsMachine) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// unattendedLs is vmchamp unattended ls [--scratch]: the machines of
// all projects and the scratch ones, as JSON. It only looks, as ls.
func unattendedLs(ctx context.Context, args []string) error {
	fl := newFlags("unattended ls")
	scratch := fl.Bool("scratch", false, "list only the scratch machines")
	parseFlags(fl, args)
	if fl.NArg() > 0 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
	ms, err, cErr := installedMachines(mctx)
	cancel()
	if err != nil {
		return err
	}
	out := unattendedLsOut{Machines: lsMachines(ms, *scratch)}
	if cErr != nil {
		out.Error = lsEngineError(cErr)
	}
	if err := writeJSON(os.Stdout, out); err != nil {
		return err
	}
	if out.Error != nil {
		os.Exit(1)
	}
	return nil
}

// lsEngineError is unattended ls's error for cErr, the containers'
// (installedMachines); nil for a default engine that does not answer
// while no project's settings are for a container (as ls: no news).
func lsEngineError(cErr error) *stateError {
	if errors.Is(cErr, engine.ErrDefaultEngineDown) {
		if dir, err := project.SettingsDir(); err != nil || !anyDockerSettings(dir) {
			return nil
		}
	}
	if ep, ok := engine.DownEndpoint(cErr); ok {
		return &stateError{
			Engine:  ep.Host,
			Message: ep.Host + " (" + ep.Source + ") does not answer (" + engine.DownReason(cErr) + ")",
			Hint:    check.DownHint(ep, cErr),
		}
	}
	return &stateError{Message: "the containers are missing: " + cErr.Error()}
}
