package e2e

// Rules of the live harness that need no machine: no build tag, so that
// their unit tests (harnessrules_unit_test.go) run with go test ./...

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// slotPool is the cap on machines running at once (VMCHAMP_LIVE_MACHINES):
// newMachine takes a slot, the machine's end gives it back.
type slotPool struct {
	ch chan struct{}

	mu       sync.Mutex
	released uint64    // slots given back so far
	lastFree time.Time // the last one given back
}

func newSlotPool(n int) *slotPool {
	return &slotPool{ch: make(chan struct{}, n)}
}

// take waits for a slot as long as the run makes progress: it fails
// only when no machine gave its slot back for stall (since the wait
// began, or since the last one given back, whichever is later). A
// machine holds its slot at most about a story's time (its distro's
// deadline, then its rm), so with stall that long a wait without any
// slot freed means a stuck run (say, stories each holding one slot and
// waiting for a second), while a long queue behind few slots
// (VMCHAMP_LIVE_MACHINES low against the work) only waits; go test's
// -timeout bounds the whole run.
func (p *slotPool) take(stall time.Duration) error {
	start := time.Now()
	for {
		p.mu.Lock()
		since := p.lastFree
		p.mu.Unlock()
		if since.Before(start) {
			since = start
		}
		left := stall - time.Since(since)
		if left <= 0 {
			return fmt.Errorf("no machine finished in %v", stall)
		}
		// One timer per stretch, not a ticker: each new select queues
		// the wait anew behind the others.
		timer := time.NewTimer(left)
		select {
		case p.ch <- struct{}{}:
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

// release gives a slot back.
func (p *slotPool) release() {
	<-p.ch
	p.mu.Lock()
	p.released++
	p.lastFree = time.Now()
	p.mu.Unlock()
}

// slotState is a look at the pool: the slots held, and how many were
// given back so far.
type slotState struct {
	held     int
	released uint64
}

func (p *slotPool) state() slotState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slotState{held: len(p.ch), released: p.released}
}

// othersBusy tells, from looks at the pool before and after a command
// of a machine whose test holds own slots, whether any other machine of
// the run held a slot meanwhile: held one before or after, or took and
// gave one back in between. Such a machine may be building, booting or
// being removed, and writes the cache's shared files then.
func othersBusy(before, after slotState, own int) bool {
	return before.held > own || after.held > own || after.released != before.released
}

// sharedLockRe names the lock files (and records) in the cache's root
// that any machine's start, boot or rm of a run writes, whoever's
// they are (internal/engine/lock.go, bases.go, containerboot.go): the
// engines' (engine-qbuilder, engine-host-<id>), a base's (base-<id>), a
// features layer's (layer-<prekey>), the bases' record's (bases), a
// container engine's boot lock and its record of the filled volume
// (boot-host-<id>).
var sharedLockRe = regexp.MustCompile(`^((engine|base|layer)-[^/]+\.lock|bases\.lock|boot-host-[0-9a-f]+\.(lock|filled))$`)

// sharedLockFile tells whether p is one of those in ours (vmchamp's
// cache dir).
func sharedLockFile(ours, p string) bool {
	return filepath.Dir(p) == ours && sharedLockRe.MatchString(filepath.Base(p))
}
