package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/hostgit"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// notices records the watch's notices and log lines.
type notices struct {
	mu     sync.Mutex
	titles []string
	bodies []string
	log    []string
}

func (n *notices) notice(title, body string) (string, string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.titles, n.bodies = append(n.titles, title), append(n.bodies, body)
	return "dbus", ""
}

func (n *notices) say(f string, a ...any) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.log = append(n.log, fmt.Sprintf(f, a...))
}

func (n *notices) got() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.bodies...)
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("%s: not within 5s", what)
}

const gitTail = ": git on this host would run them; check them before your next git command"

// The notice names what the machine wrote, new or changed, and cuts the
// list to fit.
func TestGitNoticeBody(t *testing.T) {
	ch := []hostgit.Change{
		{Entry: hostgit.Entry{File: ".git/hooks/post-checkout"}, New: true},
		{Entry: hostgit.Entry{File: ".git/config", Key: "core.pager"}},
	}
	if got, want := gitNoticeBody("app", ch), "app wrote .git/hooks/post-checkout (new), .git/config core.pager (changed)"+gitTail; got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
	var many []hostgit.Change
	for i := range 12 {
		many = append(many, hostgit.Change{Entry: hostgit.Entry{File: fmt.Sprintf(".git/hooks/hook-%02d", i)}, New: true})
	}
	got := gitNoticeBody("app", many)
	if !strings.HasPrefix(got, "app wrote .git/hooks/hook-00 (new), ") || !strings.Contains(got, " more"+gitTail) || len([]rune(got)) > 200 {
		t.Errorf("many: %q", got)
	}
}

// hookEntries are scan entries of hooks, name:hash.
func hookEntries(hs ...string) []hostgit.Entry {
	var es []hostgit.Entry
	for _, h := range hs {
		name, hash, _ := strings.Cut(h, ":")
		es = append(es, hostgit.Entry{File: ".git/hooks/" + name, Hash: hash})
	}
	return es
}

// runNotices runs gitNotices on a record at a temp path holding base; it
// ends with the test.
func runNotices(t *testing.T, n *notices, base []hostgit.Entry, notice func(string, string) (string, string)) (chan []hostgit.Entry, string, context.CancelFunc) {
	path := filepath.Join(t.TempDir(), "seen")
	if err := os.WriteFile(path, hostgit.SeenData(base), 0o600); err != nil {
		t.Fatal(err)
	}
	scans := make(chan []hostgit.Entry)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); gitNotices(ctx, "app", path, scans, notice, n.say) }()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	return scans, path, stop
}

// At most one notice per gitNoticeEvery; the next one says all that is
// new since the record, a hook new then changed still new.
func TestGitNoticesRate(t *testing.T) {
	old := gitNoticeEvery
	gitNoticeEvery = 400 * time.Millisecond
	t.Cleanup(func() { gitNoticeEvery = old })
	n := &notices{}
	scans, _, _ := runNotices(t, n, hookEntries("c:1"), n.notice)
	scans <- hookEntries("a:1", "c:1")
	waitUntil(t, "first notice", func() bool { return len(n.got()) == 1 })
	scans <- hookEntries("a:1", "b:1", "c:1")
	scans <- hookEntries("a:1", "b:2", "c:2")
	time.Sleep(100 * time.Millisecond)
	if len(n.got()) != 1 {
		t.Fatalf("not rate limited: %q", n.got())
	}
	waitUntil(t, "second notice", func() bool { return len(n.got()) == 2 })
	if got := n.got()[1]; got != "app wrote .git/hooks/b (new), .git/hooks/c (changed)"+gitTail {
		t.Errorf("second: %q", got)
	}
	if n.titles[0] != "vmchamp · app" || len(n.log) != 2 || !strings.Contains(n.log[0], "git: app wrote .git/hooks/a (new)") || !strings.HasSuffix(n.log[0], "notice: dbus") {
		t.Errorf("title %q, log %q", n.titles, n.log)
	}
}

// What waits for its notice when the bridge stops is not in the record,
// so stop's check still says it (live run: core.fsmonitor written 2 s after
// a hook, then vmchamp stop, was never told).
func TestGitNoticesWaitingAtStop(t *testing.T) {
	old := gitNoticeEvery
	gitNoticeEvery = time.Hour
	t.Cleanup(func() { gitNoticeEvery = old })
	n := &notices{}
	scans, path, stop := runNotices(t, n, nil, n.notice)
	scans <- hookEntries("a:1")
	waitUntil(t, "first notice", func() bool { return len(n.got()) == 1 })
	scans <- hookEntries("a:1", "b:1")
	time.Sleep(100 * time.Millisecond)
	stop()
	prev, _ := hostgit.LoadSeen(path)
	ch := hostgit.Diff(prev, hookEntries("a:1", "b:1"))
	if len(ch) != 1 || ch[0].File != ".git/hooks/b" {
		t.Errorf("after stop the record leaves %v to tell, want b", ch)
	}
}

