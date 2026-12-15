package sshagent

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The limits on the questions of one machine (Guard). A code is two of
// 256 words: without them a machine that opens questions and guesses
// two codes each finds one in about 32768 questions.
const (
	// WrongBudget wrong codes within BudgetWindow start a lockout.
	WrongBudget  = 4
	BudgetWindow = time.Hour
	// A lockout lasts LockoutMin (a typo costs little), each further one
	// twice as long as the one before, up to LockoutMax. The count
	// starts over with an allowed question, and once LockoutQuiet
	// passed since the last lockout ended.
	LockoutMin   = time.Minute
	LockoutMax   = time.Hour
	LockoutQuiet = 24 * time.Hour
	// After a second question in a row that was not allowed the next
	// one opens not before GapMin after it opened, twice as long after
	// each further one, up to GapMax: a question that waited its whole
	// time (ConfirmWait) meets no gap. The count starts over with an
	// allowed question, and once GapQuiet passed since the last gap.
	GapMin   = 5 * time.Second
	GapMax   = ConfirmWait
	GapQuiet = 10 * time.Minute
)

// Guard limits what a machine gets out of its questions by guessing: a
// budget of wrong codes across questions, then a lockout (no key with
// confirm for that machine), and a growing gap between questions that
// were not allowed. A user who mistypes meets a short lockout and no
// gap; a machine that keeps guessing meets LockoutMax. One Guard per
// machine, the same for its Proxy and its Codes. Nothing the machine
// does shortens a lockout: not a right code, and with File not a reboot
// inside either (that ends the bridge and starts a new one).
type Guard struct {
	Machine string
	// File, if set, keeps the state: read once, written at each change
	// (0600, whole or not at all). Memory only without it.
	File string
	// Log gets one line when a lockout starts and one when it is over,
	// at most two per gap, and none per refused request: the machine
	// sends as many as it likes.
	Log func(format string, a ...any)
	// Notice, if set, tells the user that a lockout began (LockText):
	// once per lockout, never per refused request. It must not block.
	Notice func(title, body string)

	mu     sync.Mutex
	now    func() time.Time
	loaded bool
	st     guardState
	// What the log owes: the lockout that runs, the requests refused in
	// it, whether the gap that runs has its line, the requests refused
	// in it after that line.
	inLockout   bool
	lockRefused int
	gapNoted    bool
	gapRefused  int
	saveFailed  bool
}

// guardState is what File keeps.
type guardState struct {
	Wrong       []time.Time `json:"wrong"`         // the wrong codes within BudgetWindow
	LockedUntil time.Time   `json:"locked_until"`  // the end of the last lockout
	Lockouts    int         `json:"lockouts"`      // how many since an allowed question or LockoutQuiet
	NotAllowed  int         `json:"not_allowed"`   // questions in a row that were not allowed
	NextAsk     time.Time   `json:"next_question"` // no question opens before
}

// maxGuardFile bounds File when read.
const maxGuardFile = 4 << 10

func (g *Guard) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

func (g *Guard) logf(f string, a ...any) {
	if g.Log != nil {
		g.Log(f, a...)
	}
}

// load reads File once. A state from a clock that was ahead does not
// lock for longer than the limits allow.
func (g *Guard) load(now time.Time) {
	if g.loaded {
		return
	}
	g.loaded = true
	if g.File == "" {
		return
	}
	fi, err := os.Lstat(g.File)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxGuardFile {
		return
	}
	b, err := os.ReadFile(g.File)
	var st guardState
	if err != nil || json.Unmarshal(b, &st) != nil {
		return
	}
	if max := now.Add(LockoutMax); st.LockedUntil.After(max) {
		st.LockedUntil = max
	}
	if max := now.Add(GapMax); st.NextAsk.After(max) {
		st.NextAsk = max
	}
	st.Lockouts = min(max(st.Lockouts, 0), maxDoublings)
	st.NotAllowed = min(max(st.NotAllowed, 0), maxDoublings)
	if len(st.Wrong) > WrongBudget {
		st.Wrong = st.Wrong[len(st.Wrong)-WrongBudget:]
	}
	g.st = st
	if now.Before(st.LockedUntil) {
		g.inLockout = true
		g.logf("ssh agent: the keys with confirm of %s are still locked until %s (%s left)", g.Machine, st.LockedUntil.Format("15:04:05"), ui.Dur(st.LockedUntil.Sub(now).Round(time.Second)))
	}
}

// maxDoublings bounds the counts the doublings shift by.
const maxDoublings = 16

func (g *Guard) save() {
	if g.File == "" {
		return
	}
	b, _ := json.Marshal(g.st)
	err := fsutil.WriteFile(g.File, append(b, '\n'), 0o600)
	if err != nil && !g.saveFailed {
		g.logf("ssh agent: the limits of the questions of %s are not kept over a restart of the bridge: %v", g.Machine, err)
	}
	g.saveFailed = err != nil
}

