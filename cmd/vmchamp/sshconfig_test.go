package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Two setups both have a machine foo; the default setup's Include comes
// first, so open.foo.vmchamp reaches the default setup's foo. An editor
// vmchamp-open starts for setup B's foo would open a session in A's:
// refused for B, fine for A (audit2 SSH-3). Without the Include: refused.
func TestOpenReachOtherSetup(t *testing.T) {
	home := t.TempDir()
	a := runcfg.SetupOf(home, "")
	cfgB := filepath.Join(home, "b", "config")
	b := runcfg.SetupOf(home, cfgB)
	if err := openReach(home, a, "foo"); err == nil {
		t.Error("no ~/.ssh/config: no error")
	}
	for _, s := range []runcfg.Setup{a, b} {
		if err := s.MkDir(cfgB); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.Dir, "foo.conf"), []byte("Host foo.vmchamp\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := runcfg.EnsureInclude(home, s.Include); err != nil {
			t.Fatal(err)
		}
	}
	if err := openReach(home, a, "foo"); err != nil {
		t.Errorf("default setup: %v", err)
	}
	if err := openReach(home, b, "foo"); err == nil || !strings.Contains(err.Error(), "reaches the default setup's machine foo") {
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

// The same project name in two setups: one warning line naming whose
// NAME `ssh NAME.vmchamp` reaches, never a refusal; none when it is this
// setup's own.
func TestSameNameWarning(t *testing.T) {
	home := "/home/u"
	for _, c := range []struct {
		r    runcfg.Reached
		own  bool
		want string
	}{
		{runcfg.Reached{}, true, ""},
		{runcfg.Reached{Other: true, Default: true}, true,
			"ssh web.vmchamp reaches the default setup's web; this one: vmchamp start"},
		{runcfg.Reached{Other: true, ConfigDir: "/home/u/b/config"}, true,
			"ssh web.vmchamp reaches another setup's web (~/b/config); this one: vmchamp start"},
		{runcfg.Reached{Other: true, ConfigDir: "/var/tmp/a/config"}, false,
			"ssh web.vmchamp reaches another setup's web (/var/tmp/a/config); this one: vmchamp start; vmchamp self repair puts this setup's line first"},
	} {
		if got := ui.Plain(sameNameWarning(c.r, c.own, "web", home)); got != c.want {
			t.Errorf("%+v own=%v:\n%q\nwant\n%q", c.r, c.own, got, c.want)
		}
	}
}
