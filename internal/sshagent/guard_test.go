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

// A machine that guesses codes gets nowhere. Each round it sends a sign
// request for the key that asks first (a fresh question, if the proxy
// opens one) and types MaxTries codes it has not tried yet, then waits a
// second: against the real Proxy, Asker and Codes that found the code in
// about 32768 rounds, under a minute. Now it gets no signature in 200000
// rounds (55 hours), few questions reach the user, and the log stays
// short. A reboot inside the machine every 10 rounds, which gives it a
// new bridge (new Proxy, Asker, Codes and Guard), changes nothing: the
// guard keeps its state in a file.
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
			var c *conn
			var codes *Codes
			bridge := func() {
				g := &Guard{Machine: "app", File: file, Log: log.logf, now: clock.Now}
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
			// 1 + 2 + 4 + 8 + 16 + 24 hours of lockouts fit in, each
			// after two questions.
			if notices > 20 {
				t.Errorf("%d questions reached the user in %d rounds, want a few", notices, rounds)
			}
			if next > 40 {
				t.Errorf("%d codes were compared", next)
			}
			if n := log.count("its keys with confirm are refused until"); n < 5 || n > 10 {
				t.Errorf("%d lockouts in the log, want one line each:\n%.2000s", n, log)
			}
			// A new bridge says once that the lockout still runs: not
			// counted here.
			if n := len(log.lines); rebootEvery == 0 && n > 200 {
				t.Errorf("%d log lines for %d refused requests", n, rounds)
			}
		})
	}
}

// WrongBudget wrong codes within BudgetWindow lock the machine out, each
// time twice as long, up to LockoutMax. In a lockout the right code is
// denied too, and it ends neither the lockout nor the doubling.
func TestGuardLockoutDoubles(t *testing.T) {
	clock := newTestClock()
	log := &testLog{}
	file := filepath.Join(t.TempDir(), "ssh", "m-app.confirm")
	g := &Guard{Machine: "app", File: file, Log: log.logf, now: clock.Now}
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
	for i, want := range []time.Duration{time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 16 * time.Hour, 24 * time.Hour, 24 * time.Hour} {
		if wrong(3); g.Locked() {
			t.Fatalf("lockout %d: after 3 wrong codes", i+1)
		}
		if got := wrong(1); got != CodeDenied || !g.Locked() {
			t.Fatalf("lockout %d: the fourth wrong code: %q, locked %v", i+1, got, g.Locked())
		}
		until := clock.Now().Add(want)
		if l := log.lines[len(log.lines)-1]; !strings.Contains(l, "4 wrong codes from app within 1h · its keys with confirm are refused until "+until.Format("15:04")+" (") {
			t.Errorf("lockout %d (%v): log %q", i+1, want, l)
		}
		// The right code of a question does nothing now.
		done, end := cs.Open("cloud-fox")
		if got := cs.Try("cloud-fox"); got != CodeDenied {
			t.Errorf("lockout %d: the right code: %q, want %q", i+1, got, CodeDenied)
		}
		// A new bridge (a reboot inside the machine) is locked as well.
		g2 := &Guard{Machine: "app", File: file, now: clock.Now}
		if !g2.Locked() {
			t.Errorf("lockout %d: a new guard with the same file is not locked", i+1)
		}
		clock.later(want - time.Second)
		if !g.Locked() || cs.Try("cloud-fox") != CodeDenied {
			t.Fatalf("lockout %d: over before %v", i+1, want)
		}
		clock.later(time.Second)
		if g.Locked() {
			t.Fatalf("lockout %d: not over after %v", i+1, want)
		}
		// Now the right code counts again, and does not start the
		// doubling over.
		if got := cs.Try("cloud-fox"); got != CodeOK || <-done != Allow {
			t.Errorf("after lockout %d: the right code: %q", i+1, got)
		}
		end()
		clock.later(time.Minute)
	}
	if n := log.count("wrong codes from app"); n != 7 {
		t.Errorf("%d lines for 7 lockouts:\n%s", n, log)
	}
	if n := log.count("keys with confirm work again for app"); n != 7 {
		t.Errorf("%d lines for 7 lockouts that ended:\n%s", n, log)
	}
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the state file: %v %v", fi, err)
	}
	// A quiet LockoutMax later the next lockout is the short one again.
	clock.later(LockoutMax)
	wrong(4)
	clock.later(LockoutMin)
	if g.Locked() {
		t.Error("the lockout after a quiet day is longer than the first")
	}
	// A state file that is not a small regular file is not read.
	os.Remove(file)
	os.Symlink("/dev/zero", file)
	if g3 := (&Guard{File: file, now: clock.Now}); g3.Locked() {
		t.Error("locked by a symlink")
	}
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
	g := &Guard{Machine: "app", Log: log.logf, now: clock.Now}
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
	clock.later(time.Minute)
	if _, err := c.Sign(key, data); err == nil || asked != 1 {
		t.Fatalf("in the lockout: err %v, asked %d times", err, asked)
	}
	if n := len(log.lines) - lines; n != 0 {
		t.Errorf("%d log lines for 101 refused requests:\n%s", n, log)
	}
	if _, err := c.Sign(free.PublicKey(), data); err != nil {
		t.Errorf("a key without confirm in a lockout: %v", err)
	}
	clock.later(LockoutMin)
	if _, err := c.Sign(key, data); err != nil || asked != 2 {
		t.Errorf("after the lockout: %v, asked %d", err, asked)
	}
	if log.count("keys with confirm work again for app · 101 requests refused meanwhile") != 1 {
		t.Errorf("no line for the end of the lockout:\n%s", log)
	}
}

// After a question that was not allowed the next one opens not before
// GapMin, twice as long after each further one, up to GapMax; till then
// a sign request is refused at once, without a question. An allowed
// question ends the gaps.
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
	gaps := []time.Duration{5 * s, 10 * s, 20 * s, 40 * s, 80 * s, 160 * s, 300 * s, 300 * s}
	for round := range 2 {
		for i, want := range gaps {
			if n := asked; sign() || asked != n+1 {
				t.Fatalf("round %d, question %d: not asked (%d → %d)", round, i+1, n, asked)
			}
			clock.later(want - s)
			for range 5 {
				if n := asked; sign() || asked != n {
					t.Fatalf("round %d: a question %v after one that was not allowed, want none before %v", round, want-s, want)
				}
			}
			clock.later(s)
		}
		// Allowed: the next question opens at once, and the gaps start
		// small again.
		answer = Allow
		if n := asked; !sign() || asked != n+1 {
			t.Fatalf("round %d: not asked after the last gap", round)
		}
		answer = Deny
	}
	// One line per gap, and one for the four more requests it refused.
	if n, m := log.count("no new question for app before "), log.count("4 more requests of app refused before "); n != 2*len(gaps) || m != n {
		t.Errorf("%d and %d log lines for %d gaps:\n%s", n, m, 2*len(gaps), log)
	}
	if !strings.Contains(log.String(), "no new question for app before 10:00:05 · the last one was not allowed") {
		t.Errorf("log:\n%s", log)
	}
}

// The documented way meets no gap: run a command, read the notice, end
// the command with ^C, type the words, run it again. The question whose
// asker left counts as not allowed until its answer comes; the answer
// ends the gap, the next run signs without a question, and the question
// after that opens at once. All on a clock that stands still.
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
	// Run again before the words: refused at once, and the question
	// stays open with its notice.
	if signed, q := run(false); signed || q {
		t.Fatalf("run again before the words: signed %v, a second question %v", signed, q)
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
