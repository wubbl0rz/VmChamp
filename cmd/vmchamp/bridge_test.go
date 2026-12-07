package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func TestBridgeSSH(t *testing.T) {
	got := bridgeSSH("/usr/bin/ssh", "/h/.ssh/vmchamp/app.conf", "app")
	want := []string{
		"/usr/bin/ssh", "-F", "/h/.ssh/vmchamp/app.conf", "-T", "-a", "-x",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-o", "ExitOnForwardFailure=yes",
		"app", plan.OpenCommand, "--serve",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	// The alias ends the options: what follows is the remote command.
	if i := slices.Index(got, "app"); i != len(got)-3 {
		t.Errorf("alias at %d", i)
	}
	for _, a := range got {
		if strings.Contains(a, "ForwardAgent=yes") || a == "-A" || a == "-X" || a == "-Y" || a == "-t" {
			t.Errorf("forbidden %q", a)
		}
	}
}

func TestFetchSSH(t *testing.T) {
	got := fetchSSH("/usr/bin/ssh", "/h/.ssh/vmchamp/app.conf", "app", "4711")
	want := []string{
		"/usr/bin/ssh", "-F", "/h/.ssh/vmchamp/app.conf", "-T", "-a", "-x",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-o", "ExitOnForwardFailure=yes",
		"app", plan.OpenCommand, "--copied", "4711",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

func TestForwardSSH(t *testing.T) {
	got := forwardSSH("/usr/bin/ssh", "/h/.ssh/vmchamp/app.conf", "app", "127.0.0.1:8080:127.0.0.1:3000")
	want := []string{
		"/usr/bin/ssh", "-F", "/h/.ssh/vmchamp/app.conf", "-N", "-T", "-a", "-x",
		"-o", "BatchMode=yes",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-o", "ExitOnForwardFailure=yes",
		"-L", "127.0.0.1:8080:127.0.0.1:3000",
		"app",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

// A change saved by the filter view counts for a running machine's
// netd at once (it reads the file by egress.File, as `vmchamp internal
// netd --rules`): a flow right after it, and one right after taking it
// out again, see the new rules.
func TestSavedRulesLive(t *testing.T) {
	p := isolatedProject(t)
	path, err := p.SafeRulesFile()
	if err != nil {
		t.Fatal(err)
	}
	f := egress.NewFilter(egress.File(path, nil, nil), nil)
	vet := func() error { return f.VetAddr(netip.MustParseAddrPort("203.0.113.7:443"), "tcp") }
	if err := vet(); err == nil {
		t.Fatal("allowed before the change")
	}
	env := &tuiEnv{p: p}
	if err := env.WriteRules([]byte("allow ip/tcp 203.0.113.7/32:443\nallow ip/tcp github.com:22\n")); err != nil {
		t.Fatal(err)
	}
	if err := vet(); err != nil {
		t.Fatalf("right after the save: %v", err)
	}
	if err := env.WriteRules([]byte("allow ip/tcp github.com:22\n")); err != nil {
		t.Fatal(err)
	}
	if err := vet(); err == nil {
		t.Error("allowed right after taking it out")
	}
}

func TestSSHAlive(t *testing.T) {
	serve := func(banner string) int {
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
				c.Write([]byte(banner))
				c.Close()
			}
		}()
		return l.Addr().(*net.TCPAddr).Port
	}
	at := func(state string, port int) func(context.Context) (*engine.Machine, error) {
		return func(context.Context) (*engine.Machine, error) {
			return &engine.Machine{Name: "vmchamp-app", State: state, PortMappings: []engine.PortMapping{{Guest: 22, Host: port}}}, nil
		}
	}
	ctx := context.Background()
	if !sshAlive(ctx, at("running", serve("SSH-2.0-OpenSSH\r\n"))) {
		t.Error("sshd: not alive")
	}
	if sshAlive(ctx, at("running", serve(""))) {
		t.Error("a port without sshd: alive")
	}
	if sshAlive(ctx, at("stopped", serve("SSH-2.0-OpenSSH\r\n"))) {
		t.Error("stopped: alive")
	}
	if sshAlive(ctx, func(context.Context) (*engine.Machine, error) { return nil, nil }) {
		t.Error("gone: alive")
	}
	if sshAlive(ctx, func(context.Context) (*engine.Machine, error) { return nil, errors.New("no engine") }) {
		t.Error("error: alive")
	}
	// Isolated but stopped: no way in, and no engine asked.
	if sshAlive(ctx, func(context.Context) (*engine.Machine, error) {
		return &engine.Machine{Backend: engine.BackendContainer, State: "stopped", Labels: map[string]string{engine.SettingLabel("network"): engine.NetFiltered}}, nil
	}) {
		t.Error("stopped isolated: alive")
	}
}

func TestOpenBridgeLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "app.bridge.log")
	f, err := openBridgeLog(path)
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(f, "one\n")
	f.Close()
	f, _ = openBridgeLog(path)
	io.WriteString(f, "two\n")
	f.Close()
	if b, _ := os.ReadFile(path); string(b) != "one\ntwo\n" {
		t.Errorf("not appended: %q", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	os.WriteFile(path, make([]byte, maxBridgeLog+1), 0o644)
	f, _ = openBridgeLog(path)
	io.WriteString(f, "new\n")
	f.Close()
	if b, _ := os.ReadFile(path); string(b) != "new\n" {
		t.Errorf("big log not rotated: %d bytes", len(b))
	}
	if fi, _ := os.Stat(bridge.Old(path)); fi == nil || fi.Size() != maxBridgeLog+1 {
		t.Errorf("rotated part: %v", fi)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v after a 0644 one", fi.Mode().Perm())
	}
}

// The bridge process's stdout and stderr follow its log as it rotates:
// what it prints after a rotation lands in the new file.
func TestBridgeLogStdio(t *testing.T) {
	if os.Getenv("BRIDGE_LOG_CHILD") != "" {
		f, err := openBridgeLog(os.Getenv("BRIDGE_LOG_CHILD"))
		if err != nil {
			os.Exit(2)
		}
		var std []int
		for _, fd := range []int{1, 2} {
			if bridge.SameFD(fd, f.File()) {
				std = append(std, fd)
			}
		}
		f.OnRotate(func(n *os.File) {
			for _, fd := range std {
				dupTo(int(n.Fd()), fd)
			}
		})
		io.WriteString(f, strings.Repeat("x", 100)+"\n")
		io.WriteString(f, "after rotation\n")
		fmt.Fprintln(os.Stderr, "stderr follows")
		os.Exit(0)
	}
	path := filepath.Join(t.TempDir(), "b.log")
	lf, err := openBridgeLog(path)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestBridgeLogStdio$")
	cmd.Env = append(os.Environ(), "BRIDGE_LOG_CHILD="+path, "VMCHAMP_TEST_BRIDGE_LOG_MAX=50")
	cmd.Stdout, cmd.Stderr = lf.File(), lf.File()
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	lf.Close()
	b, _ := os.ReadFile(path)
	if string(b) != "after rotation\nstderr follows\n" {
		t.Errorf("new log %q", b)
	}
	if b, _ := os.ReadFile(bridge.Old(path)); !strings.HasPrefix(string(b), "xxx") {
		t.Errorf("old log %q", b)
	}
}

// shutBackend is a machine for shutDown: running until stopped.
type shutBackend struct {
	fakeBase
	running bool
	stops   int
}

func (f *shutBackend) VM(context.Context, io.Writer, string) (*engine.Machine, error) {
	state := "stopped"
	if f.running {
		state = "running"
	}
	return &engine.Machine{Name: "app", State: state}, nil
}

func (f *shutBackend) Stop(context.Context, io.Writer, string) error {
	f.stops++
	f.running = false
	return nil
}

// shutDown: a stopped machine (no container rebooted inside) or one
// running again is left alone, never stopped.
func TestShutDown(t *testing.T) {
	p := isolatedProject(t)
	for _, tc := range []struct {
		name    string
		running bool
		again   bool
		stops   int
		said    string
	}{
		{"vm powered off", false, false, 0, "stopped or gone"},
		{"started meanwhile", true, false, 0, "runs again: left alone"},
	} {
		b := &shutBackend{running: tc.running}
		var said []string
		say := func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) }
		if again := shutDown(context.Background(), b, p, say); again != tc.again || b.stops != tc.stops {
			t.Errorf("%s: again %v, %d stops; said %q", tc.name, again, b.stops, said)
		}
		if !strings.Contains(strings.Join(said, "\n"), tc.said) {
			t.Errorf("%s: said %q, want %q", tc.name, said, tc.said)
		}
	}
}

// slowEngine is a container engine for shutDown that answers from a
// script, one entry per ask (the last one repeats): "timeout" waits
// for the ask's deadline, "err" fails at once, else VM's state or
// RebootedStopped's "true"/"false".
type slowEngine struct {
	fakeBase
	states, rebooted []string
	asks             int
}

func (*slowEngine) Caps() engine.Caps { return engine.CapsOf(engine.BackendContainer) }

func (f *slowEngine) next(ctx context.Context, script *[]string) (string, error) {
	f.asks++
	s := (*script)[0]
	if len(*script) > 1 {
		*script = (*script)[1:]
	}
	switch s {
	case "timeout":
		<-ctx.Done()
		return "", ctx.Err()
	case "err":
		return "", errors.New("engine: broken pipe")
	}
	return s, nil
}

func (f *slowEngine) VM(ctx context.Context, _ io.Writer, name string) (*engine.Machine, error) {
	s, err := f.next(ctx, &f.states)
	if err != nil || s == "gone" {
		return nil, err
	}
	return &engine.Machine{Name: name, State: s}, nil
}

func (f *slowEngine) RebootedStopped(ctx context.Context, _ string) (bool, error) {
	s, err := f.next(ctx, &f.rebooted)
	return s == "true", err
}

// A container whose engine times out or fails is not taken for stopped
// or running: shutDown asks again, with backoff, and acts on the answer,
// whichever comes first; one still running (stopping to reboot) is
// watched until it stops. Only a state not known for engineWait, or one
// that runs on for settleWait, is left alone.
func TestShutDownSlowEngine(t *testing.T) {
	defer func(a, b, c, d, e, f time.Duration) {
		engineWait, engineRetryMin, engineRetryMax, engineAskTimeout, settleWait, settlePoll = a, b, c, d, e, f
	}(engineWait, engineRetryMin, engineRetryMax, engineAskTimeout, settleWait, settlePoll)
	engineRetryMin, engineRetryMax, engineAskTimeout, settlePoll = time.Millisecond, 5*time.Millisecond, 20*time.Millisecond, time.Millisecond
	engineWait, settleWait = 200*time.Millisecond, 100*time.Millisecond
	p := isolatedProject(t)
	for _, tc := range []struct {
		name             string
		states, rebooted []string
		again            bool
		said             []string
	}{
		{"times out, then stopped to reboot", []string{"timeout", "err", "stopped"}, []string{"timeout", "true"},
			true, []string{"asking for the machine's state: context deadline exceeded: asking again", "asked again for the machine's state", "asked again for whether the machine rebooted", "starting it again"}},
		{"errs, then stopped not to reboot", []string{"err", "stopped"}, []string{"err", "false"},
			false, []string{"asking for the machine's state: engine: broken pipe", "machine stopped or gone"}},
		// The race seen: Run ended while the container was still in its
		// shutdown for the reboot.
		{"still stopping, then stopped to reboot", []string{"running", "timeout", "running", "stopping", "stopped"}, []string{"true"},
			true, []string{"machine still runs: watching it", "asked again", "starting it again"}},
		{"runs on", []string{"running"}, []string{"true"},
			false, []string{"machine still runs", "machine runs again: left alone"}},
		{"gone", []string{"timeout", "gone"}, []string{"false"},
			false, []string{"machine stopped or gone"}},
		{"never known", []string{"err"}, []string{"true"},
			false, []string{"machine state not known: engine: broken pipe: left alone"}},
		{"stopped, rebooted never known", []string{"stopped"}, []string{"timeout"},
			false, []string{"asking whether the machine rebooted: context deadline exceeded", "machine stopped or gone"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &slowEngine{states: tc.states, rebooted: tc.rebooted}
			var said []string
			say := func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) }
			start := time.Now()
			again := shutDown(context.Background(), b, p, say)
			s := strings.Join(said, "\n")
			if again != tc.again {
				t.Errorf("again %v, want %v; said:\n%s", again, tc.again, s)
			}
			for _, want := range tc.said {
				if !strings.Contains(s, want) {
					t.Errorf("said:\n%s\nwant %q", s, want)
				}
			}
			if strings.Count(s, "asking for the machine's state:") > 2 {
				t.Errorf("says every ask:\n%s", s)
			}
			if took := time.Since(start); took > engineWait+settleWait+time.Second {
				t.Errorf("took %s", took)
			}
		})
	}
}

