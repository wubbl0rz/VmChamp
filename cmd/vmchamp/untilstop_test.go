package main

import (
	"context"
	"io"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// untilStopEnv is a running fake machine in filtered (record and
// setting) whose netd has all until stop; closed is offered (no vsock
// tool needed). The string is the mode netd has in force.
func untilStopEnv(t *testing.T) (*fakeEnv, *settings.Settings, *string) {
	t.Helper()
	e := fakeProject(t)
	e.vm.caps.ClosedNeeds = ""
	e.writeSettings(t, engine.NetFiltered)
	e.vm.set(e.p.VM(), func(m *engine.Machine) { m.Labels[engine.SettingLabel("network")] = engine.NetFiltered })
	s, err := settings.Load(e.conf)
	if err != nil || s == nil {
		t.Fatalf("settings: %v", err)
	}
	netdNow := engine.NetAll
	oldState, oldUntil := netdState, netdUntilStop
	t.Cleanup(func() { netdState, netdUntilStop = oldState, oldUntil })
	netdState = func(context.Context, *engine.Machine) (string, bool) { return netdNow, true }
	netdUntilStop = func(_ context.Context, _ *engine.Machine, to string) error {
		netdNow = to
		return nil
	}
	return e, s, &netdNow
}

// A mode that cannot switch live (closed) is saved for the next start,
// and a wider mode until stop (all) ends at once: netd goes back to the
// machine's own mode.
func TestNetworkSetNotLiveEndsUntilStop(t *testing.T) {
	e, s, netdNow := untilStopEnv(t)
	m, err := e.vm.VM(e.ctx, io.Discard, e.p.VM())
	if err != nil || m == nil {
		t.Fatalf("machine: %v", err)
	}
	out, err := plainOut(t, func() error { return networkSet(e.ctx, termOut(), e.p, s, m, engine.NetClosed) })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if *netdNow != engine.NetFiltered {
		t.Errorf("netd still in %q after network=closed", *netdNow)
	}
	wantSaid(t, "network=closed", out, e.p.Name+"  network all → filtered now, the switch until stop ended", "filtered → closed saved")
	if got := savedNetwork(t, e.conf); got != engine.NetClosed {
		t.Errorf("setting %s, want closed", got)
	}
}

// The same through setup (the form's path): closed saved, the switch
// until stop ended.
func TestSetupNetworkNotLiveEndsUntilStop(t *testing.T) {
	e, s, netdNow := untilStopEnv(t)
	s.Network = engine.NetClosed
	if err := saveSettings(e.p, s); err != nil {
		t.Fatal(err)
	}
	var applied bool
	out, err := plainOut(t, func() (err error) { applied, err = setupNetworkNow(e.ctx, termOut(), e.p, s); return err })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if applied {
		t.Error("closed applied live")
	}
	if *netdNow != engine.NetFiltered {
		t.Errorf("netd still in %q after setup network=closed", *netdNow)
	}
	wantSaid(t, "setup closed", out, e.p.Name+"  network all → filtered now, the switch until stop ended", "applies at the next start")
}

// With closed saved while the machine runs filtered, status names
// network=closed as the end of all until stop, and that command ends it.
func TestStatusUntilStopHintEndsIt(t *testing.T) {
	e, s, netdNow := untilStopEnv(t)
	s.Network = engine.NetClosed
	if err := saveSettings(e.p, s); err != nil {
		t.Fatal(err)
	}
	defer func(s []func(*check.Env) check.Section) { statusSections = s }(statusSections)
	statusSections = nil
	out := e.run(t, status, "-m", e.p.Dir)
	wantSaid(t, "status", out, "all (until stop, then closed)", "· vmchamp setup -m "+shellWord(e.p.Dir)+" network=closed ends it")
	out = e.run(t, setup, "-m", e.p.Dir, "network=closed")
	if *netdNow != engine.NetFiltered {
		t.Errorf("netd still in %q after the command status named:\n%s", *netdNow, out)
	}
}
