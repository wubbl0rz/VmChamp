//go:build e2e

package e2e

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestForkFile is fork --save and --from on vm and docker (Debian): a
// running machine and the login machine are refused; the file is 0600 and
// holds the project directory, the home, the settings and the rules.
// After rm, a cut off or changed file changes nothing in a second setup;
// the whole one brings all back there, start makes a machine that has it,
// and a second import onto the project is refused. The second setup is
// docker's a VMCHAMP_DIR, vm's a config and data dir of its own: with the
// run's cache, else it would build a builder and a base disk again.
func TestForkFile(t *testing.T) {
	for _, b := range []string{"vm", "docker"} {
		t.Run(b, func(t *testing.T) {
			if b == "docker" {
				containerBackend(t, b)
			} else if !slices.Contains(cfg.backends, b) {
				t.Skipf("%s is not in %s", b, envBackends)
			}
			t.Parallel()
			forkFileStory(t, b)
		})
	}
}

func forkFileStory(t *testing.T, b string) {
	m := newMachine(t, machineOpts{backend: b, distro: plan.Debian, role: "ff", network: "filtered"})
	const rule = "allow name/https example.com:@https"
	if err := os.WriteFile(m.rulesFile(), []byte(rule+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.start(t, buildTimeout)
	m.sh(t, "echo work > /work/w && echo home > ~/h && chmod 600 ~/h && ln -s h ~/l && sudo touch /etc/only-in-machine")
	file := filepath.Join(t.TempDir(), "x.vmchamp")
	out, err := m.run(t, cmdTimeout, "fork", "--save", file)
	wantRefused(t, "--save of a running machine", out, err, "stop")
	out, err = m.run(t, cmdTimeout, "fork", "-m", "vmchamp-auth", "--save", file)
	wantRefused(t, "--save of the login machine", out, err, "vmchamp-auth")
	if _, err := os.Lstat(file); err == nil {
		t.Error("a refused fork left a file")
	}
	m.must(t, cmdTimeout, "stop")
	m.must(t, startTimeout, "fork", "--save", file)
	fi, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("the file is %v, want 0600", fi.Mode())
	}
	m.must(t, startTimeout, "rm", "--yes")

	// The second setup; the project directory is gone too.
	if err := os.Rename(m.dir, m.dir+".old"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(m.dir + ".old") })
	root := filepath.Join(live.root, "from-"+m.name)
	data := filepath.Join(root, "data")
	if b == "docker" {
		m.setEnv("VMCHAMP_DIR", root)
		m.confDir = filepath.Join(root, "config")
	} else {
		m.setEnv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
		m.setEnv("XDG_DATA_HOME", data)
		m.confDir = filepath.Join(root, "config", "vmchamp")
		data = filepath.Join(data, "vmchamp")
	}
	home, conf := filepath.Join(data, "home", m.key), filepath.Join(m.confDir, "projects", m.key+".toml")
	imp := func(file string) (string, error) {
		return m.runIn(t, filepath.Dir(m.dir), startTimeout, nil, "fork", "--yes", "--from", file, m.dir)
	}
	whole, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Clone(whole)
	changed[len(changed)/2] ^= 1
	for what, b := range map[string][]byte{"cut": whole[:len(whole)-100], "changed": changed} {
		bad := file + "." + what
		if err := os.WriteFile(bad, b, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := imp(bad)
		wantRefused(t, "--from a "+what+" file", out, err)
		for _, p := range []string{m.dir, home, conf} {
			if _, err := os.Lstat(p); err == nil {
				t.Errorf("a %s file made %s", what, p)
			}
		}
	}
	if out, err := imp(file); err != nil {
		t.Fatalf("--from: %v\n%s", err, indent(out))
	}
	for _, p := range []string{m.dir, home, conf} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("after --from: %v", err)
		}
	}
	if f := m.filterJSON(t); !slices.Contains(f.ruleTexts(), rule) {
		t.Errorf("rules after --from: %q", f.ruleTexts())
	}
	m.start(t, buildTimeout)
	if st := m.statusJSON(t); st.Paths["settings"] != conf {
		t.Errorf("settings in %s, want %s", st.Paths["settings"], conf)
	}
	got := m.sh(t, "cat /work/w ~/l; stat -c %a ~/h; test -e /etc/only-in-machine && echo old || echo new")
	if strings.Join(strings.Fields(got), " ") != "work home 600 new" {
		t.Errorf("in the new machine: %q", got)
	}
	out, err = imp(file)
	wantRefused(t, "--from onto the project", out, err, "already")
	if out, err := rmTerminal(m, 3*time.Minute, "rm"); err != nil {
		t.Fatalf("rm: %v\n%s", err, indent(out))
	}
	m.mu.Lock()
	m.removed = true
	m.mu.Unlock()
	if _, err := os.Lstat(home); err == nil {
		t.Errorf("rm left %s", home)
	}
}