// holdBridgeLock is the test binary as a bridge that holds the lock at
// path (and is ready, if ready) without serving: it says "locked" and
// sleeps until killed.
func holdBridgeLock(path string, ready bool) {
	release, ok, err := bridge.Lock(path)
	if err != nil || !ok {
		fmt.Println("not locked", err)
		os.Exit(1)
	}
	defer release()
	if ready {
		if err := bridge.SetReady(path, true); err != nil {
			fmt.Println("not ready", err)
			os.Exit(1)
		}
	}
	fmt.Println("locked")
	time.Sleep(time.Minute)
	os.Exit(0)
}

// startHolder starts holdBridgeLock for p, in a session of its own as
// spawnBridge would, and waits until it holds the lock; exited closes
// once it ended.
func startHolder(t *testing.T, p *project.Project, ready bool) (cmd *exec.Cmd, exited chan struct{}) {
	t.Helper()
	lockPath, err := p.BridgeLockFile()
	if err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "VMCHAMP_TEST_BRIDGE_HOLD="+lockPath)
	if ready {
		cmd.Env = append(cmd.Env, "VMCHAMP_TEST_BRIDGE_READY=1")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited = make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	t.Cleanup(func() { cmd.Process.Signal(syscall.SIGCONT); cmd.Process.Kill(); <-exited })
	line := make([]byte, 7)
	if _, err := io.ReadFull(out, line); err != nil || string(line) != "locked\n" {
		t.Fatalf("holder: %q, %v", line, err)
	}
	return cmd, exited
}

