package e2e

import (
	"sync"
	"testing"
	"time"
)

// A queue that waits longer in all than the stall, but sees a machine
// finish within each stretch of it, gets its slots.
func TestSlotWaitWhileProgress(t *testing.T) {
	const stall = 400 * time.Millisecond
	p := newSlotPool(2)
	for range 2 {
		if err := p.take(stall); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range 2 {
		wg.Go(func() { errs[i] = p.take(stall) })
	}
	// One machine done after 250 ms, the other 250 ms later: the second
	// waiter waits 500 ms in all, longer than the stall.
	time.Sleep(250 * time.Millisecond)
	p.release()
	time.Sleep(250 * time.Millisecond)
	p.release()
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("waiter %d: %v", i, err)
		}
	}
}

// Main machines leave two slots for the stories beside them, down to the
// smallest run.
func TestMainsCap(t *testing.T) {
	for _, c := range []struct{ machines, want int }{{3, 1}, {4, 2}, {5, 3}, {8, 6}} {
		if got := mainsCap(c.machines); got != c.want {
			t.Errorf("mainsCap(%d) = %d, want %d", c.machines, got, c.want)
		}
		if c.machines-mainsCap(c.machines) < 2 {
			t.Errorf("%d machines: fewer than 2 slots beside the mains", c.machines)
		}
	}
	if mainsCap(minMachines) < 1 {
		t.Errorf("no main machine with %d machines", minMachines)
	}
}

// Without any machine done for the stall, the wait fails.
func TestSlotWaitStalled(t *testing.T) {
	const stall = 150 * time.Millisecond
	p := newSlotPool(1)
	if err := p.take(stall); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	err := p.take(stall)
	if err == nil {
		t.Fatal("got a slot from a full pool")
	}
	if d := time.Since(t0); d < stall || d > stall+time.Second {
		t.Errorf("failed after %v, want about %v", d, stall)
	}
	if s := p.state(); s.held != 1 || s.released != 0 {
		t.Errorf("state %+v", s)
	}
}

func TestOthersBusy(t *testing.T) {
	for _, c := range []struct {
		name          string
		before, after slotState
		own           int
		want          bool
	}{
		{"alone", slotState{1, 3}, slotState{1, 3}, 1, false},
		{"alone, no slot of its own", slotState{0, 3}, slotState{0, 3}, 0, false},
		{"another held one throughout", slotState{2, 3}, slotState{2, 3}, 1, true},
		{"another took one meanwhile", slotState{1, 3}, slotState{2, 3}, 1, true},
		{"another gave one back meanwhile", slotState{2, 3}, slotState{1, 4}, 1, true},
		{"another came and went meanwhile", slotState{1, 3}, slotState{1, 4}, 1, true},
		{"a story's second machine", slotState{2, 0}, slotState{2, 0}, 1, true},
	} {
		if got := othersBusy(c.before, c.after, c.own); got != c.want {
			t.Errorf("%s: othersBusy(%+v, %+v, %d) = %t, want %t", c.name, c.before, c.after, c.own, got, c.want)
		}
	}
}

// Another machine's ssh files, its config's atomic write included, are
// its own (nightly 2026-12-18: status-writes-nothing saw the temp file).
func TestSSHFileOf(t *testing.T) {
	const d = "/h/.ssh/vmchamp/setup-52bd/"
	for p, want := range map[string]bool{
		d + "m1.conf":                 true,
		d + ".m1.conf.tmp-1825929536": true,
		d + "m1.known_hosts":          true,
		d + "m2.conf":                 false,
		d + ".m2.conf.tmp-1":          false,
		d + "setup":                   false,
		"/h/.ssh/config":              false,
	} {
		if got := sshFileOf(p, "m1"); got != want {
			t.Errorf("sshFileOf(%s, m1) = %t, want %t", p, got, want)
		}
	}
}

func TestSharedLockFile(t *testing.T) {
	const ours = "/c/vmchamp"
	for p, want := range map[string]bool{
		ours + "/engine-qbuilder.lock":              true,
		ours + "/engine-host-0123456789ab.lock":     true,
		ours + "/base-0123456789ab.lock":            true,
		ours + "/layer-abc123.lock":                 true,
		ours + "/bases.lock":                        true,
		ours + "/boot-host-0123456789ab.lock":       true,
		ours + "/boot-host-0123456789ab.filled":     true,
		ours + "/projects/x-1234.machine.lock":      false, // a project's own
		ours + "/projects/x-1234.bridge.lock":       false,
		ours + "/projects/engine-host-01.lock":      false, // not in the root
		ours + "/key.lock":                          false,
		ours + "/engine-host-0123456789ab.lock.1":   false,
		ours + "/settings":                          false,
		"/elsewhere/vmchamp/base-0123456789ab.lock": false,
	} {
		if got := sharedLockFile(ours, p); got != want {
			t.Errorf("sharedLockFile(%s) = %t, want %t", p, got, want)
		}
	}
}
