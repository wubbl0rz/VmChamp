package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// The names of vmchamp internal: the commands that had them top level
// before, the desktop proof of concept, and none other.
var internalNames = []string{"bridge", "ssh-stdio", "netd", "vsockd", "confine", "consoled", "tap",
	"container-boot", "container-limits", "guest", "reclaimd", "complete", "fork-receive", "desktop"}

func TestInternalCommands(t *testing.T) {
	cmds := internalCommands()
	if len(cmds) != len(internalNames) {
		t.Errorf("%d internal commands, want %d", len(cmds), len(internalNames))
	}
	for _, n := range internalNames {
		if cmds[n] == nil {
			t.Errorf("no internal %s", n)
		}
	}
}

// vmchamp internal NAME runs NAME; alone or with another name it says
// it is vmchamp's own and exits 2.
func TestInternalDispatch(t *testing.T) {
	// guest without a tool: its own usage error, under its new name.
	_, stderr, code := runMain(t, "internal", "guest")
	if code != 2 || !strings.Contains(stderr, "error: want a tool") {
		t.Errorf("internal guest: exit %d, %q", code, stderr)
	}
	// complete with an unknown command: nothing, exit 0.
	if out, stderr, code := runMain(t, "internal", "complete", "nope"); code != 0 || out != "" || stderr != "" {
		t.Errorf("internal complete nope: exit %d, %q %q", code, out, stderr)
	}
	for _, args := range [][]string{{"internal"}, {"internal", "nope"}, {"internal", "--help"}, {"internal", "apparmor-profile"}} {
		out, stderr, code := runMain(t, args...)
		if code != 2 || out != "" || stderr != "vmchamp internal: for vmchamp's own use\n" {
			t.Errorf("%q: exit %d, %q %q", args, code, out, stderr)
		}
	}
}

// Commands for vmchamp's own use (internal and its commands) or for
// programs (unattended): not among the overview's commands (named only
// in a sentence, overview times; -1: not looked at), in no completion
// (script: looked for in the shells' scripts, which call only vmchamp
// internal complete); a help page only where page.
func TestHiddenCommands(t *testing.T) {
	var ov bytes.Buffer
	overview(&ov)
	// The scripts name the test's binary, whose path (TMPDIR) may hold
	// any word.
	defer func(e string) { compExe = e }(compExe)
	compExe = "vmchamp"
	scripts := map[string]string{}
	for sh, gen := range compShells {
		var b bytes.Buffer
		if err := gen(&b, compCommands()); err != nil {
			t.Fatal(err)
		}
		scripts[sh] = strings.ReplaceAll(b.String(), "internal complete", "")
	}
	type hidden struct {
		name     string
		page     bool
		overview int
		script   bool
	}
	cases := []hidden{{"internal", false, 0, true}, {"unattended", true, 1, true}, {"fork", true, 0, true}}
	for _, n := range internalNames {
		cases = append(cases, hidden{n, false, -1, false})
	}
	for _, tc := range cases {
		if _, ok := findDoc(tc.name); ok != tc.page {
			t.Errorf("%s: help page %v, want %v", tc.name, ok, tc.page)
		}
		if tc.overview >= 0 && strings.Count(ov.String(), tc.name) != tc.overview || strings.Contains(ov.String(), "\n  "+tc.name+" ") {
			t.Errorf("the overview names %s other than in its sentence:\n%s", tc.name, ov.String())
		}
		for _, c := range compCommands() {
			if c.name == tc.name || slices.Contains(c.args, tc.name) {
				t.Errorf("%s in completion: %+v", tc.name, c)
			}
		}
		for sh, script := range scripts {
			if tc.script && strings.Contains(script, tc.name) {
				t.Errorf("the %s completion names %s", sh, tc.name)
			}
		}
	}
	// apparmor-profile is gone (start and self status write the profile
	// to the cache); what bridge gives the machine (vmchamp-open) is on
	// start's page.
	if _, ok := findDoc("apparmor-profile"); ok {
		t.Error("apparmor-profile still has a help page")
	}
	if b, _ := os.ReadFile(filepath.Join(guideDir, "start.md")); !strings.Contains(string(b), "vmchamp-open") {
		t.Error("guide/start.md says nothing about vmchamp-open")
	}
	if b, _ := os.ReadFile(filepath.Join(guideDir, "skill.md")); !strings.Contains(string(b), plan.SkillDir+"/SKILL.md") {
		t.Errorf("guide/skill.md does not name %s", plan.SkillDir)
	}
}
