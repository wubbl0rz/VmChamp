package hostgit

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// scans collects what Watch found, for the tests.
type scans struct {
	mu  sync.Mutex
	got [][]string
}

func (s *scans) found(es []Entry, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, names(es))
}

func (s *scans) n() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.got)
}

func (s *scans) last() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.got[len(s.got)-1]
}

// waitFor waits up to 5 s for ok.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("%s: not within 5s", what)
}

func watching(t *testing.T, dir string) *scans {
	t.Helper()
	s := &scans{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); Watch(ctx, dir, s.found) }()
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, "first scan", func() bool { return s.n() >= 1 })
	return s
}

// Without inotify (or with events missed) the rescan finds the change.
func TestWatchRescan(t *testing.T) {
	dir, _ := repo(t)
	old, oldEvery := newNotifier, RescanEvery
	newNotifier, RescanEvery = func() notifier { return nil }, 100*time.Millisecond
	t.Cleanup(func() { newNotifier, RescanEvery = old, oldEvery })
	s := watching(t, dir)
	write(t, filepath.Join(dir, ".git", "hooks", "post-checkout"), "#!/bin/sh\n", 0o755)
	waitFor(t, "rescan", func() bool { return slices.Contains(s.last(), ".git/hooks/post-checkout") })
}

// The dirs a scan read, with the names in them that matter.
func TestScanWatched(t *testing.T) {
	dir, _ := repo(t)
	root, _ := filepath.EvalSymlinks(dir)
	gd := filepath.Join(root, ".git")
	write(t, filepath.Join(gd, "modules", "lib", "HEAD"), "ref: x\n", 0o644)
	write(t, filepath.Join(root, ".husky", "pre-commit"), "#!/bin/sh\n", 0o755)
	git(t, dir, "config", "core.hooksPath", ".husky")
	git(t, dir, "config", "include.path", "../inc.cfg")
	_, w, err := scanWatch(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		dir, name string // "" name: all
	}{
		{root, ".git"}, {root, "inc.cfg"}, {root, ".husky"}, {gd, "config"}, {gd, "hooks"}, {gd, "modules"},
		{filepath.Join(gd, "hooks"), ""}, {filepath.Join(root, ".husky"), ""}, {filepath.Join(gd, "modules"), ""},
		{filepath.Join(gd, "modules", "lib"), "config"}, {filepath.Join(gd, "info"), "attributes"},
	} {
		names, ok := w[c.dir]
		if !ok || c.name == "" && names != nil || c.name != "" && names != nil && !names[c.name] {
			t.Errorf("%s %q: %v %v", c.dir, c.name, names, ok)
		}
	}
	if _, ok := w[filepath.Join(gd, "objects")]; ok {
		t.Error("objects watched")
	}
}
