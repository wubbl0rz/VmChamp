//go:build vmlive

package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// The variants of docs/dev/variants.md that stay and had no live test:
// VMCHAMP_DIR (row 45), virtiofsd_sandbox=confine (row 31), one project
// with two engines side by side (row 10) and vmchamp in a container on
// the host's engine (docker-outside-of-docker, row 7's exception).

// containerBackend skips t unless backend b is in the run and its engine
// answers.
func containerBackend(t *testing.T, b string) {
	t.Helper()
	if !slices.Contains(cfg.backends, b) {
		t.Skipf("%s is not in %s", b, envBackends)
	}
	if why := engineReady(b); why != "" {
		t.Skipf("%s: %s", b, why)
	}
}

// setEnv sets k=v in m's environment, replacing what it had.
func (m *machine) setEnv(k, v string) {
	env := slices.DeleteFunc(m.env, func(kv string) bool { return strings.HasPrefix(kv, k+"=") })
	m.env = append(env, k+"="+v)
}

// moveSettings puts m's settings file into the config dir cfgDir (the
// one vmchamp reads with m's environment) instead of the run's.
func (m *machine) moveSettings(t *testing.T, cfgDir string) string {
	t.Helper()
	b, err := os.ReadFile(m.settingsFile())
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(cfgDir, "projects", m.key+".conf")
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(m.settingsFile()); err != nil {
		t.Fatal(err)
	}
	return f
}

// TestVmchampDir: with VMCHAMP_DIR a container machine's settings, its
// home and its cached files are all under that dir, none in the XDG dirs
// (which stay for other programs), and rm removes them there.
func TestVmchampDir(t *testing.T) {
	containerBackend(t, "docker")
	m := newMachine(t, machineOpts{backend: "docker", distro: plan.Debian, role: "vdir"})
	dir := filepath.Join(live.root, "vdir-"+m.name)
	m.setEnv("VMCHAMP_DIR", dir)
	m.moveSettings(t, filepath.Join(dir, "config"))
	m.start(t, buildTimeout)
	if out := m.sh(t, "echo hi >/work/from-machine && cat /work/from-machine && test -w ~ && echo home"); strings.TrimSpace(out) != "hi\nhome" {
		t.Errorf("machine: %q", out)
	}
	home := filepath.Join(dir, "data", "home", m.key)
	if fi, err := os.Stat(home); err != nil || !fi.IsDir() {
		t.Errorf("home under VMCHAMP_DIR: %v", err)
	}
	if fs, _ := filepath.Glob(filepath.Join(dir, "cache", "projects", m.key+"*")); len(fs) == 0 {
		t.Errorf("no cached file of the project under %s/cache/projects", dir)
	}
	// Nothing of it in the XDG dirs.
	for _, g := range []string{
		filepath.Join(live.config, "vmchamp", "projects", m.key+"*"),
		filepath.Join(live.cache, "vmchamp", "projects", m.key+"*"),
		filepath.Join(live.data, "vmchamp", "home", m.key),
	} {
		if fs, _ := filepath.Glob(g); len(fs) > 0 {
			t.Errorf("with VMCHAMP_DIR, files in the XDG dirs: %v", fs)
		}
	}
	m.must(t, cmdTimeout, "status")
	if st := m.statusJSON(t); st.Name != m.name || st.State != "running" || !strings.HasPrefix(st.Paths["settings"], dir+"/") {
		t.Errorf("unattended status with VMCHAMP_DIR: %+v", st)
	}
	if out, err := rmTerminal(m, 3*time.Minute, "rm"); err != nil {
		t.Fatalf("rm: %v\n%s", err, indent(out))
	}
	m.mu.Lock()
	m.removed = true
	m.mu.Unlock()
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("rm left the home under VMCHAMP_DIR: %v", err)
	}
}

