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

// unattendedLsOut is unattended ls's JSON. Fields may only be added,
// never renamed or removed.
type unattendedLsOut struct {
	Machines []lsMachine `json:"machines"`
	// Error: an engine did not answer, so its containers are missing.
	Error *stateError `json:"error,omitempty"`
}

type lsMachine struct {
	Name      string `json:"name"`          // the machine name, its ssh alias
	Machine   string `json:"machine"`       // the machine's own name (vmchamp-<name>)
	Scratch   bool   `json:"scratch"`       // a scratch machine
	Dir       string `json:"dir,omitempty"` // the project dir; none for a scratch machine
	State     string `json:"state"`         // running or stopped, or what halts it (paused, io-error, …)
	Backend   string `json:"backend"`       // vm or container
	OtherUser bool   `json:"other_user,omitempty"`
	// Disk: what its own disk takes on the host (a vm's overlay, a
	// container's writable layer); none if the backend did not say in time.
	Disk *int64 `json:"disk_bytes,omitempty"`
}

// lsMachines are ms as ls lists them (only scratch ones with scratch), by name.
func lsMachines(ms []engine.Machine, scratch bool) []lsMachine {
	out := []lsMachine{}
	for _, m := range ms {
		name := project.NameOf(m.Name)
		sc := m.Labels[engine.ScratchLabel] == "true"
		if name == m.Name || scratch && !sc {
			continue
		}
		state := "stopped"
		if m.Alive() {
			state = m.State
		}
		dir := m.Labels[engine.ProjectLabel]
		out = append(out, lsMachine{Name: name, Machine: m.Name, Scratch: sc, Dir: dir, State: state,
			Backend: m.Backend, OtherUser: dir != "" && project.NotOurs(dir)})
	}
	slices.SortFunc(out, func(a, b lsMachine) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// unattendedLs prints all machines as JSON. Read-only, like ls.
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
	out := unattendedLsOut{Machines: lsMachines(userMachines(ms), *scratch)}
	disks := machineDisks(ctx, userMachines(ms))
	for i, m := range out.Machines {
		if d, ok := disks[m.Machine]; ok {
			out.Machines[i].Disk = &d.Used
		}
	}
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

// lsEngineError is the JSON error for cErr; nil for an unanswering
// default engine no project uses (as ls).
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
	return &stateError{Message: "could not list the containers: " + cErr.Error()}
}
