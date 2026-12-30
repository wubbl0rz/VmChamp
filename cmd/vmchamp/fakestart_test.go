package main

// Commands driven on fake backends (engine.SwapBackend) and the seams in
// seams.go, to check what start, stop, network, status, self rebuild and
// self upgrade print without a live run.

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// cmdBackend keeps machines in memory; Up labels a vm like the vm backend
// (vmLabels) and every machine gets the fake sshd's port.
type cmdBackend struct {
	name    string
	caps    engine.Caps
	sshPort int
	mu      sync.Mutex
	ms      map[string]*engine.Machine
	execs   int
	// bootErr fails Boot; boots and stops count the calls.
	bootErr      error
	boots, stops int
	// disks answers DiskSizes.
	disks map[string]engine.Disk
}

// fakeBackends swaps both backends for a cmdBackend until the test ends.
// The vm fake's Kind is not KindVM: settings would refuse KindVM on a host
// without QEMU.
func fakeBackends(t *testing.T, sshPort int) (vm, ctr *cmdBackend) {
	t.Helper()
	vmCaps := engine.CapsOf(engine.BackendVM)
	vmCaps.Kind = 0
	vm = &cmdBackend{name: engine.BackendVM, caps: vmCaps, sshPort: sshPort, ms: map[string]*engine.Machine{}}
	ctr = &cmdBackend{name: engine.BackendContainer, caps: engine.CapsOf(engine.BackendContainer), sshPort: sshPort, ms: map[string]*engine.Machine{}}
	t.Cleanup(engine.SwapBackend(vm))
	t.Cleanup(engine.SwapBackend(ctr))
	return vm, ctr
}

func (f *cmdBackend) Name() string      { return f.name }
func (f *cmdBackend) Caps() engine.Caps { return f.caps }

// copyOf gives m its own labels map, as a real backend listing would.
func (f *cmdBackend) copyOf(m *engine.Machine) *engine.Machine {
	c := *m
	c.Labels = maps.Clone(m.Labels)
	return &c
}

func (f *cmdBackend) VM(_ context.Context, _ io.Writer, name string) (*engine.Machine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m, ok := f.ms[name]; ok {
		return f.copyOf(m), nil
	}
	return nil, nil
}

func (f *cmdBackend) set(name string, change func(m *engine.Machine)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f.ms[name])
}

func (f *cmdBackend) ports() []engine.PortMapping {
	return []engine.PortMapping{{Guest: 22, Host: f.sshPort, Protocol: "tcp"}}
}

func (f *cmdBackend) Up(_ context.Context, _ io.Writer, o engine.UpOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := map[string]string{
		engine.SettingLabel("nested"):  strconv.FormatBool(o.Nested),
		engine.SettingLabel("balloon"): strconv.FormatBool(o.Balloon),
		engine.SettingLabel("network"): o.Network,
		engine.SettingLabel("persist"): "true",
		engine.SettingLabel("cpus"):    strconv.Itoa(o.CPUs),
		engine.SettingLabel("memory"):  strconv.Itoa(o.MemMiB),
		engine.SettingLabel("disk"):    strconv.Itoa(o.DiskGiB),
	}
	maps.Copy(l, o.Labels)
	engine.MarkSetup(l) // as both real backends
	pk, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	sp, err := ssh.NewPublicKey(pk)
	if err != nil {
		return err
	}
	l[engine.HostKeyLabel] = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp)))
	f.ms[o.Name] = &engine.Machine{Name: o.Name, State: "running", Labels: l, Backend: f.name, PortMappings: f.ports()}
	return nil
}

func (f *cmdBackend) Boot(_ context.Context, _ io.Writer, m *engine.Machine) error {
	f.boots++
	if f.bootErr != nil {
		return f.bootErr
	}
	f.set(m.Name, func(m *engine.Machine) { m.State, m.PortMappings = "running", f.ports() })
	return nil
}

func (f *cmdBackend) Stop(_ context.Context, _ io.Writer, name string) error {
	f.stops++
	f.set(name, func(m *engine.Machine) { m.State, m.PortMappings = "exited", nil })
	return nil
}

func (f *cmdBackend) Down(_ context.Context, _ io.Writer, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.ms, name)
	return nil
}

// Exec only counts calls, e.g. Setup's script.
func (f *cmdBackend) Exec(context.Context, io.Writer, string, engine.ExecOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execs++
	return nil
}

func (f *cmdBackend) Stats(context.Context, []string) map[string]engine.Usage { return nil }

