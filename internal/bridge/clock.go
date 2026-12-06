package bridge

import (
	"cmp"
	"context"
	"time"

	"golang.org/x/sys/unix"
)

// The machine's clock (Config.SetClock). A vm's guest keeps its own
// clock, kvm-clock, which stands still while the vm does: a vm paused
// for 3 minutes (QMP stop) is 3 minutes behind after it goes on, and
// stays so, as nothing in it (no NTP in any network mode; none in
// vmchamp's bases at all) puts it right. Run sets it from the host's
// whenever it may be off: once a session is ready (the bridge started,
// or the machine is back after it did not answer, paused say), when the
// host slept or its clock jumped (hostJumped), and every ClockEvery
// anyway (a clock that drifts, or one set in the machine): the guest's
// only time sync.

// clockTick is how often Run looks whether the host slept or its clock
// jumped, and tries again a SetClock that failed.
var clockTick = 5 * time.Second

// ClockEvery is how often Run checks the machine's clock while a
// session serves, with no other cause (Config.ClockEvery: another).
const ClockEvery = 15 * time.Minute

// clockNow is the clock ClockEvery is measured on; a var for tests.
var clockNow = time.Now

// clockTries is how often Run tries SetClock for one cause.
const clockTries = 3

// clockWait bounds one SetClock (an ssh and a command).
var clockWait = 30 * time.Second

// slowSetClock is how long a SetClock that found the clock right may
// take before clockWatch checks again: the host's time it carried is as
// old, and a machine paused meanwhile looked right against it.
var slowSetClock = HostJump

// HostJump is how far the host's clocks must jump for Run to set the
// machine's (hostJumped): less is noise.
const HostJump = 2 * time.Second

// hostClocks are the host's: how far CLOCK_BOOTTIME (with the time it
// slept) is ahead of CLOCK_MONOTONIC (without), and CLOCK_REALTIME of
// CLOCK_BOOTTIME (which a clock set or stepped by NTP moves). A var for
// tests.
var hostClocks = func() (slept, real time.Duration) {
	var boot, mono, rt unix.Timespec
	unix.ClockGettime(clockBoot, &boot)
	unix.ClockGettime(clockAwake, &mono)
	unix.ClockGettime(unix.CLOCK_REALTIME, &rt)
	b := time.Duration(boot.Nano())
	return b - time.Duration(mono.Nano()), time.Duration(rt.Nano()) - b
}

// hostJumped compares the host's clocks (hostClocks) with the last
// reading, slept and real: why the machine's clock may be off now
// ("" if not), and the new reading.
func hostJumped(slept, real time.Duration) (why string, nslept, nreal time.Duration) {
	nslept, nreal = hostClocks()
	switch d := nreal - real; {
	case nslept-slept > HostJump:
		why = "the host slept " + (nslept - slept).Round(time.Second).String()
	case d > HostJump:
		why = "the host's clock jumped " + d.Round(time.Second).String() + " ahead"
	case d < -HostJump:
		why = "the host's clock jumped " + (-d).Round(time.Second).String() + " back"
	}
	return why, nslept, nreal
}

// kickClock has clockWatch set the machine's clock (a session is
// ready).
func (s *server) kickClock() {
	if s.clockKick == nil {
		return
	}
	select {
	case s.clockKick <- struct{}{}:
	default:
	}
}

// clockWatch runs SetClock when a session got ready (kickClock) and,
// while one serves, when the host slept or its clock jumped, the
// machine went on after a pause (Paused, seen at a clockTick), or
// ClockEvery (Config.ClockEvery) passed since the last check; a failure
// it tries again each clockTick, clockTries times in all. It logs a
// clock it set, and one it found right after a jump of the host's; a
// session's or a periodic check that found it right says nothing. One
// that took long is checked again: the host's time it sent was that old.
func (s *server) clockWatch(ctx context.Context) {
	t := time.NewTicker(clockTick)
	defer t.Stop()
	_, slept, real := hostJumped(0, 0)
	why, tries := "", 0
	paused := false
	every := cmp.Or(s.c.ClockEvery, ClockEvery)
	last := clockNow() // when the last check started
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.clockKick:
			why, tries = "session", 0
		case <-t.C:
			var w string
			if w, slept, real = hostJumped(slept, real); w != "" {
				s.log.printf("%s: checking the machine's clock", w)
				why, tries = w, 0
			}
			// A pause too short for the session to end over it.
			if s.c.Paused != nil {
				p := s.c.Paused()
				if paused && !p {
					s.log.printf("machine was paused: checking its clock")
					why, tries = "pause", 0
				}
				paused = p
			}
			if why == "" && clockNow().Sub(last) >= every {
				why, tries = "periodic", 0
			}
		}
		if why == "" || !s.served.isOpen() {
			// The next session's kick checks it.
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, clockWait)
		t0, started := time.Now(), clockNow()
		off, set, err := s.c.SetClock(cctx)
		took := time.Since(t0)
		cancel()
		switch {
		case ctx.Err() != nil:
			return
		case err == nil && !set && took > slowSetClock && tries+1 < clockTries:
			// The host's time it sent may be that old: the machine
			// (paused meanwhile, say) seemed right against it.
			tries++
			s.log.printf("setting the machine's clock took %s: checking again", took.Round(time.Second))
			continue
		case err != nil:
			tries++
			if tries < clockTries {
				s.log.printf("setting the machine's clock: %v (trying again)", err)
				continue
			}
			s.log.printf("setting the machine's clock: %v (gave up)", err)
		case set:
			s.log.printf("machine's clock was %s: set it to the host's", offText(off))
		case why != "session" && why != "periodic":
			s.log.printf("machine's clock is right (%s)", offText(off))
		}
		why, last = "", started
	}
}

// offText says off (the machine's clock minus the host's) in words.
func offText(off time.Duration) string {
	r := 100 * time.Millisecond
	if off.Abs() < time.Second {
		r = time.Millisecond
	}
	if off < 0 {
		return (-off).Round(r).String() + " behind the host"
	}
	return off.Round(r).String() + " ahead of the host"
}
