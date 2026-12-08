//go:build vmlive

package e2e

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/skill"
)

// TestSkill is the machine skill on each backend (Debian): after start
// it is at plan.SkillDir, the machine's own, and both links in the home
// lead to it; a real ~/.claude/skills/vmchamp-machine of the user's stays as it
// is at the next start, and a deleted ~/.agents link comes back.
func TestSkill(t *testing.T) {
	for _, b := range []string{"vm", "docker", "podman"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if b != "vm" {
				if why := engineReady(b); why != "" {
					t.Skipf("%s: %s", b, why)
				}
			}
			t.Parallel() // the backends at once
			skillStory(t, b, plan.Debian)
		})
	}
}

func skillStory(t *testing.T, b string, d *plan.Distro) {
	m := newMachine(t, machineOpts{backend: b, distro: d, role: "sk"})
	t0 := time.Now()
	m.start(t, buildTimeout)
	t.Logf("%s: first start %v", b, time.Since(t0).Round(100*time.Millisecond))
	f := plan.SkillDir + "/SKILL.md"
	sum := fmt.Sprintf("%x  -\n", sha256.Sum256([]byte(skill.Machine)))
	if got := m.sh(t, "sha256sum < "+f); got != sum {
		t.Errorf("%s is not the machine skill: %q, want %q", f, got, sum)
	}
	if got := m.sh(t, "stat -c '%U %a' "+f); strings.TrimSpace(got) != "root 644" {
		t.Errorf("%s: %s", f, got)
	}
	u := project.DefaultUser // the machine user: e2e sets no user= in vmchamp's config
	for _, l := range plan.SkillLinks {
		if got := m.sh(t, "readlink ~/"+l+"; stat -c %U ~/"+l+"; cmp ~/"+l+"/SKILL.md "+f+" && echo same"); got != plan.SkillDir+"\n"+u+"\nsame\n" {
			t.Errorf("~/%s:\n%s", l, indent(got))
		}
	}
	if got := m.sh(t, "stat -c %U ~/.agents ~/.agents/skills ~/.claude ~/.claude/skills"); got != strings.Repeat(u+"\n", 4) {
		t.Errorf("parent dirs not the user's:\n%s", indent(got))
	}

	// The user's own dir in place of the Claude link; the other link gone.
	m.sh(t, "rm ~/.claude/skills/vmchamp-machine ~/.agents/skills/vmchamp-machine && mkdir ~/.claude/skills/vmchamp-machine && echo mine > ~/.claude/skills/vmchamp-machine/SKILL.md")
	m.must(t, cmdTimeout, "stop")
	t0 = time.Now()
	m.start(t, startTimeout)
	t.Logf("%s: second start %v", b, time.Since(t0).Round(100*time.Millisecond))
	if got := m.sh(t, "test -d ~/.claude/skills/vmchamp-machine && test ! -L ~/.claude/skills/vmchamp-machine && cat ~/.claude/skills/vmchamp-machine/SKILL.md"); got != "mine\n" {
		t.Errorf("the user's ~/.claude/skills/vmchamp-machine changed:\n%s", indent(got))
	}
	if got := m.sh(t, "readlink ~/.agents/skills/vmchamp-machine"); got != plan.SkillDir+"\n" {
		t.Errorf("~/.agents/skills/vmchamp-machine not made again: %q", got)
	}
}
