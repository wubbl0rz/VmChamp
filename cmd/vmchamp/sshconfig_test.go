package main

import (
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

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
