//go:build e2e

package e2e

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/tomlkv"
)

// Timeouts of single commands; a test's whole run is bounded by the
// distro's (VMCHAMP_LIVE_DISTRO_TO) and go test's -timeout.
const (
	buildTimeout = 30 * time.Minute // a start that builds the base
	startTimeout = 5 * time.Minute  // a start of a machine made already
	cmdTimeout   = 2 * time.Minute  // stop, status, logs, rm, edit
	sshTimeout   = 90 * time.Second // one ssh command
)

// machineOpts says what machine a test wants.
type machineOpts struct {
	backend string // vm, docker or podman: the vm backend, or container on that engine
	distro  *plan.Distro
	role    string // a few letters, in the name: main, filt, ...
	network string // "": the default (internet)
	clone   bool
	nested  bool
	// ownConfig gives the machine its own XDG_CONFIG_HOME, so global
	// files it writes (groups, user features) affect no other machine.
	ownConfig bool
}

// machine is one project of the run and the commands a user would type
// for it.
type machine struct {
	machineOpts
	s      *suite
	name   string // the machine's name and ssh alias
	dir    string // the project dir
	config string // its XDG_CONFIG_HOME: the run's, or its own (ownConfig)
	// confDir: vmchamp's config dir when a test moved it (moveSettings:
	// VMCHAMP_DIR, another XDG_CONFIG_HOME); "": config's vmchamp.
	confDir string
	// home: its HOME when a test moved it (isolate); "": the run's.
	home   string
	key    string // what names its files on the host
	env    []string
	slotMu sync.Mutex
	slot   bool
	main   bool // holds a slot of live.mains too (role main)

	mu        sync.Mutex
	outputs   []string // of each vmchamp command, for the diagnosis
	removed   bool
	diagnosed bool
}

// shortNames keep machine names within 32 characters.
var shortNames = map[string]string{
	"debian": "deb", "debian-oldstable": "dold", "debian-testing": "dtest", "debian-sid": "dsid",
	"ubuntu": "ubu", "ubuntu24": "u24", "ubuntu22": "u22",
	"fedora": "fed", "fedora-rawhide": "fraw", "arch": "arch", "cachyos": "cachy",
	"alma8": "al8", "alma9": "al9", "alma10": "al10",
}

var backendShort = map[string]string{"vm": "v", "docker": "d", "podman": "p"}

