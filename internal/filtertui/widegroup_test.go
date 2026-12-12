package filtertui

import (
	"strings"
	"testing"
)

// FLT-2: a on a wide group (@host, @internet, ...) in a project's groups
// view asks first: n stages nothing, y stages the rule on every port.
func TestAllowWideGroupAsks(t *testing.T) {
	for _, g := range []string{"@host", "@internet", "@lan", "@metadata"} {
		env := &fakeEnv{file: []byte(sample)}
		m := groupsModel(t, env)
		n := len(m.items)
		m = cursorOn(t, m, "vmchamp", g)
		m, _ = press(m, "a")
		if len(m.items) != n || m.gview.wide == nil {
			t.Fatalf("%s: a staged without asking: %q", g, texts(m))
		}
		if d := ansiStrip(m.View()); !strings.Contains(d, "Allow "+g+" on every port?") {
			t.Fatalf("%s: no question shown:\n%s", g, d)
		}
		m, _ = press(m, "n")
		if len(m.items) != n || m.gview.wide != nil || !m.gview.on {
			t.Fatalf("%s: n: rules %q, question %v", g, texts(m), m.gview.wide != nil)
		}
		m, _ = press(m, "a", "y")
		want := "allow ip/tcp " + g + ":@allports"
		if len(m.items) != n+1 || m.items[n].Text != want {
			t.Fatalf("%s: y: rules %q", g, texts(m))
		}
	}
}
