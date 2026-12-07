package bridge

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeHostClocks makes hostClocks read slept and real, which the test
// moves.
func fakeHostClocks(t *testing.T) (slept, real *atomic.Int64) {
	t.Helper()
	slept, real = new(atomic.Int64), new(atomic.Int64)
	real.Store(int64(1_764_000_000 * time.Second))
	old := hostClocks
	hostClocks = func() (time.Duration, time.Duration) {
		return time.Duration(slept.Load()), time.Duration(real.Load())
	}
	t.Cleanup(func() { hostClocks = old })
	return slept, real
}

func TestHostJumped(t *testing.T) {
	slept, real := fakeHostClocks(t)
	s0, r0 := hostClocks()
	for _, c := range []struct {
		name         string
		dslept, real time.Duration
		want         string
	}{
		{"nothing", 0, 0, ""},
		{"a short nap", HostJump, 0, ""},
		// Suspend moves the real clock along with the boot one: only
		// "slept".
		{"suspend", 3 * time.Minute, 0, "the host slept 3m0s"},
		{"NTP slews", 0, 500 * time.Millisecond, ""},
		{"stepped ahead", 0, 5 * time.Second, "the host's clock jumped 5s ahead"},
		{"stepped back", 0, -time.Hour, "the host's clock jumped 1h0m0s back"},
	} {
		slept.Add(int64(c.dslept))
		real.Add(int64(c.real))
		var why string
		why, s0, r0 = hostJumped(s0, r0)
		if why != c.want {
			t.Errorf("%s: %q, want %q", c.name, why, c.want)
		}
	}
}

func TestRealHostClocks(t *testing.T) {
	s1, r1 := hostClocks()
	if s1 < -time.Millisecond || r1 < time.Duration(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano()) {
		t.Errorf("hostClocks: slept %v, real-boot %v", s1, r1)
	}
	if why, _, _ := hostJumped(s1, r1); why != "" {
		t.Errorf("a jump between two readings at once: %s", why)
	}
}

// clockCalls records SetClock's calls and answers them from answers
// (the last one from then on).
type clockCalls struct {
	mu      sync.Mutex
	n       int
	answers []clockAnswer
	called  chan struct{}
}

type clockAnswer struct {
	off   time.Duration
	set   bool
	err   error
	delay time.Duration // before it answers
}

func (c *clockCalls) set(context.Context) (time.Duration, bool, error) {
	c.mu.Lock()
	a := c.answers[min(c.n, len(c.answers)-1)]
	c.mu.Unlock()
	time.Sleep(a.delay)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	select {
	case c.called <- struct{}{}:
	default:
	}
	return a.off, a.set, a.err
}

func (c *clockCalls) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// runClock runs Run on a session that stays ready until the test ends
// it, with SetClock answered from answers; then f.
func runClock(t *testing.T, answers []clockAnswer, paused func() bool, f func(calls *clockCalls, log *syncBuf, stop func())) {
	t.Helper()
	exe, _ := helper(t)
	defer func(d time.Duration) { clockTick = d }(clockTick)
	clockTick = 10 * time.Millisecond
	calls := &clockCalls{answers: answers, called: make(chan struct{}, 100)}
	var log syncBuf
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() {
		done <- Run(ctx, Config{
			SSH: []string{exe, "stdin"}, Alias: "m", Editor: zedAt(exe),
			Running: func() (bool, error) { return false, nil }, Log: &log, SetClock: calls.set, Paused: paused,
		})
	}()
	stopped := false
	stop := func() {
		if !stopped {
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
			stopped = true
		}
	}
	defer stop()
	f(calls, &log, stop)
}

// waitCalls waits until SetClock was called n times in all.
func waitCalls(t *testing.T, c *clockCalls, n int, log *syncBuf) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for c.count() < n {
		select {
		case <-c.called:
		case <-deadline:
			t.Fatalf("SetClock called %d times, want %d:\n%s", c.count(), n, log.String())
		}
	}
}

// waitLogged waits until the log has s n times: a check's line comes
// after its SetClock returned.
func waitLogged(t *testing.T, log *syncBuf, s string, n int) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); strings.Count(log.String(), s) < n; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("log has %q fewer than %d times:\n%s", s, n, log.String())
		}
	}
}

