package check

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// projectDialTimeout bounds ForProject's asking the machine's sshd.
const projectDialTimeout = 2 * time.Second

// ForProject is what of the host touches the project's machine, for
// vmchamp status: on vm /dev/kvm and virtiofsd's sandbox; network closed
// without what it needs (engine.ClosedNeeds); on docker what the machine's engine says
// of its host (tun, SELinux, rootful); the free space where its files
// go (a statfs, no walk); and the machine itself (e.Machine): its sshd,
// netd and vsock device. Only problems, Warn and Fail (verbose also
// hints, an Info with a Hint): nothing of other
// machines, the storage totals or the tools (vmchamp self status has
// all of those). Its parts run at once.
func ForProject(e *Env) Section {
	sec := Section{Title: "host"}
	if e == nil || e.Project == nil {
		return sec
	}
	var parts []func() []Item
	switch e.Backend {
	case engine.BackendVM:
		parts = append(parts, func() []Item {
			st := statKVM("/dev/kvm")
			st.container = inContainer("/")
			return []Item{kvmItem(st)}
		}, func() []Item {
			return []Item{sandboxItem(engine.VirtiofsdSandbox, engine.CheckUserns(ctxOf(e), false), engine.HasLandlock(), true)}
		})
	case engine.BackendDocker:
		parts = append(parts, func() []Item { return engineNoteItems(e) })
	}
	parts = append(parts, func() []Item {
		// Only settings of the machine's backend (e.Backend): with
		// another one (setup changed it), start makes a new machine.
		s, _ := settingsItem(e.Project)
		if s == nil || s.Backend != e.Backend {
			return nil
		}
		if it, ok := networkItem(s, engine.NetworkOK); ok {
			return []Item{it}
		}
		return nil
	})
	parts = append(parts, func() []Item { return projectFreeItems(e) })
	if m := e.Machine; m != nil {
		parts = append(parts, func() []Item {
			up := dialAll([]engine.Machine{*m}, projectDialTimeout)
			it, ok := machineProblem(m, probes{
				dirExists: func(dir string) bool { fi, err := os.Stat(dir); return err == nil && fi.IsDir() },
				sshUp:     up,
			})
			if !ok {
				return nil
			}
			return []Item{it}
		})
	}
	got := make([][]Item, len(parts))
	var wg sync.WaitGroup
	for i, f := range parts {
		wg.Go(func() { got[i] = f() })
	}
	wg.Wait()
	for _, items := range got {
		for _, it := range items {
			// Verbose also a hint (AppArmor on Docker); never a Brief:
			// status's own lines say what is fine.
			if it.Status == Warn || it.Status == Fail || e.Verbose && it.Hint != "" {
				it.Brief = ""
				sec.Items = append(sec.Items, it)
			}
		}
	}
	return sec
}

// engineNoteItems are the project's engine (the run's: its settings')
// for a container machine: a Fail if there is none or it does not
// answer, else what it says of its host: no usable tun device, SELinux,
// rootful, AppArmor.
func engineNoteItems(e *Env) []Item {
	ctx, cancel := context.WithTimeout(ctxOf(e), engineTimeout)
	defer cancel()
	ep, err := engine.HostEndpoint()
	if err != nil {
		return []Item{{Status: Fail, Label: "container engine", Detail: oneLine(err.Error()),
			Hint: "the machine is a container: start its engine, or vmchamp setup another backend"}}
	}
	cli, err := engine.NewClient(ctx)
	if err != nil {
		return []Item{{Status: Fail, Label: "container engine",
			Detail: ep.Host + " (" + ep.Source + ") does not answer (" + engine.DownReason(err) + ")", Hint: DownHint(ep, err)}}
	}
	var items []Item
	if d, h := engine.TunProblem(cli); d != "" {
		items = append(items, Item{Status: Fail, Label: "/dev/net/tun", Detail: d, Hint: h})
	}
	if d := engine.SELinuxNote(cli); d != "" {
		items = append(items, Item{Status: Warn, Label: "SELinux", Detail: d, Hint: "for a machine SELinux confines, use the vm backend"})
	}
	apparmor, rootful := engine.HostNotes(cli)
	return append(items, hostNoteItems(engine.BackendDocker, apparmor, rootful)...)
}

// projectFreeItems is the free space where the project's files go: the
// cache dir (a vm machine's disk) and its home's dir.
func projectFreeItems(e *Env) []Item {
	var places []place
	if e.Backend == engine.BackendVM {
		if cache, err := project.CacheDir(); err == nil {
			places = append(places, place{"cache", cache})
		}
	}
	if homes, err := project.HomesDir(); err == nil && homes != "" {
		places = append(places, place{"homes", homes})
	}
	return freeItems(places)
}