// newMachine makes the project of o (dir and settings, no machine yet)
// and takes a machine slot until rm. Its cleanup diagnoses a failure,
// then removes the machine and kills what is left of it.
func newMachine(t *testing.T, o machineOpts) *machine {
	t.Helper()
	d := shortNames[o.distro.Name]
	if d == "" {
		d = o.distro.Name
	}
	m := &machine{machineOpts: o, s: live}
	m.name = fmt.Sprintf("l%s-%s%s-%s", live.id, backendShort[o.backend], d, o.role)
	if !regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`).MatchString(m.name) {
		t.Fatalf("machine name %q is not valid", m.name)
	}
	m.dir = filepath.Join(live.root, "p", m.name)
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(m.dir))
	m.key = m.name + "-" + hex.EncodeToString(sum[:4])
	m.env = live.environ(o.backend)
	m.config = live.config
	if o.ownConfig {
		m.config = filepath.Join(live.root, "config-"+m.name)
		m.env = append(m.env, "XDG_CONFIG_HOME="+m.config) // the last one counts
	}
	// Register before its files exist, so other tests' writesNothing
	// ignore them.
	live.mu.Lock()
	live.machines[m.name] = m
	live.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(m.settingsFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.settingsFile(), []byte(m.settings()), 0o644); err != nil {
		t.Fatal(err)
	}
	// A distro's time without any machine done means a stuck run.
	if o.role == "main" {
		if err := live.mains.take(cfg.distroTO); err != nil {
			t.Fatalf("no slot for a main machine: %v (%s=%d)", err, envMachines, cfg.machines)
		}
	}
	if err := live.slots.take(cfg.distroTO); err != nil {
		if o.role == "main" {
			live.mains.release()
		}
		t.Fatalf("no slot for a machine: %v (%s=%d)", err, envMachines, cfg.machines)
	}
	m.slot, m.main = true, o.role == "main"
	t.Cleanup(func() { m.finish(t) })
	return m
}

func (m *machine) settings() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# vmchamp live test\nname = %q\ndistro = %q\nbackend = %q\n", m.name, m.distro.Name, m.engineBackend())
	if m.backend == "vm" {
		fmt.Fprintf(&b, "cpus = 2\nmemory = %d\ndisk = 10\nnested = %t\n", cfg.memMiB, m.nested)
	}
	if m.network != "" {
		fmt.Fprintf(&b, "network = %q\n", m.network)
	}
	fmt.Fprintf(&b, "clone = %t\ngit_name = \"vmchamp live\"\ngit_email = \"live@vmchamp.invalid\"\n", m.clone)
	return b.String()
}

// engineBackend is the settings' backend: vm, or container for docker
// and podman (the engine is chosen by m.env's socket).
func (m *machine) engineBackend() string {
	if m.backend == "vm" {
		return engine.BackendVM
	}
	return engine.BackendContainer
}

func (m *machine) settingsFile() string {
	return filepath.Join(m.config, "vmchamp", "projects", m.key+".toml")
}

// rulesFile is the project's network rules (vmchamp filter's file).
func (m *machine) rulesFile() string {
	return filepath.Join(m.config, "vmchamp", "projects", m.key+".rules")
}

// groupsFile is the user's global groups file of m's config.
func (m *machine) groupsFile() string {
	return filepath.Join(m.config, "vmchamp", "groups")
}

// setSetting changes key in the settings file to value (features by
// commas), as setup would, without applying it.
func (m *machine) setSetting(t testing.TB, key, value string) {
	t.Helper()
	b, err := os.ReadFile(m.settingsFile())
	if err != nil {
		t.Fatal(err)
	}
	kind := tomlkv.String
	switch key {
	case "cpus", "memory", "disk":
		kind = tomlkv.Int
	case "nested", "balloon", "clone", "sudo":
		kind = tomlkv.Bool
	case "features", "auth":
		kind = tomlkv.List
	}
	if err := os.WriteFile(m.settingsFile(), tomlkv.Set(b, key, tomlkv.Format(kind, value)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// savedSetting is key's value in m's settings file (settings.Peek: a vm
// backend does not load in a test binary without QEMU), and the file's
// text for messages.
func (m *machine) savedSetting(t testing.TB, key string) (string, string) {
	t.Helper()
	b, err := os.ReadFile(m.settingsFile())
	if err != nil {
		t.Fatal(err)
	}
	return settings.Peek(b, key), string(b)
}

// Files of the machine on the host.
func (m *machine) cacheFile(ext string) string {
	return filepath.Join(live.cache, "vmchamp", "projects", m.key+ext)
}
func (m *machine) bridgeLogPath() string { return m.cacheFile(".bridge.log") }
func (m *machine) homeDir() string       { return filepath.Join(live.data, "vmchamp", "home", m.key) }

// sshSetup is where m's ssh entries are and what its aliases are: its
// config dir is its XDG_CONFIG_HOME's, not the default, so its entries
// are in a subdir of their own and its aliases carry the setup's ID
// (runcfg.Setup).
func (m *machine) sshSetup() runcfg.Setup {
	dir := m.confDir
	if dir == "" {
		dir = filepath.Join(m.config, "vmchamp")
	}
	return runcfg.SetupOf(cmp.Or(m.home, live.home), dir)
}
func (m *machine) sshConf() string { return filepath.Join(m.sshSetup().Dir, m.name+".conf") }

// setupID is the long ID of m's setup (project.SetupHash), in its
// machine's name and label (engine.SetupLabel); "" in the default setup.
func (m *machine) setupID() string {
	if s := m.sshSetup(); s.Own {
		return strings.TrimPrefix(filepath.Base(s.Dir), "setup-")
	}
	return ""
}

// vmName is m's machine name (project.Project.VM): vmchamp-ID-NAME.
func (m *machine) vmName() string {
	if id := m.setupID(); id != "" {
		return "vmchamp-" + id + "-" + m.name
	}
	return "vmchamp-" + m.name
}

// alias is m's ssh alias (NAME.ID.vmchamp), rootAlias root's
// (root.NAME.ID.vmchamp), openAlias the editors' (open.NAME.ID.vmchamp).
func (m *machine) alias() string     { return m.sshSetup().Alias(m.name) }
func (m *machine) rootAlias() string { return m.sshSetup().RootAlias(m.name) }
func (m *machine) openAlias() string { return m.sshSetup().OpenAlias(m.name) }
func (m *machine) vmDir() string {
	return filepath.Join(live.cache, "vmchamp", "vm", "machines", m.vmName())
}

// runtimeDir is the vm machine's runtime dir (engine.vmRuntimePath).
func (m *machine) runtimeDir() string {
	sum := sha256.Sum256([]byte(m.vmName()))
	return filepath.Join(live.run, "vmchamp", hex.EncodeToString(sum[:])[:12])
}

// pidOf is the pid in the runtime dir's pidfile name, 0 if none.
func (m *machine) pidOf(name string) int {
	b, err := os.ReadFile(filepath.Join(m.runtimeDir(), name))
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid
}

// run runs vmchamp args in the project dir without a terminal and
// returns its output, escapes stripped.
func (m *machine) run(t testing.TB, timeout time.Duration, args ...string) (string, error) {
	t.Helper()
	return m.runEnv(t, timeout, nil, args...)
}

func (m *machine) runEnv(t testing.TB, timeout time.Duration, env []string, args ...string) (string, error) {
	t.Helper()
	return m.runIn(t, m.dir, timeout, env, args...)
}

// runIn is runEnv in another dir than the project's.
func (m *machine) runIn(t testing.TB, dir string, timeout time.Duration, env []string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, live.bin, args...)
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, m.env...), env...)
	cmd.Stdin = nil
	cmd.WaitDelay = 10 * time.Second // a helper it left holding the pipe
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	t0 := time.Now()
	err := cmd.Run()
	text := clean(out.String())
	if ctx.Err() != nil {
		err = fmt.Errorf("timed out after %v: %w", timeout, err)
	}
	m.record(fmt.Sprintf("$ vmchamp %s (%v, err %v)\n%s", strings.Join(args, " "), time.Since(t0).Round(100*time.Millisecond), err, text))
	t.Logf("%s: vmchamp %s: %v%s", m.name, strings.Join(args, " "), time.Since(t0).Round(100*time.Millisecond), errText(err))
	return text, err
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return " (" + err.Error() + ")"
}

func (m *machine) record(s string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.outputs = append(m.outputs, s)
	if len(m.outputs) > 12 {
		m.outputs = m.outputs[len(m.outputs)-12:]
	}
}

// must is run that fails the test on an error.
func (m *machine) must(t testing.TB, timeout time.Duration, args ...string) string {
	t.Helper()
	out, err := m.run(t, timeout, args...)
	if err != nil {
		t.Fatalf("%s: vmchamp %s: %v\n%s", m.name, strings.Join(args, " "), err, indent(out))
	}
	return out
}

// start runs vmchamp start --detach --yes (yes to any question, e.g.
// rebuilding an old base) and checks the machine runs. Tests that want
// start's refusal of a question run start --detach themselves.
func (m *machine) start(t testing.TB, timeout time.Duration) string {
	t.Helper()
	out := m.must(t, timeout, "start", "--detach", "--yes")
	m.wantRunning(t, "start", out)
	return out
}

// wantRunning fails t (fatally) unless unattended status says m runs;
// what and out are the command before it, for the log.
func (m *machine) wantRunning(t testing.TB, what, out string) {
	t.Helper()
	if st := m.statusJSON(t); st.State != "running" {
		t.Fatalf("%s: after %s the machine is %q, not running:\n%s", m.name, what, st.State, indent(out))
	}
}

// ssh runs cmd in the machine via the ssh config entry vmchamp wrote.
func (m *machine) ssh(t testing.TB, timeout time.Duration, cmd string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, "ssh", "-F", m.sshConf(), "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=3", m.alias(), cmd)
	c.Env = m.env
	c.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	if ctx.Err() != nil {
		err = fmt.Errorf("timed out after %v: %w", timeout, err)
	}
	return clean(out.String()), err
}

// sh is ssh that fails the test on an error.
func (m *machine) sh(t testing.TB, cmd string) string {
	t.Helper()
	out, err := m.ssh(t, sshTimeout, cmd)
	if err != nil {
		t.Fatalf("%s: ssh %q: %v\n%s", m.name, cmd, err, indent(out))
	}
	return out
}

// bootIDCmd prints what tells one boot from the next: the kernel's boot
// id (a container's is the host's) and PID 1's start time (a VM's may
// repeat).
const bootIDCmd = `echo "$(cat /proc/sys/kernel/random/boot_id)-$(cut -d' ' -f22 /proc/1/stat)"`

var bootIDRe = regexp.MustCompile(`^[0-9a-f-]{36}-[0-9]+$`)

// bootID is the machine's boot id (bootIDCmd), "" if ssh fails.
func (m *machine) bootID(t testing.TB) string {
	out, err := m.ssh(t, 15*time.Second, bootIDCmd)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// bridgeMark is where the bridge log ends now, for bridgeSince.
func (m *machine) bridgeMark() int64 {
	fi, err := os.Stat(m.bridgeLogPath())
	if err != nil {
		return 0
	}
	return fi.Size()
}

// bridgeSince is what the bridge logged after mark, also across a
// rotation into .1.
func (m *machine) bridgeSince(mark int64) string {
	cur, _ := os.ReadFile(m.bridgeLogPath())
	if int64(len(cur)) >= mark {
		return string(cur[mark:])
	}
	old, _ := os.ReadFile(m.bridgeLogPath() + ".1")
	if int64(len(old)) >= mark {
		return string(old[mark:]) + string(cur)
	}
	return string(cur)
}

// waitBridge waits until the bridge logged each of res, in that order,
// after mark, and returns what it logged.
func (m *machine) waitBridge(t testing.TB, mark int64, timeout time.Duration, res ...string) string {
	t.Helper()
	var log string
	waitUntil(t, timeout, "the bridge log to show "+strings.Join(res, " → "), func() (bool, string) {
		log = m.bridgeSince(mark)
		_, ok := inOrder(log, res...)
		return ok, "bridge log since the mark:\n" + indent(tail(log, 30))
	})
	return log
}

// inOrder tells whether text matches each of res, one after another; it
// returns the index after the last match.
func inOrder(text string, res ...string) (int, bool) {
	at := 0
	for _, r := range res {
		loc := regexp.MustCompile(r).FindStringIndex(text[at:])
		if loc == nil {
			return at, false
		}
		at += loc[1]
	}
	return at, true
}

// waitUntil polls f every half second (backing off to 2 s) until it is
// true or timeout passed; then the test fails with f's last detail.
func waitUntil(t testing.TB, timeout time.Duration, what string, f func() (bool, string)) {
	t.Helper()
	end := time.Now().Add(timeout)
	wait := 500 * time.Millisecond
	for {
		ok, detail := f()
		if ok {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("waited %v for %s%s", timeout, what, prefixed("\n", detail))
		}
		time.Sleep(wait)
		wait = min(wait*3/2, 2*time.Second)
	}
}

func prefixed(p, s string) string {
	if s == "" {
		return ""
	}
	return p + s
}

// diagnose logs why a test of m failed: the last commands' output and
// the ends of the bridge log and, on vm, the console and helper logs.
func (m *machine) diagnose(t testing.TB) {
	m.mu.Lock()
	outs := append([]string{}, m.outputs...)
	m.mu.Unlock()
	var b strings.Builder
	fmt.Fprintf(&b, "==== diagnosis of %s (%s %s, network %q)\n", m.name, m.backend, m.distro.Name, m.network)
	for _, o := range outs[max(0, len(outs)-4):] {
		fmt.Fprintf(&b, "---- %s\n", tail(o, 25))
	}
	if log, err := os.ReadFile(m.bridgeLogPath()); err == nil {
		fmt.Fprintf(&b, "---- bridge log (end)\n%s\n", tail(string(log), 40))
	}
	if m.backend == "vm" {
		if log, err := os.ReadFile(filepath.Join(m.vmDir(), "console.log")); err == nil {
			fmt.Fprintf(&b, "---- console (end)\n%s\n", tail(clean(string(log)), 30))
		}
		// How forwards to the guest failed: refused (no sshd) or timeout
		// (no network).
		if log, err := os.ReadFile(filepath.Join(m.vmDir(), "netd.log")); err == nil && len(log) > 0 {
			fmt.Fprintf(&b, "---- netd.log (end)\n%s\n", tail(string(log), 15))
		}
		for _, f := range []string{"vsockd.log", "qemu.err", "netd.err"} {
			if log, err := os.ReadFile(filepath.Join(m.runtimeDir(), f)); err == nil && len(log) > 0 {
				fmt.Fprintf(&b, "---- %s (end)\n%s\n", f, tail(string(log), 10))
			}
		}
	}
	t.Log(b.String())
}

// finish ends the machine's part in t: on failure diagnose once (while
// the logs exist), then forceRemove.
func (m *machine) finish(t testing.TB) {
	m.mu.Lock()
	diagnose := t.Failed() && !m.diagnosed
	m.diagnosed = m.diagnosed || diagnose
	m.mu.Unlock()
	if diagnose {
		m.diagnose(t)
	}
	m.forceRemove()
}

// forceRemove removes the machine if not gone yet: rm --force in a
// terminal, then kills leftover processes and removes the container.
func (m *machine) forceRemove() {
	m.mu.Lock()
	removed := m.removed
	m.removed = true
	m.mu.Unlock()
	if !removed {
		if !live.hurry.Load() {
			rmTerminal(m, 3*time.Minute, "rm", "--force")
		}
		killUnder(m.markers()...)
		if m.backend != "vm" {
			engineCmd(m.backend, 30*time.Second, "rm", "-f", m.vmName())
		} else if live.hurry.Load() {
			// Its disk may be in a kept cache; else the root goes anyway.
			removeAll(m.vmDir())
		}
	}
	m.releaseSlot()
}

func (m *machine) releaseSlot() {
	m.slotMu.Lock()
	defer m.slotMu.Unlock()
	if m.slot {
		live.slots.release()
		m.slot = false
	}
	if m.main {
		live.mains.release()
		m.main = false
	}
}

// newMachinePair is newMachine of a and b for a story that runs both at
// once: one story at a time takes its two slots, so that two stories never
// each hold one and wait for the other's.
func newMachinePair(t *testing.T, a, b machineOpts) (*machine, *machine) {
	t.Helper()
	live.pairMu.Lock()
	defer live.pairMu.Unlock()
	return newMachine(t, a), newMachine(t, b)
}

// markers are paths in the argv of the machine's processes on the host.
func (m *machine) markers() []string {
	marks := []string{m.dir + "/", m.sshConf(), m.homeDir() + "/"}
	if m.backend == "vm" {
		marks = append(marks, m.runtimeDir()+"/", m.vmDir()+"/")
	} else {
		// A container's netd (network internet or all).
		marks = append(marks, m.netdMark())
	}
	return marks
}

// clean takes terminal escapes and carriage returns out of s.
func clean(s string) string {
	s = ansiRe.ReplaceAllString(s, "")
	return strings.ReplaceAll(s, "\r", "")
}

var ansiRe = regexp.MustCompile(`\x1b(\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)|[()][0-9A-Za-z]|[=>78])`)

func indent(s string) string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return "    (nothing)"
	}
	return "    " + strings.ReplaceAll(s, "\n", "\n    ")
}

// tail is the last n lines of s.
func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = append([]string{fmt.Sprintf("[... %d lines]", len(lines)-n)}, lines[len(lines)-n:]...)
	}
	return strings.Join(lines, "\n")
}

// runLabel is the engine.TestRunLabel value for images and volumes
// vmchamp makes: the run's root, whose cleanup removes them, or with a
// kept cache the cache dir, so engine bases and layers stay for the next
// run like vm disks do (until freshCache).
func (s *suite) runLabel() string {
	if cfg.cache != "" {
		return cfg.cache
	}
	return s.root
}

// environ is vmchamp's environment for backend: the user's, with
// everything that would reach outside the run replaced.
func (s *suite) environ(backend string) []string {
	passVMChamp := map[string]bool{"VMCHAMP_QEMU": true, "VMCHAMP_VIRTIOFSD": true, "VMCHAMP_VSOCKD": true}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasPrefix(k, "VMCHAMP_") && !passVMChamp[k],
			strings.HasPrefix(k, "XDG_"), strings.HasPrefix(k, "DOCKER_"), strings.HasPrefix(k, "CONTAINER_"),
			strings.HasPrefix(k, "GIT_"), strings.HasPrefix(k, "SSH_"), strings.HasPrefix(k, "DBUS_"):
			continue
		}
		switch k {
		case "HOME", "PATH", "DISPLAY", "WAYLAND_DISPLAY", "EDITOR", "VISUAL", "PAGER", "LESS", "TERM":
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"HOME="+s.home,
		"XDG_CACHE_HOME="+s.cache,
		"XDG_CONFIG_HOME="+s.config,
		"XDG_DATA_HOME="+s.data,
		"XDG_RUNTIME_DIR="+s.run,
		"PATH="+s.fakeBin+":"+os.Getenv("PATH"),
		"WAYLAND_DISPLAY=vmchamp-live-fake",
		// The bridge's notices: to the fake server, not the user.
		"DBUS_SESSION_BUS_ADDRESS="+s.bus,
		"VMCHAMP_EDITOR=zed",
		"EDITOR="+filepath.Join(s.fakeBin, "editor-none"),
		"PAGER=cat",
		"TERM=dumb",
		// Labels its images and volumes for cleanEngine (runLabel).
		engine.TestRunEnv+"="+s.runLabel(),
	)
	switch backend {
	case "vm":
		// Build bases in the QEMU builder, never on a host engine; cap
		// the console log at consoleMax.
		env = append(env, "VMCHAMP_ENGINE=vm", "VMCHAMP_CONSOLE_MAX="+strconv.Itoa(consoleMax))
	case "docker":
		env = append(env, "DOCKER_HOST="+cfg.dockerURL, "DOCKER_CONFIG="+filepath.Join(s.root, "dockercfg"))
	case "podman":
		env = append(env, "DOCKER_HOST="+cfg.podmanURL, "DOCKER_CONFIG="+filepath.Join(s.root, "dockercfg"))
	}
	return env
}

// stepper runs a story's steps in order, skipping the rest once one fails
// (they build on it) or the deadline passed.
type stepper struct {
	t        *testing.T
	deadline time.Time
	failed   string
}

func (s *stepper) step(name string, f func(t *testing.T)) bool {
	why := ""
	switch {
	case s.failed != "":
		why = "after " + s.failed + " failed"
	case s.late() != "":
		why = s.late()
	}
	if why != "" {
		s.t.Run(name, func(t *testing.T) { t.Skip(why) })
		return false
	}
	if !s.t.Run(name, f) {
		s.failed = name
		return false
	}
	return true
}

// check is a step later steps do not build on: its failure skips nothing.
func (s *stepper) check(name string, f func(t *testing.T)) {
	failed := s.failed
	s.step(name, f)
	if failed == "" {
		s.failed = ""
	}
}
