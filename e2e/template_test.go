//go:build e2e

package e2e

import (
	"os"
	"slices"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestTemplate is setup --save and --from on vm and docker (Debian): a
// filtered project saved as a template; a second project started from it
// has its settings and rules, and they hold in its machine: the allowed
// name loads, another does not. The second one's own later rules stay when
// the template is applied again.
func TestTemplate(t *testing.T) {
	for _, b := range []string{"vm", "docker"} {
		t.Run(b, func(t *testing.T) {
			if b == "docker" {
				containerBackend(t, b)
			} else if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			t.Parallel()
			templateStory(t, b)
		})
	}
}

func templateStory(t *testing.T, b string) {
	src := newMachine(t, machineOpts{backend: b, distro: plan.Debian, role: "ts", network: "filtered"})
	const rule = "allow name/https example.com:@https"
	if err := os.WriteFile(src.rulesFile(), []byte(rule+"  # kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	name := "e2e-" + src.name
	src.must(t, cmdTimeout, "setup", "--save", name)
	out, err := src.run(t, cmdTimeout, "setup", "--save", name)
	wantRefused(t, "--save over a template", out, err, name)

	m := newMachine(t, machineOpts{backend: b, distro: plan.Debian, role: "tf", network: "internet"})
	if err := os.Remove(m.settingsFile()); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	out, err = m.run(t, cmdTimeout, "setup", "--from", name+"-no", "--yes")
	wantExit(t, "--from an unknown template", out, err, 2)
	out, err = m.run(t, buildTimeout, "start", "--detach", "--from", name, "name="+m.name)
	if err != nil {
		t.Fatalf("start --from: %v\n%s", err, indent(out))
	}
	if st := m.statusJSON(t); st.Network != "filtered" || st.State != "running" {
		t.Errorf("status: network %s, state %s", st.Network, st.State)
	}
	if f := m.filterJSON(t); !slices.Equal(f.ruleTexts(), []string{rule}) {
		t.Errorf("rules %q", f.ruleTexts())
	}
	m.sh(t, "curl -sSf -m 20 -o /dev/null https://example.com/")
	if out, err := m.ssh(t, cmdTimeout, "curl -sS -m 10 -o /dev/null https://example.org/"); err == nil {
		t.Errorf("a name without a rule loads:\n%s", out)
	}
	m.must(t, cmdTimeout, "filter", "rm", "1")
	m.must(t, cmdTimeout, "filter", "add", "allow", "name/https", "example.net:@https")
	m.must(t, cmdTimeout, "setup", "--from", name, "--yes")
	if f := m.filterJSON(t); !slices.Equal(f.ruleTexts(), []string{"allow name/https example.net:@https"}) {
		t.Errorf("rules after a second --from: %q", f.ruleTexts())
	}
	out, err = m.run(t, cmdTimeout, "start", "--detach", "--from", name)
	wantRefused(t, "start --from with settings", out, err, "setup")
}