// The session's check: once, when it is ready; a clock it set is
// logged, one that was right is not. A jump of the host's clocks
// checks it again, and says so.
func TestRunSetClock(t *testing.T) {
	slept, real := fakeHostClocks(t)
	runClock(t, []clockAnswer{{off: -180*time.Second - 640*time.Millisecond, set: true}, {off: 12 * time.Millisecond}}, nil, func(calls *clockCalls, log *syncBuf, stop func()) {
		waitCalls(t, calls, 1, log)
		time.Sleep(50 * time.Millisecond)
		if calls.count() != 1 {
			t.Errorf("SetClock called %d times without a jump:\n%s", calls.count(), log.String())
		}
		slept.Add(int64(10 * time.Minute))
		waitCalls(t, calls, 2, log)
		real.Add(int64(-time.Hour))
		waitCalls(t, calls, 3, log)
		waitLogged(t, log, "is right", 2)
		stop()
		l := log.String()
		for _, want := range []string{
			"machine's clock was 3m0.6s behind the host: set it to the host's",
			"the host slept 10m0s: checking the machine's clock",
			"the host's clock jumped 1h0m0s back: checking the machine's clock",
			"machine's clock is right (12ms ahead of the host)",
		} {
			if !strings.Contains(l, want) {
				t.Errorf("log lacks %q:\n%s", want, l)
			}
		}
		if n := strings.Count(l, "is right"); n != 2 {
			t.Errorf("%d lines 'is right', want 2 (the jumps, not the session):\n%s", n, l)
		}
	})
}

// A SetClock that fails is tried again clockTries times in all, then
// given up until the next cause.
func TestRunSetClockFails(t *testing.T) {
	fakeHostClocks(t)
	runClock(t, []clockAnswer{{err: errors.New("ssh: no answer")}}, nil, func(calls *clockCalls, log *syncBuf, stop func()) {
		waitCalls(t, calls, clockTries, log)
		waitLogged(t, log, "(gave up)", 1)
		time.Sleep(50 * time.Millisecond) // no more tries
		stop()
		if calls.count() != clockTries {
			t.Errorf("SetClock called %d times, want %d", calls.count(), clockTries)
		}
		l := log.String()
		if strings.Count(l, "(trying again)") != clockTries-1 || strings.Count(l, "ssh: no answer (gave up)") != 1 {
			t.Errorf("log:\n%s", l)
		}
	})
}

// A pause the session lived through: the clock is checked once the
// machine goes on.
func TestRunSetClockShortPause(t *testing.T) {
	fakeHostClocks(t)
	var paused atomic.Bool
	runClock(t, []clockAnswer{{}, {off: -20 * time.Second, set: true}}, paused.Load, func(calls *clockCalls, log *syncBuf, stop func()) {
		waitCalls(t, calls, 1, log)
		paused.Store(true)
		time.Sleep(50 * time.Millisecond)
		if calls.count() != 1 {
			t.Errorf("SetClock called %d times while paused:\n%s", calls.count(), log.String())
		}
		paused.Store(false)
		waitCalls(t, calls, 2, log)
		waitLogged(t, log, "set it", 1)
		stop()
		l := log.String()
		for _, want := range []string{"machine was paused: checking its clock", "machine's clock was 20s behind the host: set it"} {
			if !strings.Contains(l, want) {
				t.Errorf("log lacks %q:\n%s", want, l)
			}
		}
	})
}

// A check that took long (the machine paused while it ran) found the
// clock right against an old time: it is checked again.
func TestRunSetClockSlow(t *testing.T) {
	fakeHostClocks(t)
	defer func(d time.Duration) { slowSetClock = d }(slowSetClock)
	slowSetClock = 30 * time.Millisecond
	slow := clockAnswer{off: time.Millisecond, delay: 2 * slowSetClock}
	runClock(t, []clockAnswer{slow, {off: -40 * time.Second, set: true}, {}}, nil, func(calls *clockCalls, log *syncBuf, stop func()) {
		waitCalls(t, calls, 2, log)
		waitLogged(t, log, "set it", 1)
		time.Sleep(50 * time.Millisecond) // no third check
		stop()
		l := log.String()
		if calls.count() != 2 || !strings.Contains(l, "checking again") || !strings.Contains(l, "was 40s behind the host: set it") {
			t.Errorf("%d calls, log:\n%s", calls.count(), l)
		}
	})
}

