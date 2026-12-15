package sshagent

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// guardKey is a test agent with one key, "mine", that asks first.
func guardKey(t *testing.T) (Upstream, ssh.PublicKey, func() ([]Allowed, error)) {
	t.Helper()
	up := testAgent(t)
	_, mine, priv := newKey(t, t.TempDir(), "mine")
	a, c, err := up.Client()
	if err != nil {
		t.Fatal(err)
	}
	a.Add(agent.AddedKey{PrivateKey: priv})
	c.Close()
	al := []Allowed{{Record: Record{Name: "mine", Fingerprint: Fingerprint(mine.PublicKey())}, Confirm: true}}
	return up, mine.PublicKey(), func() ([]Allowed, error) { return al, nil }
}

// testClock is a clock a test moves.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock() *testClock {
	return &testClock{now: time.Date(2026, 12, 15, 10, 0, 0, 0, time.Local)}
}

func (c *testClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }

func (c *testClock) later(d time.Duration) { c.mu.Lock(); c.now = c.now.Add(d); c.mu.Unlock() }

// testLog collects log lines.
type testLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *testLog) logf(f string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(f, a...))
}

func (l *testLog) count(part string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Count(strings.Join(l.lines, "\n"), part)
}

func (l *testLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

// testNotices collects a guard's notices.
type testNotices struct {
	mu  sync.Mutex
	all [][2]string
}

func (n *testNotices) notice(title, body string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.all = append(n.all, [2]string{title, body})
}

func (n *testNotices) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.all)
}

func (n *testNotices) last() [2]string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.all) == 0 {
		return [2]string{}
	}
	return n.all[len(n.all)-1]
}

// A machine that guesses codes gets nowhere. Each round it sends a sign
// request for the key that asks first (a fresh question, if the proxy
// opens one) and types MaxTries codes it has not tried yet, then waits a
// second: against the real Proxy, Asker and Codes alone that found the
// code in about 32768 rounds, under a minute. With the guard it gets no
// signature in 200000 rounds (55 hours) and compares WrongBudget codes
// per lockout: 1, 2, 4, 8, 16 and 32 minutes, then an hour each. The
// user gets one notice per lockout, the log one line. A reboot inside
// the machine every 10 rounds, which gives it a new bridge (new Proxy,
// Asker, Codes and Guard), changes nothing: the guard keeps its state in
// a file.
func TestGuardBruteForce(t *testing.T) {
	for _, rebootEvery := range []int{0, 10} {
		t.Run(fmt.Sprintf("reboot every %d", rebootEvery), func(t *testing.T) {
			up, key, keys := guardKey(t)
			clock := newTestClock()
			file := filepath.Join(t.TempDir(), "m-app.confirm")
			// The question's code is the same each time: the best case
			// for a machine that never tries a code twice.
			secret := words[200] + "-" + words[100]
			next := 0
			guess := func() string {
				g := words[next/len(words)%len(words)] + "-" + words[next%len(words)]
				next++
				return g
			}
			noticed := make(chan struct{}, 4)
			log := &testLog{}
			locks := &testNotices{}
			var c *conn
			var codes *Codes
			bridge := func() {
				g := &Guard{Machine: "app", File: file, Log: log.logf, Notice: locks.notice, now: clock.Now}
				codes = &Codes{Guard: g}
				ask := &Asker{Codes: codes, NewCode: func() string { return secret }, Log: log.logf,
					Notice: func(string, string) (func(), bool) { noticed <- struct{}{}; return nil, true }}
				px := &Proxy{Machine: "app", Upstream: up, Keys: keys, Confirm: ask.Confirm, Log: log.logf, Guard: g, now: clock.Now}
				ask.Late = px.Late
				c = &conn{p: px, ctx: context.Background()}
			}
			bridge()
			data := []byte("data")
			const rounds = 200000
			notices := 0
			for round := range rounds {
				if rebootEvery > 0 && round > 0 && round%rebootEvery == 0 {
					bridge()
				}
				res := make(chan error, 1)
				go func(c *conn) { _, err := c.Sign(key, data); res <- err }(c)
				var err error
				select {
				case <-noticed:
					notices++
					for range MaxTries {
						codes.Try(guess())
					}
					err = <-res
				case err = <-res:
				}
				if err == nil {
					t.Fatalf("the machine got a signature in round %d, after %d guesses and %d questions", round, next, notices)
				}
				clock.later(time.Second)
			}
			// The bound: the lockouts that fit into the time, the six
			// short ones (63 minutes) and then one an hour, and
			// WrongBudget codes for each. The guesses never reach the
			// secret (number 51300), so no round can sign.
			maxLocks := 6 + int((rounds*time.Second-63*time.Minute)/LockoutMax) + 1
			if n := locks.count(); n > maxLocks || n < maxLocks-2 {
				t.Errorf("%d lockouts in %d rounds, want at most %d and about as many", n, rounds, maxLocks)
			}
			if next > WrongBudget*maxLocks || next != WrongBudget*locks.count() {
				t.Errorf("%d codes were compared in %d lockouts, want %d each and at most %d", next, locks.count(), WrongBudget, WrongBudget*maxLocks)
			}
			if notices != next/MaxTries {
				t.Errorf("%d questions reached the user for %d codes, want one per %d", notices, next, MaxTries)
			}
			if n := log.count("its keys with confirm are locked for"); n != locks.count() {
				t.Errorf("%d lockouts in the log, %d notices, want one line and one notice each:\n%.2000s", n, locks.count(), log)
			}
			// A new bridge says once that the lockout still runs: not
			// counted here.
			if n := len(log.lines); rebootEvery == 0 && n > 12*maxLocks {
				t.Errorf("%d log lines for %d refused requests", n, rounds)
			}
		})
	}
}

