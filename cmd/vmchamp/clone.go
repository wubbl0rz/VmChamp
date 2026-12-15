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

// A cloned project has no mount of its directory: its /work is the
// machine's own git repo, kept in its home on the host (cloneWork), so it
// survives a new machine. Commits move only via git over ssh through the
// remote remoteName: the host never runs git in the machine's repo, whose
// hooks and config the machine controls.

// cloneWork is the directory in a home that is a cloned machine's /work.
const cloneWork = "work"

// remoteName is the remote of a cloned project's repo for its machine.
const remoteName = "vmchamp"

func isGitRepo(dir string) bool {
	if dir == "" {
		return false
	}
	out, err := hostgit.Command(context.Background(), dir, "rev-parse", "--is-inside-work-tree").Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// cloned tells whether p's saved settings say it is cloned.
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

// hasClone tells whether home holds a cloned machine's repo.
func hasClone(home string) bool {
	_, err := os.Lstat(filepath.Join(home, cloneWork, ".git"))
	return err == nil
}

// hostGit runs git in p's directory with ssh through conf. The machine may
// have written that repo's hooks and config (it was mounted before clone
// was turned on): hostgit's Command runs none of them, and a repo whose
// config hostgit.CheckConfig refuses gets no git at all. Remotes are
// named by URL (machineURL), never by remoteName, whose settings come from
// the repo config.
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
		return "", ui.Untrusted(fmt.Errorf("git %s: %s", args[0], msg)) // the machine's "remote:" lines
	}
	return strings.TrimSpace(string(out)), nil
}

// gitChecked holds the dirs hostgit.CheckConfig passed in this run.
var gitChecked sync.Map

// machineURL is p's machine's repo for host git; remoteName points there
// too, for the user's "git push vmchamp".
func machineURL(p *project.Project) string { return thisSetup().Alias(p.Name) + ":/work" }

func machineSh(ctx context.Context, p *project.Project, conf, script string) (string, error) {
	cmd := exec.CommandContext(ctx, "ssh", "-F", conf, thisSetup().Alias(p.Name), script)
	// Capped: the machine's output may never end.
	out, stderr := engine.HeadBuffer{Max: 64 << 10}, engine.HeadBuffer{}
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", ui.Untrusted(fmt.Errorf("in %s: %s", p.Name, cmp.Or(strings.TrimSpace(stderr.String()), err.Error())))
	}
	return strings.TrimSpace(out.String()), nil
}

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

func removeRemote(ctx context.Context, p *project.Project) {
	if _, err := hostGit(ctx, p, "", "remote", "get-url", remoteName); err == nil {
		hostGit(ctx, p, "", "remote", "remove", remoteName)
	}
}

// cloneRepo sets up cloned p's remote and, while the machine's repo has no
// branch yet, pushes the current branch and checks it out there.
func cloneRepo(ctx context.Context, t *ui.Task, p *project.Project, conf string) error {
	if !isGitRepo(p.Dir) {
		return fmt.Errorf("%s is no git repo any more: git init there, or turn clone off: vmchamp setup", p.Dir)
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
		// Refused because /work has its own changes: not worth failing
		// start over, the next start tries again.
		if dirty, derr := machineSh(ctx, p, conf, "cd /work && git status --porcelain"); derr != nil || dirty == "" {
			return err
		}
		t.Warn("/work has changes of its own, %s not pushed: commit them there, or git push %s %s", branch, remoteName, branch)
		return nil
	}
	if _, err := machineSh(ctx, p, conf, "cd /work && "+checkoutScript(branch)); err != nil {
		t.Warn("/work has changes of its own: %s was pushed but not checked out (in the machine: git -C /work checkout %s)", branch, branch)
		return nil
	}
	if dirty, _ := hostGit(ctx, p, "", "status", "--porcelain"); dirty != "" {
		t.Warn("changes not committed stay on the host: /work has the last commit of %s", branch)
	}
	return nil
}

// checkoutScript checks out branch in an unborn /work by merging from the
// empty tree, which keeps staged files and refuses to overwrite files
// (git reset --hard deleted them), and only then points HEAD at it.
func checkoutScript(branch string) string {
	ref := shq.Quote("refs/heads/" + branch)
	return `e=$(git hash-object -t tree /dev/null) && git read-tree -m -u "$e" ` + ref + ` && git symbolic-ref HEAD ` + ref
}

// wipMsg and wipWho mark a wipScript snapshot (isSnapshot).
const (
	wipMsg = "vmchamp pull: not committed in /work"
	wipWho = "vmchamp <vmchamp@localhost>"
)

