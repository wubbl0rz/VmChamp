package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Three setups have a machine foo: the default one (foo.vmchamp), B
// (foo.ID.vmchamp) and a twin of B with B's ID (1 in 65536), whose
// Include comes first: open.foo.ID.vmchamp reaches the twin's foo. An
// editor vmchamp-open starts for B's foo would open a session in the
// twin's: refused for B (audit2 SSH-3), fine for the twin and the
// default setup, whose aliases are their own (F104). Without the
// Include: refused.
func TestOpenReachOtherSetup(t *testing.T) {
	home := t.TempDir()
	a := runcfg.SetupOf(home, "")
	cfgB := filepath.Join(home, "b", "config")
	b := runcfg.SetupOf(home, cfgB)
	cfgTwin := ""
	for i := 0; cfgTwin == ""; i++ {
		if d := filepath.Join(home, fmt.Sprintf("twin%d", i), "config"); runcfg.SetupOf(home, d).ID == b.ID {
			cfgTwin = d
		}
	}
	twin := runcfg.SetupOf(home, cfgTwin)
	if err := openReach(home, a, "foo"); err == nil {
		t.Error("no ~/.ssh/config: no error")
	}
	for _, s := range []struct {
		s   runcfg.Setup
		dir string
	}{{b, cfgB}, {a, ""}, {twin, cfgTwin}} {
		if err := s.s.MkDir(s.dir); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.s.Dir, "foo.conf"), []byte("Host "+s.s.Alias("foo")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := runcfg.EnsureInclude(home, s.s.Include); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []runcfg.Setup{a, twin} {
		if err := openReach(home, s, "foo"); err != nil {
			t.Errorf("%s: %v", s.Dir, err)
		}
	}
	if err := openReach(home, b, "foo"); err == nil || !strings.Contains(err.Error(), "open.foo."+b.ID+".vmchamp reaches the machine foo of another setup (~/twin") {
		t.Errorf("setup B: %v", err)
	}
	if err := openReach(home, b, "bar"); err != nil {
		t.Errorf("setup B, a name only it has: %v", err)
	}
}

// What the machine prints on stderr ends up in machineSh's error, but
// never as vmchamp's fix line (audit2 MSC-3).
func TestMachineShErrorNoFix(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\necho 'x: sudo id' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	p := isolatedProject(t)
	_, err := machineSh(context.Background(), p, "/dev/null", "true")
	if err == nil || !strings.Contains(err.Error(), "sudo id") {
		t.Fatalf("err %v", err)
	}
	var b strings.Builder
	ui.Error(&b, err)
	if strings.Contains(b.String(), "\n  ") {
		t.Errorf("a fix line from the machine:\n%s", b.String())
	}
}
