package main

import (
	"strings"
	"testing"
)

// filter groups show --global is refused, saying why: show finds a
// group wherever it is (completion does not offer --global there).
func TestGroupsShowGlobal(t *testing.T) {
	p := isolatedProject(t)
	t.Chdir(p.Dir)
	_, stderr, code := runMain(t, "filter", "groups", "show", "--global", "@lan")
	if code != 2 || !strings.Contains(stderr, "filter groups show takes no --global") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}
