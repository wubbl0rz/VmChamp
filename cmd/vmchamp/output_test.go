package main

import (
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

func TestResult(t *testing.T) {
	p := &project.Project{Name: "app"}
	for _, c := range []struct {
		removed []string
		kept    string
		want    string
	}{
		{[]string{"app"}, "", "removed app"},
		{[]string{"app", "unused vm base disk (286 MiB)"}, "", "removed app, unused vm base disk (286 MiB)"},
		{[]string{"app", "settings"}, "/h/app", "removed app, settings · home kept in /h/app"},
		{nil, "", "nothing removed · app has no machine"},
	} {
		if got := result(p, c.removed, c.kept); got != c.want {
			t.Errorf("result(%q, %q) = %q, want %q", c.removed, c.kept, got, c.want)
		}
	}
}
