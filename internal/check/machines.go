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
		s.Items = append(s.Items, Item{Status: Fail, Label: "machines", Detail: oneLine(msErr.Error())})
		return s
	}
	ms = slices.Clone(ms)
	slices.SortFunc(ms, func(a, b engine.Machine) int { return strings.Compare(a.Name, b.Name) })
	var items []Item
	var login []Item
	n, running := 0, 0
	for i := range ms {
		m := &ms[i]
		if m.Name == project.Login().VM() {
			// vmchamp's own, not the user's: an item of its own when
			// something is wrong (the verbose table lists it).
			if it := loginItem(m, pr); it.Status != Info {
				login = append(login, it)
			}
			continue
		}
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
	s.Items = append(s.Items, login...)
	return s
}

// loginItem is the login machine m of vmchamp auth: vmchamp starts and
// stops it, so the only fix offered is self repair, which removes it.
func loginItem(m *engine.Machine, pr probes) Item {
	it := Item{Status: Info, Label: "login machine", Detail: project.LoginName + " · " + m.State, Brief: project.LoginName + " · " + m.State}
	switch {
	case m.VsockDown, m.NetdDown:
		it.Detail = project.LoginName + " · a helper stopped"
	case m.Halted():
		it.Detail = project.LoginName + " · does not run · " + m.HaltedWhy()
	case m.Running() && m.HasSSH() && !pr.sshUp[m.Name]:
		it.Detail = project.LoginName + " · ssh does not answer · it may still be booting"
	default:
		return it
	}
	it.Status, it.Hint = Warn, "vmchamp self repair · removes it and its logins"
	return it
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
	it = Item{Status: Warn, Label: project.NameOf(m.Name)}
	if !scratch && dir != "" && pr.notOurs != nil && pr.notOurs(dir) {
		// Another host user's, on a shared engine: theirs to look after.
		return Item{}, false
	}
	switch {
	case dir == "" && !scratch:
		it.Detail = "not made by this vmchamp"
		it.Hint = "vmchamp rm -m " + project.NameOf(m.Name) + " · removes it"
	case !scratch && !pr.dirExists(dir):
		it.Detail = "project directory gone · " + dir
		it.Hint = "vmchamp move --relink -m " + project.NameOf(m.Name) + " · in its new directory takes it over; vmchamp rm -m " + project.NameOf(m.Name) + " removes it"
	case m.VsockDown:
		it.Detail = "a helper (" + engine.VsockdName + ") stopped · ssh cannot reach the machine"
		it.Hint = "vmchamp start -m " + target + " · starts it again"
	case m.NetdLost:
		it.Detail = "its network helper stopped · it has no network, ssh cannot reach it"
		it.Hint = "vmchamp stop -m " + target + " && vmchamp start -m " + target
	case m.NetdDown:
		it.Detail = "its network helper stopped · it has no network, ssh cannot reach it"
		it.Hint = "vmchamp start -m " + target + " · starts it again"
	case m.Halted():
		// Alive without its guest running: QEMU paused it for a disk it
		// could not write, it is paused, it crashed.
		it.Detail = "does not run · " + m.HaltedWhy()
		start, stop := "vmchamp start -m "+target, "vmchamp stop -m "+target
		switch {
		case m.Resumable() && m.State == "io-error":
			it.Hint = start + " · continues it once the host has space again; " + stop + " ends it"
		case m.Resumable():
			it.Hint = start + " · continues it"
		default:
			it.Hint = stop + " && " + start
		}
	case m.Running() && m.HasSSH() && !pr.sshUp[m.Name]:
		it.Detail = "ssh does not answer · it may still be booting"
		it.Hint = "vmchamp stop -m " + target + " && vmchamp start -m " + target
	case len(m.FullShares) > 0:
		// Since its start: virtiofsd says it once, not when it is over.
		it.Detail = "had too many files of the host open in " + strings.Join(m.FullShares, ", ") + " · programs there get \"Too many open files in system\""
		it.Hint = "vmchamp stop -m " + target + " && vmchamp start -m " + target + " · if it goes on"
	default:
		return Item{}, false
	}
	return it, true
}
