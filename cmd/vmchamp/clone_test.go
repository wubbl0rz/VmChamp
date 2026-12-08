package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// cloneFixture is a cloned project and its "machine": a fake ssh on
// PATH runs what it is given here, with /work as the directory work,
// which is set up as plan.Setup sets up a cloned /work. Each test gets
// its own copy of the files, made once (cloneTemplate).
func cloneFixture(t *testing.T) (p *project.Project, work, conf string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+k+"_NAME", "t")
		t.Setenv("GIT_"+k+"_EMAIL", "t@example.com")
	}
	work = filepath.Join(tmp, "machine")
	t.Setenv("PATH", filepath.Join(tmp, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("WORK", work)
	cloneTemplate.once.Do(func() { cloneTemplate.dir = makeCloneTemplate(t) })
	if cloneTemplate.dir == "" {
		t.Fatal("no clone fixture")
	}
	if err := os.CopyFS(tmp, os.DirFS(cloneTemplate.dir)); err != nil {
		t.Fatal(err)
	}
	return &project.Project{Name: "proj", Dir: filepath.Join(tmp, "proj")}, work, filepath.Join(tmp, "conf")
}

// cloneTemplate is cloneFixture's files, made once (git takes long to
// set up), removed after the tests (TestMain).
var cloneTemplate struct {
	once sync.Once
	dir  string
}

// makeCloneTemplate makes cloneFixture's files in a new dir: bin/ssh,
// machine (/work) and proj, the project.
func makeCloneTemplate(t *testing.T) string {
	tmp, err := os.MkdirTemp("", "vmchamp-clone-")
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(tmp, "machine")
	bin := filepath.Join(tmp, "bin")
	os.Mkdir(bin, 0o755)
	// ssh -F conf [-o ...] host command: the command, with /work here (cd
	// /work, git's '/work'; not in wipMsg) and git's helpers as git
	// subcommands.
	os.WriteFile(filepath.Join(bin, "ssh"), []byte(`#!/bin/sh
for a; do cmd=$a; done
cmd=$(printf '%s' "$cmd" | sed -e "s|cd /work|cd $WORK|g" -e "s|'/work'|'$WORK'|g" -e 's/git-upload-pack/git upload-pack/' -e 's/git-receive-pack/git receive-pack/')
cd "$HOME" && exec sh -c "$cmd"
`), 0o755)
	os.Mkdir(work, 0o755)
	// As plan.Setup, without runuser.
	setup := strings.ReplaceAll(strings.Join(plan.CloneRepo(), "\n"), `runuser -u "$u" -- `, "")
	run(t, "", "sh", "-c", strings.ReplaceAll(setup, "/work", shq.Quote(work)))

	dir := filepath.Join(tmp, "proj")
	os.Mkdir(dir, 0o755)
	run(t, dir, "git", "init", "-q", "-b", "trunk")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o644)
	run(t, dir, "git", "add", "a.txt")
	run(t, dir, "git", "commit", "-q", "-m", "a")
	return tmp
}

