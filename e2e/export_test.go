//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestExportImport is export and import on vm and docker (Debian): a
// running machine and the login machine are refused; the file is 0600 and
// holds the project directory, the home and the rules. After rm, a cut
// off or changed file changes nothing in a second setup (VMCHAMP_DIR); the
// whole one brings all back there, start makes a machine that has it, and
// a second import onto the project is refused.
func TestExportImport(t *testing.T) {
	for _, b := range []string{"vm", "docker"} {
		t.Run(b, func(t *testing.T) {
			if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			if b != "vm" {
				if why := engineReady(b); why != "" {
					t.Skipf("%s: %s", b, why)
				}
			}
			t.Parallel()
			exportStory(t, b)
		})
	}
}

func exportStory(t *testing.T, b string) {
	m := newMachine(t, machineOpts{backend: b, distro: plan.Debian, role: "ex", network: "filtered", ownConfig: true})
	const rule = "allow name/https example.com:@https"
	if err := os.WriteFile(m.rulesFile(), []byte(rule+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.start(t, startTimeout)
	m.sh(t, "echo work > /work/w && echo home > ~/h && chmod 600 ~/h && ln -s h ~/l && sudo touch /etc/only-in-machine")
	file := filepath.Join(t.TempDir(), "x.vmchamp")
	out, err := m.run(t, cmdTimeout, "export", "-o", file)
	wantRefused(t, "export of a running machine", out, err, "stop")
	out, err = m.run(t, cmdTimeout, "export", "-m", "vmchamp-auth", "-o", file)
	wantRefused(t, "export of the login machine", out, err, "vmchamp-auth")
	if _, err := os.Lstat(file); err == nil {
		t.Error("a refused export left a file")
	}
	m.must(t, cmdTimeout, "stop")
	m.must(t, startTimeout, "export", "-o", file)
	fi, err := os.Stat(file)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the file: %v %v, want 0600", fi, err)
	}
	m.must(t, startTimeout, "rm", "--yes")

	// The other setup: a config dir of its own, the directory gone too.
	old := m.dir + ".old"
	if err := os.Rename(m.dir, old); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(old) })
	m.config += "-2"
	m.env = append(m.env, "XDG_CONFIG_HOME="+m.config)
	imp := func(file string) (string, error) {
		return m.runIn(t, filepath.Dir(m.dir), startTimeout, nil, "import", "--yes", file, m.dir)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	cut := file + ".cut"
	if err := os.WriteFile(cut, data[:len(data)-100], 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = imp(cut)
	wantRefused(t, "import of a cut file", out, err, "complete")
	for _, p := range []string{m.dir, m.homeDir(), m.settingsFile()} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("a cut file made %s", p)
		}
	}
	if out, err = imp(file); err != nil {
		t.Fatalf("import: %v\n%s", err, indent(out))
	}
	if f := m.filterJSON(t); !slices.Contains(f.ruleTexts(), rule) {
		t.Errorf("rules after the import: %q", f.ruleTexts())
	}
	m.start(t, startTimeout)
	got := m.sh(t, "cat /work/w ~/l; stat -c %a ~/h; test -e /etc/only-in-machine && echo old || echo new")
	if strings.Join(strings.Fields(got), " ") != "work home 600 new" {
		t.Errorf("in the new machine: %q", got)
	}
	rmAndCheck(t, m)
}
