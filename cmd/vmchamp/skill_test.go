package main

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/skill"
)

// vmchamp skill prints the host skill, --machine the machine's, as
// they are; it is a visible command, completed like the others.
func TestSkillCommand(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, c := range []struct {
		args []string
		want string
	}{{[]string{"skill"}, skill.Host}, {[]string{"skill", "--machine"}, skill.Machine}} {
		out, errOut, code := runMain(t, c.args...)
		if code != 0 || out != c.want || errOut != "" {
			t.Errorf("%q: exit %d, stderr %q, stdout the skill: %v", c.args, code, errOut, out == c.want)
		}
	}
	if skill.Host == skill.Machine {
		t.Error("the host and the machine skill are the same")
	}
	if _, errOut, code := runMain(t, "skill", "x"); code != 2 || !strings.Contains(errOut, "want no arguments") {
		t.Errorf("an argument: exit %d %q", code, errOut)
	}
	if out, _, _ := runMain(t, "--help"); !strings.Contains(out, "skill") {
		t.Error("skill not in the overview")
	}
	i := -1
	for j, c := range compCommands() {
		if c.name == "skill" {
			i = j
		}
	}
	if i < 0 || len(compCommands()[i].flags) != 1 || compCommands()[i].flags[0].name != "machine" {
		t.Error("skill not completed with --machine")
	}
}