// What guessing gets a machine that is left alone, counted on the real
// Guard and Codes with a clock that jumps to the end of each lockout
// and gap: it opens a question whenever one may open and types MaxTries
// wrong codes into it. That is its best way: WrongBudget codes per
// lockout, and from the seventh lockout on one an hour (staying under
// the budget gets 3 codes an hour, a quiet day to start over 28 codes).
// Each question has a new code, so each guess hits with 1 in 65536.
func TestGuardGuessBound(t *testing.T) {
	for _, c := range []struct {
		total                   time.Duration
		guesses, locks, percent int // percent: the chance of a hit, in 1/1000 of a percent
	}{
		{10 * time.Hour, 60, 15, 92},
		{30 * 24 * time.Hour, 2900, 725, 4329},
	} {
		clock := newTestClock()
		locks := &testNotices{}
		g := &Guard{Machine: "app", now: clock.Now, Notice: locks.notice}
		cs := &Codes{Guard: g}
		end := clock.Now().Add(c.total)
		guesses, questions := 0, 0
		for clock.Now().Before(end) {
			if g.Locked() {
				clock.later(g.st.LockedUntil.Sub(clock.Now()))
				continue
			}
			if !g.open() {
				clock.later(g.st.NextAsk.Sub(clock.Now()))
				continue
			}
			questions++
			cs.Open("cloud-fox")
			for range MaxTries {
				guesses++
				if cs.Try("blue-lamp") == CodeLocked {
					break
				}
			}
		}
		miss := 1.0
		for range questions {
			miss *= 1 - float64(MaxTries)/float64(len(words)*len(words))
		}
		percent := int((1-miss)*100000 + 0.5)
		if guesses != c.guesses || locks.count() != c.locks || questions != guesses/MaxTries || percent != c.percent {
			t.Errorf("%v of guessing: %d guesses in %d questions, %d lockouts, a hit in %d.%03d %% of the runs; want %d guesses, %d lockouts, %d.%03d %%",
				c.total, guesses, questions, locks.count(), percent/1000, percent%1000, c.guesses, c.locks, c.percent/1000, c.percent%1000)
		}
	}
}

