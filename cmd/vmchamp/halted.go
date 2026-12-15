package main

import (
	"fmt"
	"io"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// A halted machine (engine.Machine.Halted) is alive without its guest
// running: QEMU paused it after a failed disk write (io-error, the disk
// of the host is full), someone paused it, it crashed. stop and rm end
// it like a running one; start continues it where it can
// (engine.Machine.Resumable) and says how to restart it where not.

// haltedFix is the fix line for the halted m: start where that continues
// it, else stop and start. cmd colours a command (ui.Cyan; nil: plain).
func haltedFix(m *engine.Machine, stop, start string, cmd func(string) string) string {
	if cmd == nil {
		cmd = func(s string) string { return s }
	}
	switch {
	case m.Resumable() && m.State == "io-error":
		return cmd(start) + " · continues it once the host has space again; " + cmd(stop) + " ends it"
	case m.Resumable():
		return cmd(start) + " · continues it"
	}
	return cmd(stop + " && " + start)
}

// haltedCommands are the stop and start commands of p, for a fix line.
func haltedCommands(p *project.Project) (stop, start string) {
	stop, _ = recreateCommands(p)
	return stop, startCommand(p)
}

// haltedError is why a command that needs p's machine running or stopped
// cannot go on with the halted m, and what to run.
func haltedError(p *project.Project, m *engine.Machine) error {
	stop, start := haltedCommands(p)
	return fmt.Errorf("%s does not run: %s\n  %s", p.Name, m.HaltedWhy(), haltedFix(m, stop, start, ui.Cyan))
}

// stillHaltedError: start continued m, and its guest stopped again (now
// in state).
func stillHaltedError(p *project.Project, m *engine.Machine, state string) error {
	now := *m
	now.State = state
	if !now.Halted() {
		return fmt.Errorf("%s did not continue (%s)", p.Name, state)
	}
	stop, start := haltedCommands(p)
	what := now.HaltedWhy()
	if state == "io-error" {
		what = "a disk still cannot be written (is the disk of the host full?)"
	}
	return fmt.Errorf("%s cannot continue: %s\n  %s", p.Name, what, haltedFix(&now, stop, start, ui.Cyan))
}

// haltedAside is what stop adds to its result for a machine that was
// halted.
func haltedAside(m *engine.Machine) string {
	if m.State == "io-error" {
		return "QEMU had paused it, a disk could not be written"
	}
	return "it was " + m.State
}

// lsHalted warns of each halted machine in ms below ls's table.
func lsHalted(w io.Writer, ms []engine.Machine) {
	for i := range ms {
		m := &ms[i]
		if !m.Halted() {
			continue
		}
		name := project.NameOf(m.Name)
		opt := machineOpt(name)
		ui.Problem(w, ui.KindWarning, name+" does not run: "+m.HaltedWhy(), haltedFix(m, "vmchamp stop"+opt, "vmchamp start"+opt, nil))
	}
}
