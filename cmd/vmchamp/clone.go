package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/hostgit"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// A cloned project (settings' Clone) has no mount of its directory:
// its /work is a git repo of the machine's own, kept in its home on the
// host (cloneWork), so it survives a new machine and goes with the
// home. Commits go in and out with git over ssh only, through the remote
// remoteName of the project's repo: the host never runs git in the
// machine's repo, whose hooks and config the machine writes.

// cloneWork is the directory in a home that is /work of a cloned
// machine.
const cloneWork = "work"

// remoteName is the remote of a cloned project's repo for its machine.
const remoteName = "vmchamp"

// isGitRepo tells whether dir is in a git work tree.
func isGitRepo(dir string) bool {
	if dir == "" {
		return false
	}
	out, err := hostgit.Command(context.Background(), dir, "rev-parse", "--is-inside-work-tree").Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// cloned tells whether p is cloned, as its saved settings say.
func cloned(p *project.Project) bool {
	if p.Dir == "" {
		return false
	}
	path, err := p.SettingsFile()
	if err != nil {
		return false
	}
	s, err := settings.Load(path)
	return err == nil && s != nil && s.Clone
}

// hasClone tells whether the home dir holds a cloned machine's
// repo.
func hasClone(home string) bool {
	_, err := os.Lstat(filepath.Join(home, cloneWork, ".git"))
	return err == nil
}

// hostGit runs git in p's directory, with ssh through conf (vmchamp's
// entry: no Include in ~/.ssh/config needed), and returns its output.
// The machine may have written that repo's hooks and config (it was
// mounted before clone was turned on): hostgit's Command runs none of
// them, and a repo whose config hostgit.CheckConfig refuses gets no git
// at all. A remote is named by its URL (machineURL), never by
// remoteName, whose settings are the repo config's.
func hostGit(ctx context.Context, p *project.Project, conf string, args ...string) (string, error) {
	if _, ok := gitChecked.Load(p.Dir); !ok {
		if err := hostgit.CheckConfig(ctx, p.Dir); err != nil {
			return "", err
		}
		gitChecked.Store(p.Dir, true)
	}
	cmd := hostgit.Command(ctx, p.Dir, args...)
	if conf != "" {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh -F "+shq.Quote(conf))
	}
	var stderr engine.HeadBuffer // with the machine's "remote:" lines
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return strings.TrimSpace(string(out)), nil
}

// gitChecked holds the dirs hostgit.CheckConfig passed in this run.
var gitChecked sync.Map

// machineURL is the URL of p's machine's repo, for host git: the remote
// remoteName points there too, for the user's git push vmchamp.
func machineURL(p *project.Project) string { return runcfg.Alias(p.Name) + ":/work" }

// machineSh runs the shell command script in p's machine over ssh, as
// its user, and returns its output.
func machineSh(ctx context.Context, p *project.Project, conf, script string) (string, error) {
	cmd := exec.CommandContext(ctx, "ssh", "-F", conf, runcfg.Alias(p.Name), script)
	// The machine's output: kept in part, it may not end.
	out, stderr := engine.HeadBuffer{Max: 64 << 10}, engine.HeadBuffer{}
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("in %s: %s", p.Name, cmp.Or(strings.TrimSpace(stderr.String()), err.Error()))
	}
	return strings.TrimSpace(out.String()), nil
}

// ensureRemote points p's remote remoteName at its machine's /work.
func ensureRemote(ctx context.Context, p *project.Project) error {
	url := machineURL(p)
	got, err := hostGit(ctx, p, "", "remote", "get-url", remoteName)
	switch {
	case err != nil:
		_, err = hostGit(ctx, p, "", "remote", "add", remoteName, url)
	case got != url:
		_, err = hostGit(ctx, p, "", "remote", "set-url", remoteName, url)
	}
	return err
}

// removeRemote removes p's remote remoteName, if it has one (rm).
func removeRemote(ctx context.Context, p *project.Project) {
	if _, err := hostGit(ctx, p, "", "remote", "get-url", remoteName); err == nil {
		hostGit(ctx, p, "", "remote", "remove", remoteName)
	}
}