// startBridge keeps a bridge that is ready, unless the machine was booted
// since; one not ready in bridgeTakeover (hung, stopped, waiting) it
// stops, and starts a new one, logging why, instead of waiting for it.
func TestStartBridgeTakeover(t *testing.T) {
	defer func(r, o time.Duration) { bridgeReady, bridgeTakeover = r, o }(bridgeReady, bridgeTakeover)
	bridgeReady, bridgeTakeover = 5*time.Second, 100*time.Millisecond
	for _, tc := range []struct {
		name          string
		ready, booted bool
		sigstop       bool
		kept          bool
		why           string
	}{
		{"ready", true, false, false, true, ""},
		{"not ready", false, false, false, false, "it is not ready after 100ms"},
		{"stopped", false, false, true, false, "it is not ready after 100ms"},
		{"stopped ready", true, false, true, false, "it is not ready after 100ms"},
		{"stopped ready, booted", true, true, true, false, "before this start"},
		{"ready, booted", true, true, false, false, "before this start"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := isolatedProject(t)
			old, oldExited := startHolder(t, p, tc.ready)
			if tc.sigstop {
				old.Process.Signal(syscall.SIGSTOP)
				waitStopped(t, old.Process.Pid)
			}
			spawned := 0
			defer func(f func(*project.Project, string) (<-chan struct{}, error)) { spawnBridgeProc = f }(spawnBridgeProc)
			spawnBridgeProc = func(p *project.Project, _ string) (<-chan struct{}, error) {
				spawned++
				_, exited := startHolder(t, p, true)
				return exited, nil
			}
			start := time.Now()
			started, err := startBridge(p, tc.booted)
			took := time.Since(start)
			if err != nil {
				t.Fatal(err)
			}
			if limit := bridgeTakeover + 4*time.Second; took > limit {
				t.Errorf("took %s", took)
			}
			logPath, _ := p.BridgeLogFile()
			b, _ := os.ReadFile(logPath)
			if tc.kept {
				if started || spawned != 0 {
					t.Errorf("started %v, %d spawned, want the old one kept", started, spawned)
				}
				select {
				case <-oldExited:
					t.Error("the old bridge ended")
				default:
				}
				if len(b) != 0 {
					t.Errorf("log %q", b)
				}
				return
			}
			if !started || spawned != 1 {
				t.Errorf("started %v, %d spawned", started, spawned)
			}
			select {
			case <-oldExited:
			case <-time.After(5 * time.Second):
				t.Fatal("the old bridge still runs")
			}
			want := fmt.Sprintf("start: stopped the bridge (pid %d, since ", old.Process.Pid)
			if !strings.Contains(string(b), want) || !strings.Contains(string(b), tc.why) {
				t.Errorf("log %q, want %q … %q", b, want, tc.why)
			}
		})
	}
}