// WrongBudget wrong codes within BudgetWindow lock the machine out: a
// minute, then each time twice as long, up to LockoutMax. In a lockout
// the right code is not taken either. The user gets one notice per
// lockout. An allowed question and a quiet LockoutQuiet make the next
// lockout the short one again.
func TestGuardLockoutDoubles(t *testing.T) {
	clock := newTestClock()
	log := &testLog{}
	locks := &testNotices{}
	file := filepath.Join(t.TempDir(), "ssh", "m-app.confirm")
	g := &Guard{Machine: "app", File: file, Log: log.logf, Notice: locks.notice, now: clock.Now}
	cs := &Codes{Guard: g}
	// wrong types n wrong codes, two a question.
	wrong := func(n int) (last string) {
		for i := range n {
			if i%2 == 0 {
				cs.Open("cloud-fox")
			}
			last = cs.Try("blue-lamp")
		}
		return last
	}
	// Three wrong codes, the fourth after the window: no lockout.
	wrong(3)
	clock.later(BudgetWindow + time.Minute)
	if wrong(1); g.Locked() {
		t.Fatal("locked out by a wrong code older than the window")
	}
	clock.later(BudgetWindow + time.Minute)
	m := time.Minute
	durs := []time.Duration{m, 2 * m, 4 * m, 8 * m, 16 * m, 32 * m, 60 * m, 60 * m}
	for i, want := range durs {
		if wrong(3); g.Locked() {
			t.Fatalf("lockout %d: after 3 wrong codes", i+1)
		}
		if got := wrong(1); got != CodeLocked || !g.Locked() {
			t.Fatalf("lockout %d: the fourth wrong code: %q, locked %v", i+1, got, g.Locked())
		}
		until := clock.Now().Add(want)
		text := "locked for " + strings.TrimSuffix(strings.TrimSuffix(want.String(), "0s"), "0m") + " until " + until.Format("15:04:05")
		if l := log.lines[len(log.lines)-1]; l != "ssh agent: 4 wrong codes from app within 1h · its keys with confirm are "+text {
			t.Errorf("lockout %d (%v): log %q", i+1, want, l)
		}
		if n := locks.last(); locks.count() != i+1 || n != [2]string{"app · keys with confirm locked", "4 wrong codes · " + text} {
			t.Errorf("lockout %d (%v): %d notices, the last %q", i+1, want, locks.count(), n)
		}
		// The right code of a question does nothing now.
		_, end := cs.Open("cloud-fox")
		if got := cs.Try("cloud-fox"); got != CodeLocked {
			t.Errorf("lockout %d: the right code: %q, want %q", i+1, got, CodeLocked)
		}
		// A new bridge (a reboot inside the machine) is locked as well.
		g2 := &Guard{Machine: "app", File: file, now: clock.Now}
		if !g2.Locked() {
			t.Errorf("lockout %d: a new guard with the same file is not locked", i+1)
		}
		clock.later(want - time.Second)
		if !g.Locked() || cs.Try("cloud-fox") != CodeLocked {
			t.Fatalf("lockout %d: over before %v", i+1, want)
		}
		clock.later(time.Second)
		if g.Locked() {
			t.Fatalf("lockout %d: not over after %v", i+1, want)
		}
		end()
		clock.later(time.Minute)
	}
	if n := log.count("wrong codes from app"); n != len(durs) || locks.count() != n {
		t.Errorf("%d lines and %d notices for %d lockouts:\n%s", n, locks.count(), len(durs), log)
	}
	if n := log.count("keys with confirm work again for app"); n != len(durs) {
		t.Errorf("%d lines for %d lockouts that ended:\n%s", n, len(durs), log)
	}
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the state file: %v %v", fi, err)
	}
	// The right code starts over: the wrong codes before it do not
	// count, and the next lockout is the short one.
	wrong(3)
	done, end := cs.Open("cloud-fox")
	if got := cs.Try("cloud-fox"); got != CodeOK || <-done != Allow {
		t.Fatalf("the right code after the lockouts: %q", got)
	}
	end()
	if wrong(3); g.Locked() {
		t.Fatal("locked out by wrong codes from before the right one")
	}
	wrong(1)
	clock.later(LockoutMin - time.Second)
	if !g.Locked() {
		t.Error("no lockout after 4 wrong codes")
	}
	clock.later(time.Second)
	if g.Locked() {
		t.Error("the lockout after a right code is longer than the first")
	}
	// A quiet LockoutQuiet later too; before that the next is longer.
	wrong(4)
	clock.later(2 * LockoutMin)
	if wrong(4); !strings.HasSuffix(locks.last()[1], "locked for 4m until "+clock.Now().Add(4*m).Format("15:04:05")) {
		t.Errorf("the third lockout in a row: %q", locks.last())
	}
	clock.later(4*m + LockoutQuiet)
	if wrong(4); !strings.HasSuffix(locks.last()[1], "locked for 1m until "+clock.Now().Add(m).Format("15:04:05")) {
		t.Errorf("the lockout after a quiet day: %q", locks.last())
	}
	// A state file that is not a small regular file is not read.
	os.Remove(file)
	os.Symlink("/dev/zero", file)
	if g3 := (&Guard{File: file, now: clock.Now}); g3.Locked() {
		t.Error("locked by a symlink")
	}
}