// TestTwoEngines: one project's machine on rootless Podman while
// DOCKER_HOST names Docker (both engines side by side): every command
// uses the engine the settings record and says so once; ls lists it;
// Docker never gets a container of it.
func TestTwoEngines(t *testing.T) {
	containerBackend(t, "docker")
	containerBackend(t, "podman")
	m := newMachine(t, machineOpts{backend: "podman", distro: plan.Debian, role: "two"})
	m.start(t, buildTimeout)
	b, _ := os.ReadFile(m.settingsFile())
	if !strings.Contains(string(b), "engine=podman") || !strings.Contains(string(b), "engine_host="+cfg.podmanURL) {
		t.Fatalf("settings do not record the engine:\n%s", indent(string(b)))
	}
	docker := []string{"DOCKER_HOST=" + cfg.dockerURL}
	// The note that $DOCKER_HOST is not the machine's engine: named by
	// both engines' addresses (its wording: cmd/vmchamp/engines_test.go).
	noted := func(out string) bool { return hasWords(out, "$DOCKER_HOST", cfg.dockerURL, cfg.podmanURL) }
	notOnDocker := func(when string) {
		t.Helper()
		if out, _ := engineCmd("docker", 30*time.Second, "ps", "-a", "-q", "--filter", "name=^"+m.vmName()+"$"); out != "" {
			t.Errorf("%s: a container of it on Docker: %s", when, out)
		}
	}
	out, err := m.runEnv(t, cmdTimeout, docker, "status")
	if err != nil || !noted(out) {
		t.Errorf("status with DOCKER_HOST at Docker: %v\n%s", err, indent(out))
	}
	sto, _, err := m.runSplit(t, cmdTimeout, "unattended", "status") // m.env: the run's DOCKER_HOST is Podman's
	if st := parseState(t, m, sto); err != nil || st.State != "running" {
		t.Errorf("unattended status: %v, %+v", err, st)
	}
	out, err = m.runEnv(t, cmdTimeout, docker, "ls")
	if err != nil || !strings.Contains(out, m.name) {
		t.Errorf("ls with DOCKER_HOST at Docker: %v\n%s", err, indent(out))
	}
	if out, err := m.runEnv(t, cmdTimeout, docker, "stop"); err != nil {
		t.Fatalf("stop with DOCKER_HOST at Docker: %v\n%s", err, indent(out))
	}
	if st, _ := engineCmd("podman", 30*time.Second, "inspect", "--format", "{{.State.Running}}", m.vmName()); st != "false" {
		t.Errorf("after stop the Podman container runs: %q", st)
	}
	out, err = m.runEnv(t, startTimeout, docker, "start", "--detach", "--yes")
	if err != nil || !noted(out) || strings.Count(out, cfg.dockerURL) != 1 {
		t.Fatalf("start with DOCKER_HOST at Docker: %v\n%s", err, indent(out))
	}
	if st, _ := engineCmd("podman", 30*time.Second, "inspect", "--format", "{{.State.Running}}", m.vmName()); st != "true" {
		t.Errorf("after start the Podman container does not run: %q", st)
	}
	notOnDocker("after start")
	if out := m.sh(t, "echo ok"); strings.TrimSpace(out) != "ok" {
		t.Errorf("ssh: %q", out)
	}
}

