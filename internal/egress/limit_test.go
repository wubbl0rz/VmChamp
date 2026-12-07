package egress

import (
	"testing"
	"time"
)

// summed waits for the summary at the window's end: a line in l.
func (l *logs) summed(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		l.mu.Lock()
		n := len(l.lines)
		l.mu.Unlock()
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no summary at the window's end")
		}
	}
}

func TestLimiter(t *testing.T) {
	old := logWindow
	logWindow = 100 * time.Millisecond
	defer func() { logWindow = old }()
	var lg logs
	d := NewLimiter(lg.printf)
	for range logBurst + 5 {
		d.Deny("denied")
	}
	if n := len(lg.take()); n != logBurst {
		t.Errorf("%d lines, want %d", n, logBurst)
	}
	lg.summed(t)
	if s := lg.take(); len(s) != 1 || s[0] != "5 more denied" {
		t.Errorf("summary %q", s)
	}
	// A new window logs again.
	d.Deny("again")
	if s := lg.take(); len(s) != 1 || s[0] != "again" {
		t.Errorf("new window %q", s)
	}
	NewLimiter(nil).Deny("nowhere")
}

// netd's log of failed forwards is the same limiter (it had a copy of its
// own), its sum in its own word.
func TestLogLimiter(t *testing.T) {
	old := logWindow
	logWindow = 100 * time.Millisecond
	defer func() { logWindow = old }()
	var lg logs
	l := NewLogLimiter(lg.printf, "refused")
	for i := range logBurst + 3 {
		l.Deny("forward %d: refused", i)
	}
	if s := lg.take(); len(s) != logBurst || s[1] != "forward 1: refused" {
		t.Errorf("lines %q", s)
	}
	lg.summed(t)
	if s := lg.take(); len(s) != 1 || s[0] != "3 more refused" {
		t.Errorf("summary %q", s)
	}
}

// A denied name is logged once per onceWindow, whatever asks for it how
// often; another key is logged at once.
func TestDenyOnce(t *testing.T) {
	old, oldMax := onceWindow, maxOnce
	onceWindow, maxOnce = 200*time.Millisecond, 4
	defer func() { onceWindow, maxOnce = old, oldMax }()
	var lg logs
	l := NewLimiter(lg.printf)
	for range 5 {
		l.DenyOnce("evil.test", "deny dns %s", "evil.test")
	}
	l.DenyOnce("other.test", "deny dns %s", "other.test")
	if s := lg.take(); len(s) != 2 || s[0] != "deny dns evil.test" || s[1] != "deny dns other.test" {
		t.Errorf("lines %q", s)
	}
	time.Sleep(300 * time.Millisecond)
	l.DenyOnce("evil.test", "again")
	if s := lg.take(); len(s) != 1 || s[0] != "again" {
		t.Errorf("after the window %q", s)
	}
	// Past maxOnce keys the old ones go: never more than maxOnce.
	for i := range 10 {
		l.DenyOnce(string(rune('a'+i)), "k")
	}
	if n := len(l.once); n > maxOnce {
		t.Errorf("%d keys kept", n)
	}
}

// A denied name whose line the burst dropped (counted only) is logged
// the next time it is asked for in a window with room, not a minute on.
func TestDenyOnceDropped(t *testing.T) {
	old, oldOnce := logWindow, onceWindow
	logWindow, onceWindow = 100*time.Millisecond, time.Hour
	defer func() { logWindow, onceWindow = old, oldOnce }()
	var lg logs
	l := NewLimiter(lg.printf)
	for range logBurst {
		l.Deny("other")
	}
	l.DenyOnce("evil.test", "deny dns %s", "evil.test")
	if s := lg.take(); len(s) != logBurst {
		t.Errorf("%d lines, want %d", len(s), logBurst)
	}
	lg.summed(t)
	l.DenyOnce("evil.test", "deny dns %s", "evil.test")
	l.DenyOnce("evil.test", "deny dns %s", "evil.test")
	if s := lg.take(); len(s) != 2 || s[0] != "1 more denied" || s[1] != "deny dns evil.test" {
		t.Errorf("after the window %q", s)
	}
}