func run(t *testing.T, dir string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %q: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestCloneRepo(t *testing.T) {
	p, work, conf := cloneFixture(t)
	ctx := context.Background()
	// Not committed on the host: not in the machine.
	os.WriteFile(filepath.Join(p.Dir, "local.txt"), []byte("mine\n"), 0o644)
	var log strings.Builder
	if err := cloneRepo(ctx, ui.NewLineTask("t", time.Now(), io.Discard, &log), p, conf); err != nil {
		t.Fatal(err)
	}
	if got := ui.Plain(log.String()); !strings.Contains(got, "changes not committed stay on the host: /work has the last commit of trunk") {
		t.Errorf("warning:\n%s", got)
	}
	if b, err := os.ReadFile(filepath.Join(work, "a.txt")); err != nil || string(b) != "a\n" {
		t.Fatalf("a.txt in the machine: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(work, "local.txt")); err == nil {
		t.Error("local.txt went into the machine")
	}
	if got := run(t, work, "git", "symbolic-ref", "--short", "HEAD"); got != "trunk" {
		t.Errorf("machine's branch %q, want trunk", got)
	}
	if got := run(t, p.Dir, "git", "remote", "get-url", remoteName); got != "proj.vmchamp:/work" {
		t.Errorf("remote %q", got)
	}

	// The next start pushes nothing: the machine has its own commits.
	os.WriteFile(filepath.Join(work, "b.txt"), []byte("b\n"), 0o644)
	run(t, work, "git", "add", "b.txt")
	run(t, work, "git", "commit", "-q", "-m", "b")
	if err := cloneRepo(ctx, ui.NewTask("t", time.Now()), p, conf); err != nil {
		t.Fatal(err)
	}
	if got := run(t, work, "git", "log", "--format=%s", "-1"); got != "b" {
		t.Errorf("machine's last commit %q, want b", got)
	}

	// A push of the host goes in (updateInstead).
	os.WriteFile(filepath.Join(p.Dir, "a.txt"), []byte("a2\n"), 0o644)
	run(t, p.Dir, "git", "commit", "-q", "-am", "a2")
	run(t, p.Dir, "git", "fetch", "-q", remoteName)
	run(t, p.Dir, "git", "merge", "-q", remoteName+"/trunk")
	run(t, p.Dir, "git", "push", "-q", remoteName, "trunk")
	if b, _ := os.ReadFile(filepath.Join(work, "a.txt")); string(b) != "a2\n" {
		t.Errorf("a.txt in the machine after the push: %q", b)
	}
}

func TestPullRepo(t *testing.T) {
	p, work, conf := cloneFixture(t)
	ctx := context.Background()
	if err := cloneRepo(ctx, ui.NewTask("t", time.Now()), p, conf); err != nil {
		t.Fatal(err)
	}
	const prefix = "proj-0123abcd"
	pull := func(what string, notes ...string) {
		t.Helper()
		got, gotNotes, err := pullRepo(ctx, p, conf, prefix)
		if err != nil {
			t.Fatal(err)
		}
		if got != what {
			t.Errorf("got %q, want %q", got, what)
		}
		if len(gotNotes) != len(notes) {
			t.Fatalf("notes %q, want %d like %q", gotNotes, len(notes), notes)
		}
		for i, n := range notes {
			if !strings.HasPrefix(gotNotes[i], n) {
				t.Errorf("note %q, want it to start with %q", gotNotes[i], n)
			}
		}
	}
	rev := func(ref string) string { t.Helper(); return run(t, p.Dir, "git", "rev-parse", ref) }

	run(t, work, "git", "checkout", "-q", "-b", "feat")
	os.WriteFile(filepath.Join(work, "f.txt"), []byte("f\n"), 0o644)
	run(t, work, "git", "add", "f.txt")
	run(t, work, "git", "commit", "-q", "-m", "f")
	// Not committed: a change, a staged file, an untracked one.
	os.WriteFile(filepath.Join(work, "a.txt"), []byte("changed\n"), 0o644)
	os.WriteFile(filepath.Join(work, "staged.txt"), []byte("s\n"), 0o644)
	run(t, work, "git", "add", "staged.txt")
	os.WriteFile(filepath.Join(work, "new.txt"), []byte("n\n"), 0o644)
	status := run(t, work, "git", "status", "--porcelain")

	pull("/work pulled as branches " + prefix + "/feat, " + prefix + "/trunk, " + prefix + "/wip (not committed)")
	for file, want := range map[string]string{"a.txt": "changed", "staged.txt": "s", "new.txt": "n", "f.txt": "f"} {
		if got := run(t, p.Dir, "git", "show", prefix+"/wip:"+file); got != want {
			t.Errorf("wip's %s: %q, want %q", file, got, want)
		}
	}
	if got := run(t, work, "git", "status", "--porcelain"); got != status {
		t.Errorf("the machine's repo changed:\n%s\nwas:\n%s", got, status)
	}
	if got, want := rev(prefix+"/feat"), run(t, work, "git", "rev-parse", "feat"); got != want {
		t.Errorf("feat is %s, the machine's %s", got, want)
	}

	// A commit on top: the same branch, moved on, no note.
	run(t, work, "git", "commit", "-q", "-m", "staged")
	pull("/work pulled as branches " + prefix + "/feat, " + prefix + "/trunk, " + prefix + "/wip (not committed)")
	if got, want := rev(prefix+"/feat"), run(t, work, "git", "rev-parse", "feat"); got != want {
		t.Errorf("feat is %s after a commit, the machine's %s", got, want)
	}

	// Rewritten: overwritten anyway, with the old commit in the note.
	old := rev(prefix + "/feat")
	run(t, work, "git", "commit", "-q", "--amend", "-m", "staged, amended")
	pull("/work pulled as branches "+prefix+"/feat, "+prefix+"/trunk, "+prefix+"/wip (not committed)",
		prefix+"/feat overwritten: the machine rewrote it, it was "+short(old))
	if got, want := rev(prefix+"/feat"), run(t, work, "git", "rev-parse", "feat"); got != want {
		t.Errorf("feat is %s after the amend, the machine's %s", got, want)
	}

	// All committed and feat gone: wip goes, feat stays.
	feat := rev(prefix + "/feat")
	wip := rev(prefix + "/wip")
	run(t, work, "git", "add", "-A")
	run(t, work, "git", "commit", "-q", "-m", "all")
	run(t, work, "git", "checkout", "-q", "trunk")
	run(t, work, "git", "branch", "-q", "-D", "feat")
	pull("/work pulled as branch "+prefix+"/trunk",
		prefix+"/wip removed: all of /work is committed now (it was "+short(wip)+")",
		prefix+"/feat kept: not a branch of the machine (git branch -D "+prefix+"/feat removes it)")
	if got := rev(prefix + "/feat"); got != feat {
		t.Errorf("the kept feat is %s, was %s", got, feat)
	}
	if out := run(t, p.Dir, "git", "branch", "--list", prefix+"/wip"); out != "" {
		t.Errorf("wip still there: %q", out)
	}
}

// A branch wip of the machine's own keeps the name: what is not
// committed is wip-2.
func TestPullRepoWipBranch(t *testing.T) {
	p, work, conf := cloneFixture(t)
	ctx := context.Background()
	if err := cloneRepo(ctx, ui.NewTask("t", time.Now()), p, conf); err != nil {
		t.Fatal(err)
	}
	run(t, work, "git", "branch", "wip")
	os.WriteFile(filepath.Join(work, "x.txt"), []byte("x\n"), 0o644)
	what, notes, err := pullRepo(ctx, p, conf, "proj-0123abcd")
	if err != nil || len(notes) > 0 ||
		what != "/work pulled as branches proj-0123abcd/trunk, proj-0123abcd/wip, proj-0123abcd/wip-2 (not committed)" {
		t.Fatalf("%q, notes %q, %v", what, notes, err)
	}
	if got := run(t, p.Dir, "git", "show", "proj-0123abcd/wip-2:x.txt"); got != "x" {
		t.Errorf("wip-2's x.txt: %q", got)
	}
}

// A snapshot is known by its commit: a branch wip of the machine's that
// comes or goes does not flip the snapshot's name, nor is it removed or
// overwritten as one.
func TestPullRepoWipNames(t *testing.T) {
	p, work, conf := cloneFixture(t)
	ctx := context.Background()
	if err := cloneRepo(ctx, ui.NewTask("t", time.Now()), p, conf); err != nil {
		t.Fatal(err)
	}
	const pre = "proj-0123abcd/"
	pull := func(what string, notes ...string) {
		t.Helper()
		got, gotNotes, err := pullRepo(ctx, p, conf, "proj-0123abcd")
		if err != nil {
			t.Fatal(err)
		}
		if got != what {
			t.Errorf("got %q, want %q", got, what)
		}
		if len(gotNotes) != len(notes) {
			t.Fatalf("notes %q, want %d like %q", gotNotes, len(notes), notes)
		}
		for i, n := range notes {
			if !strings.HasPrefix(gotNotes[i], n) {
				t.Errorf("note %q, want it to start with %q", gotNotes[i], n)
			}
		}
	}
	rev := func(dir, ref string) string { t.Helper(); return run(t, dir, "git", "rev-parse", ref) }
	gone := func(name string) {
		t.Helper()
		if out := run(t, p.Dir, "git", "branch", "--list", pre+name); out != "" {
			t.Errorf("%s still there: %q", name, out)
		}
	}

	os.WriteFile(filepath.Join(work, "x.txt"), []byte("x\n"), 0o644)
	pull("/work pulled as branches " + pre + "trunk, " + pre + "wip (not committed)")

	// The machine makes a branch wip: it takes the name, quietly.
	run(t, work, "git", "branch", "wip")
	pull("/work pulled as branches " + pre + "trunk, " + pre + "wip, " + pre + "wip-2 (not committed)")
	if got, want := rev(p.Dir, pre+"wip"), rev(work, "wip"); got != want {
		t.Errorf("wip is %s, the machine's %s", got, want)
	}

	// It deletes it: wip is kept as any branch, the snapshot stays wip-2.
	wip := rev(work, "wip")
	run(t, work, "git", "branch", "-q", "-D", "wip")
	pull("/work pulled as branches "+pre+"trunk, "+pre+"wip-2 (not committed)",
		pre+"wip kept: not a branch of the machine")
	if got := rev(p.Dir, pre+"wip"); got != wip {
		t.Errorf("the kept wip is %s, was %s", got, wip)
	}
	if got := run(t, p.Dir, "git", "show", pre+"wip-2:x.txt"); got != "x" {
		t.Errorf("wip-2's x.txt: %q", got)
	}

	// All committed: wip-2 goes, wip is no snapshot and stays.
	run(t, work, "git", "add", "-A")
	run(t, work, "git", "commit", "-q", "-m", "x")
	snap := rev(p.Dir, pre+"wip-2")
	pull("/work pulled as branch "+pre+"trunk",
		pre+"wip-2 removed: all of /work is committed now (it was "+short(snap)+")",
		pre+"wip kept: not a branch of the machine")
	gone("wip-2")
	if got := rev(p.Dir, pre+"wip"); got != wip {
		t.Errorf("the kept wip is %s, was %s", got, wip)
	}

	// A kept branch wip-2 of the machine's is not overwritten either.
	run(t, work, "git", "branch", "wip-2")
	pull("/work pulled as branches "+pre+"trunk, "+pre+"wip-2",
		pre+"wip kept: not a branch of the machine")
	wip2 := rev(work, "wip-2")
	run(t, work, "git", "branch", "-q", "-D", "wip-2")
	os.WriteFile(filepath.Join(work, "y.txt"), []byte("y\n"), 0o644)
	pull("/work pulled as branches "+pre+"trunk, "+pre+"wip-3 (not committed)",
		pre+"wip kept: not a branch of the machine",
		pre+"wip-2 kept: not a branch of the machine")
	if got := rev(p.Dir, pre+"wip-2"); got != wip2 {
		t.Errorf("the kept wip-2 is %s, was %s", got, wip2)
	}

	// Once those are gone the snapshot is wip again: wip-3, stale, goes
	// quietly.
	run(t, p.Dir, "git", "branch", "-q", "-D", pre+"wip", pre+"wip-2")
	pull("/work pulled as branches " + pre + "trunk, " + pre + "wip (not committed)")
	gone("wip-3")
	if got := run(t, p.Dir, "git", "show", pre+"wip:y.txt"); got != "y" {
		t.Errorf("wip's y.txt: %q", got)
	}
}

// A branch wip/... of the machine's takes the name wip too, as a
// directory: the snapshot is wip-2, and one of before under wip goes,
// first, else git could not make wip/....
func TestPullRepoWipDir(t *testing.T) {
	p, work, conf := cloneFixture(t)
	ctx := context.Background()
	if err := cloneRepo(ctx, ui.NewTask("t", time.Now()), p, conf); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(work, "x.txt"), []byte("x\n"), 0o644)
	if _, _, err := pullRepo(ctx, p, conf, "proj-0123abcd"); err != nil {
		t.Fatal(err)
	}
	run(t, work, "git", "branch", "wip/foo")
	what, notes, err := pullRepo(ctx, p, conf, "proj-0123abcd")
	if err != nil || len(notes) > 0 ||
		what != "/work pulled as branches proj-0123abcd/trunk, proj-0123abcd/wip/foo, proj-0123abcd/wip-2 (not committed)" {
		t.Fatalf("%q, notes %q, %v", what, notes, err)
	}
	if got := run(t, p.Dir, "git", "show", "proj-0123abcd/wip-2:x.txt"); got != "x" {
		t.Errorf("wip-2's x.txt: %q", got)
	}
}

// A branch kept from before in the way of one of the machine's (feat,
// now feat/x): an error naming it, before anything is fetched; once it
// is gone, pull works, whatever the remote's tracking branches hold
// (pull leaves them alone).
func TestPullRepoKeptInTheWay(t *testing.T) {
	p, work, conf := cloneFixture(t)
	ctx := context.Background()
	if err := cloneRepo(ctx, ui.NewTask("t", time.Now()), p, conf); err != nil {
		t.Fatal(err)
	}
	run(t, work, "git", "branch", "feat")
	if _, _, err := pullRepo(ctx, p, conf, "proj-0123abcd"); err != nil {
		t.Fatal(err)
	}
	// What git fetch vmchamp of the user's own leaves.
	run(t, p.Dir, "git", "fetch", "-q", remoteName)
	run(t, work, "git", "branch", "-D", "feat")
	run(t, work, "git", "branch", "feat/x")
	_, _, err := pullRepo(ctx, p, conf, "proj-0123abcd")
	if err == nil || !strings.Contains(err.Error(), "proj-0123abcd/feat, kept from before, is in the way of the machine's branch feat/x") {
		t.Fatalf("err %v", err)
	}
	if out := run(t, p.Dir, "git", "branch", "--list", "proj-0123abcd/feat/x"); out != "" {
		t.Errorf("fetched anyway: %q", out)
	}
	run(t, p.Dir, "git", "branch", "-D", "proj-0123abcd/feat")
	what, notes, err := pullRepo(ctx, p, conf, "proj-0123abcd")
	if err != nil || len(notes) > 0 || what != "/work pulled as branches proj-0123abcd/feat/x, proj-0123abcd/trunk" {
		t.Fatalf("%q, notes %q, %v", what, notes, err)
	}
}

// Who and what make a snapshot, both.
func TestIsSnapshot(t *testing.T) {
	if !isSnapshot(wipWho, wipWho, wipMsg) {
		t.Error("a snapshot is none")
	}
	for _, c := range [][3]string{
		{"t <t@example.com>", wipWho, wipMsg},
		{wipWho, "t <t@example.com>", wipMsg},
		{wipWho, wipWho, "wip"},
	} {
		if isSnapshot(c[0], c[1], c[2]) {
			t.Errorf("%q is a snapshot", c)
		}
	}
}

// A branch pull would change that is checked out in a worktree: an
// error naming it, before anything is fetched.
func TestPullRepoCheckedOut(t *testing.T) {
	p, work, conf := cloneFixture(t)
	ctx := context.Background()
	if err := cloneRepo(ctx, ui.NewTask("t", time.Now()), p, conf); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pullRepo(ctx, p, conf, "proj-0123abcd"); err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(t.TempDir(), "tree")
	run(t, p.Dir, "git", "worktree", "add", "-q", tree, "proj-0123abcd/trunk")
	run(t, work, "git", "branch", "feat")
	_, _, err := pullRepo(ctx, p, conf, "proj-0123abcd")
	if err == nil || !strings.Contains(err.Error(), "proj-0123abcd/trunk is checked out in "+tree) ||
		!strings.Contains(err.Error(), "switch to another branch") {
		t.Fatalf("err %v", err)
	}
	if out := run(t, p.Dir, "git", "branch", "--list", "proj-0123abcd/feat"); out != "" {
		t.Errorf("fetched anyway: %q", out)
	}
	// Checked out in the main worktree, too.
	run(t, p.Dir, "git", "worktree", "remove", tree)
	run(t, p.Dir, "git", "switch", "-q", "proj-0123abcd/trunk")
	if _, _, err := pullRepo(ctx, p, conf, "proj-0123abcd"); err == nil || !strings.Contains(err.Error(), "proj-0123abcd/trunk is checked out in "+p.Dir) {
		t.Fatalf("err %v", err)
	}
}

// An empty /work: nothing fetched, no branch made.
func TestPullRepoEmpty(t *testing.T) {
	p, _, conf := cloneFixture(t)
	what, notes, err := pullRepo(context.Background(), p, conf, "proj-0123abcd")
	if err != nil || len(notes) > 0 || what != "nothing in /work to pull" {
		t.Fatalf("%q, notes %q, %v", what, notes, err)
	}
	if out := run(t, p.Dir, "git", "for-each-ref", "refs/heads/proj-0123abcd/"); out != "" {
		t.Errorf("branches: %q", out)
	}
}

// Staged in /work before the first push (a first start with no commit
// on the host): the checkout keeps it (git reset --hard deleted it).
func TestCloneRepoKeepsStaged(t *testing.T) {
	p, work, conf := cloneFixture(t)
	os.WriteFile(filepath.Join(work, "new.txt"), []byte("staged\n"), 0o644)
	run(t, work, "git", "add", "new.txt")
	if err := cloneRepo(context.Background(), ui.NewTask("t", time.Now()), p, conf); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(work, "new.txt")); err != nil || string(b) != "staged\n" {
		t.Errorf("new.txt: %q, %v", b, err)
	}
	if got := run(t, work, "git", "diff", "--cached", "--name-only", "HEAD"); got != "new.txt" {
		t.Errorf("staged: %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(work, "a.txt")); string(b) != "a\n" {
		t.Errorf("a.txt: %q", b)
	}
	if got := run(t, work, "git", "symbolic-ref", "--short", "HEAD"); got != "trunk" {
		t.Errorf("machine's branch %q, want trunk", got)
	}
}

// A file of /work in the way of the checkout: it stays as it is, and so
// does HEAD; start goes on, the branch is pushed.
func TestCloneRepoInTheWay(t *testing.T) {
	p, work, conf := cloneFixture(t)
	head := run(t, work, "git", "symbolic-ref", "HEAD")
	os.WriteFile(filepath.Join(work, "a.txt"), []byte("mine\n"), 0o644)
	if err := cloneRepo(context.Background(), ui.NewTask("t", time.Now()), p, conf); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(work, "a.txt")); string(b) != "mine\n" {
		t.Errorf("a.txt overwritten: %q", b)
	}
	if got := run(t, work, "git", "symbolic-ref", "HEAD"); got != head {
		t.Errorf("HEAD %q, was %q", got, head)
	}
	if got := run(t, work, "git", "for-each-ref", "--format=%(refname)", "refs/heads"); got != "refs/heads/trunk" {
		t.Errorf("machine's branches %q", got)
	}
}