// cloneRepo sets up the remote of cloned p and, while its machine's
// repo has no branch yet, pushes the current branch there and checks it
// out: the machine starts with the project's last commit.
func cloneRepo(ctx context.Context, t *ui.Task, p *project.Project, conf string) error {
	if !isGitRepo(p.Dir) {
		return fmt.Errorf("%s is no git repo any more: git init there, or turn clone off (vmchamp setup)", p.Dir)
	}
	if err := ensureRemote(ctx, p); err != nil {
		return err
	}
	heads, err := hostGit(ctx, p, conf, "ls-remote", "--heads", machineURL(p))
	if err != nil || heads != "" {
		return err
	}
	branch, err := hostGit(ctx, p, "", "symbolic-ref", "--short", "HEAD")
	if err != nil {
		t.Warn("%s: no branch checked out on the host, nothing pushed: git push %s <branch>", p.Name, remoteName)
		return nil
	}
	if _, err := hostGit(ctx, p, "", "rev-parse", "--verify", "-q", "HEAD"); err != nil {
		t.Warn("%s has no commit yet, /work is empty: once there is one, the next vmchamp start pushes %s", p.Dir, branch)
		return nil
	}
	t.Phase("pushing %s", branch)
	if _, err := hostGit(ctx, p, conf, "push", "-q", machineURL(p), "HEAD:refs/heads/"+branch); err != nil {
		// Refused because /work has changes of its own (updateInstead,
		// the branch named as the machine's unborn one): no reason to
		// stop start, and the next one tries again.
		if dirty, derr := machineSh(ctx, p, conf, "cd /work && git status --porcelain"); derr != nil || dirty == "" {
			return err
		}
		t.Warn("/work has changes of its own, %s not pushed: commit them there, or git push %s %s", branch, remoteName, branch)
		return nil
	}
	if _, err := machineSh(ctx, p, conf, "cd /work && "+checkoutScript(branch)); err != nil {
		t.Warn("/work has changes of its own: %s was pushed but not checked out (git -C /work checkout %s)", branch, branch)
		return nil
	}
	if dirty, _ := hostGit(ctx, p, "", "status", "--porcelain"); dirty != "" {
		t.Warn("changes not committed stay on the host: /work has the last commit of %s", branch)
	}
	return nil
}

// checkoutScript, in /work, checks out branch where no branch was yet:
// a merge from the empty tree, which keeps what is staged there and
// refuses to overwrite files (git reset --hard deleted them), and only
// then points HEAD at it.
func checkoutScript(branch string) string {
	ref := shq.Quote("refs/heads/" + branch)
	return `e=$(git hash-object -t tree /dev/null) && git read-tree -m -u "$e" ` + ref + ` && git symbolic-ref HEAD ` + ref
}

// wipMsg and wipWho are the message and the author and committer of
// a snapshot wipScript makes: what tells a snapshot from a commit of
// the machine's (isSnapshot).
const (
	wipMsg = "vmchamp pull: not committed in /work"
	wipWho = "vmchamp <vmchamp@localhost>"
)

// wipScript runs in the machine's /work: what is not committed there
// (staged, changed and untracked files, not ignored ones) as a commit on
// HEAD under refs/vmchamp/wip, for the fetch; it prints "wip" if there
// is any. Through an index of its own: the repo's stays as it is.
const wipScript = `set -e; cd /work
i=$(mktemp); trap 'rm -f "$i"' EXIT
cp .git/index "$i" 2>/dev/null || rm -f "$i"
GIT_INDEX_FILE=$i git add -A
tree=$(GIT_INDEX_FILE=$i git write-tree)
head=$(git rev-parse -q --verify HEAD || true)
if [ -n "$head" ]; then base=$(git rev-parse "$head^{tree}"); else base=$(git hash-object -t tree /dev/null); fi
if [ "$tree" = "$base" ]; then exit 0; fi
c=$(echo "` + wipMsg + `" | GIT_AUTHOR_NAME=vmchamp GIT_AUTHOR_EMAIL=vmchamp@localhost \
  GIT_COMMITTER_NAME=vmchamp GIT_COMMITTER_EMAIL=vmchamp@localhost git commit-tree "$tree" ${head:+-p "$head"})
git update-ref refs/vmchamp/wip "$c"
echo wip`

