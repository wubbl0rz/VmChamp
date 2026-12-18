package e2e

// Live harness rules that need no machine: no build tag, so their unit
// tests run with go test ./...

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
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

// minMachines is the fewest machines at once a run can do with: a
// distro's main machine runs beside its isolated story's two.
const minMachines = 3

// mainsCap is how many main machines (a distro's or an engine's first one,
// kept while the other stories run beside it) may hold slots at once out
// of machines: two slots stay for the stories beside them, whose isolated
// story takes two at once (newMachinePair). Without it, mains alone could
// fill the pool, each story waiting for a second slot (nightly 2026-12-17
// with 5 machines: 3 vm distros, docker and podman held all five).
func mainsCap(machines int) int { return max(1, machines-2) }

func newSlotPool(n int) *slotPool {
	return &slotPool{ch: make(chan struct{}, n)}
}

// take waits for a slot as long as the run makes progress: it fails only
// when no slot was given back for stall (counted from the later of the
// wait's start and the last release). With stall about a story's time, a
// wait with no slot freed means a stuck run (stories each holding one slot
// and waiting for a second), while a long queue behind few slots just
// waits; go test's -timeout bounds the whole run.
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

// slotState is a snapshot of the pool: slots held and released so far.
type slotState struct {
	held     int
	released uint64
}

func (p *slotPool) state() slotState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slotState{held: len(p.ch), released: p.released}
}

// othersBusy tells, from pool snapshots around a command of a test that
// holds own slots, whether another machine held a slot meanwhile; such a
// machine may be building, booting or being removed, writing the cache's
// shared files.
func othersBusy(before, after slotState, own int) bool {
	return before.held > own || after.held > own || after.released != before.released
}

// sshFileOf tells whether p is one of the ssh files vmchamp keeps for
// the machine name: its config (also the temp file of its atomic write,
// .NAME.conf.tmp-N, which a start of that machine leaves for a moment)
// and its known hosts.
func sshFileOf(p, name string) bool {
	return strings.Contains(p, "/"+name+".conf") || strings.Contains(p, "/."+name+".conf.tmp-") ||
		strings.Contains(p, "/"+name+".known_hosts")
}

// sharedLockRe matches the lock files (and records) in the cache's root
// that any machine's start, boot or rm writes (internal/engine/lock.go,
// bases.go, containerboot.go): engine-, base-, layer- and bases locks and
// a container engine's boot-host- lock and filled-volume record.
var sharedLockRe = regexp.MustCompile(`^((engine|base|layer)-[^/]+\.lock|bases\.lock|boot-host-[0-9a-f]+\.(lock|filled))$`)

// sharedLockFile tells whether p is a shared lock file directly in ours
// (vmchamp's cache dir).
func sharedLockFile(ours, p string) bool {
	return filepath.Dir(p) == ours && sharedLockRe.MatchString(filepath.Base(p))
}