// A bridge that ends while start waits for it to be ready is replaced at
// once, without a note.
func TestStartBridgeOldEnds(t *testing.T) {
	defer func(r, o time.Duration) { bridgeReady, bridgeTakeover = r, o }(bridgeReady, bridgeTakeover)
	bridgeReady, bridgeTakeover = 5*time.Second, 3*time.Second
	p := isolatedProject(t)
	old, oldExited := startHolder(t, p, false)
	defer func(f func(*project.Project, string) (<-chan struct{}, error)) { spawnBridgeProc = f }(spawnBridgeProc)
	spawnBridgeProc = func(p *project.Project, _ string) (<-chan struct{}, error) {
		_, exited := startHolder(t, p, true)
		return exited, nil
	}
	go func() { time.Sleep(200 * time.Millisecond); old.Process.Kill() }()
	start := time.Now()
	if started, err := startBridge(p, false); err != nil || !started {
		t.Fatalf("started %v, %v", started, err)
	}
	<-oldExited
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %s", took)
	}
}

// A bridge that does not start is a warning on start's line, in its own
// phase: the terminal works without it.
func TestEnsureBridgeFails(t *testing.T) {
	p := isolatedProject(t)
	defer func(f func(*project.Project, string) (<-chan struct{}, error)) { spawnBridgeProc = f }(spawnBridgeProc)
	spawnBridgeProc = func(*project.Project, string) (<-chan struct{}, error) { return nil, errors.New("no process today") }
	var phases, log strings.Builder
	ensureBridge(ui.NewLineTask("app", time.Now(), &phases, &log), p, false)
	if phases.String() != "app: starting the bridge\n" {
		t.Errorf("phases %q", phases.String())
	}
	if got := ui.Plain(log.String()); !strings.Contains(got, "bridge not started: no process today") {
		t.Errorf("warning %q", got)
	}
}

