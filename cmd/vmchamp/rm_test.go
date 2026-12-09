package main

import (
	"os"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// rm asks in one line: the name, scratch or another directory's, how the
// machine is, and the home or what stays.
func TestRmQuestion(t *testing.T) {
	home, _ := os.UserHomeDir()
	running := &engine.Machine{State: "running"}
	stopped := &engine.Machine{State: "exited"}
	app := &project.Project{Dir: home + "/src/app", Name: "app"}
	tmp := project.Scratch("tmp-k3x9")
	for _, c := range []struct {
		p           *project.Project
		m           *engine.Machine
		home, other bool
		want        string
	}{
		{app, stopped, true, false, "Remove app (stopped, home too)?"},
		{app, running, true, false, "Remove app (running: sessions end, home too)?"},
		{app, stopped, false, false, "Remove app (stopped, only /work stays)?"},
		{app, running, false, false, "Remove app (running: sessions end, only /work stays)?"},
		{app, stopped, true, true, "Remove app in ~/src/app (stopped, home too)?"},
		{app, nil, true, false, "Remove app (its home)?"},
		{app, nil, false, true, "Remove app in ~/src/app?"},
		{tmp, stopped, false, false, "Remove scratch tmp-k3x9 (stopped, nothing stays)?"},
		{tmp, running, true, false, "Remove scratch tmp-k3x9 (running: sessions end, home too)?"},
	} {
		if got := rmQuestion(c.p, c.m, c.home, c.other); got != c.want {
			t.Errorf("got  %q\nwant %q", got, c.want)
		}
	}
}