// TestVirtiofsdConfine: with virtiofsd_sandbox=confine (vmchamp self config)
// a vm machine starts, its virtiofsd runs confined (no_new_privs, in
// this user and mount namespace: no namespace sandbox of its own),
// /work is shared both ways, and status says it is the weaker sandbox.
// The config is the machine's own (a config dir of its own).
func TestVirtiofsdConfine(t *testing.T) {
	if !slices.Contains(cfg.backends, "vm") {
		t.Skipf("vm is not in %s", envBackends)
	}
	m := newMachine(t, machineOpts{backend: "vm", distro: plan.Debian, role: "conf"})
	cfgHome := filepath.Join(live.root, "conf-"+m.name)
	m.setEnv("XDG_CONFIG_HOME", cfgHome)
	m.moveSettings(t, filepath.Join(cfgHome, "vmchamp"))
	m.must(t, cmdTimeout, "self", "config", "virtiofsd_sandbox", "confine")
	m.start(t, buildTimeout)
	if err := os.WriteFile(filepath.Join(m.dir, "from-host"), []byte("host\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := m.sh(t, "cat /work/from-host && echo guest >/work/from-guest"); strings.TrimSpace(out) != "host" {
		t.Errorf("/work in the machine: %q", out)
	}
	if b, err := os.ReadFile(filepath.Join(m.dir, "from-guest")); err != nil || string(b) != "guest\n" {
		t.Errorf("/work on the host: %q %v", b, err)
	}
	pids, _ := filepath.Glob(filepath.Join(m.runtimeDir(), "virtiofsd-*.pid"))
	if len(pids) == 0 {
		t.Fatal("no virtiofsd pidfile")
	}
	selfNS := func(ns string) string { l, _ := os.Readlink("/proc/self/ns/" + ns); return l }
	for _, f := range pids {
		b, _ := os.ReadFile(f)
		pid := strings.TrimSpace(string(b))
		st, err := os.ReadFile("/proc/" + pid + "/status")
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		if !strings.Contains(string(st), "NoNewPrivs:\t1") || !strings.Contains(string(st), "Seccomp:\t2") {
			t.Errorf("virtiofsd %s not confined:\n%s", pid, st)
		}
		for _, ns := range []string{"user", "mnt"} {
			if l, _ := os.Readlink("/proc/" + pid + "/ns/" + ns); l != selfNS(ns) {
				t.Errorf("virtiofsd %s in a %s namespace of its own (%s): the namespace sandbox, not confine", pid, ns, l)
			}
		}
	}
	if it, ok := m.selfJSON(t).item("virtiofsd sandbox"); !ok || it.Status != "warning" {
		t.Errorf("unattended self status: virtiofsd sandbox %+v (found %v), want a warning (the weaker one)", it, ok)
	}
}

// TestDockerOutsideOfDocker: vmchamp in a container of its own on the
// host's Docker socket (a dev container's docker-outside-of-docker).
// The engine says the host's name, not the container's, so it counts as
// elsewhere, on the same kernel: status says start checks it; start
// refuses before any build when the engine does not see vmchamp's data
// dir at the same path, and runs the machine when the container has the
// run's dirs at the same paths as the host.
func TestDockerOutsideOfDocker(t *testing.T) {
	containerBackend(t, "docker")
	img := hostBoxImage(t)

	t.Run("data dir not shared", func(t *testing.T) {
		m := newMachine(t, machineOpts{backend: "docker", distro: plan.Debian, role: "dooda"})
		// vmchamp's data dir is the dev container's own.
		b := newBox(t, m, img, boxOpts{engine: true, devHost: "devcontainer", own: []string{live.data}})
		// The engine's part is the host's, a note: self status --verbose.
		js, _ := b.exec(t, cmdTimeout, "sh", "-c", live.bin+" unattended self status 2>/dev/null")
		if it, ok := parseSelfReport(t, js).item("container machines"); !ok || it.Status != "info" {
			t.Errorf("unattended self status in the dev container: container machines %+v (found %v), want info (the engine elsewhere)", it, ok)
		}
		// Refused, naming the dir the engine does not see; no container
		// (below).
		out, err := b.run(t, cmdTimeout, "start", "--detach")
		wantRefused(t, "start without the data dir shared", out, err, filepath.Join(live.data, "vmchamp", "home"))
		if got, _ := engineCmd("docker", time.Minute, "ps", "-a", "-q", "--filter", "name=^"+m.vmName()+"$"); got != "" {
			t.Errorf("refused, but the engine has %s", m.vmName())
		}
	})

	t.Run("shared", func(t *testing.T) {
		m := newMachine(t, machineOpts{backend: "docker", distro: plan.Debian, role: "doodb"})
		b := newBox(t, m, img, boxOpts{engine: true, devHost: "devcontainer"})
		mark := "dood " + live.id
		if err := os.WriteFile(filepath.Join(m.dir, "mark"), []byte(mark+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := b.run(t, buildTimeout, "start", "--detach", "--yes")
		if err != nil {
			t.Fatalf("start in the dev container: %v\n%s", err, indent(out))
		}
		out, err = b.exec(t, sshTimeout, "ssh", "-F", m.sshConf(), "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", m.alias(), "cat /work/mark && echo hi >/work/back")
		if err != nil || strings.TrimSpace(out) != mark {
			t.Errorf("ssh from the dev container: %v, want %q\n%s", err, mark, indent(out))
		}
		if b, err := os.ReadFile(filepath.Join(m.dir, "back")); err != nil || string(b) != "hi\n" {
			t.Errorf("/work of the machine is not the project: %q %v", b, err)
		}
		out, err = b.rmTerminal(t, 3*time.Minute, "rm", "--force", m.name)
		if err != nil {
			t.Errorf("rm in the dev container: %v\n%s", err, indent(tail(out, 20)))
		}
		if got, _ := engineCmd("docker", time.Minute, "ps", "-a", "-q", "--filter", "name=^"+m.vmName()+"$"); got != "" {
			t.Errorf("rm in the dev container left %s on the engine", m.vmName())
		}
	})
}