func (f *cmdBackend) DiskSizes(_ context.Context, names []string) map[string]engine.Disk {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]engine.Disk{}
	for _, n := range names {
		if d, ok := f.disks[n]; ok {
			out[n] = d
		}
	}
	return out
}

func (f *cmdBackend) Machines(context.Context) ([]engine.Machine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ms []engine.Machine
	for _, m := range f.ms {
		ms = append(ms, *f.copyOf(m))
	}
	return ms, nil
}

func (f *cmdBackend) Resize(context.Context, io.Writer, string, engine.Sizes, map[string]string) error {
	return nil
}

// fakeSSHD answers every connection with an ssh banner (engine.SSHUp).
func fakeSSHD(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			io.WriteString(c, "SSH-2.0-fake\r\n")
			c.Close()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

// plainOut returns what f writes to stdout, without escape sequences.
func plainOut(t *testing.T, f func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	got := make(chan string)
	go func() { b, _ := io.ReadAll(r); got <- string(b) }()
	ferr := f()
	os.Stdout = old
	w.Close()
	var lines []string
	for l := range strings.Lines(<-got) {
		lines = append(lines, ui.Plain(l))
	}
	return strings.Join(lines, "\n"), ferr
}

func wantSaid(t *testing.T, what, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("%s: no %q in:\n%s", what, w, out)
		}
	}
}

// fakeEnv is a project on the fake backends with a recorded vm base disk,
// so start creates its machine without a build.
type fakeEnv struct {
	p      *project.Project
	vm     *cmdBackend
	ctr    *cmdBackend
	ctx    context.Context
	conf   string // the settings file
	stdout string // the first start's
}

