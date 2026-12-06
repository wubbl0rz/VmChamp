package hostgit

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Seen lists hooks (not the samples, not files git would not run) and
// the repo's own config that runs programs; Changed names what is new.
func TestSeenChanged(t *testing.T) {
	dir, _ := repo(t)
	ctx := context.Background()
	hooks := filepath.Join(dir, ".git", "hooks")
	os.MkdirAll(hooks, 0o755)
	os.WriteFile(filepath.Join(hooks, "pre-commit.sample"), []byte("#!/bin/sh\n"), 0o755)
	os.WriteFile(filepath.Join(hooks, "notes"), []byte("not executable\n"), 0o644)
	// The user's global config is the user's.
	git(t, dir, "config", "--global", "core.pager", "less")
	git(t, dir, "config", "alias.st", "status")
	first, err := Seen(ctx, dir)
	if err != nil || len(first) != 0 {
		t.Fatalf("clean repo: %q, %v", first, err)
	}
	if got := Changed(nil, first); len(got) != 0 {
		t.Errorf("nothing there, first time: %q", got)
	}
	// What a machine would plant.
	os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte("#!/bin/sh\necho x\n"), 0o755)
	os.Symlink("/elsewhere", filepath.Join(hooks, "post-checkout"))
	git(t, dir, "config", "core.fsmonitor", "/x")
	git(t, dir, "config", "alias.evil", "!sh -c x")
	cur, err := Seen(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".git/hooks/post-checkout", ".git/hooks/pre-commit", "alias.evil", "core.fsmonitor"}
	got := Changed(first, cur)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("Changed = %q, want %q (seen %q)", got, want, cur)
	}
	// The same again: nothing new; a hook changed: it alone.
	if got := Changed(cur, cur); len(got) != 0 {
		t.Errorf("unchanged: %q", got)
	}
	os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte("#!/bin/sh\necho y\n"), 0o755)
	again, _ := Seen(ctx, dir)
	if got := Changed(cur, again); !slices.Equal(got, []string{".git/hooks/pre-commit"}) {
		t.Errorf("changed hook: %q", got)
	}
	// The record reads back.
	path := filepath.Join(t.TempDir(), "rec")
	os.WriteFile(path, SeenData(again), 0o600)
	back, ok, err := LoadSeen(path)
	if err != nil || !ok || !slices.Equal(back, again) {
		t.Errorf("LoadSeen: %q %v %v", back, ok, err)
	}
	if s, ok, err := LoadSeen(path + "-none"); s != nil || ok || err != nil {
		t.Errorf("no record: %q %v %v", s, ok, err)
	}
	// No repo: nothing.
	if s, err := Seen(ctx, t.TempDir()); s != nil || err != nil {
		t.Errorf("no repo: %q %v", s, err)
	}
	for _, l := range again {
		if strings.Contains(l, "sample") || strings.Contains(l, "notes") || strings.Contains(l, "pager") || strings.Contains(l, "alias.st") {
			t.Errorf("seen %q", l)
		}
	}
}
