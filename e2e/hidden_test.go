//go:build vmlive

package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

// TestGroups: the user's groups, live, once (vm, hostSideDistro: they
// are netd's and the host's, not the guest's), on a filtered machine
// with a config dir of its own (ownConfig), so that its global groups
// file is no other machine's.
//
//   - hidden: groups of the user's that hide vmchamp's of the same name,
//     one at each of the user's levels: the global groups file (@quay,
//     @pypi) and a feature of the user's (@chrome, the built-in feature
//     chrome's). filter, filter groups (with vmchamp's listed as
//     hidden), filter test (of the deciding rule) and status warn of
//     each; netd goes by the user's: the user's names resolve and answer
//     HTTPS, vmchamp's do not resolve; without the global file
//     vmchamp's @quay and @pypi are back, at once.
//   - global: filteredGroups (a group with an include and an exclude, a
//     group of ports changed while the machine runs).
func TestGroups(t *testing.T) {
	if !slices.Contains(cfg.backends, "vm") {
		t.Skipf("vm is not in %s", envBackends)
	}
	if err := syscall.Access("/dev/kvm", 6); err != nil { // R_OK|W_OK
		t.Skipf("/dev/kvm: %v", err)
	}
	needInternet(t)
	m := newMachine(t, machineOpts{backend: "vm", distro: hostSideDistro(), role: "grp", network: "filtered", ownConfig: true})
	installProbe(t, m)
	st := &stepper{t: t, deadline: time.Now().Add(cfg.distroTO)}
	if !st.step("hidden", func(t *testing.T) { hiddenGroups(t, m) }) {
		return
	}
	st.check("global", func(t *testing.T) { filteredGroups(t, m) })
	st.step("rm", func(t *testing.T) { rmAndCheck(t, m) })
}

// hiddenGroups: TestGroups' hidden; it starts m.
func hiddenGroups(t *testing.T, m *machine) {
	cdir := filepath.Join(m.config, "vmchamp")
	global, feature := m.groupsFile(), filepath.Join(cdir, "features", "hidetest.toml")
	if err := os.MkdirAll(filepath.Dir(feature), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(global, "# the live test's\ngroup @quay\n  include example.com\n\ngroup @pypi\n  include example.org\n")
	write(feature, `summary = "the live test's: a group that hides the built-in feature chrome's"
script = { default = "true\n" }
filter = { groups = { chrome = ["example.net"] } }
`)
	write(m.rulesFile(), `# the live test's
allow name/https @quay:@https
allow name/https @pypi:@https
allow name/https @chrome:@https
`)
	hiders := []string{"@quay", "@pypi", "@chrome"}
	// unattended filter warns of each (a warning naming the group).
	allWarned := func() {
		t.Helper()
		f := m.filterJSON(t)
		for _, g := range hiders {
			if !f.warned(g) {
				t.Errorf("unattended filter does not warn of %s: %q", g, f.Warnings)
			}
		}
	}
	allWarned()
	if out, err := m.run(t, cmdTimeout, "filter", "groups"); err != nil || !hasWords(out, hiders...) {
		t.Errorf("filter groups: %v\n%s", err, indent(out))
	}
	// Each name twice: the user's, which hides, and vmchamp's (or the
	// feature chrome's), hidden.
	for _, c := range []struct{ name, source, feature, include, hiddenSource, hiddenFeature, hiddenInclude string }{
		{"@quay", "global", "", "example.com", "vmchamp", "", "quay.io"},
		{"@pypi", "global", "", "example.org", "vmchamp", "", "pypi.org"},
		{"@chrome", "feature", "hidetest", "example.net", "feature", "chrome", "dl.google.com"},
	} {
		var mine, hidden *groupInfo
		gs := m.groupsJSON(t, c.name)
		for i, g := range gs {
			if g.Hidden {
				hidden = &gs[i]
			} else {
				mine = &gs[i]
			}
		}
		switch {
		case mine == nil || hidden == nil:
			t.Errorf("unattended groups %s: want the user's and the hidden one: %+v", c.name, gs)
		case mine.Kind != "names" || mine.Source != c.source || mine.Feature != c.feature || !slices.Contains(mine.Include, c.include) || mine.Hides == "":
			t.Errorf("unattended groups %s, the user's: %+v", c.name, *mine)
		case hidden.Source != c.hiddenSource || hidden.Feature != c.hiddenFeature || !slices.Contains(hidden.Include, c.hiddenInclude) || hidden.HiddenBy == "":
			t.Errorf("unattended groups %s, the hidden one: %+v", c.name, *hidden)
		}
	}
	// filter test: allowed (exit 0) by rule 2, the warning of @pypi.
	if out, err := m.run(t, cmdTimeout, "filter", "test", "example.org"); err != nil || !hasWords(out, "rule 2", "@pypi") {
		t.Errorf("filter test example.org: %v, want rule 2 and @pypi's warning:\n%s", err, indent(out))
	}

	t0 := time.Now()
	m.start(t, startTimeout)
	t.Logf("start %v", time.Since(t0).Round(100*time.Millisecond))
	if out, _ := m.run(t, cmdTimeout, "status"); !hasWords(out, hiders...) {
		t.Errorf("status does not warn of %q:\n%s", hiders, indent(out))
	}
	// netd: the user's names, not vmchamp's.
	fetch := func(host string, want bool) {
		t.Helper()
		_, err := m.ssh(t, sshTimeout, "getent hosts "+host)
		code, cout := curl(t, m, "", "https://"+host+"/")
		if (err == nil) != want || okCode(code) != want {
			t.Errorf("%s: resolves %t, HTTPS %s, want %t: %s", host, err == nil, code, want, cout)
		}
	}
	for _, h := range []string{"example.com", "example.org", "example.net"} {
		fetch(h, true)
	}
	for _, h := range []string{"quay.io", "pypi.org", "dl.google.com"} {
		fetch(h, false)
	}
	// Without the global file: vmchamp's @quay, at once.
	if err := os.Remove(global); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, "quay.io resolves by vmchamp's @quay", func() (bool, string) {
		out, err := m.ssh(t, sshTimeout, "getent hosts quay.io")
		return err == nil, out
	})
	fetch("example.com", false)
	if f := m.filterJSON(t); f.warned("@quay") || f.warned("@pypi") || !f.warned("@chrome") {
		t.Errorf("unattended filter without the global groups: want the warning of @chrome only: %q", f.Warnings)
	}
	for _, g := range []string{"@quay", "@pypi"} {
		if gs := m.groupsJSON(t, g); len(gs) != 1 || gs[0].Hidden || gs[0].Source != "vmchamp" {
			t.Errorf("unattended groups %s without the global groups: want vmchamp's only: %+v", g, gs)
		}
	}
}

// groupInfo is a group of vmchamp unattended groups (the fields the
// tests look at).
type groupInfo struct {
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`   // addresses, names or ports
	Source   string   `json:"source"` // global, feature, vmchamp
	Feature  string   `json:"feature"`
	Origin   string   `json:"origin"`
	Include  []string `json:"include"`
	Exclude  []string `json:"exclude"`
	Hidden   bool     `json:"hidden"`
	HiddenBy string   `json:"hidden_by"`
	Hides    string   `json:"hides"`
}

// groupsJSON is vmchamp unattended groups of m, of the groups names (all
// without).
func (m *machine) groupsJSON(t testing.TB, names ...string) []groupInfo {
	t.Helper()
	var out struct {
		Groups []groupInfo `json:"groups"`
	}
	m.unattended(t, &out, append([]string{"groups"}, names...)...)
	return out.Groups
}