// The machine's unborn branch named as the host's, and staged changes in
// /work: the push is refused (updateInstead), which does not stop start.
func TestCloneRepoSameBranchStaged(t *testing.T) {
	p, work, conf := cloneFixture(t)
	run(t, work, "git", "symbolic-ref", "HEAD", "refs/heads/trunk")
	os.WriteFile(filepath.Join(work, "new.txt"), []byte("staged\n"), 0o644)
	run(t, work, "git", "add", "new.txt")
	for range 2 {
		if err := cloneRepo(context.Background(), ui.NewTask("t", time.Now()), p, conf); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(work, "new.txt")); err != nil || string(b) != "staged\n" {
		t.Errorf("new.txt: %q, %v", b, err)
	}
}

// A project with no commit yet: start pushes nothing and says so.
func TestCloneRepoNoCommit(t *testing.T) {
	p, work, conf := cloneFixture(t)
	run(t, "", "rm", "-rf", filepath.Join(p.Dir, ".git"))
	run(t, p.Dir, "git", "init", "-q")
	if err := cloneRepo(context.Background(), ui.NewTask("t", time.Now()), p, conf); err != nil {
		t.Fatal(err)
	}
	if got := run(t, work, "git", "for-each-ref"); got != "" {
		t.Errorf("machine's refs: %q", got)
	}
}