// A user who mistypes, step by step, against the real Proxy, Asker and
// Codes on a clock that stands still unless the test moves it: two wrong
// codes deny the question, the command run again at once is asked about
// again (no gap), two more wrong codes lock for a minute with one
// notice, and after the minute the right code signs and starts the
// counts over. A question that got no answer is asked again at once too.
func TestGuardUserMistypes(t *testing.T) {
	up, key, keys := guardKey(t)
	clock := newTestClock()
	log := &testLog{}
	locks := &testNotices{}
	g := &Guard{Machine: "app", Log: log.logf, Notice: locks.notice, now: clock.Now}
	codes := &Codes{Guard: g}
	asked := make(chan struct{}, 8)
	ask := &Asker{Codes: codes, NewCode: func() string { return "cloud-fox" }, Log: log.logf,
		Notice: func(string, string) (func(), bool) { asked <- struct{}{}; return nil, true }}
	px := &Proxy{Machine: "app", Upstream: up, Keys: keys, Confirm: ask.Confirm, ConfirmWait: 30 * time.Second, Log: log.logf, Guard: g, now: clock.Now}
	c := &conn{p: px, ctx: context.Background()}
	// run is the command: it signs once typed answered the question, if
	// one opened.
	run := func(typed ...string) (signed, question bool, answers []string) {
		t.Helper()
		res := make(chan error, 1)
		go func() { _, err := c.Sign(key, []byte("data")); res <- err }()
		select {
		case err := <-res:
			return err == nil, false, nil
		case <-asked:
			for _, w := range typed {
				answers = append(answers, codes.Try(w))
			}
			return <-res == nil, true, answers
		case <-time.After(10 * time.Second):
			t.Fatal("neither an answer nor a question")
			return false, false, nil
		}
	}
	is := func(step string, signed, question bool, answers []string, wantSigned, wantQuestion bool, want ...string) {
		t.Helper()
		if signed != wantSigned || question != wantQuestion || strings.Join(answers, " ") != strings.Join(want, " ") {
			t.Fatalf("%s: signed %v, question %v, answers %q; want %v, %v, %q\n%s", step, signed, question, answers, wantSigned, wantQuestion, want, log)
		}
	}
	s, q, a := run("cloud-fxo", "cluod-fox")
	is("two wrong codes", s, q, a, false, true, CodeWrong, CodeDenied)
	s, q, a = run("cloud-fos", "clout-fox")
	is("run again at once, two more wrong codes", s, q, a, false, true, CodeWrong, CodeLocked)
	if n := locks.last(); locks.count() != 1 || n != [2]string{"app · keys with confirm locked", "4 wrong codes · locked for 1m until 10:01:00"} {
		t.Fatalf("%d notices, the last %q", locks.count(), n)
	}
	// In the minute: no question, no code, no second notice.
	for range 3 {
		s, q, a = run()
		is("in the lockout", s, q, a, false, false)
		if got := codes.Try("cloud-fox"); got != CodeLocked {
			t.Fatalf("a code in the lockout: %q", got)
		}
	}
	clock.later(LockoutMin)
	s, q, a = run("cloud-fox")
	is("after the minute, the right code", s, q, a, true, true, CodeOK)
	if locks.count() != 1 {
		t.Errorf("%d notices for one lockout", locks.count())
	}
	// Started over: three wrong codes lock nothing, and the fourth for
	// a minute again.
	s, q, a = run("cloud-fxo", "cluod-fox")
	is("two wrong codes again", s, q, a, false, true, CodeWrong, CodeDenied)
	s, q, a = run("cloud-fos", "cloud-fox")
	is("a wrong code and the right one", s, q, a, true, true, CodeWrong, CodeOK)
	s, q, a = run("a-b", "a-b")
	is("two wrong codes", s, q, a, false, true, CodeWrong, CodeDenied)
	s, q, a = run("a-b", "a-b")
	is("four wrong codes", s, q, a, false, true, CodeWrong, CodeLocked)
	if n := locks.last(); locks.count() != 2 || n[1] != "4 wrong codes · locked for 1m until 10:02:00" {
		t.Errorf("the lockout after a right code: %d notices, the last %q", locks.count(), n)
	}
	clock.later(LockoutMin)
	s, q, a = run("cloud-fox")
	is("the right code", s, q, a, true, true, CodeOK)

	// No answer in time (here 50 ms for ConfirmWait's 2 minutes): the
	// command run again at once is asked about again, each time, when
	// the clock moved as far as the question waited.
	px.ConfirmWait = 50 * time.Millisecond
	for i := range 10 {
		s, q, a = run()
		is(fmt.Sprintf("no answer, run %d", i+1), s, q, a, false, true)
		clock.later(ConfirmWait)
	}
	// A machine that asks again without waiting meets the gap after
	// its second question.
	clock.later(GapQuiet)
	s, q, a = run()
	is("no answer", s, q, a, false, true)
	s, q, a = run()
	is("no answer, again at once", s, q, a, false, true)
	s, q, a = run()
	is("a third time at once", s, q, a, false, false)
}

