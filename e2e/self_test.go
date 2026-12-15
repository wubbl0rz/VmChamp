//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// selfSetup is an isolated vmchamp setup for one machine (own VMCHAMP_DIR,
// HOME and user name, so its base tag is its own) that self uninstall may
// remove whole.
type selfSetup struct {
	dir      string // VMCHAMP_DIR
	home     string
	baseIDs0 []string // the bases before uninstall
}

// isolate moves m into a new selfSetup under the run's root, config user set to user.
func isolate(t *testing.T, m *machine, user string) *selfSetup {
	t.Helper()
	root := filepath.Join(live.root, "self-"+m.name)
	su := &selfSetup{dir: filepath.Join(root, "v"), home: filepath.Join(root, "home")}
	if err := os.MkdirAll(su.home, 0o755); err != nil {
		t.Fatal(err)
	}
	// A git identity, as the suite's home has.
	if b, err := os.ReadFile(filepath.Join(live.home, ".gitconfig")); err == nil {
		os.WriteFile(filepath.Join(su.home, ".gitconfig"), b, 0o644)
	}
	m.env = append(m.env, "VMCHAMP_DIR="+su.dir, "HOME="+su.home)
	// Its setup is another one: its container's name and its ssh entries
	// carry that setup's ID (m.vmName, m.sshSetup).
	m.confDir, m.home = filepath.Join(su.dir, "config"), su.home
	conf := su.settingsFile(m)
	if err := os.MkdirAll(filepath.Dir(conf), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, []byte(m.settings()), 0o644); err != nil {
		t.Fatal(err)
	}
	m.must(t, cmdTimeout, "self", "config", "user="+user)
	return su
}

func (su *selfSetup) settingsFile(m *machine) string {
	return filepath.Join(su.dir, "config", "projects", m.key+".toml")
}

func (su *selfSetup) basesFile() string {
	return filepath.Join(su.dir, "cache", "vm", "vmchamp-bases.json")
}

// bases reads the setup's record of its bases: engine → ref → record.
func (su *selfSetup) bases(t *testing.T) map[string]map[string]map[string]any {
	t.Helper()
	b, err := os.ReadFile(su.basesFile())
	if err != nil {
		t.Fatal(err)
	}
	var bs map[string]map[string]map[string]any
	if err := json.Unmarshal(b, &bs); err != nil {
		t.Fatal(err)
	}
	return bs
}

// baseIDs are the image IDs the setup records.
func (su *selfSetup) baseIDs(t *testing.T) []string {
	var ids []string
	for _, refs := range su.bases(t) {
		for _, b := range refs {
			ids = append(ids, b["id"].(string))
		}
	}
	slices.Sort(ids)
	return ids
}

