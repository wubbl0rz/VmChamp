package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// lsFlags returns the flag set of ls and its --scratch.
func lsFlags() (fl *flag.FlagSet, scratch *bool) {
	fl = newFlags("ls")
	scratch = fl.Bool("scratch", false, "list only the scratch machines")
	return fl, scratch
}

// machineNameList are the names of the machines of all projects and
// the scratch ones (only those: scratch), sorted, as ls lists them;
// none if they cannot be listed.
func machineNameList(ctx context.Context, scratch bool) []string {
	ms, err, _ := installedMachines(ctx)
	if err != nil {
		return nil
	}
	var names []string
	for _, m := range ms {
		if project.NameOf(m.Name) == m.Name || scratch && m.Labels[engine.ScratchLabel] != "true" {
			continue
		}
		names = append(names, project.NameOf(m.Name))
	}
	slices.Sort(names)
	return names
}

// ls lists the machines of all projects and the scratch ones: name (the
// ssh host), state and project directory. It changes nothing.
func ls(ctx context.Context, args []string) error {
	fl, scratch := lsFlags()
	parseFlags(fl, args)
	if fl.NArg() > 0 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	// The engines are asked at once (engine.DockerMachines), the run's
	// own at most machinesTimeout.
	mctx, cancel := context.WithTimeout(ctx, machinesTimeout)
	ms, err, cErr := installedMachines(mctx)
	cancel()
	if err != nil {
		return err
	}
	// Problems come last, after the table.
	defer func() {
		switch {
		case cErr == nil:
		case errors.Is(cErr, engine.ErrDefaultEngineDown):
			// Only if a machine may be a container: else the builds' fallback
			// to the builder VM is no news (status tells).
			if dir, err := project.SettingsDir(); err == nil && anyDockerSettings(dir) {
				ui.Warn(os.Stdout, "the host's engine does not answer (%s): its containers are not listed", engine.DownReason(cErr))
			}
		default:
			ui.Warn(os.Stdout, "the containers are missing: %v", cErr)
		}
	}()
	// What is not a project's machine is no one's.
	ms = slices.DeleteFunc(ms, func(m engine.Machine) bool {
		return project.NameOf(m.Name) == m.Name ||
			*scratch && m.Labels[engine.ScratchLabel] != "true"
	})
	slices.SortFunc(ms, func(a, b engine.Machine) int { return strings.Compare(a.Name, b.Name) })
	if len(ms) == 0 {
		fmt.Printf("no machines %s %s creates one\n", ui.Dim("·"), ui.Cyan("vmchamp start"))
		return nil
	}
	// Stats samples for a quarter of a second.
	// By backend and engine: one machine's of each says which.
	running := map[string][]string{}
	backends := map[string]engine.Backend{}
	for _, m := range ms {
		if m.Running() {
			k := m.Backend + " " + m.Engine.Host
			running[k] = append(running[k], m.Name)
			backends[k] = engine.BackendOf(&m)
		}
	}
	us := map[string]engine.Usage{}
	for k, names := range running {
		maps.Copy(us, backends[k].Stats(ctx, names))
	}
	cpus, mems := map[string]string{}, map[string]string{}
	anyUsage := false
	for _, m := range ms {
		if u, ok := us[m.Name]; ok {
			cpus[m.Name], mems[m.Name] = cpuText(u), memText(&m, u, "/")
			anyUsage = true
		}
	}
	var rows [][]string
	home := homeDir()
	for _, m := range ms {
		state := m.State
		if m.Running() {
			state = ui.Green(state)
		}
		row := []string{ui.Bold(project.NameOf(m.Name)), state}
		if anyUsage {
			row = append(row, cpus[m.Name], mems[m.Name])
		}
		rows = append(rows, append(row, ui.Dim(lsWhere(&m, home))))
	}
	head := []string{"name", "state"}
	var right []int
	if anyUsage {
		head, right = append(head, "cpu", "memory"), []int{2}
	}
	ui.Table(os.Stdout, append(head, "where"), rows, right...)
	return nil
}

// lsWhere is ls's where of m: its project's directory (~ for home),
// whose it is and what kind.
func lsWhere(m *engine.Machine, home string) string {
	who := tildeHome(owner(m), home)
	if d := m.Labels[engine.ProjectLabel]; d != "" && project.NotOurs(d) {
		who += " · another user's"
	}
	if n := m.Caps().Noun; n != "" {
		who += " · " + n
	}
	if m.Caps().HostDisk {
		who += vmDiskNote(m.Name)
	}
	return who
}
