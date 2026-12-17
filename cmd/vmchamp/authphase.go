package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// sayPhase shows what is done now in the login machine: a machine's start
// shows it as its task's phase. nil shows nothing (a command, a bridge).
type sayPhase func(f string, a ...any)

func (p sayPhase) say(f string, a ...any) {
	if p != nil {
		p(f, a...)
	}
}

// startSteps is what a machine's start does in the login machine, each
// step its task's phase, so a renewal never waits without a word; it
// keeps the step for the warning when claudeStartWait runs out.
type startSteps struct {
	out   startOut
	begin time.Time
	now   string
}

func newStartSteps(out startOut) *startSteps {
	return &startSteps{out: out, begin: time.Now()}
}

// phase is the step done now.
func (s *startSteps) phase(f string, a ...any) {
	s.now = fmt.Sprintf(f, a...)
	s.out.Phase("%s", s.now)
}

// errRenewedMeanwhile: while this start waited for the login machine,
// the one that held it (most often the bridge of the machine that starts)
// renewed the login: no need to wait for the rest of its use (an update,
// the stop).
var errRenewedMeanwhile = errors.New("renewed meanwhile")

// startLockPoll is how often a start that waits for the login machine
// tries the lock and looks whether the login was renewed meanwhile.
var startLockPoll = 250 * time.Millisecond

// lock is claudeLock; when another holds the lock, the wait for it (up to
// wait) is a step of its own, and ends with errRenewedMeanwhile as soon
// as renewed says the login on the host holds again.
func (s *startSteps) lock(ctx context.Context, wait time.Duration, renewed func() bool) (unlock func(), err error) {
	unlock, err = claudeLock(ctx, 0)
	if !errors.Is(err, errClaudeBusy) || wait <= 0 {
		return unlock, err
	}
	s.phase("waiting for the login machine · another vmchamp uses it")
	for end := time.Now().Add(wait); ; {
		if renewed() {
			return nil, errRenewedMeanwhile
		}
		unlock, err = claudeLock(ctx, 0)
		if !errors.Is(err, errClaudeBusy) || !time.Now().Before(end) {
			return unlock, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(startLockPoll):
		}
	}
}

// loginRun is claudeLoginRun as a step: the login machine's start shows
// its own lines, without the task's line meanwhile.
func (s *startSteps) loginRun(ctx context.Context) (run claudeRun, started bool, err error) {
	s.phase("starting the login machine %s", authName)
	resume := s.out.Pause()
	defer resume()
	return claudeLoginRun(ctx)
}

// gaveUp is err, or when ctx's time ran out (or the wait for the lock),
// which step it ran out in and after how long.
func (s *startSteps) gaveUp(ctx context.Context, err error) error {
	if err == nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) && !errors.Is(err, errClaudeBusy) {
		return err
	}
	what := s.now
	if what == "" {
		what = "waiting"
	}
	return fmt.Errorf("gave up after %s · %s", ui.Dur(time.Since(s.begin)), what)
}
