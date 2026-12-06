//go:build vmlive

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
)

// selfSetup is an isolated setup of vmchamp for one machine: its own
// VMCHAMP_DIR (config, cache, data), HOME (~/.ssh) and user name (so
// its base is its own, no other run's tag), which self uninstall may
// remove whole. Nothing of the suite's dirs, nor of another run.
type selfSetup struct {
	dir      string // VMCHAMP_DIR
	home     string
	baseIDs0 []string // the bases before uninstall
}

// isolate moves m into a selfSetup under the run's root: its settings
// into the setup's config, vmchamp's config user set to user.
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
	conf := su.settingsFile(m)
	if err := os.MkdirAll(filepath.Dir(conf), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, []byte(m.settings()), 0o644); err != nil {
		t.Fatal(err)
	}
	m.must(t, cmdTimeout, "self", "config", "user", user)
	return su
}

func (su *selfSetup) settingsFile(m *machine) string {
	return filepath.Join(su.dir, "config", "projects", m.key+".conf")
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

// TestSelfCommands (docker, one debian container in an isolated setup):
// self rebuild builds the base anew and touches no machine; status and
// unattended status say a newer base is ready; start without a terminal
// only hints, in one asks: w snoozes (recorded), y rebuilds the machine
// on the newer base. A self rebuild killed (SIGKILL) leaves its build
// container, self repair --yes removes it (and only it) and checks the
// Include. self uninstall refuses a running machine without --stop,
// without a terminal without --yes, a wrong word removes nothing;
// --stop --yes removes the setup's container, images, dirs, ssh files
// and Include, and nothing else of the engine.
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
		c1, _ = containerOf(m)
		if out := m.must(t, cmdTimeout, "status"); strings.Contains(out, "newer base") {
			t.Errorf("status before a rebuild:\n%s", indent(out))
		}
		if out := m.must(t, cmdTimeout, "self", "rebuild", "fedora"); !strings.Contains(out, "no base to rebuild") {
			t.Errorf("--distro fedora:\n%s", indent(out))
		}
	})
	if !st.step("self rebuild", func(t *testing.T) {
		out := m.must(t, buildTimeout, "self", "rebuild")
		if !strings.Contains(out, "rebuilt debian, docker") || !strings.Contains(out, "next vmchamp start asks") {
			t.Errorf("self rebuild:\n%s", indent(out))
		}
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
		if out := m.must(t, cmdTimeout, "status"); !strings.Contains(out, "· a newer base is ready") {
			t.Errorf("status:\n%s", indent(out))
		}
		out := m.must(t, cmdTimeout, "unattended", "status")
		var js map[string]any
		if err := json.Unmarshal([]byte(out), &js); err != nil || js["newer_base"] != true {
			t.Errorf("unattended status (%v):\n%s", err, indent(out))
		}
	})
	st.check("start hints", func(t *testing.T) {
		out := m.must(t, startTimeout, "start")
		if !strings.Contains(out, "a newer base is ready") {
			t.Errorf("start of a running machine:\n%s", indent(out))
		}
		if c, _ := containerOf(m); c != c1 {
			t.Error("start replaced a running machine")
		}
	})
	if !st.step("stop", func(t *testing.T) { m.must(t, cmdTimeout, "stop") }) {
		return
	}
	st.check("w snoozes", func(t *testing.T) {
		tm := m.startTerm(t, startTimeout, "start")
		tm.expect(t, startTimeout, `A newer base is ready \(built [^)]*\)\. Rebuild `+m.name+` on it now\?`)
		tm.send("w\r")
		tm.expect(t, startTimeout, m.name+"  ready in")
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
		if out := m.must(t, cmdTimeout, "status"); !strings.Contains(out, "a newer base is ready (snoozed") {
			t.Errorf("status snoozed:\n%s", indent(out))
		}
		m.must(t, cmdTimeout, "stop")
	})
	if !st.step("y rebuilds", func(t *testing.T) {
		su.unsnooze(t)
		tm := m.startTerm(t, buildTimeout, "start")
		tm.expect(t, startTimeout, `A newer base is ready`)
		tm.send("y\r")
		tm.expect(t, buildTimeout, m.name+"  ready in")
		tm.cancel()
		tm.wait(10 * time.Second)
		c, img := containerOf(m)
		if c == "" || c == c1 {
			t.Errorf("y kept the machine: %s", c)
		}
		if b := su.baseIDs(t); len(b) != 1 || b[0] != img {
			t.Errorf("the new machine's image %s, the base %q", img, b)
		}
		if out := m.must(t, cmdTimeout, "status"); strings.Contains(out, "newer base") {
			t.Errorf("status after y:\n%s", indent(out))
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
		// Not --yes, no terminal: kept.
		out := m.must(t, cmdTimeout, "self", "repair")
		if !strings.Contains(out, "1 left by a killed build") || !strings.Contains(out, "kept 1 build container") {
			t.Errorf("self repair:\n%s", indent(out))
		}
		out = m.must(t, cmdTimeout, "self", "repair", "--yes")
		if !strings.Contains(out, "removed 1 build container") || !regexp.MustCompile(`ssh Include +at the top of ~/.ssh/config`).MatchString(out) {
			t.Errorf("self repair --yes:\n%s", indent(out))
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

	if out, err := m.run(t, cmdTimeout, "self", "uninstall", "--yes"); err == nil || !strings.Contains(out, "--stop") {
		t.Errorf("running, no --stop: %v\n%s", err, indent(out))
	}
	if out, err := m.run(t, cmdTimeout, "self", "uninstall", "--stop"); err == nil || !strings.Contains(out, "--yes") {
		t.Errorf("no terminal, no --yes: %v\n%s", err, indent(out))
	}
	tm := m.startTerm(t, cmdTimeout, "self", "uninstall", "--stop")
	tm.expect(t, cmdTimeout, `this removes all of the above, for good; type uninstall to go on:`)
	tm.send("nope\r")
	tm.expect(t, cmdTimeout, "nothing removed")
	tm.wait(10 * time.Second)
	if c2, _ := containerOf(m); c2 != c {
		t.Fatal("a wrong word removed the machine")
	}
	list := tm.text()
	for _, w := range []string{"vmchamp self uninstall removes:", "1 machine: " + m.name + " (docker, running)", "base debian", su.dir, "~/.ssh/vmchamp", "the Include line", "it leaves:", "this vmchamp itself"} {
		if !strings.Contains(list, w) {
			t.Errorf("the list lacks %q:\n%s", w, indent(list))
		}
	}

	out := m.must(t, cmdTimeout, "self", "uninstall", "--stop", "--yes")
	if !strings.Contains(out, "removed vmchamp's files") {
		t.Errorf("uninstall:\n%s", indent(out))
	}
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
	// Nothing else of the engine went (a concurrent run may remove its
	// own meanwhile: what is missing is listed to look at).
	after := snap()
	var gone []string
	for id := range before {
		if !after[id] && !ours[id] {
			gone = append(gone, id)
		}
	}
	if len(gone) > 0 {
		// The container's own volumes go with it; anything else is to
		// look at.
		t.Logf("gone from the engine besides the container and the base (its volumes, or another run's own removals?): %q", gone)
	}
}

// TestSelfRebuildVM (vm, one debian machine; to run after the nightly,
// it builds the vm base anew): self rebuild makes the base and its disk
// anew, status says a newer base is ready, start in a terminal asks and
// y makes the machine anew of the new disk; self repair without --yes
// and a terminal checks the vm tools (in use: only checked) and keeps
// the builder.
func TestSelfRebuildVM(t *testing.T) {
	if !slices.Contains(cfg.backends, "vm") || syscall.Access("/dev/kvm", 6) != nil {
		t.Skip("no vm backend")
	}
	m := newMachine(t, machineOpts{backend: "vm", distro: plan.Debian, role: "srb"})
	st := &stepper{t: t, deadline: time.Now().Add(cfg.distroTO)}
	if !st.step("start", func(t *testing.T) { m.start(t, buildTimeout) }) {
		return
	}
	disk := func() string {
		b, _ := os.ReadFile(filepath.Join(m.vmDir(), "machine.json"))
		return string(b)
	}
	before := disk()
	if !st.step("self rebuild", func(t *testing.T) {
		out := m.must(t, buildTimeout, "self", "rebuild", "debian")
		if !strings.Contains(out, "rebuilt debian, vm") {
			t.Errorf("self rebuild:\n%s", indent(out))
		}
		if disk() != before {
			t.Error("self rebuild changed the machine")
		}
		if out := m.must(t, cmdTimeout, "status"); !strings.Contains(out, "· a newer base is ready") {
			t.Errorf("status:\n%s", indent(out))
		}
	}) {
		return
	}
	st.check("repair checks", func(t *testing.T) {
		out := m.must(t, cmdTimeout, "self", "repair")
		if !strings.Contains(out, "vm tools") || !strings.Contains(out, "builder vm") {
			t.Errorf("self repair:\n%s", indent(out))
		}
		if strings.Contains(out, "removed the builder vm") {
			t.Error("repair removed the builder without asking")
		}
	})
	if !st.step("stop", func(t *testing.T) { m.must(t, cmdTimeout, "stop") }) {
		return
	}
	st.check("y rebuilds", func(t *testing.T) {
		tm := m.startTerm(t, buildTimeout, "start")
		tm.expect(t, startTimeout, `A newer base is ready`)
		tm.send("y\r")
		tm.expect(t, buildTimeout, m.name+"  ready in")
		tm.cancel()
		tm.wait(10 * time.Second)
		if disk() == before {
			t.Error("y kept the machine")
		}
		if out := m.must(t, cmdTimeout, "status"); strings.Contains(out, "newer base") {
			t.Errorf("status after y:\n%s", indent(out))
		}
	})
}