// unsnooze takes the snooze (w) out of the setup's records.
func (su *selfSetup) unsnooze(t *testing.T) {
	t.Helper()
	bs := su.bases(t)
	for _, refs := range bs {
		for _, b := range refs {
			delete(b, "snoozed")
		}
	}
	data, _ := json.MarshalIndent(bs, "", "  ")
	if err := os.WriteFile(su.basesFile(), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// containerOf is the ID and image of m's container ("" if none).
func containerOf(m *machine) (id, image string) {
	out, err := engineCmd(m.backend, 30*time.Second, "inspect", "--format", "{{.Id}} {{.Image}}", m.vmName())
	if err != nil {
		return "", ""
	}
	id, image, _ = strings.Cut(out, " ")
	return id, image
}

// TestSelfCommands (docker, isolated setup): self rebuild makes a new base
// and touches no machine; start then hints (running) or asks (stopped:
// w snoozes, y rebuilds; no terminal needs --yes). A killed rebuild's
// container is removed by self repair --yes, and only it. self uninstall
// --stop --yes removes exactly the setup's things, nothing else of the engine.
func TestSelfCommands(t *testing.T) {
	if !slices.Contains(cfg.backends, "docker") {
		t.Skipf("docker is not in %s", envBackends)
	}
	if why := engineReady("docker"); why != "" {
		t.Skipf("docker: %s", why)
	}
	m := newMachine(t, machineOpts{backend: "docker", distro: plan.Debian, role: "self"})
	su := isolate(t, m, "selfcmd"+live.id)
	st := &stepper{t: t, deadline: time.Now().Add(cfg.distroTO)}
	if !st.step("start", func(t *testing.T) { m.start(t, buildTimeout) }) {
		return
	}
	var b1 []string
	var c1 string
	st.check("no newer base", func(t *testing.T) {
		b1 = su.baseIDs(t)
		if c1, _ = containerOf(m); c1 == "" {
			t.Fatalf("the engine has no container %s", m.vmName())
		}
		if st := m.statusJSON(t); st.NewerBase {
			t.Errorf("unattended status before a rebuild: newer_base")
		}
		// No machine of fedora: nothing to rebuild, no base made.
		m.must(t, cmdTimeout, "self", "rebuild", "fedora")
		if b := su.baseIDs(t); !slices.Equal(b, b1) {
			t.Errorf("self rebuild fedora changed the bases %q → %q", b1, b)
		}
	})
	if !st.step("self rebuild", func(t *testing.T) {
		m.must(t, buildTimeout, "self", "rebuild")
		if b2 := su.baseIDs(t); len(b2) != 1 || slices.Equal(b2, b1) {
			t.Fatalf("bases %q → %q", b1, b2)
		}
		if c, _ := containerOf(m); c != c1 {
			t.Errorf("self rebuild changed the container: %s → %s", c1, c)
		}
	}) {
		return
	}
	st.check("status says so", func(t *testing.T) {
		m.must(t, cmdTimeout, "status")
		if st := m.statusJSON(t); !st.NewerBase || st.NewerBaseSnoozed {
			t.Errorf("unattended status: newer_base %v, snoozed %v", st.NewerBase, st.NewerBaseSnoozed)
		}
	})
	st.check("start hints", func(t *testing.T) {
		out := m.must(t, startTimeout, "start", "--detach")
		if !hasWords(out, "newer base") {
			t.Errorf("start of a running machine does not hint at the newer base:\n%s", indent(out))
		}
		if c, _ := containerOf(m); c != c1 {
			t.Error("start replaced a running machine")
		}
	})
	if !st.step("stop", func(t *testing.T) { m.must(t, cmdTimeout, "stop") }) {
		return
	}
	st.check("no terminal refuses", func(t *testing.T) {
		out, err := m.run(t, startTimeout, "start", "--detach")
		wantRefused(t, "start of the stopped machine, a newer base ready, no terminal", out, err, "newer base", "--yes")
		if c, _ := containerOf(m); c != c1 {
			t.Error("start without a terminal replaced the machine")
		}
		if st := m.statusJSON(t); st.State != "stopped" || !st.NewerBase {
			t.Errorf("after the refusal: %s, newer_base %v", st.State, st.NewerBase)
		}
	})
	st.check("w snoozes", func(t *testing.T) {
		tm := m.startTerm(t, startTimeout, "start")
		tm.expect(t, startTimeout, `(?i)newer base[^\n]*`+regexp.QuoteMeta(m.name))
		tm.send("w\r")
		tm.expect(t, startTimeout, readyRe(m.name))
		tm.cancel()
		tm.wait(10 * time.Second)
		if c, _ := containerOf(m); c != c1 {
			t.Error("w replaced the machine")
		}
		snoozed := false
		for _, refs := range su.bases(t) {
			for _, b := range refs {
				snoozed = snoozed || b["snoozed"] != nil
			}
		}
		if !snoozed {
			t.Error("w recorded no snooze")
		}
		if st := m.statusJSON(t); !st.NewerBase || !st.NewerBaseSnoozed {
			t.Errorf("unattended status after w: newer_base %v, snoozed %v", st.NewerBase, st.NewerBaseSnoozed)
		}
		m.must(t, cmdTimeout, "stop")
	})
	if !st.step("y rebuilds", func(t *testing.T) {
		su.unsnooze(t)
		tm := m.startTerm(t, buildTimeout, "start")
		tm.expect(t, startTimeout, `(?i)newer base`)
		tm.send("y\r")
		tm.expect(t, buildTimeout, readyRe(m.name))
		tm.cancel()
		tm.wait(10 * time.Second)
		c, img := containerOf(m)
		if c == "" || c == c1 {
			t.Errorf("y kept the machine: %s", c)
		}
		if b := su.baseIDs(t); len(b) != 1 || b[0] != img {
			t.Errorf("the new machine's image %s, the base %q", img, b)
		}
		if st := m.statusJSON(t); st.NewerBase {
			t.Errorf("unattended status after y: newer_base")
		}
	}) {
		return
	}

	st.check("repair removes a killed build's container", func(t *testing.T) {
		cmd := exec.Command(live.bin, "self", "rebuild")
		cmd.Dir, cmd.Env = m.dir, m.env
		cmd.Stdin = nil
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		pid := cmd.Process.Pid
		killed := false
		defer func() {
			if !killed {
				cmd.Process.Kill()
			}
			cmd.Wait()
		}()
		host, _ := os.Hostname()
		label := "vmchamp.build=" + host + "/" + strconv.Itoa(os.Getuid()) + "/" + strconv.Itoa(pid)
		var ids []string
		for end := time.Now().Add(5 * time.Minute); time.Now().Before(end) && len(ids) == 0; time.Sleep(time.Second) {
			ids, _ = listLines("docker", "ps", "-aq", "--no-trunc", "--filter", "label="+label)
		}
		if len(ids) != 1 {
			t.Fatalf("no build container of pid %d: %q", pid, ids)
		}
		cmd.Process.Signal(syscall.SIGKILL)
		killed = true
		cmd.Wait()
		if left, _ := listLines("docker", "ps", "-aq", "--no-trunc", "--filter", "label="+label); len(left) != 1 {
			t.Fatalf("after SIGKILL: %q", left)
		}
		// No terminal and no --yes: refused, kept.
		out, err := m.run(t, cmdTimeout, "self", "repair")
		wantRefused(t, "self repair without --yes", out, err, "--yes")
		if left, _ := listLines("docker", "ps", "-aq", "--no-trunc", "--filter", "label="+label); len(left) != 1 {
			t.Errorf("self repair without --yes removed the build container: %q\n%s", left, indent(out))
		}
		m.must(t, cmdTimeout, "self", "repair", "--yes")
		// vmchamp puts a comment above the Include.
		if b, err := os.ReadFile(filepath.Join(su.home, ".ssh", "config")); err != nil || firstDirective(string(b)) != runcfg.SetupOf(su.home, filepath.Join(su.dir, "config")).Include {
			t.Errorf("after self repair --yes ~/.ssh/config does not start with %q (%v):\n%s", runcfg.SetupOf(su.home, filepath.Join(su.dir, "config")).Include, err, b)
		}
		if left, _ := listLines("docker", "ps", "-aq", "--no-trunc", "--filter", "label="+label); len(left) != 0 {
			t.Errorf("left: %q", left)
		}
		if c, _ := containerOf(m); c == "" {
			t.Error("repair removed the machine")
		}
	})

	st.check("self uninstall", func(t *testing.T) { selfUninstallCheck(t, m, su) })
}

// selfUninstallCheck is TestSelfCommands's uninstall: m runs, in su.
func selfUninstallCheck(t *testing.T, m *machine, su *selfSetup) {
	c, _ := containerOf(m)
	if c == "" {
		t.Fatal("no container to start with")
	}
	ours := map[string]bool{c: true}
	su.baseIDs0 = su.baseIDs(t)
	for _, id := range su.baseIDs0 {
		ours[id] = true
	}
	// Everything else of the engine, to check it stays.
	snap := func() map[string]bool {
		all := map[string]bool{}
		for _, args := range [][]string{{"ps", "-aq", "--no-trunc"}, {"images", "-aq", "--no-trunc"}, {"volume", "ls", "-q"}} {
			ls, err := listLines("docker", args...)
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range ls {
				all[l] = true
			}
		}
		return all
	}
	before := snap()

	out, err := m.run(t, cmdTimeout, "self", "uninstall", "--yes")
	wantRefused(t, "self uninstall of a running machine without --stop", out, err, "--stop")
	out, err = m.run(t, cmdTimeout, "self", "uninstall", "--stop")
	wantRefused(t, "self uninstall without a terminal or --yes", out, err, "--yes")
	if c2, _ := containerOf(m); c2 != c {
		t.Fatal("a refused uninstall removed the machine")
	}
	tm := m.startTerm(t, cmdTimeout, "self", "uninstall", "--stop")
	tm.expect(t, cmdTimeout, `uninstall[^\n]*\[no\][ \t]*$`)
	tm.send("nope\r")
	if err := tm.wait(10 * time.Second); exitCode(err) != 0 {
		t.Errorf("a wrong word: exit %d (%v)", exitCode(err), err)
	}
	if c2, _ := containerOf(m); c2 != c {
		t.Fatal("a wrong word removed the machine")
	}
	if _, err := os.Stat(su.dir); err != nil {
		t.Fatalf("a wrong word removed %s: %v", su.dir, err)
	}
	list := tm.text()
	if !hasWords(list, m.name, "debian", su.dir, "~/.ssh/vmchamp", "Include") {
		t.Errorf("the list lacks the machine, the base, %s, ~/.ssh/vmchamp or the Include:\n%s", su.dir, indent(list))
	}

	m.must(t, cmdTimeout, "self", "uninstall", "--stop", "--yes")
	if c2, _ := containerOf(m); c2 != "" {
		t.Error("the container is still there")
	}
	for _, id := range su.baseIDs0 {
		if _, err := engineCmd("docker", 30*time.Second, "image", "inspect", id); err == nil {
			t.Errorf("image %s is still there", id)
		}
	}
	for _, p := range []string{su.dir, filepath.Join(su.home, ".ssh", "vmchamp")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s is still there", p)
		}
	}
	if b, err := os.ReadFile(filepath.Join(su.home, ".ssh", "config")); err == nil && strings.Contains(string(b), "vmchamp") {
		t.Errorf("~/.ssh/config still names vmchamp:\n%s", b)
	}
	// A concurrent run may remove its own things meanwhile: only logged.
	after := snap()
	var gone []string
	for id := range before {
		if !after[id] && !ours[id] {
			gone = append(gone, id)
		}
	}
	if len(gone) > 0 {
		t.Logf("gone from the engine besides the container and the base (its volumes, or another run's own removals?): %q", gone)
	}
}

// firstDirective is the first non-blank, non-comment line of an ssh config.
func firstDirective(config string) string {
	for _, l := range strings.Split(config, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			return l
		}
	}
	return ""
}
