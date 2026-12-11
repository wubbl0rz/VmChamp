package main

import (
	"context"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// networkSetCases need no live switch; NAME and DIR in the output stand
// for the project's name and directory.
var networkSetCases = []struct {
	m          *engine.Machine
	from, mode string
	want       string
}{
	{nil, "filtered", "internet", "NAME  network filtered → internet saved · next start: vmchamp start -m DIR\n"},
	{nil, "internet", "internet", "NAME  network internet already · the setting\n"},
	{machine("exited", "filtered"), "filtered", "closed", "NAME  network filtered → closed saved · next start: vmchamp start -m DIR\n"},
	{machine("running", "filtered"), "filtered", "closed", "NAME  network filtered → closed saved · applies at the next start\n" +
		"\nhint: not at once: a container goes to network closed only by a restart\n  vmchamp stop -m DIR && vmchamp start -m DIR\n"},
}

// network MODE prints to stdout; the filter view's quiet switch writes the
// same lines to its writer and nothing to stdout.
func TestNetworkSetOutput(t *testing.T) {
	ctx := context.Background()
	for _, quiet := range []bool{false, true} {
		for _, c := range networkSetCases {
			p, s, _ := networkProject(t, "backend = \"container\"\nnetwork = \""+c.from+"\"\n")
			want := strings.NewReplacer("NAME", p.Name, "DIR", p.Dir).Replace(c.want)
			var w strings.Builder
			stdout := stdoutOf(t, func() error {
				if quiet {
					return networkSet(ctx, quietOut(&w), p, s, c.m, c.mode)
				}
				return networkSet(ctx, termOut(), p, s, c.m, c.mode)
			})
			got := stdout
			if quiet {
				if stdout != "" {
					t.Errorf("quiet %s → %s: on stdout %q", c.from, c.mode, stdout)
				}
				got = w.String()
			}
			if got != want {
				t.Errorf("quiet %t, %s → %s:\ngot  %q\nwant %q", quiet, c.from, c.mode, got, want)
			}
		}
	}
}
