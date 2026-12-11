package hostgit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
		{"remote.p-vm:/work.url", "evil.example:/x"},
		{"remote.p-vm:/work.vcs", "x"},
	} {
		git(t, dir, "config", kv[0], kv[1])
		err := CheckConfig(ctx, dir)
		if err == nil || !strings.Contains(err.Error(), strings.ToLower(kv[0])) {
			t.Errorf("%s: %v", kv[0], err)
		}
		git(t, dir, "config", "--unset", kv[0])
	}
}

// allowFile lets the test's git use local paths as remotes (Safe
// allows ssh only): protocol.file.allow, which Safe does not set, as
// config of the command's scope from the environment.
func allowFile(t *testing.T) {
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "protocol.file.allow")
	t.Setenv("GIT_CONFIG_VALUE_0", "always")
}

// A submodule's config is the machine's too, and CheckConfig does not
// read it: status must not run its clean filter (git status recurses
// into submodules, and submodule.NAME.ignore=none in the repo's config
// beats a -c diff.ignoreSubmodules).
func TestStatusRunsNoSubmoduleFilter(t *testing.T) {
	dir, marker := repo(t)
	allowFile(t)
	sub := t.TempDir()
	git(t, sub, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(sub, "f.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, sub, "add", "f.txt")
	git(t, sub, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "f")
	git(t, dir, "submodule", "add", "-q", sub, "sub")
	git(t, dir, "config", "submodule.sub.ignore", "none")
	filter := filepath.Join(t.TempDir(), "clean")
	if err := os.WriteFile(filter, []byte("#!/bin/sh\necho \"$0\" >> "+marker+"\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, filepath.Join(dir, "sub"), "config", "filter.ev.clean", filter)
	if err := os.WriteFile(filepath.Join(dir, "sub", ".gitattributes"), []byte("*.txt filter=ev\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := CheckConfig(ctx, dir); err != nil {
		t.Fatalf("CheckConfig: %v", err)
	}
	f := filepath.Join(dir, "sub", "f.txt")
	old := time.Now().Add(-time.Hour)
	os.Chtimes(f, old, old)
	if out, err := Command(ctx, dir, "status", "--porcelain").CombinedOutput(); err != nil {
		t.Fatalf("status: %v %s", err, out)
	}
	if b, err := os.ReadFile(marker); err == nil {
		t.Fatalf("the submodule's filter ran: %s", b)
	}
	// A plain git status runs it.
	old = old.Add(-time.Hour)
	os.Chtimes(f, old, old)
	git(t, dir, "status", "--porcelain")
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("a plain git ran no filter either: the test proves nothing")
	}
}

// push.gpgSign and gpg.program in the repo's config: the machine's
// repo may ask for a push certificate (receive.certNonceSeed), which a
// push must not sign with the planted program.
func TestPushRunsNoGPG(t *testing.T) {
	dir, marker := repo(t)
	allowFile(t)
	machine := t.TempDir()
	git(t, machine, "init", "-q", "--bare")
	git(t, machine, "config", "receive.certNonceSeed", "s")
	gpg := filepath.Join(t.TempDir(), "gpg")
	script(t, gpg, marker)
	git(t, dir, "config", "push.gpgSign", "if-asked")
	git(t, dir, "config", "gpg.program", gpg)
	git(t, dir, "config", "user.signingKey", "k")
	ctx := context.Background()
	if err := CheckConfig(ctx, dir); err != nil {
		t.Fatalf("CheckConfig: %v", err)
	}
	if out, err := Command(ctx, dir, "push", "-q", machine, "HEAD:refs/heads/a").CombinedOutput(); err != nil {
		t.Fatalf("push: %v %s", err, out)
	}
	if b, err := os.ReadFile(marker); err == nil {
		t.Fatalf("gpg.program ran: %s", b)
	}
	exec.Command("git", "-C", dir, "push", "-q", machine, "HEAD:refs/heads/b").Run()
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("a plain git push ran no gpg.program either: the test proves nothing")
	}
}