// wipScript commits what is uncommitted in /work (staged, changed and
// untracked, not ignored) onto HEAD as refs/vmchamp/wip, using a private
// index so the repo's stays untouched; prints "wip" if there was any.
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

// pullClone is vmchamp pull, also run by rm before it deletes the home: it
// fetches every branch and the uncommitted work of cloned p's machine into
// the project's repo (pullRepo), booting m if stopped (booted tells the
// caller). what is "" if the home holds no repo yet.
func pullClone(ctx context.Context, t *ui.Task, p *project.Project, m *engine.Machine, home string) (what string, notes []string, booted bool, err error) {
	homeDir, err := p.HomeDir()
	if err != nil || !hasClone(homeDir) {
		return "", nil, false, err
	}
	if m == nil {
		return "", nil, false, errors.New("no machine to pull the commits of /work from (vmchamp start first)")
	}
	t.Phase("pulling /work")
	if m.Halted() {
		return "", nil, false, haltedError(p, m)
	}
	if !m.Running() {
		// As start does before a boot: refuse a machine of a newer vmchamp.
		if err := madeByNewer(p.Name, m); err != nil {
			return "", nil, false, err
		}
		// As start does before a boot.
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
	conf, err := writeSSHConfig(p, home, m, key, agentFor(p, s))
	if err != nil {
		return "", nil, booted, err
	}
	what, notes, err = pullRepo(ctx, p, conf, pullPrefix(p, id))
	return what, notes, booted, err
}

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

// cloneID returns s's CloneID, creating and saving it first if missing.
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

// pullRepo fetches /work's branches as prefix/<branch> and the uncommitted
// work (wipScript) as prefix/wip. Branches the machine rewrote are
// overwritten and ones it dropped are kept, each with a note. Snapshots are
// recognised by commit (isSnapshot), not name; a real branch named wip
// pushes the snapshot to wip-2, -3, ... A branch to change that is
// checked out on the host is an error, raised before fetching.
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
	// Taken: a machine branch or an older non-snapshot branch, also as a
	// directory (wip/x), which git cannot have next to a branch wip.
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

	// Remove stale snapshots first: one may be in the way of a machine
	// branch (wip, now wip/x).
	var notes []string
	for _, name := range stale {
		old := before[name].sha
		if _, err := hostGit(ctx, p, "", "update-ref", "-d", "refs/heads/"+name, old); err != nil {
			return "", nil, err
		}
		if wip == "" {
			// Otherwise silently: the new snapshot is the one to look at.
			notes = append(notes, fmt.Sprintf("%s removed: all of /work is committed now (it was %s)", name, short(old)))
		}
	}
	if len(branches) > 0 || wip != "" {
		// "+" overwrites branches the machine rewrote. Fetch by URL, not
		// the remote, so the user's tracking branches (vmchamp/main) stay
		// untouched; stale ones there could fail the fetch.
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

// pullPrefix is the branch prefix <name>-<id>; not vmchamp/, which is the
// remote's (vmchamp/main).
func pullPrefix(p *project.Project, id string) string {
	return p.Name + "-" + id
}

type prefixBranch struct {
	sha      string
	snapshot bool
}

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

func isSnapshot(author, committer, subject string) bool {
	return author == wipWho && committer == wipWho && subject == wipMsg
}

// notCheckedOut errors on the first of branches checked out in a worktree
// of p's repo: git fetch would refuse to change it, with an unclear message.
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

// notInTheWay errors on the first existing branch (not stale) that clashes
// with a machine branch as a directory (feat vs feat/x), which git fetch
// could not create.
func notInTheWay(before map[string]prefixBranch, stale, branches []string, prefix string) error {
	for _, name := range slices.Sorted(maps.Keys(before)) {
		if slices.Contains(stale, name) {
			continue
		}
		for _, b := range branches {
			if n := prefix + "/" + b; strings.HasPrefix(n, name+"/") || strings.HasPrefix(name, n+"/") {
				return fmt.Errorf("%s, kept from before, is in the way of the machine branch %s, nothing pulled: git branch -D %s · or -m to keep it", name, b, name)
			}
		}
	}
	return nil
}

func isAncestor(ctx context.Context, p *project.Project, old, now string) bool {
	_, err := hostGit(ctx, p, "", "merge-base", "--is-ancestor", old, now)
	return err == nil
}

func short(sha string) string {
	return sha[:min(len(sha), 12)]
}
