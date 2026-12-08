package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/skill"
)

// Setup writes the machine skill at every start and links it into the
// home where missing, never in place of what is there.
func TestSetupSkill(t *testing.T) {
	m := newSetupMachine(t)
	home := filepath.Join(m.dir, "home")
	if err := os.Mkdir(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if len(SkillLinks) != 2 || SkillLinks[0] != ".agents/skills/vmchamp-machine" || SkillLinks[1] != ".claude/skills/vmchamp-machine" ||
		SkillDir != "/usr/share/vmchamp/skills/vmchamp-machine" {
		t.Fatalf("places: %q %q", SkillDir, SkillLinks)
	}
	dir := filepath.Join(m.dir, "share", "skills", "vmchamp-machine")
	f := filepath.Join(dir, "SKILL.md")
	agents, claude := filepath.Join(home, SkillLinks[0]), filepath.Join(home, SkillLinks[1])
	check := func() {
		t.Helper()
		if b, err := os.ReadFile(f); err != nil || string(b) != skill.Machine {
			t.Errorf("SKILL.md is not the machine skill: %v", err)
		}
		if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o644 {
			t.Errorf("SKILL.md mode: %v %v", fi, err)
		}
	}
	mc := Machine{User: "vmchamp-nobody", PubKey: "ssh-ed25519 AAAA", Hostname: "p"}
	m.run(mc)
	check()
	for _, l := range []string{agents, claude} {
		if target, err := os.Readlink(l); err != nil || target != dir {
			t.Errorf("%s: %q %v", l, target, err)
		}
		if b, err := os.ReadFile(filepath.Join(l, "SKILL.md")); err != nil || string(b) != skill.Machine {
			t.Errorf("%s does not lead to the skill: %v", l, err)
		}
	}

	// Renewed at every start; a deleted link comes back; the user's
	// own dir stays.
	if err := os.WriteFile(f, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Remove(agents)
	os.Remove(claude)
	if err := os.Mkdir(claude, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claude, "SKILL.md"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.run(mc)
	check()
	if target, err := os.Readlink(agents); err != nil || target != dir {
		t.Errorf("deleted link not made again: %q %v", target, err)
	}
	if b, _ := os.ReadFile(filepath.Join(claude, "SKILL.md")); string(b) != "mine" {
		t.Errorf("the user's dir changed: %q", b)
	}

	// A link the user pointed elsewhere stays, broken too; so does a file.
	os.Remove(agents)
	if err := os.Symlink("/nowhere", agents); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(claude)
	if err := os.WriteFile(claude, []byte("a file"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.run(mc)
	if target, _ := os.Readlink(agents); target != "/nowhere" {
		t.Errorf("the user's link replaced: %q", target)
	}
	if b, _ := os.ReadFile(claude); string(b) != "a file" {
		t.Errorf("the user's file replaced: %q", b)
	}
}

// A link that cannot be made is a warning, not a failed start; nor is
// a home that is not there.
func TestSetupSkillFails(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes anywhere")
	}
	m := newSetupMachine(t)
	home := filepath.Join(m.dir, "home")
	if err := os.Mkdir(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, ".agents"), 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Join(home, ".agents"), 0o755)
	script := strings.Join(skillSetup(), "\n")
	script = strings.ReplaceAll(script, seedAs, "")
	script = strings.ReplaceAll(script, "/usr/share/vmchamp", filepath.Join(m.dir, "share"))
	for _, h := range []string{home, filepath.Join(m.dir, "none"), ""} {
		cmd := exec.Command("sh", "-c", "set -e\nh="+h+"\n"+script+"\necho done")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.HasSuffix(string(out), "done\n") {
			t.Errorf("h=%s: %v %s", h, err, out)
		}
		if h == home && !strings.Contains(string(out), "vmchamp: cannot link "+home+"/.agents/skills/vmchamp-machine") {
			t.Errorf("no warning: %s", out)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ".claude", "skills", "vmchamp-machine")); err != nil {
		t.Errorf("the other link not made: %v", err)
	}
}
