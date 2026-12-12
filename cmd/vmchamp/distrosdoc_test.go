package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// guide/distros.md's table names every Linux of plan.Distros and
// plan.MoreDistros, each once, and no other: adding or removing one
// needs the page too.
func TestDistrosGuide(t *testing.T) {
	page, err := os.ReadFile(filepath.Join(guideDir, "distros.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, table, ok := strings.Cut(string(page), "## The Linuxes")
	if !ok {
		t.Fatal("guide/distros.md: no section ## The Linuxes")
	}
	// The first table after the heading: its rows up to the first other line.
	var rows []string
	for l := range strings.SplitSeq(strings.TrimLeft(table, "\n"), "\n") {
		if !strings.HasPrefix(l, "|") {
			break
		}
		if !strings.HasPrefix(l, "| Linux ") && !strings.HasPrefix(l, "|---") {
			rows = append(rows, l)
		}
	}
	if len(rows) == 0 {
		t.Fatal("guide/distros.md: no table rows under ## The Linuxes")
	}
	inParens := regexp.MustCompile("\\(`([a-z0-9-]+)`")
	var onPage []string
	for _, r := range rows {
		for _, m := range inParens.FindAllStringSubmatch(r, -1) {
			onPage = append(onPage, m[1])
		}
	}
	var want []string
	for _, d := range slices.Concat(plan.Distros, plan.MoreDistros) {
		want = append(want, d.Name)
	}
	slices.Sort(onPage)
	slices.Sort(want)
	if !slices.Equal(onPage, want) {
		t.Errorf("guide/distros.md's table names %v,\nplan.Distros and plan.MoreDistros are %v", onPage, want)
	}
}
