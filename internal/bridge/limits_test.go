package bridge

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// Lifecycle lines are limited too, more generously than requests: past
// their burst they are dropped, and a note of their own says how many.
func TestLoggerLifecycleFlood(t *testing.T) {
	defer func(b, r float64, d time.Duration) { lifeBurst, lifeRate, dropNoteEvery = b, r, d }(lifeBurst, lifeRate, dropNoteEvery)
	lifeBurst, lifeRate, dropNoteEvery = 30, 0.001, time.Hour
	var buf syncBuf
	l := &logger{w: &buf}
	for i := range 100 {
		l.printf("ssh ended %d", i)
	}
	for i := range logBurst + 5 {
		l.requestf("copy request %d", i)
	}
	l.close()
	log := buf.String()
	if n := strings.Count(log, "ssh ended"); n != 30 {
		t.Errorf("%d lifecycle lines, want 30:\n%s", n, log)
	}
	if !strings.Contains(log, "ssh ended 29\n") || strings.Contains(log, "ssh ended 30\n") {
		t.Errorf("not the first 30 lifecycle lines:\n%s", log)
	}
	if !regexp.MustCompile(`\(70 bridge log lines dropped since \d\d:\d\d:\d\d\)`).MatchString(log) {
		t.Errorf("no note on the 70 lifecycle lines dropped:\n%s", log)
	}
	if !strings.Contains(log, "(5 request log lines dropped since ") {
		t.Errorf("no note on the 5 request lines dropped:\n%s", log)
	}
}

// The default lifecycle limit lets ~100 a minute through: a burst of
// 100, then refilled at 100 a minute.
func TestLoggerLifecycleRate(t *testing.T) {
	l := newLimiter(lifeBurst, lifeRate)
	now := time.Now()
	n := 0
	for range 200 {
		if l.allow(now) {
			n++
		}
	}
	if n != 100 {
		t.Errorf("burst %d, want 100", n)
	}
	n = 0
	for i := range 600 {
		if l.allow(now.Add(time.Duration(i+1) * 100 * time.Millisecond)) {
			n++
		}
	}
	if n < 99 || n > 101 {
		t.Errorf("%d in the next minute, want ~100", n)
	}
}

// A note comes on its own after dropNoteEvery, also for lifecycle lines.
func TestLoggerLifecycleNoteTimer(t *testing.T) {
	defer func(b, r float64, d time.Duration) { lifeBurst, lifeRate, dropNoteEvery = b, r, d }(lifeBurst, lifeRate, dropNoteEvery)
	lifeBurst, lifeRate, dropNoteEvery = 2, 0.001, 50*time.Millisecond
	var buf syncBuf
	l := &logger{w: &buf}
	for range 5 {
		l.printf("reconnecting")
	}
	time.Sleep(4 * dropNoteEvery)
	if !strings.Contains(buf.String(), "(3 bridge log lines dropped since ") {
		t.Errorf("no timed note:\n%s", buf.String())
	}
	l.close()
	if n := strings.Count(buf.String(), "dropped since"); n != 1 {
		t.Errorf("%d notes, want 1:\n%s", n, buf.String())
	}
}

// The log rotates at max: the full one becomes Old (replacing the one
// there), so there are never more than two files, and writing goes on in
// the new one.
func TestLogFileRotate(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/sub/b.log"
	l, err := OpenLog(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 30 {
		fmt.Fprintf(l, "line %02d xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n", i) // 44 bytes
	}
	l.Close()
	files, _ := os.ReadDir(dir + "/sub")
	if len(files) != 2 {
		t.Errorf("%d files, want 2: %v", len(files), files)
	}
	cur, _ := os.ReadFile(path)
	old, _ := os.ReadFile(Old(path))
	// 44-byte lines, rotated once 100 is reached: 3 a file.
	if !strings.HasPrefix(string(cur), "line 27 ") || strings.Count(string(cur), "\n") != 3 {
		t.Errorf("current log %q", cur)
	}
	if !strings.HasPrefix(string(old), "line 24 ") || strings.Count(string(old), "\n") != 3 {
		t.Errorf("old log %q", old)
	}
	for _, p := range []string{path, Old(path)} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", p, fi, err)
		}
	}
}

// Two writers of the same log (the bridge and another vmchamp): one that
// finds it rotated by the other goes on in the new file, and the rotated
// one is not rotated again.
func TestLogFileTwoWriters(t *testing.T) {
	path := t.TempDir() + "/b.log"
	a, _ := OpenLog(path, 50)
	b, _ := OpenLog(path, 50)
	defer a.Close()
	defer b.Close()
	fmt.Fprint(a, strings.Repeat("a", 60)+"\n")
	fmt.Fprint(b, "b1\n") // rotates
	fmt.Fprint(a, "a2\n") // follows
	cur, _ := os.ReadFile(path)
	old, _ := os.ReadFile(Old(path))
	if string(cur) != "b1\na2\n" {
		t.Errorf("current log %q", cur)
	}
	if string(old) != strings.Repeat("a", 60)+"\n" {
		t.Errorf("old log %q", old)
	}
	var mu sync.Mutex
	rotated := 0
	a.OnRotate(func(*os.File) { mu.Lock(); rotated++; mu.Unlock() })
	os.Remove(path)
	fmt.Fprint(a, "a3\n")
	if cur, _ := os.ReadFile(path); string(cur) != "a3\n" || rotated != 1 {
		t.Errorf("after the log was removed: %q, %d rotations", cur, rotated)
	}
}

// A session that says ready and ends at once does not start the backoff
// over (the machine could make the bridge reconnect as fast as it can);
// one that served for stableSession does.
func TestRunBackoffStable(t *testing.T) {
	defer func(a, b, s time.Duration) { backoffMin, backoffMax, stableSession = a, b, s }(backoffMin, backoffMax, stableSession)
	backoffMin, backoffMax, stableSession = 10*time.Millisecond, 80*time.Millisecond, 150*time.Millisecond
	for _, tc := range []struct {
		hold string
		want []string
		not  string
	}{
		{"0s", []string{"in 10ms", "in 20ms", "in 40ms"}, ""},
		{"300ms", []string{"in 10ms"}, "in 20ms"},
	} {
		t.Run(tc.hold, func(t *testing.T) {
			exe, _ := helper(t)
			t.Setenv("BRIDGE_HOLD", tc.hold)
			alive := 3
			var log syncBuf
			err := Run(context.Background(), Config{
				SSH: []string{exe, "readyexit"}, Alias: "m", Editor: zedAt(exe),
				Running: func() (bool, error) { alive--; return alive >= 0, nil }, Log: &log,
			})
			if err != nil {
				t.Fatal(err)
			}
			l := log.String()
			if n := strings.Count(l, "connected to the machine"); n != 4 {
				t.Errorf("%d sessions ready, want 4:\n%s", n, l)
			}
			for _, s := range tc.want {
				if !strings.Contains(l, "reconnecting "+s) {
					t.Errorf("log lacks reconnecting %s:\n%s", s, l)
				}
			}
			if tc.not != "" && strings.Contains(l, "reconnecting "+tc.not) {
				t.Errorf("backoff not started over:\n%s", l)
			}
		})
	}
}