// locked tells whether a lockout runs at now; the first time after one
// ended it says so in the log. With g.mu held.
func (g *Guard) locked(now time.Time) bool {
	g.load(now)
	if now.Before(g.st.LockedUntil) {
		return true
	}
	if g.inLockout {
		g.inLockout = false
		if g.lockRefused > 0 {
			g.logf("ssh agent: keys with confirm work again for %s · %d requests refused meanwhile", g.Machine, g.lockRefused)
		} else {
			g.logf("ssh agent: keys with confirm work again for %s", g.Machine)
		}
		g.lockRefused = 0
	}
	return false
}

// Locked tells whether a lockout runs: no key with confirm, no code.
func (g *Guard) Locked() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.locked(g.clock())
}

// refuseLocked is Locked for a sign request, which it counts if refused.
func (g *Guard) refuseLocked() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.locked(g.clock()) {
		return false
	}
	g.lockRefused++
	return true
}

// wrongCode counts a wrong code and tells whether a lockout runs now.
func (g *Guard) wrongCode() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clock()
	if g.locked(now) {
		return true
	}
	recent := g.st.Wrong[:0]
	for _, t := range g.st.Wrong {
		// Not from a clock that was ahead either.
		if now.Sub(t) < BudgetWindow && !t.After(now) {
			recent = append(recent, t)
		}
	}
	g.st.Wrong = append(recent, now)
	defer g.save()
	if len(g.st.Wrong) < WrongBudget {
		return false
	}
	if !g.st.LockedUntil.IsZero() && now.Sub(g.st.LockedUntil) >= LockoutQuiet {
		g.st.Lockouts = 0
	}
	d := min(LockoutMin<<g.st.Lockouts, LockoutMax)
	g.st.Lockouts = min(g.st.Lockouts+1, maxDoublings)
	g.st.LockedUntil = now.Add(d)
	g.st.Wrong = nil
	g.inLockout, g.lockRefused = true, 0
	g.logf("ssh agent: %d wrong codes from %s within %s · its keys with confirm are locked for %s until %s", WrongBudget, g.Machine, ui.Dur(BudgetWindow), ui.Dur(d), g.st.LockedUntil.Format("15:04:05"))
	if g.Notice != nil {
		g.Notice(LockText(g.Machine, d, g.st.LockedUntil))
	}
	return true
}

// LockText is the notice of a lockout of machine that lasts d, until
// until: its title and body. The lockout is for all keys with confirm of
// the machine, and the title says so. Nothing in it is the machine's to
// choose: its name is the host's.
func LockText(machine string, d time.Duration, until time.Time) (title, body string) {
	return fmt.Sprintf("%s · keys with confirm locked", machine),
		fmt.Sprintf("%d wrong codes · locked for %s until %s", WrongBudget, ui.Dur(d), until.Format("15:04:05"))
}

// gapAfter is the gap after the nth question in a row that was not
// allowed: none after the first.
func gapAfter(n int) time.Duration {
	if n < 2 {
		return 0
	}
	return min(GapMin<<(n-2), GapMax)
}

// open tells whether a question may open now: not in a lockout and not
// in the gap after those that were not allowed. If so it counts the
// question as not allowed from now on, until allowed says otherwise: so
// one that the end of the bridge cuts short counts. Its gap runs from
// now, not from its end: a user who took that long over a question (to
// read, to mistype twice) and runs the command again at once is asked
// again; a machine that answers itself in no time waits.
func (g *Guard) open() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clock()
	if g.locked(now) {
		g.lockRefused++
		return false
	}
	if now.Before(g.st.NextAsk) {
		if g.gapNoted {
			g.gapRefused++
		} else {
			g.gapNoted = true
			g.logf("ssh agent: no new question for %s before %s · its last %d were not allowed", g.Machine, g.st.NextAsk.Format("15:04:05"), g.st.NotAllowed)
		}
		return false
	}
	g.gapOver()
	if g.st.NotAllowed > 0 && now.Sub(g.st.NextAsk) >= GapQuiet {
		g.st.NotAllowed = 0
	}
	g.st.NotAllowed = min(g.st.NotAllowed+1, maxDoublings)
	g.st.NextAsk = now.Add(gapAfter(g.st.NotAllowed))
	g.save()
	return true
}

// gapOver says how many more requests the gap before refused, if any.
func (g *Guard) gapOver() {
	if g.gapRefused > 0 {
		g.logf("ssh agent: %d more requests of %s refused before %s", g.gapRefused, g.Machine, g.st.NextAsk.Format("15:04:05"))
	}
	g.gapNoted, g.gapRefused = false, 0
}

// allowed starts the counts over: the user allowed a question (only the
// right code does that, and none is taken in a lockout), also one whose
// asker had left. No gap, no wrong codes counted, and the next lockout
// is the short one again. It ends no lockout.
func (g *Guard) allowed() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load(g.clock())
	if g.st.NotAllowed == 0 && g.st.NextAsk.IsZero() && g.st.Lockouts == 0 && len(g.st.Wrong) == 0 {
		return
	}
	g.gapOver()
	g.st.NotAllowed, g.st.NextAsk, g.st.Lockouts, g.st.Wrong = 0, time.Time{}, 0, nil
	g.save()
}
