package filtertui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
)

// groupedEnv: files.pythonhosted.org and pypi.org (in @pypi) blocked,
// other.example.com between them (newer than pypi.org), no group.
func groupedEnv() *fakeEnv {
	pypi := "allow name/https @pypi:@https"
	return &fakeEnv{file: []byte("allow name/https github.com:@https\n"), blks: []blocks.Target{
		{Target: "files.pythonhosted.org:443", Count: 12, Last: now.Add(-2 * time.Minute), Allow: "allow name/https files.pythonhosted.org:@https", Group: "@pypi", GroupAllow: pypi},
		{Target: "other.example.com:443", Count: 3, Last: now.Add(-3 * time.Minute), Allow: "allow name/https other.example.com:@https"},
		{Target: "pypi.org:443", Count: 4, Last: now.Add(-5 * time.Minute), Allow: "allow name/https pypi.org:@https", Group: "@pypi", GroupAllow: pypi},
	}}
}

func shownTargets(m Model) []string {
	var out []string
	for _, t := range m.shownBlocks() {
		out = append(out, t.Target)
	}
	return out
}

// F81: the blocked list tags a host with its group, the hosts of a
// group together; the hint says Enter allows the group or the host.
func TestBlockedGroupTag(t *testing.T) {
	m := sized(newModel(t, groupedEnv(), BlockedPane), 80, 24)
	if got, want := shownTargets(m), []string{"files.pythonhosted.org:443", "pypi.org:443", "other.example.com:443"}; !slices.Equal(got, want) {
		t.Errorf("order %q, want %q", got, want)
	}
	v := ansiStrip(m.View())
	var line string
	for _, l := range strings.Split(v, "\n") {
		if strings.Contains(l, "files.pythonhosted.org") {
			line = l
		}
		if len([]rune(l)) > 80 {
			t.Errorf("line of %d: %q", len([]rune(l)), l)
		}
	}
	f := strings.Fields(strings.Trim(line, "│ "))
	if len(f) < 5 || f[0] != "files.pythonhosted.org:443" || f[1] != "@pypi" || f[2] != "name/https" || f[3] != "12×" {
		t.Errorf("line %q", line)
	}
	if k, h := m.hint(); k != infoHint || h != "part of @pypi: Enter allows the group (2 hosts), or only this one" {
		t.Errorf("hint %v %q", k, h)
	}
	// A host without a group: no hint, no tag.
	m, _ = press(m, "end")
	if k, h := m.hint(); k != noHint {
		t.Errorf("no group: hint %v %q", k, h)
	}
}

// F80: Enter on a host of a group asks: the group (picked) or only the
// host. Without a group Enter allows at once.
func TestAllowGroupChoice(t *testing.T) {
	m := sized(newModel(t, groupedEnv(), BlockedPane), 80, 24)
	m, _ = press(m, "enter")
	if !m.choice.on {
		t.Fatal("no choice")
	}
	v := ansiStrip(m.View())
	for _, s := range []string{"Allow files.pythonhosted.org", "› allow @pypi  pypi.org, files.pythonhosted.org", "  allow only files.pythonhosted.org", "Enter allow"} {
		if !strings.Contains(v, s) {
			t.Errorf("no %q in\n%s", s, v)
		}
	}
	// Esc: nothing.
	if e, _ := press(m, "esc"); e.choice.on || e.Dirty() {
		t.Error("Esc staged or stayed")
	}
	// Enter: the group's rule; its hosts go from the list.
	g, _ := press(m, "enter")
	if g.choice.on || !slices.Contains(texts(g), "allow name/https @pypi:@https") {
		t.Fatalf("group: %q", texts(g))
	}
	if got := shownTargets(g); !slices.Equal(got, []string{"other.example.com:443"}) {
		t.Errorf("shown after the group: %q", got)
	}
	// ↓ Enter: only the host.
	o, _ := press(m, "down")
	if v := ansiStrip(o.View()); !strings.Contains(v, "› allow only files.pythonhosted.org") {
		t.Errorf("↓ did not pick only:\n%s", v)
	}
	o, _ = press(o, "enter")
	if !slices.Contains(texts(o), "allow name/https files.pythonhosted.org:@https") || slices.Contains(texts(o), "allow name/https @pypi:@https") {
		t.Fatalf("only: %q", texts(o))
	}
	if got := shownTargets(o); !slices.Equal(got, []string{"other.example.com:443", "pypi.org:443"}) {
		t.Errorf("shown after only: %q", got)
	}
	// No group: at once.
	n, _ := press(m, "esc", "end", "enter")
	if n.choice.on || !slices.Contains(texts(n), "allow name/https other.example.com:@https") {
		t.Errorf("no group: choice %v %q", n.choice.on, texts(n))
	}
}

// Without colour the pick still shows (›), and at 80 columns the
// popup fits.
func TestAllowGroupChoicePlain(t *testing.T) {
	m := sized(newModel(t, groupedEnv(), BlockedPane), 80, 24)
	m, _ = press(m, "enter")
	d := m.choiceDialog()
	if !strings.Contains(d, "› allow @pypi") {
		t.Errorf("no ›:\n%s", d)
	}
	for _, l := range strings.Split(ansiStrip(d), "\n") {
		if len([]rune(l)) > 78 {
			t.Errorf("%d wide: %q", len([]rune(l)), l)
		}
	}
}