// A bridge that finds the lock held says so in the log, with the holder,
// and ends at once.
func TestRunBridgeLockHeld(t *testing.T) {
	p := isolatedProject(t)
	old, _ := startHolder(t, p, true)
	start := time.Now()
	_, stderr, code := runMain(t, "internal", "bridge", p.Dir)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %s", took)
	}
	logPath, _ := p.BridgeLogFile()
	b, _ := os.ReadFile(logPath)
	want := fmt.Sprintf("another bridge (pid %d, since ", old.Process.Pid)
	if !strings.Contains(string(b), want) || !strings.Contains(string(b), "holds the lock") {
		t.Errorf("log %q, want %q", b, want)
	}
}

// rebootBackend is a container that stopped as it rebooted inside.
type rebootBackend struct{ shutBackend }

func (*rebootBackend) RebootedStopped(context.Context, string) (bool, error) { return true, nil }

// The bridge waits for the machine lock only briefly: a start holding it
// (which may wait for this very bridge) wins, and the bridge goes on.
func TestRebootedStoppedLockBusy(t *testing.T) {
	defer func(d time.Duration) { machineLockWait = d }(machineLockWait)
	machineLockWait = 200 * time.Millisecond
	p := isolatedProject(t)
	lockPath, _ := p.MachineLockFile()
	unlock, err := engine.LockFile(context.Background(), lockPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	say := func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) }
	start := time.Now()
	if rebootedStopped(context.Background(), &rebootBackend{}, p, say) {
		t.Error("starting it again while the machine lock is held")
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("took %s", took)
	}
	if s := strings.Join(said, "\n"); !strings.Contains(s, "machine lock: held by") || !strings.Contains(s, "left alone") {
		t.Errorf("said %q", said)
	}
	unlock()
	said = nil
	if !rebootedStopped(context.Background(), &rebootBackend{}, p, say) {
		t.Errorf("not started again with the lock free; said %q", said)
	}
}

