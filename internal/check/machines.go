package check

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// sshDialTimeout bounds asking a running machine's sshd: an isolated
// container's goes through the engine's exec, whose first connect takes
// Podman about 1.6s. The machines are asked all at once.
const sshDialTimeout = 5 * time.Second

// probes is what Machines asks about the machines beyond the backends'
// lists; tests fake it.
type probes struct {
	dirExists func(dir string) bool
	// notOurs: a directory this user may not look at (another host
	// user's project); nil: none is.
	notOurs func(dir string) bool
	sshUp   map[string]bool // machine name -> sshd answers
}

// Machines counts vmchamp's machines (vm and containers) and reports
// orphans and machines whose sshd does not answer.
func Machines(e *Env) Section {
	return machinesSection(e.Machines, e.MachinesErr, probes{
		dirExists: func(dir string) bool { fi, err := os.Stat(dir); return err == nil && fi.IsDir() },
		notOurs:   project.NotOurs,
		sshUp:     dialAll(e.Machines, sshDialTimeout),
	})
}

// dialAll asks, all at once, the sshd of every running machine in ms
// (engine.DialSSH: its port, or one exec'd in an isolated container).
func dialAll(ms []engine.Machine, timeout time.Duration) map[string]bool {
	up := map[string]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := range ms {
		m := &ms[i]
		if !m.Running() || !m.HasSSH() {
			continue
		}
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			ok := false
			if c, err := engine.DialSSH(ctx, m); err == nil {
				c.Close()
				ok = true
			}
			mu.Lock()
			up[m.Name] = ok
			mu.Unlock()
		})
	}
	wg.Wait()
	return up
}

func machinesSection(ms []engine.Machine, msErr error, pr probes) Section {
	s := Section{Title: "machines"}
	if msErr != nil {
		s.Items = append(s.Items, Item{Status: Fail, Label: "machines", Detail: oneLine(msErr.Error()),
			Hint: "the machines cannot be listed; try again, the next vmchamp start shows the same error"})
		return s
	}
	ms = slices.Clone(ms)
	slices.SortFunc(ms, func(a, b engine.Machine) int { return strings.Compare(a.Name, b.Name) })
	var items []Item
	n, running := 0, 0
	for i := range ms {
		m := &ms[i]
		n++
		if m.Running() {
			running++
		}
		if it, ok := machineProblem(m, pr); ok {
			items = append(items, it)
		}
	}
	count := "no machines"
	if n > 0 {
		count = plural(n, "machine") + ", " + strconv.Itoa(running) + " running"
	}
	s.Items = append([]Item{{Status: Info, Label: "machines", Brief: count}}, items...)
	return s
}

// machineProblem is what is wrong with a project's machine m, ok false if
// nothing is.
func machineProblem(m *engine.Machine, pr probes) (it Item, ok bool) {
	dir := m.Labels[engine.ProjectLabel]
	scratch := dir == "" && m.Labels[engine.ScratchLabel] == "true"
	target := shq.Word(dir)
	if scratch {
		target = project.NameOf(m.Name)
	}
	it = Item{Status: Warn, Label: m.Name}
	if !scratch && dir != "" && pr.notOurs != nil && pr.notOurs(dir) {
		// Another host user's, on a shared engine: theirs to look after.
		return Item{}, false
	}
	switch {
	case dir == "" && !scratch:
		it.Detail = "not made by this vmchamp"
		it.Hint = "vmchamp rm -m " + project.NameOf(m.Name) + " · removes it, after asking"
	case !scratch && !pr.dirExists(dir):
		it.Detail = "project directory gone · " + dir
		it.Hint = "vmchamp move --relink -m " + project.NameOf(m.Name) + " · in its new directory takes it over; vmchamp rm -m " + project.NameOf(m.Name) + " removes it"
	case m.VsockDown:
		it.Detail = "its vsock device (" + engine.VsockdName + ") does not run · ssh and the bridge cannot reach it"
		it.Hint = "vmchamp start -m " + target + " · starts it again"
	case m.NetdDown:
		it.Detail = "its network (netd) does not run · it reaches nothing, ssh and the bridge cannot reach it"
		it.Hint = "vmchamp start -m " + target + " · starts it again"
	case m.Running() && m.HasSSH() && !pr.sshUp[m.Name]:
		it.Detail = "sshd does not answer"
		it.Hint = "it may still be booting; if it stays so: vmchamp stop -m " + target + " && vmchamp start -m " + target
	default:
		return Item{}, false
	}
	return it, true
}
