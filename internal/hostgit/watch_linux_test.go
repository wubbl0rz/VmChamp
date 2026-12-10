package hostgit

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// inotify: a change is found within the debounce, long before a rescan;
// writes within the debounce make one scan; a write to the index (a name
// that does not matter) makes none.
func TestWatchInotify(t *testing.T) {
	dir, _ := repo(t)
	oldEvery, oldDeb := RescanEvery, Debounce
	RescanEvery, Debounce = time.Hour, 300*time.Millisecond
	t.Cleanup(func() { RescanEvery, Debounce = oldEvery, oldDeb })
	n := systemNotifier()
	if n == nil {
		t.Skip("no inotify")
	}
	n.close()
	s := watching(t, dir)
	hooks := filepath.Join(dir, ".git", "hooks")
	write(t, filepath.Join(hooks, "post-checkout"), "#!/bin/sh\n", 0o755)
	write(t, filepath.Join(hooks, "pre-push"), "#!/bin/sh\n", 0o755)
	waitFor(t, "inotify", func() bool { return slices.Contains(s.last(), ".git/hooks/pre-push") })
	time.Sleep(600 * time.Millisecond)
	if n := s.n(); n != 2 {
		t.Errorf("%d scans, want 2 (the first, one for both writes): %q", n, s.got)
	}
	os.WriteFile(filepath.Join(dir, ".git", "index.lock"), nil, 0o644)
	os.Remove(filepath.Join(dir, ".git", "index.lock"))
	time.Sleep(600 * time.Millisecond)
	if n := s.n(); n != 2 {
		t.Errorf("a name that does not matter made a scan: %q", s.got)
	}
	// A new submodule dir, then its config: watched as it comes.
	write(t, filepath.Join(dir, ".git", "modules", "lib", "HEAD"), "ref: x\n", 0o644)
	waitFor(t, "new module", func() bool { return s.n() >= 3 })
	time.Sleep(600 * time.Millisecond)
	write(t, filepath.Join(dir, ".git", "modules", "lib", "config"), "[core]\n\tpager = x\n", 0o644)
	waitFor(t, "module config", func() bool { return slices.Contains(s.last(), ".git/modules/lib/config core.pager") })
}
