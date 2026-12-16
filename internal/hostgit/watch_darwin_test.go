package hostgit

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// kqueue: a change is found within the debounce, long before a rescan, a
// write into a file that is there too; writes within the debounce make one
// scan, and the scan itself (which opens and reads the files) none.
func TestWatchKqueue(t *testing.T) {
	dir, _ := repo(t)
	oldEvery, oldDeb := RescanEvery, Debounce
	RescanEvery, Debounce = time.Hour, 300*time.Millisecond
	t.Cleanup(func() { RescanEvery, Debounce = oldEvery, oldDeb })
	s := watching(t, dir)
	hooks := filepath.Join(dir, ".git", "hooks")
	write(t, filepath.Join(hooks, "post-checkout"), "#!/bin/sh\n", 0o755)
	write(t, filepath.Join(hooks, "pre-push"), "#!/bin/sh\n", 0o755)
	waitFor(t, "kqueue", func() bool { return slices.Contains(s.last(), ".git/hooks/pre-push") })
	time.Sleep(900 * time.Millisecond)
	if n := s.n(); n != 2 {
		t.Errorf("%d scans, want 2 (the first, one for both writes): %q", n, s.got)
	}
	// In place: the dir's vnode does not change.
	f, err := os.OpenFile(filepath.Join(dir, ".git", "config"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("[core]\n\tpager = x\n")
	f.Close()
	waitFor(t, "a write in place", func() bool { return slices.Contains(s.last(), ".git/config core.pager") })
	write(t, filepath.Join(dir, ".git", "modules", "lib", "HEAD"), "ref: x\n", 0o644)
	n := s.n()
	waitFor(t, "new module", func() bool { return s.n() > n })
	time.Sleep(900 * time.Millisecond)
	write(t, filepath.Join(dir, ".git", "modules", "lib", "config"), "[core]\n\tpager = x\n", 0o644)
	waitFor(t, "module config", func() bool { return slices.Contains(s.last(), ".git/modules/lib/config core.pager") })
}