// Without a session that serves, a jump waits for the next session.
func TestRunSetClockNoSession(t *testing.T) {
	slept, _ := fakeHostClocks(t)
	exe, _ := helper(t)
	defer func(d, w, p time.Duration) { clockTick, AnswerWait, answerPoll = d, w, p }(clockTick, AnswerWait, answerPoll)
	clockTick, AnswerWait, answerPoll = 10*time.Millisecond, time.Second, 5*time.Millisecond
	calls := &clockCalls{answers: []clockAnswer{{}}, called: make(chan struct{}, 100)}
	var log syncBuf
	var answers atomic.Int32
	err := Run(context.Background(), Config{
		// It never gets ready: the session ends at once, and the machine
		// does not answer until it is gone.
		SSH: []string{exe, "exit"}, Alias: "m", Editor: zedAt(exe),
		Running: func() (bool, error) { return answers.Load() < 20, nil },
		Answers: func() bool {
			if answers.Add(1) == 5 {
				slept.Add(int64(time.Hour))
			}
			return false
		},
		Log: &log, SetClock: calls.set,
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.count() != 0 {
		t.Errorf("SetClock called %d times without a session:\n%s", calls.count(), log.String())
	}
}

// A paused machine is waited for as long as it is, not only AnswerWait;
// once it answers again, the new session sets its clock.
func TestRunPaused(t *testing.T) {
	fakeHostClocks(t)
	exe, out := helper(t)
	defer func(w, p, a, b time.Duration) { AnswerWait, answerPoll, backoffMin, backoffMax = w, p, a, b }(AnswerWait, answerPoll, backoffMin, backoffMax)
	AnswerWait, answerPoll, backoffMin, backoffMax = 30*time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond
	t.Setenv("BRIDGE_BOOTS", testBoot)
	calls := &clockCalls{answers: []clockAnswer{{off: -time.Minute, set: true}}, called: make(chan struct{}, 100)}
	var log syncBuf
	var polls atomic.Int32
	paused := func() bool { return polls.Load() < 50 } // ~50ms: longer than AnswerWait
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		// The second session's check, then the end.
		for deadline := time.Now().Add(5 * time.Second); calls.count() < 2 && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	err := Run(ctx, Config{
		SSH: []string{exe, "boot"}, Alias: "m", Editor: zedAt(exe),
		Running: func() (bool, error) { return true, nil },
		Paused:  paused,
		Answers: func() bool { polls.Add(1); return !paused() },
		Log:     &log, SetClock: calls.set,
	})
	// Each session opened /work/x: those editors outlive Run.
	waitEditors(t, out, &log)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, log.String())
	}
	l := log.String()
	if calls.count() < 2 {
		t.Errorf("SetClock called %d times, want 2 (one per session)", calls.count())
	}
	if !strings.Contains(l, "machine is paused, waiting for it") || strings.Contains(l, "did not answer for") {
		t.Errorf("log:\n%s", l)
	}
}

func TestClockEvery(t *testing.T) {
	if ClockEvery != 15*time.Minute {
		t.Errorf("ClockEvery %s, want 15m", ClockEvery)
	}
}

// fakeClockNow makes clockNow read a time the test moves.
func fakeClockNow(t *testing.T) *atomic.Int64 {
	t.Helper()
	now := new(atomic.Int64)
	now.Store(time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC).UnixNano())
	old := clockNow
	clockNow = func() time.Time { return time.Unix(0, now.Load()) }
	t.Cleanup(func() { clockNow = old })
	return now
}

// Every ClockEvery while a session serves, the clock is checked anyway:
// one found right says nothing, one set is logged; a failure is tried
// again clockTries times; before ClockEvery passed, nothing is checked.
func TestRunSetClockPeriodic(t *testing.T) {
	fakeHostClocks(t)
	now := fakeClockNow(t)
	answers := []clockAnswer{
		{off: 3 * time.Millisecond},         // the session's
		{off: 400 * time.Millisecond},       // the first period: right
		{off: -90 * time.Second, set: true}, // the second: set
		{err: errors.New("ssh: no answer")}, // the third fails…
		{err: errors.New("ssh: no answer")}, // …again
		{off: 2 * time.Millisecond},         // and is right
	}
	runClock(t, answers, nil, func(calls *clockCalls, log *syncBuf, stop func()) {
		waitCalls(t, calls, 1, log)
		now.Add(int64(ClockEvery - time.Second))
		time.Sleep(60 * time.Millisecond)
		if calls.count() != 1 {
			t.Fatalf("SetClock called %d times before ClockEvery passed:\n%s", calls.count(), log.String())
		}
		now.Add(int64(time.Second))
		waitCalls(t, calls, 2, log)
		time.Sleep(60 * time.Millisecond)
		if calls.count() != 2 {
			t.Fatalf("SetClock called %d times, want 2: once per period:\n%s", calls.count(), log.String())
		}
		now.Add(int64(ClockEvery))
		waitCalls(t, calls, 3, log)
		now.Add(int64(ClockEvery))
		waitCalls(t, calls, 6, log)
		time.Sleep(60 * time.Millisecond)
		stop()
		l := log.String()
		if calls.count() != 6 {
			t.Errorf("SetClock called %d times, want 6:\n%s", calls.count(), l)
		}
		if strings.Contains(l, "is right") {
			t.Errorf("a check that found the clock right logged:\n%s", l)
		}
		if !strings.Contains(l, "machine's clock was 1m30s behind the host: set it") || strings.Count(l, "(trying again)") != 2 {
			t.Errorf("log:\n%s", l)
		}
	})
}

// Config.ClockEvery sets another period.
func TestRunSetClockEvery(t *testing.T) {
	fakeHostClocks(t)
	exe, _ := helper(t)
	defer func(d time.Duration) { clockTick = d }(clockTick)
	clockTick = 5 * time.Millisecond
	calls := &clockCalls{answers: []clockAnswer{{}}, called: make(chan struct{}, 100)}
	var log syncBuf
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() {
		done <- Run(ctx, Config{
			SSH: []string{exe, "stdin"}, Alias: "m", Editor: zedAt(exe),
			Running: func() (bool, error) { return false, nil }, Log: &log, SetClock: calls.set, ClockEvery: 30 * time.Millisecond,
		})
	}()
	waitCalls(t, calls, 4, &log)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
