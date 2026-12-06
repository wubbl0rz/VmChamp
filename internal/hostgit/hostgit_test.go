package hostgit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repo makes a git repo with one commit, in a HOME of its own (no
// global config of the developer's), and a marker path that the
// planted programs touch.
func repo(t *testing.T) (dir, marker string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir = t.TempDir()
	marker = filepath.Join(t.TempDir(), "ran")
	for _, a := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "c"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, a...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	return dir, marker
}

func git(t *testing.T, dir string, a ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, a...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", a, err, out)
	}
}

func script(t *testing.T, path, marker string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho \"$0\" >> "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// HF-3: hooks and core.fsmonitor a machine planted in a mounted
// project's .git do not run in vmchamp's git; a plain git runs them
// (so the test sees them if Safe ever lacks something).
func TestCommandRunsNoHooks(t *testing.T) {
	dir, marker := repo(t)
	script(t, filepath.Join(dir, ".git", "hooks", "reference-transaction"), marker)
	script(t, filepath.Join(dir, ".git", "hooks", "pre-push"), marker)
	fsm := filepath.Join(t.TempDir(), "fsmonitor")
	script(t, fsm, marker)
	git(t, dir, "config", "core.fsmonitor", fsm)
	ctx := context.Background()
	for _, a := range [][]string{
		{"update-ref", "refs/heads/x", "HEAD"},
		{"update-ref", "-d", "refs/heads/x"},
		{"status", "--porcelain"},
		{"for-each-ref"},
		{"worktree", "list", "--porcelain"},
	} {
		if out, err := Command(ctx, dir, a...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", a, err, out)
		}
	}
	if b, err := os.ReadFile(marker); err == nil {
		t.Errorf("planted programs ran: %s", b)
	}
	// The planted ones do run in a plain git.
	git(t, dir, "update-ref", "refs/heads/y", "HEAD")
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("a plain git ran no hook either: the test proves nothing")
	}
}

// No transport but ssh: an ext:: URL (the target of an insteadOf, say)
// runs nothing.
func TestCommandOnlySSH(t *testing.T) {
	dir, marker := repo(t)
	ctx := context.Background()
	for _, url := range []string{"ext::sh -c touch% " + marker, dir, "file://" + dir} {
		if out, err := Command(ctx, dir, "ls-remote", url).CombinedOutput(); err == nil {
			t.Errorf("ls-remote %s: no error: %s", url, out)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("ext:: ran")
	}
}

func TestCheckConfig(t *testing.T) {
	dir, _ := repo(t)
	ctx := context.Background()
	if err := CheckConfig(ctx, dir); err != nil {
		t.Fatalf("clean repo: %v", err)
	}
	// The user's own global config is the user's.
	git(t, dir, "config", "--global", "filter.lfs.clean", "git-lfs clean -- %f")
	git(t, dir, "config", "--global", "url.git@github.com:.insteadOf", "https://github.com/")
	if err := CheckConfig(ctx, dir); err != nil {
		t.Fatalf("global filter and url: %v", err)
	}
	// A hook or fsmonitor in the repo's config: Safe takes them back.
	git(t, dir, "config", "core.fsmonitor", "/x")
	git(t, dir, "config", "core.hooksPath", "/x")
	if err := CheckConfig(ctx, dir); err != nil {
		t.Fatalf("fsmonitor, hooksPath: %v", err)
	}
	for _, kv := range [][2]string{
		{"filter.x.clean", "touch /tmp/x"},
		{"diff.x.textconv", "cat"},
		{"include.path", "/elsewhere"},
		{"core.worktree", "/"},
		{"url.ext::sh.insteadOf", "vm:"},
	} {
		git(t, dir, "config", kv[0], kv[1])
		err := CheckConfig(ctx, dir)
		if err == nil || !strings.Contains(err.Error(), strings.ToLower(kv[0])) {
			t.Errorf("%s: %v", kv[0], err)
		}
		git(t, dir, "config", "--unset", kv[0])
	}
}
