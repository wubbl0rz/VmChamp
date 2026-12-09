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

const gitTail = ": git on this host would run them — check before your next git"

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

// At most one notice per gitNoticeEvery; what comes meanwhile is merged
// into the next.
func TestGitNoticesRate(t *testing.T) {
	old := gitNoticeEvery
	gitNoticeEvery = 400 * time.Millisecond
	t.Cleanup(func() { gitNoticeEvery = old })
	n := &notices{}
	news := make(chan []hostgit.Change)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); gitNotices(ctx, "app", news, n.notice, n.say) }()
	defer func() { cancel(); <-done }()
	hook := func(name string, isNew bool) []hostgit.Change {
		return []hostgit.Change{{Entry: hostgit.Entry{File: ".git/hooks/" + name}, New: isNew}}
	}
	news <- hook("a", true)
	waitUntil(t, "first notice", func() bool { return len(n.got()) == 1 })
	news <- hook("b", true)
	news <- hook("c", false)
	news <- hook("b", false) // b stays new
	time.Sleep(100 * time.Millisecond)
	if len(n.got()) != 1 {
		t.Fatalf("not rate limited: %q", n.got())
	}
	waitUntil(t, "merged notice", func() bool { return len(n.got()) == 2 })
	if got := n.got()[1]; got != "app wrote .git/hooks/b (new), .git/hooks/c (changed)"+gitTail {
		t.Errorf("merged: %q", got)
	}
	if n.titles[0] != "vmchamp · app" || len(n.log) != 2 || !strings.Contains(n.log[0], "git: app wrote .git/hooks/a (new)") || !strings.HasSuffix(n.log[0], "notice: dbus") {
		t.Errorf("title %q, log %q", n.titles, n.log)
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