// fakeProject is fakeEnv after a first start. Stdin is /dev/null and no
// bridge process starts.
func fakeProject(t *testing.T) *fakeEnv {
	t.Helper()
	isolatedProject(t) // the XDG dirs
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "none.sock"))
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	oldIn := os.Stdin
	os.Stdin = null
	t.Cleanup(func() { os.Stdin = oldIn; null.Close() })
	fakeBridgeOff(t)

	e := &fakeEnv{ctx: context.Background()}
	e.vm, e.ctr = fakeBackends(t, fakeSSHD(t))
	dir := filepath.Join(t.TempDir(), "fakeapp")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	e.p = project.At(dir)
	if e.conf, err = e.p.SettingsFile(); err != nil {
		t.Fatal(err)
	}
	e.writeSettings(t, "all")
	s, err := settings.Load(e.conf)
	if err != nil || s == nil {
		t.Fatalf("settings: %v", err)
	}
	s.TakeHost(settings.DetectHost()) // as start: the base's variant
	// A freshly built base disk for findBase.
	bases, err := engine.VMBasesDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"root.raw", "vmlinuz", "initrd"} {
		os.MkdirAll(filepath.Join(bases, "d0"), 0o755)
		if err := os.WriteFile(filepath.Join(bases, "d0", f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b := engine.Base{ID: "sha256:" + strings.Repeat("ab", 32), Built: time.Now().UTC().Format(time.RFC3339), Disk: "d0"}
	if err := engine.SetBase("docker:fake", baseRef(e.p, s), b, false); err != nil {
		t.Fatal(err)
	}
	if e.stdout, err = plainOut(t, func() error { return start(e.ctx, []string{"--detach", "-m", dir}) }); err != nil {
		t.Fatalf("first start: %v\n%s", err, e.stdout)
	}
	return e
}

// fakeBridgeOff keeps start from spawning a bridge process.
func fakeBridgeOff(t *testing.T) {
	t.Helper()
	old := spawnBridgeProc
	spawnBridgeProc = func(*project.Project, string) (<-chan struct{}, error) { return nil, fmt.Errorf("no bridge in tests") }
	oldStart := bridgeStart
	bridgeStart = func(*project.Project, bool) (bool, error) { return false, nil } // one serves it
	t.Cleanup(func() { spawnBridgeProc, bridgeStart = old, oldStart })
}

func (e *fakeEnv) writeSettings(t *testing.T, network string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(e.conf), 0o755)
	conf := "backend = \"vm\"\ndistro = \"debian\"\ncpus = 1\nmemory = 1024\nnetwork = \"" + network + "\"\n"
	if err := os.WriteFile(e.conf, []byte(conf), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e *fakeEnv) run(t *testing.T, cmd func(context.Context, []string) error, args ...string) string {
	t.Helper()
	out, err := plainOut(t, func() error { return cmd(e.ctx, args) })
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

// start reports creating, starting, restarting netd, switching the network
// in place, and ready.
func TestStartSays(t *testing.T) {
	e := fakeProject(t)
	name, dir := e.p.Name, e.p.Dir
	wantSaid(t, "new machine", e.stdout, name+": creating the machine", name+"  ready in ", "· ssh "+thisSetup().Alias(name))
	if m, _ := e.vm.VM(e.ctx, io.Discard, e.p.VM()); m == nil || !m.Running() || e.vm.execs == 0 {
		t.Fatalf("no machine running and set up: %+v", m)
	}

	e.vm.set(e.p.VM(), func(m *engine.Machine) { m.State = "exited" })
	out := e.run(t, start, "--detach", "-m", dir)
	wantSaid(t, "stopped machine", out, name+": starting the machine", name+"  ready in ")
	if strings.Contains(out, "creating the machine") {
		t.Errorf("stopped machine made anew:\n%s", out)
	}

	// netd gone (Machine.NetdDown).
	restarts := 0
	defer func(f func(context.Context, *engine.Machine) error) { netdRestart = f }(netdRestart)
	netdRestart = func(_ context.Context, m *engine.Machine) error {
		restarts++
		e.vm.set(m.Name, func(m *engine.Machine) { m.NetdDown = false })
		return nil
	}
	e.vm.set(e.p.VM(), func(m *engine.Machine) { m.NetdDown = true })
	out = e.run(t, start, "--detach", "-m", dir)
	wantSaid(t, "netd down", out, name+": starting its network again", name+"  ready in ")
	if restarts != 1 {
		t.Errorf("netd started %d times", restarts)
	}

	// Made in filtered, the settings now say all: netd switches in place.
	defer func(f func(context.Context, *engine.Machine, string) error) { netdSwitch = f }(netdSwitch)
	var switched []string
	netdSwitch = func(_ context.Context, m *engine.Machine, to string) error {
		switched = append(switched, to)
		l := maps.Clone(m.Labels)
		l[engine.SettingLabel("network")] = to
		m.Labels = l
		e.vm.set(m.Name, func(m *engine.Machine) { m.Labels = maps.Clone(l) })
		return nil
	}
	e.vm.set(e.p.VM(), func(m *engine.Machine) { m.Labels[engine.SettingLabel("network")] = engine.NetFiltered })
	out = e.run(t, start, "--detach", "-m", dir)
	wantSaid(t, "network switched", out, name+": switching the network to all", name+"  network filtered → all, applied now", name+"  ready in ")
	if len(switched) != 1 || switched[0] != engine.NetAll {
		t.Errorf("switched %q", switched)
	}
}

func TestStopSays(t *testing.T) {
	e := fakeProject(t)
	out := e.run(t, stop, "-m", e.p.Dir)
	if want := "stopped " + e.p.Name; !strings.Contains(out, want) {
		t.Errorf("no %q in:\n%s", want, out)
	}
	if m, _ := e.vm.VM(e.ctx, io.Discard, e.p.VM()); m == nil || m.Running() {
		t.Errorf("machine %+v", m)
	}
	out = e.run(t, stop, "-m", e.p.Dir)
	wantSaid(t, "stopped already", out, e.p.Name+" is exited already")
}

// setup network=MODE switches a running machine at once;
// network=all-until-stop switches netd alone (the setting and the record
// stay), status shows it and the mode the next start has; network=MODE of
// its own ends it.
func TestNetworkAndStatusSay(t *testing.T) {
	e := fakeProject(t)
	defer func(f func(context.Context, *engine.Machine, string) error) { netdSwitch = f }(netdSwitch)
	netdSwitch = func(_ context.Context, m *engine.Machine, to string) error {
		m.Labels = maps.Clone(m.Labels)
		m.Labels[engine.SettingLabel("network")] = to
		e.vm.set(m.Name, func(vm *engine.Machine) { vm.Labels = maps.Clone(m.Labels) })
		return nil
	}
	out := e.run(t, setup, "-m", e.p.Dir, "network=internet")
	wantSaid(t, "network internet", out, e.p.Name+"  network all → internet, applied now")

	netdNow := ""
	defer func(f func(context.Context, *engine.Machine) (string, bool)) { netdState = f }(netdState)
	netdState = func(_ context.Context, m *engine.Machine) (string, bool) {
		return cmp.Or(netdNow, m.Labels[engine.SettingLabel("network")]), true
	}
	defer func(f func(context.Context, *engine.Machine, string) error) { netdUntilStop = f }(netdUntilStop)
	netdUntilStop = func(_ context.Context, m *engine.Machine, to string) error {
		netdNow = to
		return nil
	}
	out = e.run(t, setup, "-m", e.p.Dir, "network=all-until-stop")
	wantSaid(t, "until stop", out, e.p.Name+"  network internet → all until stop, then internet again")
	if netdNow != engine.NetAll {
		t.Errorf("netd has %q", netdNow)
	}
	if s, _ := settings.Load(e.conf); s == nil || s.Network != engine.NetInternet {
		t.Errorf("the setting changed: %+v", s)
	}

	defer func(s []func(*check.Env) check.Section) { statusSections = s }(statusSections)
	statusSections = nil
	out = e.run(t, status, "-m", e.p.Dir)
	wantSaid(t, "status", out, "all (until stop, then internet)")
	wantSaid(t, "status", out, "· vmchamp setup -m "+shellWord(e.p.Dir)+" network=internet ends it")

	out = e.run(t, setup, "-m", e.p.Dir, "network=internet")
	wantSaid(t, "ended", out, e.p.Name+"  network all → internet now, the switch until stop ended")
	if netdNow != engine.NetInternet {
		t.Errorf("netd has %q after the end", netdNow)
	}
}

// A netd that keeps ending is restarted ever later and a bounded number of
// times; one that stayed up starts the count anew.
func TestNetdRetry(t *testing.T) {
	r := &netdRetry{every: 5 * time.Second, stable: time.Minute}
	t0 := time.Unix(1000, 0)
	now, said := t0, 0
	var at []int
	for range 200 {
		due, last := r.due(now)
		if last {
			said++
		}
		if due {
			at = append(at, int(now.Sub(t0)/time.Second))
			r.tried(now)
			r.alive(now.Add(time.Second)) // up, but not for long
		}
		now = now.Add(5 * time.Second)
	}
	if want := []int{0, 10, 30, 70, 150, 310}; !slices.Equal(at, want) || said != 1 {
		t.Errorf("restarts at %v (want %v), gave up %d times", at, want, said)
	}
	r.alive(now)
	r.alive(now.Add(30 * time.Second))
	if due, last := r.due(now.Add(31 * time.Second)); due || last {
		t.Error("a short life ends the giving up")
	}
	r.alive(now.Add(40 * time.Second))
	r.alive(now.Add(100 * time.Second))
	if due, _ := r.due(now.Add(101 * time.Second)); !due {
		t.Error("not restarted after a long life")
	}
}

// The bridge restarts a machine's dead netd and says so.
func TestWatchNetdSays(t *testing.T) {
	p := isolatedProject(t)
	_, ctr := fakeBackends(t, 0)
	ctr.ms[p.VM()] = &engine.Machine{Name: p.VM(), State: "running", Backend: engine.BackendContainer, NetdDown: true,
		Labels: map[string]string{engine.SettingLabel("network"): engine.NetInternet}}
	defer func(f func(context.Context, *engine.Machine) error) { netdRestart = f }(netdRestart)
	netdRestart = func(_ context.Context, m *engine.Machine) error {
		ctr.set(m.Name, func(m *engine.Machine) { m.NetdDown = false })
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var said []string
	watchNetd(ctx, ctr, p, time.Millisecond, func(f string, a ...any) {
		said = append(said, fmt.Sprintf(f, a...))
		cancel()
	})
	if len(said) != 1 || said[0] != "its network (netd) was gone: started it again" {
		t.Errorf("said %q", said)
	}
}

// self rebuild rebuilds each base and says what the next start will ask.
func TestSelfRebuildSays(t *testing.T) {
	e := fakeProject(t)
	defer func(f func(context.Context, *ui.Task, string, string) (*engineConn, func(), error)) {
		rebuildConnect = f
	}(rebuildConnect)
	rebuildConnect = func(context.Context, *ui.Task, string, string) (*engineConn, func(), error) {
		return &engineConn{engine: "docker:fake"}, func() {}, nil
	}
	defer func(f func(context.Context, *ui.Task, *engineConn, *project.Project, *settings.Settings) (engine.Base, error)) {
		rebuildBuild = f
	}(rebuildBuild)
	built := 0
	rebuildBuild = func(context.Context, *ui.Task, *engineConn, *project.Project, *settings.Settings) (engine.Base, error) {
		built++
		return engine.Base{ID: "sha256:" + strings.Repeat("cd", 32)}, nil
	}
	out := e.run(t, selfRebuild)
	wantSaid(t, "self rebuild", out, "rebuilt debian, vm", "· cdcdcdcdcdcd · for "+e.p.Name,
		"the next vmchamp start of each project offers its machine the new base")
	if built != 1 {
		t.Errorf("built %d bases", built)
	}
}