// rm --all and --leftovers keep a home with a cloned repo, unless force.
func TestKeepClones(t *testing.T) {
	iso, plain := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(iso, cloneWork, ".git"), 0o755)
	ls := []check.Leftover{
		{Item: check.Item{Label: "iso"}, Paths: []string{"/settings/iso", iso}},
		{Item: check.Item{Label: "plain"}, Paths: []string{plain}},
	}
	rest, kept := keepClones(ls, false)
	if len(rest) != 1 || rest[0].Label != "plain" || len(kept) != 1 || kept[0] != "iso" {
		t.Errorf("rest %v, kept %q", rest, kept)
	}
	if rest, kept = keepClones(ls, true); len(rest) != 2 || len(kept) != 0 {
		t.Errorf("force: rest %v, kept %q", rest, kept)
	}
}

// rm --all without the host's engine keeps the projects on the container
// backend: their containers may be there.
func TestKeepContainers(t *testing.T) {
	dir := t.TempDir()
	dock, vm := filepath.Join(dir, "d-12345678.toml"), filepath.Join(dir, "v-12345678.toml")
	os.WriteFile(dock, []byte("backend = \"container\"\ncpus = 1\nmemory = 512\n"), 0o644)
	os.WriteFile(vm, []byte("backend = \"vm\"\ncpus = 1\nmemory = 512\n"), 0o644)
	ls := []check.Leftover{
		{Item: check.Item{Label: "d"}, Paths: []string{"/homes/d-12345678", dock}},
		{Item: check.Item{Label: "v"}, Paths: []string{"/homes/v-12345678", vm}},
		{Item: check.Item{Label: "gone"}, Paths: []string{"/homes/gone-12345678"}},
	}
	rest, kept := keepContainers(ls)
	if len(rest) != 2 || rest[0].Label != "v" || rest[1].Label != "gone" || len(kept) != 1 || kept[0] != "d (container backend)" {
		t.Errorf("rest %v, kept %q", rest, kept)
	}
	// ls warns about the engine only then.
	if !anyDockerSettings(dir) {
		t.Error("docker settings not found")
	}
	os.Remove(dock)
	if anyDockerSettings(dir) || anyDockerSettings(filepath.Join(dir, "missing")) {
		t.Error("docker settings found where there are none")
	}
}
