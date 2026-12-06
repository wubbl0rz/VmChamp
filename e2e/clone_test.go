//go:build vmlive

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// git runs git in the project dir as the user would: ssh to the machine
// through its ssh config entry (ssh reads the passwd home's config, not
// $HOME's, so the Include vmchamp put there is not seen).
func (m *machine) git(t testing.TB, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", m.dir}, args...)...)
	cmd.Env = append(append([]string{}, m.env...), "GIT_SSH_COMMAND=ssh -F "+m.sshConf())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, indent(string(out)))
	}
	return strings.TrimSpace(string(out))
}

// cloneStory: a cloned project's machine gets the current branch, its
// /work is not the project dir, pull brings its branches and what is
// not committed (wip) back, git push gives it the host's; rm pulls
// first.
func cloneStory(t *testing.T, backend string, d *plan.Distro, deadline time.Time) {
	m := newMachine(t, machineOpts{backend: backend, distro: d, role: "clone", clone: true})
	m.git(t, "init", "-q")
	os.WriteFile(filepath.Join(m.dir, "README"), []byte("from the host\n"), 0o644)
	m.git(t, "add", "README")
	m.git(t, "commit", "-q", "-m", "host commit")
	hostHead := m.git(t, "rev-parse", "HEAD")
	st := &stepper{t: t, deadline: deadline}
	if !st.step("start", func(t *testing.T) {
		m.start(t, startTimeout)
		copyNow(t, m)
		if out := m.sh(t, "git -C /work rev-parse HEAD"); strings.TrimSpace(out) != hostHead {
			t.Errorf("/work's HEAD %q, want the host's %s", out, hostHead)
		}
		// /work is the machine's own repo, not the project dir.
		m.sh(t, "echo machine > /work/only-in-machine")
		if _, err := os.Stat(filepath.Join(m.dir, "only-in-machine")); err == nil {
			t.Errorf("a file written to /work is in the project dir")
		}
	}) {
		return
	}
	st.step("pull", func(t *testing.T) {
		m.sh(t, `cd /work && git checkout -q -b feat && echo feat > feat.txt && git add feat.txt && git commit -q -m "machine commit" && echo dirty >> README`)
		out := m.must(t, startTimeout, "pull")
		t.Logf("pull:\n%s", indent(out))
		branches := m.git(t, "branch", "--format=%(refname:short)")
		for _, want := range []string{"/main", "/feat", "/wip"} {
			if !strings.Contains(branches, m.name+"-") || !strings.Contains(branches, want) {
				t.Errorf("no branch %s<id>%s after pull:\n%s", m.name+"-", want, indent(branches))
			}
		}
		if head := m.git(t, "rev-parse", "HEAD"); head != hostHead {
			t.Errorf("pull moved the host's HEAD")
		}
		if b, _ := os.ReadFile(filepath.Join(m.dir, "README")); string(b) != "from the host\n" {
			t.Errorf("pull changed the host's files: %q", b)
		}
	})
	st.step("push", func(t *testing.T) {
		m.git(t, "push", "-q", "vmchamp", "HEAD:refs/heads/from-host")
		if out := m.sh(t, "git -C /work branch --list from-host"); !strings.Contains(out, "from-host") {
			t.Errorf("git push vmchamp did not reach the machine: %q", out)
		}
	})
	st.check("selinux", func(t *testing.T) { selinuxCheck(t, m) })
	st.step("rm", func(t *testing.T) {
		m.sh(t, `cd /work && echo late > late.txt && git add late.txt && git commit -q -m late`)
		rmAndCheck(t, m)
		// rm pulled first: the late commit is on the host.
		if out := m.git(t, "log", "--all", "--format=%s"); !strings.Contains(out, "late") {
			t.Errorf("rm did not pull the machine's last commit:\n%s", indent(out))
		}
	})
}