// pullClone is vmchamp pull, and rm before it deletes the home: it
// fetches every branch of cloned p's machine, and what is not committed
// there as wip, into branches of the project's repo (pullRepo), booting
// m for it if it is stopped (booted: the caller may stop it again). It
// says what it pulled, "" if the home holds no repo of the machine yet,
// and notes on what it overwrote or kept.
func pullClone(ctx context.Context, t *ui.Task, p *project.Project, m *engine.Machine, home string) (what string, notes []string, booted bool, err error) {
	homeDir, err := p.HomeDir()
	if err != nil || !hasClone(homeDir) {
		return "", nil, false, err
	}
	if m == nil {
		return "", nil, false, errors.New("no machine to pull the commits of /work from (vmchamp start first)")
	}
	t.Phase("pulling /work")
	if !m.Running() {
		// As start before a boot: not one of a newer vmchamp.
		if err := madeByNewer(p.Name, m); err != nil {
			return "", nil, false, err
		}
		// As start before a boot: netd reads the rules again.
		if err := checkPlace(ctx, p); err != nil {
			return "", nil, false, err
		}
		mb := engine.BackendOf(m)
		if err := mb.Boot(ctx, t.Log(), m); err != nil {
			return "", nil, false, fmt.Errorf("starting it to pull /work: %w", err)
		}
		booted = true
		if m, err = mb.VM(ctx, t.Log(), p.VM()); err != nil || m == nil {
			return "", nil, booted, fmt.Errorf("starting it to pull /work: %v", cmp.Or(err, errors.New("machine gone")))
		}
	}
	if !m.HasSSH() {
		return "", nil, booted, errors.New("it has no ssh port to pull /work through")
	}
	if err := engine.WaitSSH(ctx, m, 60*time.Second); err != nil {
		return "", nil, booted, err
	}
	key, _, err := runcfg.EnsureKey(home)
	if err != nil {
		return "", nil, booted, err
	}
	s, err := loadSettings(p)
	if err != nil {
		return "", nil, booted, err
	}
	id, err := cloneID(p, s)
	if err != nil {
		return "", nil, booted, err
	}
	conf, err := writeSSHConfig(p, home, m, key, s.SSHAgent)
	if err != nil {
		return "", nil, booted, err
	}
	what, notes, err = pullRepo(ctx, p, conf, pullPrefix(p, id))
	return what, notes, booted, err
}

// loadSettings is the saved settings of p, an error if there are none.
func loadSettings(p *project.Project) (*settings.Settings, error) {
	path, err := p.SettingsFile()
	if err != nil {
		return nil, err
	}
	s, err := settings.Load(path)
	if err == nil && s == nil {
		err = fmt.Errorf("%s has no settings (vmchamp setup)", p.Name)
	}
	return s, err
}

// cloneID is s's CloneID, which it first makes and saves if s has none.
func cloneID(p *project.Project, s *settings.Settings) (string, error) {
	if s.CloneID != "" {
		return s.CloneID, nil
	}
	path, err := p.SettingsFile()
	if err != nil {
		return "", err
	}
	s.CloneID = settings.NewCloneID()
	return s.CloneID, s.Save(path, p.Dir)
}

