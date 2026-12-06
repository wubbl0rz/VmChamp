//go:build vmlive

package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestHiddenGroups: groups of the user's that hide vmchamp's of the same
// name, one at each of the user's levels: the global groups file
// (@quay, @pypi) and a feature of the user's
// (@chrome, the built-in feature chrome's). filter, filter groups (with
// vmchamp's listed as hidden), filter test (of the deciding rule) and
// status warn of each; netd goes by the user's: in a running filtered
// machine (vm, Debian) the user's names resolve and answer HTTPS,
// vmchamp's do not resolve; without the global file vmchamp's @quay
// and @pypi are back, at once. The global files go at the end (no other test runs
// meanwhile: the top-level tests run one after the other).
func TestHiddenGroups(t *testing.T) {
	if !slices.Contains(cfg.backends, "vm") {
		t.Skipf("vm is not in %s", envBackends)
	}
	needInternet(t)
	m := newMachine(t, machineOpts{backend: "vm", distro: plan.Debian, role: "hid", network: "filtered"})
	cdir := filepath.Join(live.config, "vmchamp")
	global, feature := filepath.Join(cdir, "groups"), filepath.Join(cdir, "features", "hidetest.toml")
	t.Cleanup(func() {
		os.Remove(global)
		os.Remove(feature)
	})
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
	warns := []string{
		"@quay: yours (the global groups) hides vmchamp's @quay; rename yours to use vmchamp's",
		"@pypi: yours (the global groups) hides vmchamp's @pypi; rename yours to use vmchamp's",
		"@chrome: yours (feature hidetest) hides feature chrome's @chrome; rename yours to use feature chrome's",
	}
	allWarned := func(cmd string, out string) {
		t.Helper()
		for _, w := range warns {
			if !strings.Contains(out, w) {
				t.Errorf("%s does not warn %q:\n%s", cmd, w, indent(out))
			}
		}
	}
	out, _ := m.run(t, cmdTimeout, "filter")
	allWarned("filter", out)
	out, _ = m.run(t, cmdTimeout, "filter", "groups")
	allWarned("filter groups", out)
	for _, re := range []string{`@quay +names +vmchamp, hidden +quay\.io`, `@pypi +names +vmchamp, hidden +pypi\.org`,
		`@chrome +names +feature chrome, hidden +dl\.google\.com`, `@quay +names +global +example\.com`,
		`@pypi +names +global +example\.org`, `@chrome +names +feature hidetest +example\.net`} {
		if !regexp.MustCompile(re).MatchString(out) {
			t.Errorf("filter groups: no line %q:\n%s", re, indent(out))
		}
	}
	out, _ = m.run(t, cmdTimeout, "filter", "test", "example.org")
	if !strings.Contains(out, "allowed by rule 2") || !strings.Contains(out, warns[1]) || strings.Contains(out, warns[0]) {
		t.Errorf("filter test example.org: allowed by rule 2, the warning of @pypi only:\n%s", indent(out))
	}

	t0 := time.Now()
	m.start(t, startTimeout)
	t.Logf("start %v", time.Since(t0).Round(100*time.Millisecond))
	out, _ = m.run(t, cmdTimeout, "status")
	allWarned("status", out)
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
	out, _ = m.run(t, cmdTimeout, "filter")
	if strings.Contains(out, warns[0]) || strings.Contains(out, warns[1]) || !strings.Contains(out, "@quay (vmchamp)") || !strings.Contains(out, "@pypi (vmchamp)") {
		t.Errorf("filter without the global groups: no warning of @quay or @pypi, vmchamp's in use:\n%s", indent(out))
	}
	rmAndCheck(t, m)
}
