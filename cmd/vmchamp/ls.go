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
	"sync"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func lsFlags() (fl *flag.FlagSet, scratch *bool) {
	fl = newFlags("ls")
	scratch = fl.Bool("scratch", false, "list only the scratch machines")
	return fl, scratch
}

func ls(ctx context.Context, args []string) error {
	fl, scratch := lsFlags()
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
	defer func() {
		switch {
		case cErr == nil:
		case errors.Is(cErr, engine.ErrDefaultEngineDown):
			// Only if a machine may be a container: otherwise falling back to the
			// builder VM is no news.
			if dir, err := project.SettingsDir(); err == nil && anyDockerSettings(dir) {
				ui.Warn(os.Stdout, "containers not listed: the container engine does not answer (%s)", engine.DownReason(cErr))
			}
		default:
			ui.Warn(os.Stdout, "could not list the containers: %v", cErr)
		}
	}()
	// Drop machines that belong to no project, and vmchamp's own.
	ms = slices.DeleteFunc(userMachines(ms), func(m engine.Machine) bool {
		return project.NameOf(m.Name) == m.Name ||
			*scratch && m.Labels[engine.ScratchLabel] != "true"
	})
	slices.SortFunc(ms, func(a, b engine.Machine) int { return strings.Compare(a.Name, b.Name) })
	if len(ms) == 0 {
		if *scratch {
			fmt.Printf("no scratch machines %s %s creates one\n", ui.Dim("·"), ui.Cyan("vmchamp scratch"))
		} else {
			fmt.Printf("no machines %s %s creates one\n", ui.Dim("·"), ui.Cyan("vmchamp start"))
		}
		return nil
	}
	// Stats samples for 250 ms, so ask once per backend and engine.
	running := map[string][]string{}
	backends := map[string]engine.Backend{}
	for _, m := range ms {
		if m.Running() {
			k := m.Backend + " " + m.Engine.Host
			running[k] = append(running[k], m.Name)
			backends[k] = engine.BackendOf(&m)
		}
	}
	// The disks meanwhile: a header per vm, one list per container engine.
	var disks map[string]engine.Disk
	var wg sync.WaitGroup
	wg.Go(func() { disks = machineDisks(ctx, ms) })
	us := map[string]engine.Usage{}
	for k, names := range running {
		maps.Copy(us, backends[k].Stats(ctx, names))
	}
	wg.Wait()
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
	engines := lsEngines(ms)
	for _, m := range ms {
		state := m.State
		switch {
		case m.Running():
			state = ui.Green(state)
		case m.Halted():
			state = ui.Yellow(state)
		}
		name := ui.Bold(project.NameOf(m.Name))
		if engine.Emulated(m.Labels[engine.ArchLabel]) {
			name += ui.Aside(engine.MachineArchOf(&m))
		}
		row := []string{name, state}
		if anyUsage {
			row = append(row, cpus[m.Name], mems[m.Name])
		}
		if len(disks) > 0 {
			disk := ""
			if d, ok := disks[m.Name]; ok {
				disk = ui.Bytes(d.Used)
			}
			row = append(row, disk)
		}
		where := lsWhere(&m, home)
		if engines > 1 && m.Caps().HostEngine {
			if n := engine.EngineName(m.Engine); n != "" {
				where += " in " + n
			}
		}
		rows = append(rows, append(row, ui.Dim(where)))
	}
	head := []string{"name", "state"}
	var right []int
	if anyUsage {
		head, right = append(head, "cpu", "memory"), []int{2}
	}
	if len(disks) > 0 {
		head, right = append(head, "disk"), append(right, len(head))
	}
	ui.Table(os.Stdout, append(head, "where"), rows, right...)
	lsHalted(os.Stdout, ms)
	lsAsks(os.Stdout, ms)
	return nil
}

// lsEngines counts the engines the container machines of ms are on: with
// more than one, ls names each machine's (Colima, Docker Desktop, podman).
func lsEngines(ms []engine.Machine) int {
	var hosts []string
	for _, m := range ms {
		if !m.Caps().HostEngine || m.Engine.Host == "" {
			continue
		}
		if !slices.ContainsFunc(hosts, func(h string) bool { return engine.SameHost(h, m.Engine.Host) }) {
			hosts = append(hosts, m.Engine.Host)
		}
	}
	return len(hosts)
}

func lsWhere(m *engine.Machine, home string) string {
	who := tildeHome(owner(m), home)
	if d := m.Labels[engine.ProjectLabel]; d != "" && project.NotOurs(d) {
		who += " · another user's"
	}
	if n := m.Caps().Noun; n != "" {
		who += " · " + n
	}
	return who
}