// pullRepo is pullClone once p's machine answers ssh through conf: it
// fetches the branches of /work there as branches prefix/<branch>, and
// what is not committed (wipScript) as prefix/wip, and says which. Each
// pull updates the same branches: one the machine rewrote is overwritten
// anyway, one it no longer has stays, and each such is a note. A
// snapshot is known by its commit (isSnapshot), not its name: one not
// under this pull's name goes, with a note if nothing is left not
// committed. A branch wip of the machine's, or one of the host's that
// is no snapshot, keeps the name: the snapshot is then wip-2, -3, ...
// A branch it would change that is checked out on the host is an
// error, before anything is fetched.
func pullRepo(ctx context.Context, p *project.Project, conf, prefix string) (string, []string, error) {
	if err := ensureRemote(ctx, p); err != nil {
		return "", nil, err
	}
	wip, err := machineSh(ctx, p, conf, wipScript)
	if err != nil {
		return "", nil, err
	}
	heads, err := hostGit(ctx, p, conf, "ls-remote", "--heads", machineURL(p))
	if err != nil {
		return "", nil, err
	}
	var branches []string
	for _, line := range strings.Split(heads, "\n") {
		if _, ref, ok := strings.Cut(line, "\t"); ok {
			branches = append(branches, strings.TrimPrefix(strings.TrimSpace(ref), "refs/heads/"))
		}
	}
	before, err := prefixBranches(ctx, p, prefix)
	if err != nil {
		return "", nil, err
	}
	// Taken: a branch of the machine's, or one of before that is no
	// snapshot; as a directory too (wip/x), which git cannot have
	// beside a branch wip.
	taken := func(name string) bool {
		b, ok := before[prefix+"/"+name]
		if slices.Contains(branches, name) || ok && !b.snapshot {
			return true
		}
		for _, br := range branches {
			if strings.HasPrefix(br, name+"/") {
				return true
			}
		}
		for br := range before {
			if strings.HasPrefix(br, prefix+"/"+name+"/") {
				return true
			}
		}
		return false
	}
	wipName := "wip"
	for i := 2; taken(wipName); i++ {
		wipName = fmt.Sprintf("wip-%d", i)
	}
	wipRef := prefix + "/" + wipName

	// What changes: the machine's branches, the snapshot, and the
	// snapshots of before that are neither (stale).
	var stale []string
	for _, name := range slices.Sorted(maps.Keys(before)) {
		b := strings.TrimPrefix(name, prefix+"/")
		if before[name].snapshot && !(wip != "" && name == wipRef) && !slices.Contains(branches, b) {
			stale = append(stale, name)
		}
	}
	changed := slices.Clone(stale)
	for _, b := range branches {
		changed = append(changed, prefix+"/"+b)
	}
	if wip != "" {
		changed = append(changed, wipRef)
	}
	if err := notCheckedOut(ctx, p, changed); err != nil {
		return "", nil, err
	}
	if err := notInTheWay(before, stale, branches, prefix); err != nil {
		return "", nil, err
	}

	// Stale snapshots go first: one may be in the way of a branch of
	// the machine's (wip, now wip/x).
	var notes []string
	for _, name := range stale {
		old := before[name].sha
		if _, err := hostGit(ctx, p, "", "update-ref", "-d", "refs/heads/"+name, old); err != nil {
			return "", nil, err
		}
		if wip == "" {
			// Else quietly: the new snapshot is the one to look at.
			notes = append(notes, fmt.Sprintf("%s removed: all of /work is committed now (it was %s)", name, short(old)))
		}
	}
	if len(branches) > 0 || wip != "" {
		// +: a branch the machine rewrote is overwritten (a note below).
		// By URL, not the remote: its tracking branches (vmchamp/main)
		// stay as they are, those of the user's git fetch (old ones
		// there could fail the fetch: vmchamp/feat, now feat/x).
		specs := []string{"+refs/heads/*:refs/heads/" + prefix + "/*"}
		if wip != "" {
			specs = append(specs, "+refs/vmchamp/wip:refs/heads/"+wipRef)
		}
		if _, err := hostGit(ctx, p, conf, append([]string{"fetch", "-q", "--no-tags", machineURL(p)}, specs...)...); err != nil {
			return "", nil, err
		}
	}
	after, err := prefixBranches(ctx, p, prefix)
	if err != nil {
		return "", nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(before)) {
		old, now := before[name].sha, after[name].sha
		switch {
		case before[name].snapshot || now == "":
			// A snapshot: a new one each time, or gone.
		case !slices.Contains(branches, strings.TrimPrefix(name, prefix+"/")):
			notes = append(notes, fmt.Sprintf("%s kept: not a branch of the machine (git branch -D %s removes it)", name, name))
		case now != old && !isAncestor(ctx, p, old, now):
			notes = append(notes, fmt.Sprintf("%s overwritten: the machine rewrote it, it was %s (git branch %s-old %s gets that back)", name, short(old), name, short(old)))
		}
	}

	if len(branches) == 0 && wip == "" {
		return "nothing in /work to pull", notes, nil
	}
	var names []string
	for _, b := range slices.Sorted(slices.Values(branches)) {
		names = append(names, prefix+"/"+b)
	}
	if wip != "" {
		names = append(names, wipRef+" (not committed)")
	}
	word := "branches"
	if len(names) == 1 {
		word = "branch"
	}
	return "/work pulled as " + word + " " + strings.Join(names, ", "), notes, nil
}