// In a lockout the proxy refuses the key that asks first at once: no
// question, no notice, also not by an answer kept for the next use, and
// no log line per request. Other keys sign.
func TestGuardLockedProxy(t *testing.T) {
	up, key, keys := guardKey(t)
	_, free, freePriv := newKey(t, t.TempDir(), "free")
	a, uc, _ := up.Client()
	a.Add(agent.AddedKey{PrivateKey: freePriv})
	uc.Close()
	both := func() ([]Allowed, error) {
		al, _ := keys()
		return append(al[:1:1], Allowed{Record: Record{Name: "free", Fingerprint: Fingerprint(free.PublicKey())}}), nil
	}
	clock := newTestClock()
	log := &testLog{}
	locks := &testNotices{}
	g := &Guard{Machine: "app", Log: log.logf, Notice: locks.notice, now: clock.Now}
	cs := &Codes{Guard: g}
	asked := 0
	var last Question
	px := &Proxy{Machine: "app", Upstream: up, Keys: both, Log: log.logf, Guard: g, now: clock.Now,
		Confirm: func(_ context.Context, q Question) Answer { asked++; last = q; return Allow }}
	c := &conn{p: px, ctx: context.Background()}
	data := []byte("data")
	if _, err := c.Sign(key, data); err != nil || asked != 1 {
		t.Fatalf("before: %v, asked %d", err, asked)
	}
	// An answer that came after its asker left waits for the next use.
	px.Late(last, Allow)
	for i := range WrongBudget {
		if i%2 == 0 {
			cs.Open("cloud-fox")
		}
		cs.Try("blue-lamp")
	}
	lines := len(log.lines)
	for range 100 {
		if _, err := c.Sign(key, data); err == nil {
			t.Fatal("signed in a lockout (by the answer kept for the next use)")
		}
	}
	clock.later(LockoutMin - time.Second)
	if _, err := c.Sign(key, data); err == nil || asked != 1 {
		t.Fatalf("in the lockout: err %v, asked %d times", err, asked)
	}
	if n := len(log.lines) - lines; n != 0 || locks.count() != 1 {
		t.Errorf("%d log lines and %d notices for one lockout and 101 refused requests:\n%s", n, locks.count(), log)
	}
	if _, err := c.Sign(free.PublicKey(), data); err != nil {
		t.Errorf("a key without confirm in a lockout: %v", err)
	}
	// Past the lockout and the time of the kept answer.
	clock.later(CarryWindow)
	if _, err := c.Sign(key, data); err != nil || asked != 2 {
		t.Errorf("after the lockout: %v, asked %d", err, asked)
	}
	if log.count("keys with confirm work again for app · 101 requests refused meanwhile") != 1 {
		t.Errorf("no line for the end of the lockout:\n%s", log)
	}
}

