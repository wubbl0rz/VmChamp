//go:build vmlive

package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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
}