// pullPrefix is the branch prefix of p's machine's repo with CloneID
// id: <name>-<id>/<branch>. Not vmchamp/: that is the remote's
// (vmchamp/main).
func pullPrefix(p *project.Project, id string) string {
	return p.Name + "-" + id
}

// prefixBranch is a branch of prefixBranches: its commit, and whether
// that is a snapshot of wipScript's.
type prefixBranch struct {
	sha      string
	snapshot bool
}

// prefixBranches maps each branch prefix/... of p's repo to its commit.
func prefixBranches(ctx context.Context, p *project.Project, prefix string) (map[string]prefixBranch, error) {
	out, err := hostGit(ctx, p, "", "for-each-ref",
		"--format=%(refname)%00%(objectname)%00%(authorname) %(authoremail)%00%(committername) %(committeremail)%00%(contents:subject)",
		"refs/heads/"+prefix+"/")
	if err != nil {
		return nil, err
	}
	refs := map[string]prefixBranch{}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Split(line, "\x00"); len(f) == 5 {
			refs[strings.TrimPrefix(f[0], "refs/heads/")] = prefixBranch{f[1], isSnapshot(f[2], f[3], f[4])}
		}
	}
	return refs, nil
}

// isSnapshot tells whether a commit by author, committed by committer,
// with subject, is a snapshot of wipScript's.
func isSnapshot(author, committer, subject string) bool {
	return author == wipWho && committer == wipWho && subject == wipMsg
}

// notCheckedOut is an error naming the first of branches that is
// checked out in a worktree of p's repo: git fetch would refuse to
// change it, unclearly.
func notCheckedOut(ctx context.Context, p *project.Project, branches []string) error {
	out, err := hostGit(ctx, p, "", "worktree", "list", "--porcelain")
	if err != nil {
		return err
	}
	var dir string
	for _, line := range strings.Split(out, "\n") {
		if d, ok := strings.CutPrefix(line, "worktree "); ok {
			dir = d
		}
		if name, ok := strings.CutPrefix(line, "branch refs/heads/"); ok && slices.Contains(branches, name) {
			return fmt.Errorf("%s is checked out in %s, and pull would change it: switch to another branch there first (git switch), nothing pulled", name, dir)
		}
	}
	return nil
}

// notInTheWay is an error naming the first branch of before (not one
// of stale, which go) in the way of a machine's branch of branches, as
// prefix/<branch>: one is the other's directory (feat, now feat/x),
// and git fetch could not make it.
func notInTheWay(before map[string]prefixBranch, stale, branches []string, prefix string) error {
	for _, name := range slices.Sorted(maps.Keys(before)) {
		if slices.Contains(stale, name) {
			continue
		}
		for _, b := range branches {
			if n := prefix + "/" + b; strings.HasPrefix(n, name+"/") || strings.HasPrefix(name, n+"/") {
				return fmt.Errorf("%s, kept from before, is in the way of the machine's branch %s: git branch -D (or -m) it first, nothing pulled", name, b)
			}
		}
	}
	return nil
}

// isAncestor tells whether commit old is in the history of now.
func isAncestor(ctx context.Context, p *project.Project, old, now string) bool {
	_, err := hostGit(ctx, p, "", "merge-base", "--is-ancestor", old, now)
	return err == nil
}

// short is the abbreviation of commit sha that git log shows.
func short(sha string) string {
	return sha[:min(len(sha), 12)]
}