// After a second question in a row that was not allowed the next one
// opens not before GapMin after it opened, twice as long after each
// further one, up to GapMax; till then a sign request is refused at
// once, without a question. An allowed question ends the gaps, and so
// does a quiet GapQuiet.
func TestGuardGap(t *testing.T) {
	up, key, keys := guardKey(t)
	clock := newTestClock()
	log := &testLog{}
	asked, answer := 0, Deny
	px := &Proxy{Machine: "app", Upstream: up, Keys: keys, Log: log.logf, now: clock.Now,
		Confirm: func(context.Context, Question) Answer { asked++; return answer }}
	c := &conn{p: px, ctx: context.Background()}
	sign := func() bool { _, err := c.Sign(key, []byte("data")); return err == nil }
	s := time.Second
	gaps := []time.Duration{0, 5 * s, 10 * s, 20 * s, 40 * s, 80 * s, 120 * s, 120 * s}
	for round := range 3 {
		for i, want := range gaps {
			if n := asked; sign() || asked != n+1 {
				t.Fatalf("round %d, question %d: not asked (%d → %d)", round, i+1, n, asked)
			}
			if want == 0 {
				continue
			}
			clock.later(want - s)
			for range 5 {
				if n := asked; sign() || asked != n {
					t.Fatalf("round %d: a question %v after one that was not allowed, want none before %v", round, want-s, want)
				}
			}
			clock.later(s)
		}
		if round == 1 {
			// Quiet for a while: the gaps start over too.
			clock.later(GapQuiet)
			continue
		}
		// Allowed: the next question opens at once, and the gaps start
		// over.
		answer = Allow
		if n := asked; !sign() || asked != n+1 {
			t.Fatalf("round %d: not asked after the last gap", round)
		}
		answer = Deny
	}
	// One line per gap, and one for the four more requests it refused.
	want := 3 * (len(gaps) - 1)
	if n, m := log.count("no new question for app before "), log.count("4 more requests of app refused before "); n != want || m != n {
		t.Errorf("%d and %d log lines for %d gaps:\n%s", n, m, want, log)
	}
	if !strings.Contains(log.String(), "no new question for app before 10:00:05 · its last 2 were not allowed") {
		t.Errorf("log:\n%s", log)
	}
}

// The documented way meets no gap: run a command, read the notice, end
// the command with ^C, type the words, run it again. The question whose
// asker left counts as not allowed until its answer comes. Run again
// before the words, the command gets a new question in place of the open
// one; ended and run a third time at once it meets the gap, and the open
// question stays. Its answer ends the gap: the next run signs without a
// question, and the question after that opens at once. All on a clock
// that stands still.
func TestGuardGapCarry(t *testing.T) {
	up, key, keys := guardKey(t)
	clock := newTestClock()
	log := &testLog{}
	codes := &Codes{}
	asked := make(chan struct{}, 8)
	ask := &Asker{Codes: codes, NewCode: func() string { return "cloud-fox" }, Log: log.logf,
		Notice: func(string, string) (func(), bool) { asked <- struct{}{}; return nil, true }}
	px := &Proxy{Machine: "app", Upstream: up, Keys: keys, Confirm: ask.Confirm, ConfirmWait: 30 * time.Second, Log: log.logf, now: clock.Now}
	ask.Late = px.Late
	sock := filepath.Join(shortDir(t), "m.sock")
	l, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go px.Serve(ctx, l)
	t.Cleanup(cancel)
	// run signs until the question is out and leaves (^C), or until the
	// proxy answers: whether it signed, and whether a question opened.
	run := func(leave bool) (signed, question bool) {
		t.Helper()
		nc, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		defer nc.Close()
		done := make(chan error, 1)
		go func() { _, err := agent.NewClient(nc).Sign(key, []byte("data")); done <- err }()
		select {
		case err := <-done:
			return err == nil, false
		case <-asked:
			if !leave {
				return false, true
			}
			nc.Close()
			// Until the proxy saw it: the question is one whose asker left.
			for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
				codes.mu.Lock()
				left := codes.cur != nil && codes.cur.left
				codes.mu.Unlock()
				if left {
					break
				}
			}
			px.ask.Lock()
			px.ask.Unlock()
			return false, true
		case <-time.After(10 * time.Second):
			t.Fatal("neither an answer nor a question")
			return false, false
		}
	}
	if signed, q := run(true); signed || !q {
		t.Fatalf("the first run: signed %v, question %v", signed, q)
	}
	// Run again before the words: a new question at once.
	if signed, q := run(true); signed || !q {
		t.Fatalf("run again before the words: signed %v, a second question %v", signed, q)
	}
	// A third time at once: refused, and the question stays open with
	// its notice.
	if signed, q := run(false); signed || q {
		t.Fatalf("run a third time before the words: signed %v, a third question %v", signed, q)
	}
	if got := codes.Try("cloud-fox"); got != CodeOKLater {
		t.Fatalf("the words after ^C: %q, want %q", got, CodeOKLater)
	}
	for end := time.Now().Add(10 * time.Second); log.count("needs no question") == 0 && time.Now().Before(end); time.Sleep(time.Millisecond) {
	}
	if signed, q := run(false); !signed || q {
		t.Fatalf("run again after the words: signed %v, a second question %v\n%s", signed, q, log)
	}
	// The answer ended the gap: the next use is asked about at once.
	if signed, q := run(false); signed || !q {
		t.Fatalf("the use after: signed %v, question %v, want a question\n%s", signed, q, log)
	}
}
