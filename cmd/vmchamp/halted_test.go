package main

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// A vm QEMU paused because the disk of the host was full (io-error) is
// alive: stop ends it (it said "is io-error already" and left qemu
// running, so that start failed with "already running").
func TestStopHalted(t *testing.T) {
	for _, st := range []string{"io-error", "paused", "guest-panicked"} {
		t.Run(st, func(t *testing.T) {
			e := fakeProject(t)
			e.vm.set(e.p.VM(), func(m *engine.Machine) { m.State = st })
			out := e.run(t, stop, "-m", e.p.Dir)
			wantSaid(t, "stop", out, "stopped "+e.p.Name)
			if strings.Contains(out, "already") || e.vm.stops != 1 {
				t.Errorf("not stopped (%d stops):\n%s", e.vm.stops, out)
			}
			if st == "io-error" {
				wantSaid(t, "stop", out, "QEMU had paused it, a disk could not be written")
			}
			if m, _ := e.vm.VM(e.ctx, io.Discard, e.p.VM()); m == nil || m.Alive() {
				t.Errorf("machine %+v", m)
			}
		})
	}
}

// start continues a machine QEMU paused and says why it was; one that
// cannot continue is an error with what to run, and no new boot.
func TestStartHalted(t *testing.T) {
	e := fakeProject(t)
	name, dir := e.p.Name, e.p.Dir
	e.vm.set(e.p.VM(), func(m *engine.Machine) { m.State = "io-error" })
	out := e.run(t, start, "--detach", "-m", dir)
	wantSaid(t, "continued", out, name+": continuing the machine",
		"warning: "+name+" was paused by QEMU, a disk could not be written (was the disk of the host full?) · continued now", name+"  ready in ")
	if strings.Contains(out, "starting the machine") || strings.Contains(out, "creating the machine") || e.vm.boots != 1 {
		t.Errorf("not continued in place (%d boots):\n%s", e.vm.boots, out)
	}

	// The disk is still full: the guest stops again.
	e.vm.set(e.p.VM(), func(m *engine.Machine) { m.State = "io-error" })
	e.vm.bootErr = &engine.HaltedError{Name: e.p.VM(), State: "io-error"}
	_, err := plainOut(t, func() error { return start(e.ctx, []string{"--detach", "-m", dir}) })
	want := name + " cannot continue: a disk still cannot be written (is the disk of the host full?)\n  vmchamp start -m "
	if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "continues it once the host has space again; vmchamp stop -m ") {
		t.Errorf("start with the disk still full: %v", err)
	}
	e.vm.bootErr = nil

	// Paused by hand: continued without a warning.
	e.vm.set(e.p.VM(), func(m *engine.Machine) { m.State = "paused" })
	out = e.run(t, start, "--detach", "-m", dir)
	wantSaid(t, "paused", out, name+": continuing the machine", name+"  ready in ")
	if strings.Contains(out, "warning:") {
		t.Errorf("a warning for a paused machine:\n%s", out)
	}

	// Crashed: only stop ends it.
	boots := e.vm.boots
	e.vm.set(e.p.VM(), func(m *engine.Machine) { m.State = "guest-panicked" })
	_, err = plainOut(t, func() error { return start(e.ctx, []string{"--detach", "-m", dir}) })
	if err == nil || !strings.Contains(err.Error(), name+" does not run: it is guest-panicked\n  vmchamp stop -m ") || !strings.Contains(err.Error(), " && vmchamp start -m ") {
		t.Errorf("start of a crashed machine: %v", err)
	}
	if e.vm.boots != boots {
		t.Error("a crashed machine was booted")
	}
	if m, _ := e.vm.VM(e.ctx, io.Discard, e.p.VM()); m == nil || m.State != "guest-panicked" {
		t.Errorf("machine %+v", m)
	}
}

// status and ls show the state of a halted machine and what to run.
func TestStatusAndLsHalted(t *testing.T) {
	e := fakeProject(t)
	e.vm.set(e.p.VM(), func(m *engine.Machine) { m.State = "io-error" })
	defer func(s []func(*check.Env) check.Section) { statusSections = s }(statusSections)
	statusSections = nil
	out := e.run(t, status, "-m", e.p.Dir)
	// What halts it and what to run is the machines check's (internal/check).
	wantSaid(t, "status", out, e.p.Name+"  io-error")
	if strings.Contains(out, "the machine does not run") {
		t.Errorf("the hint of a stopped machine:\n%s", out)
	}

	out = e.run(t, ls)
	wantSaid(t, "ls", out, "io-error", "warning: "+e.p.Name+" does not run: QEMU paused it, a disk could not be written (is the disk of the host full?)",
		"vmchamp start -m "+e.p.Name+" · continues it once the host has space again; vmchamp stop -m "+e.p.Name+" ends it")

	ms := []engine.Machine{
		{Name: project.Scratch("a").VM(), State: "running", Backend: engine.BackendVM},
		{Name: project.Scratch("b").VM(), State: "exited", Backend: engine.BackendVM},
		{Name: project.Scratch("c").VM(), State: "paused", Backend: engine.BackendContainer},
		{Name: project.Scratch("d").VM(), State: "internal-error", Backend: engine.BackendVM},
	}
	got, _ := plainOut(t, func() error { lsHalted(os.Stdout, ms); return nil })
	want := "warning: c does not run: it is paused\n  vmchamp start -m c · continues it\n" +
		"warning: d does not run: it is internal-error\n  vmchamp stop -m d && vmchamp start -m d"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}

	// The unattended pages say the state, never "stopped".
	lm := lsMachines([]engine.Machine{{Name: project.Scratch("x").VM(), State: "io-error", Backend: engine.BackendVM, Labels: map[string]string{engine.ScratchLabel: "true"}}}, false)
	if len(lm) != 1 || lm[0].State != "io-error" {
		t.Errorf("lsMachines: %+v", lm)
	}
}

// rm asks with the state; move, fork and --recreate take a halted
// machine for one that is alive.
func TestHaltedIsAlive(t *testing.T) {
	e := fakeProject(t)
	e.vm.set(e.p.VM(), func(m *engine.Machine) { m.State = "io-error" })
	m, _ := e.vm.VM(e.ctx, io.Discard, e.p.VM())
	if q := rmQuestion(e.p, m, false, false); !strings.Contains(q, "(io-error, only /work stays)") {
		t.Errorf("rm asks %q", q)
	}
	if _, err := planRecreate(e.p, m, nil); err == nil || !strings.Contains(err.Error(), "is io-error: --recreate replaces only a stopped machine") {
		t.Errorf("--recreate: %v", err)
	}
	replaced, err := settle(e.p, m, []string{"features"}, resize{}, true, settleActions{warn: func(string) {}})
	if replaced || err != nil {
		t.Errorf("settle replaces a halted machine: %v %v", replaced, err)
	}
}