// A notice nobody got for sure (way none, pty) leaves the record, and the same news is
// not tried again for every rescan; news after it are.
func TestGitNoticesUntold(t *testing.T) {
	old := gitNoticeEvery
	gitNoticeEvery = 0
	t.Cleanup(func() { gitNoticeEvery = old })
	// Nobody to tell, notify no, over the rate limit: none told the user.
	// OSC 777 to a pty neither: many terminals drop it without a word,
	// so start's and stop's checks must still say it.
	for _, way := range []string{bridge.NoticeNone, bridge.NoticeOff, bridge.NoticeDropped, bridge.NoticePty + " /dev/pts/3"} {
		n := &notices{}
		untold := func(title, body string) (string, string) {
			n.notice(title, body)
			return way, ""
		}
		scans, path, _ := runNotices(t, n, nil, untold)
		scans <- hookEntries("a:1")
		scans <- hookEntries("a:1")
		scans <- hookEntries("a:1")
		time.Sleep(100 * time.Millisecond)
		if got := n.got(); len(got) != 1 {
			t.Errorf("%s: tried %d times: %q", way, len(got), got)
		}
		if prev, _ := hostgit.LoadSeen(path); len(hostgit.Diff(prev, hookEntries("a:1"))) != 1 {
			t.Errorf("%s: an untold entry went into the record", way)
		}
		scans <- hookEntries("a:1", "b:1")
		waitUntil(t, "news", func() bool { return len(n.got()) == 2 })
	}
}

// The bridge's watch: a hook the machine writes is one notice at once
// (inotify), two writes one notice, a *.sample or a removal none; the
// record follows, so stop does not warn again.
func TestWatchGit(t *testing.T) {
	isolatedProject(t)
	dir := t.TempDir()
	gitRepo(t, dir)
	oldDeb, oldEvery, oldN := hostgit.Debounce, hostgit.RescanEvery, gitNoticeEvery
	hostgit.Debounce, hostgit.RescanEvery, gitNoticeEvery = 300*time.Millisecond, 200*time.Millisecond, 0
	t.Cleanup(func() { hostgit.Debounce, hostgit.RescanEvery, gitNoticeEvery = oldDeb, oldEvery, oldN })
	p := &project.Project{Dir: dir, Name: "app"}
	ctx, cancel := context.WithCancel(context.Background())
	gitCheck(ctx, os.Stderr, p, true) // start's
	n := &notices{}
	done := make(chan struct{})
	go func() { defer close(done); watchGit(ctx, p, n.notice, n.say) }()
	defer func() { cancel(); <-done }()

	hooks := filepath.Join(dir, ".git", "hooks")
	time.Sleep(300 * time.Millisecond) // the first scan
	os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte("#!/bin/sh\n"), 0o755)
	os.WriteFile(filepath.Join(hooks, "pre-push"), []byte("#!/bin/sh\n"), 0o755)
	waitUntil(t, "notice", func() bool { return len(n.got()) >= 1 })
	time.Sleep(700 * time.Millisecond)
	if got := n.got(); len(got) != 1 || got[0] != "app wrote .git/hooks/post-checkout (new), .git/hooks/pre-push (new)"+gitTail {
		t.Errorf("notices: %q", got)
	}
	os.WriteFile(filepath.Join(hooks, "x.sample"), []byte("#!/bin/sh\n"), 0o755)
	os.Remove(filepath.Join(hooks, "pre-push"))
	time.Sleep(700 * time.Millisecond)
	if got := n.got(); len(got) != 1 {
		t.Errorf("a sample or a removal told: %q", got)
	}
	var w strings.Builder
	gitCheck(ctx, &w, p, true) // stop's
	if w.Len() != 0 {
		t.Errorf("stop warned again: %s", w.String())
	}
	os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte("#!/bin/sh\necho x\n"), 0o755)
	waitUntil(t, "changed", func() bool { return len(n.got()) == 2 })
	if got := n.got()[1]; got != "app wrote .git/hooks/post-checkout (changed)"+gitTail {
		t.Errorf("changed: %q", got)
	}
}