// waitStopped waits until pid is in state T (a SIGSTOP takes a moment to
// land, longer on a busy host).
func waitStopped(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if i := strings.LastIndexByte(string(b), ')'); i > 0 && i+2 < len(b) && b[i+2] == 'T' {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("pid %d not stopped", pid)
}

// A machine that reports reboots one after another gets a start at most
// once a restartGap: a bridge younger than that waits; a stop ends the
// wait without a start.
func TestWaitRestart(t *testing.T) {
	if restartGap != 10*time.Second {
		t.Errorf("restartGap %s, want 10s", restartGap)
	}
	defer func(g time.Duration) { restartGap = g }(restartGap)
	restartGap = 50 * time.Millisecond
	var said []string
	say := func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) }
	ctx := context.Background()

	if !waitRestart(ctx, time.Now().Add(-time.Second), say) || len(said) != 0 {
		t.Errorf("an old bridge waited: %q", said)
	}
	start := time.Now()
	if !waitRestart(ctx, start, say) {
		t.Error("no start")
	}
	if d := time.Since(start); d < restartGap {
		t.Errorf("started again after %s", d)
	}
	if len(said) != 1 || !strings.Contains(said[0], "once in 50ms at most") {
		t.Errorf("said %q", said)
	}
	restartGap = time.Minute // the stop comes first
	ctx, cancel := context.WithCancel(ctx)
	time.AfterFunc(10*time.Millisecond, cancel)
	if waitRestart(ctx, time.Now(), say) {
		t.Error("started again after a stop")
	}
}

// rm after a bridge that did not stop: its lock (and log) stay, so a
// new bridge finds it held, and the machine lock another run holds
// stays; free ones go.
func TestRemoveCacheFilesHeld(t *testing.T) {
	p := isolatedProject(t)
	lock, _ := p.BridgeLockFile()
	mlock, _ := p.MachineLockFile()
	logf, _ := p.BridgeLogFile()
	build, _ := p.BuildLogFile()
	release, ok, err := bridge.Lock(lock)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	defer release()
	unlock, err := engine.LockFile(context.Background(), mlock, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	for _, f := range []string{logf, build} {
		os.WriteFile(f, []byte("x\n"), 0o600)
	}
	exists := func(f string) bool { _, err := os.Stat(f); return err == nil }

	removeCacheFiles(ui.NewTask("app", time.Now()), p)
	if !exists(lock) || !exists(mlock) || !exists(logf) || exists(build) {
		t.Errorf("held: lock %t, machine lock %t, log %t, build log %t", exists(lock), exists(mlock), exists(logf), exists(build))
	}
	if _, ok, _ := bridge.Lock(lock); ok {
		t.Error("a second bridge got the lock")
	}

	release()
	unlock()
	removeCacheFiles(ui.NewTask("app", time.Now()), p)
	for _, f := range []string{lock, mlock, logf} {
		if exists(f) {
			t.Errorf("%s kept", f)
		}
	}
}

// A lock file removed while a run waited for it: the run locks the one
// at the path, not the removed one, so a later run waits for it.
func TestRemoveLockWhileWaiting(t *testing.T) {
	p := isolatedProject(t)
	mlock, _ := p.MachineLockFile()
	unlock, err := engine.LockFile(context.Background(), mlock, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, waits := make(chan func()), make(chan struct{}, 1)
	go func() {
		u, err := engine.LockFile(context.Background(), mlock, func(int) {
			select {
			case waits <- struct{}{}:
			default:
			}
		})
		if err != nil {
			t.Error(err)
		}
		got <- u
	}()
	<-waits // waiting, its file open
	unlock()
	// rm between the first's unlock and the second's next try.
	if held, err := engine.RemoveLock(mlock); err != nil {
		t.Fatal(err)
	} else if !held {
		// Removed; the second must lock a file at the path.
		u := <-got
		defer u()
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if _, err := engine.LockFile(ctx, mlock, nil); err == nil {
			t.Error("a third run got the lock the second holds")
		}
		return
	}
	(<-got)()
}
