package main

// vmchamp-open: `vmchamp-open [path]` in a machine opens path in the editor on the
// host. start starts `vmchamp internal bridge`, hidden, in the background, one per
// machine; it holds a management ssh to the machine and opens what that
// asks (package bridge). The machine is not trusted: everything but the
// path is decided here.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// maxBridgeLog is the size at which the bridge log rotates (to
// bridge.Old: at most two files). VMCHAMP_TEST_BRIDGE_LOG_MAX (bytes) sets
// another, only for tests (live ones of the rotation).
var maxBridgeLog int64 = 5 << 20

// clockEvery is how often the bridge checks a vm's clock with no other
// cause (bridge.Config.ClockEvery; 0: bridge.ClockEvery).
// VMCHAMP_TEST_CLOCK_EVERY (a Go duration) sets another, only for live
// tests.
var clockEvery time.Duration

func init() {
	if n, err := strconv.ParseInt(os.Getenv("VMCHAMP_TEST_BRIDGE_LOG_MAX"), 10, 64); err == nil && n > 0 {
		maxBridgeLog = n
	}
	if d, err := time.ParseDuration(os.Getenv("VMCHAMP_TEST_CLOCK_EVERY")); err == nil && d > 0 {
		clockEvery = d
	}
}

// runBridge is `vmchamp internal bridge`, which start starts in p.Dir: it serves
// vmchamp-open for the project's machine until that is gone, stop stops it
// (SIGTERM) or another bridge holds the lock (then it says so in the
// log and exits at once).
func runBridge(ctx context.Context, args []string) error {
	p, home, err := load(ctx, newFlags("internal bridge"), args)
	if err != nil {
		return err
	}
	started := time.Now()
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	lockPath, err := p.BridgeLockFile()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return err
	}
	release, ok, err := bridge.Lock(lockPath)
	if err != nil {
		return err
	}
	logPath, err := p.BridgeLogFile()
	if err != nil {
		release()
		return err
	}
	if !ok {
		// Another bridge serves the machine, or hangs: start stops one
		// that is not ready soon (startBridge). Said, else this one
		// left no trace.
		bridgeNote(logPath, "bridge: pid %d not serving %s: another bridge (%s) holds the lock", os.Getpid(), p.Name, holderText(lockPath))
		return nil
	}
	defer release()
	logf, err := openBridgeLog(logPath)
	if err != nil {
		return err
	}
	defer logf.Close()
	// Started by spawnBridge, its stdout and stderr (a panic, say) are
	// the log too: they follow it when it rotates.
	var std []int
	for _, fd := range []int{1, 2} {
		if bridge.SameFD(fd, logf.File()) {
			std = append(std, fd)
		}
	}
	logf.OnRotate(func(f *os.File) {
		for _, fd := range std {
			dupTo(int(f.Fd()), fd)
		}
	})
	say := func(f string, a ...any) {
		fmt.Fprintf(logf, "%s bridge: %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(f, a...))
	}

	ssh, err := exec.LookPath("ssh")
	if err != nil {
		say("no ssh: %v", err)
		return nil
	}
	conf := sshConfigPath(home, p.Name)
	// The backend of the machine start started: VM and Stop go there.
	var b engine.Backend = engine.VMBackend{}
	fctx, cancel := context.WithTimeout(ctx, bridgeLookup)
	m, err := findVM(fctx, p, savedBackend(p), io.Discard)
	cancel()
	if err != nil {
		m = nil
	}
	if m != nil {
		b = engine.BackendOf(m)
	}
	say("serving %s (pid %d)", p.Name, os.Getpid())
	if m != nil && engine.OnNetd(m) {
		go watchNetd(ctx, b, p, netdWatch, say)
	}
	err = bridge.Run(ctx, bridge.Config{
		SSH: bridgeSSH(ssh, conf, runcfg.Alias(p.Name)),
		// Editors connect without the host's ssh agent (runcfg.OpenAlias):
		// the guest says when.
		Alias: runcfg.OpenAlias(p.Name),
		Editor: func(want string) (bridge.Editor, string, []string, error) {
			return bridge.Pick(os.Getenv(bridge.EditorEnv), want)
		},
		// A vm's qemu runs on across a reboot inside; a paused machine
		// goes on later.
		// Not knowing (the engine timed out or failed) is an error, not
		// "stopped": Run asks again.
		Running: func() (bool, error) {
			s, err := machineState(ctx, b, p)
			return s == "running" || s == "paused", err
		},
		Paused: func() bool { s, _ := machineState(ctx, b, p); return s == "paused" },
		Answers: func() bool {
			return sshAlive(ctx, func(ctx context.Context) (*engine.Machine, error) { return b.VM(ctx, io.Discard, p.VM()) })
		},
		Log:       logf,
		Forward:   func(spec string) []string { return forwardSSH(ssh, conf, runcfg.Alias(p.Name), spec) },
		Fetch:     func(id string) []string { return fetchSSH(ssh, conf, runcfg.Alias(p.Name), id) },
		Clipboard: func() ([]string, bool, error) { return projectClipboard(p, bridge.Clipboard) },
		Name:      p.Name,
		Notify:    bridge.Notify,
		BootID:    func(ctx context.Context) (string, error) { return machineBootID(ctx, b, p) },
		Claim:     forwardClaim(say),
		OnForwards: func(fwds []bridge.Fwd) {
			if err := bridge.SetForwards(lockPath, fwds); err != nil {
				say("recording the forwards: %v", err)
			}
		},
		// What start waits for (startBridge).
		Ready: func(ready bool) {
			if err := bridge.SetReady(lockPath, ready); err != nil {
				say("marking ready: %v", err)
			}
		},
		SetClock:   guestClock(m, b, p),
		ClockEvery: clockEvery,
		// vmchamp-info filter: views of the rules, computed here.
		Net: func(ctx context.Context, req bridge.Request) (string, error) { return netAnswer(ctx, p, req) },
	})
	again := false
	switch {
	case ctx.Err() != nil:
	case errors.Is(err, bridge.ErrRebooted):
		// Set up and checked again before a bridge serves the new boot,
		// as after any boot: start's checks hold per boot.
		say("machine rebooted inside: starting it again")
		again = true
	case errors.Is(err, bridge.ErrNoAnswer):
		say("machine does not answer, but it still runs: left alone")
	case errors.Is(err, bridge.ErrNoState):
		// It may have stopped to reboot meanwhile: shutDown asks again.
		say("%v", err)
		again = shutDown(ctx, b, p, say)
	case err != nil:
		say("ended: %v", err)
	default:
		// Run ended as the machine stopped.
		again = shutDown(ctx, b, p, say)
	}
	if again && !waitRestart(ctx, started, say) {
		again = false
	}
	if again {
		// start starts a bridge of its own: this one's lock goes first.
		release()
		if err := startAgain(p, logPath); err != nil {
			say("starting it again: %v", err)
		}
	}
	say("ended")
	return nil
}

// restartGap is the least time between two starts a bridge runs for its
// machine (startAgain): the machine asks for each (its root can say
// "rebooted", or leave a reboot behind, without end). Each start makes
// a new bridge, so one that started at started waits until restartGap
// after it.
var restartGap = 10 * time.Second

// waitRestart waits until the bridge that started at started may start
// its machine again; false: ctx ended first (stop), no start.
func waitRestart(ctx context.Context, started time.Time, say func(string, ...any)) bool {
	d := time.Until(started.Add(restartGap))
	if d <= 0 {
		return ctx.Err() == nil
	}
	say("starting it again in %s: once in %s at most", d.Round(100*time.Millisecond), restartGap)
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// holderText is the bridge holding the lock at path, for a log line
// ("pid N, since …").
func holderText(lockPath string) string {
	h, err := bridge.ReadHolder(lockPath)
	switch {
	case err != nil:
		return err.Error()
	case h.PID == 0:
		return "one just starting"
	}
	return h.String()
}

// bridgeLookup bounds the bridge's look for its machine as it starts.
const bridgeLookup = 30 * time.Second

// machineLockWait bounds the bridge's waits for the machine lock: a
// start, stop or rm holds it, and wins (it may wait for this very
// bridge, startBridge); the bridge never waits for it without end.
var machineLockWait = 10 * time.Second

// lockMachineBriefly takes p's machine lock for the bridge, waiting up to
// machineLockWait.
func lockMachineBriefly(ctx context.Context, p *project.Project) (unlock func(), err error) {
	lockPath, err := p.MachineLockFile()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, machineLockWait)
	defer cancel()
	unlock, err = engine.LockFile(ctx, lockPath, nil)
	if errors.Is(err, context.DeadlineExceeded) {
		who := engine.HolderText(lockPath)
		if who == "" {
			who = "another process"
		}
		return nil, fmt.Errorf("held by %s for %s", who, machineLockWait)
	}
	return unlock, err
}

// netdWatch is how often the bridge looks whether a container's netd
// still runs.
const netdWatch = 5 * time.Second

// watchNetd starts the netd of p's container (network internet or all)
// again when it is gone while the container runs (Machine.NetdDown),
// until ctx ends: under the machine lock, as start would, on the port it
// had (the ssh config names it).
func watchNetd(ctx context.Context, b engine.Backend, p *project.Project, every time.Duration, say func(string, ...any)) {
	down := func() *engine.Machine {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		m, err := b.VM(ctx, io.Discard, p.VM())
		if err != nil || m == nil || !m.NetdDown {
			return nil
		}
		return m
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if down() == nil {
			continue
		}
		// A start, stop or rm holding the lock deals with it: looked
		// at again next time.
		unlock, err := lockMachineBriefly(ctx, p)
		if err != nil {
			continue
		}
		if m := down(); m != nil {
			if err := netdRestart(ctx, m); err != nil {
				say("its network (netd) is gone, starting it again: %v", err)
			} else {
				say("its network (netd) was gone: started it again")
			}
		}
		unlock()
	}
}

// shutDown is what the bridge does once bridge.Run ended as p's machine
// stopped. A container stops as it shuts down inside, also for a reboot:
// that one it starts again (rebootedStopped). (A vm rebooted inside comes
// back by itself: Run ends with bridge.ErrRebooted for it.) One stopped
// otherwise it leaves alone. A state the engine cannot tell is asked
// again (engineAsk); one still not known is left alone. A container
// that still runs may be stopping for its reboot (Run saw it stopped, or
// did not know): it is watched for settleWait, and started again if it
// stops so; one that runs on was started meanwhile and is left alone
// (that start's bridge serves it, and stops this one).
func shutDown(ctx context.Context, b engine.Backend, p *project.Project, say func(string, ...any)) (again bool) {
	state := func(ctx context.Context) (string, error) { return machineState(ctx, b, p) }
	s, err := engineAsk(ctx, "the machine's state", state, say)
	if err != nil {
		say("machine state not known: %v: left alone", err)
		return false
	}
	if !mayStop(s) {
		return rebootedStopped(ctx, b, p, say)
	}
	if _, ok := b.(engine.RebootStopper); !ok {
		say("machine runs again: left alone")
		return false
	}
	say("machine still runs: watching it for %s, it may be stopping to reboot", settleWait)
	deadline := time.Now().Add(settleWait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(settlePoll):
		}
		s, err := engineAsk(ctx, "the machine's state", state, say)
		switch {
		case err != nil:
			say("machine state not known: %v: left alone", err)
			return false
		case !mayStop(s):
			return rebootedStopped(ctx, b, p, say)
		}
	}
	say("machine runs again: left alone")
	return false
}

// settleWait is how long shutDown watches a container that still runs
// after Run ended (one stopping to reboot exits within its stop
// timeout), asking every settlePoll.
var settleWait, settlePoll = 2 * time.Minute, time.Second

// mayStop tells whether a machine in state may still stop by itself:
// running (a container's shutdown runs until its init exits) or
// stopping (Podman's state while it stops one).
func mayStop(state string) bool { return state == "running" || state == "stopping" }

// engineWait bounds how long engineAsk asks the engine again; the pause
// between two asks doubles from engineRetryMin up to engineRetryMax.
var engineWait, engineRetryMin, engineRetryMax = 2 * time.Minute, 250 * time.Millisecond, 5 * time.Second

// engineAskTimeout bounds one ask of the engine (machineState,
// RebootedStopped).
var engineAskTimeout = 10 * time.Second

// engineAsk asks the engine for what (ask, each within engineAskTimeout)
// until it answers, with backoff, for at most engineWait: a slow or hung
// engine (an image commit) times out or fails for a while, and that is
// "not known", never "no". It says once that it asks again; err is the
// last error once engineWait or ctx ended.
func engineAsk[T any](ctx context.Context, what string, ask func(context.Context) (T, error), say func(string, ...any)) (T, error) {
	deadline := time.Now().Add(engineWait)
	wait := engineRetryMin
	for i := 0; ; i++ {
		actx, cancel := context.WithTimeout(ctx, engineAskTimeout)
		v, err := ask(actx)
		cancel()
		if err == nil {
			if i > 0 {
				say("asked again for %s: the engine answers", what)
			}
			return v, nil
		}
		if ctx.Err() != nil || !time.Now().Add(wait).Before(deadline) {
			return v, err
		}
		if i == 0 {
			say("asking for %s: %v: asking again for up to %s", what, err, engineWait)
		}
		select {
		case <-ctx.Done():
			return v, err
		case <-time.After(wait):
		}
		wait = min(2*wait, engineRetryMax)
	}
}

// rebootedStopped is shutDown for p's machine that stopped: a container
// rebooted inside stops (engine.RebootStopper), and is started again
// like a VM that rebooted; under the machine lock, so that a stop, start
// or rm meanwhile wins. Anything else stays as it is, also one whose
// engine cannot tell (engineAsk).
func rebootedStopped(ctx context.Context, b engine.Backend, p *project.Project, say func(string, ...any)) (again bool) {
	rs, ok := b.(engine.RebootStopper)
	rebooted := func() bool {
		if !ok {
			return false
		}
		r, err := engineAsk(ctx, "whether the machine rebooted", func(ctx context.Context) (bool, error) {
			return rs.RebootedStopped(ctx, p.VM())
		}, say)
		if err != nil {
			say("asking whether the machine rebooted: %v", err)
		}
		return r
	}
	if !rebooted() {
		say("machine stopped or gone")
		return false
	}
	unlock, err := lockMachineBriefly(ctx, p)
	if err != nil {
		// A start or stop holds it: what it does wins.
		say("machine lock: %v: left alone", err)
		return false
	}
	defer unlock()
	if !rebooted() {
		say("machine started, stopped or removed meanwhile: left alone")
		return false
	}
	say("machine rebooted inside and stopped: starting it again")
	return true
}

// machineState is the state of p's machine (b.VM): running, paused,
// stopped, …; "" if there is none. err: the engine did not tell (a
// timeout, a failure), which is not knowing, not "stopped".
func machineState(ctx context.Context, b engine.Backend, p *project.Project) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, engineAskTimeout)
	defer cancel()
	m, err := b.VM(ctx, io.Discard, p.VM())
	if err != nil {
		return "", err
	}
	if m == nil {
		return "", nil
	}
	return m.State, nil
}

// errCopyOff is how a copy is refused when the project's setting
// clipboard is off.
var errCopyOff = errors.New("copying into the host's clipboard is off for this project (setting clipboard, vmchamp setup on the host)")

// projectClipboard is bridge.Config.Clipboard for p: clip's command,
// unless p's settings turn copying off (clipboard=no), and quiet for
// clipboard=quiet (no notification); read anew at each copy so that a
// change applies at once. Settings that do not read refuse it too.
func projectClipboard(p *project.Project, clip func() ([]string, error)) (argv []string, quiet bool, err error) {
	path, err := p.SettingsFile()
	if err != nil {
		return nil, false, err
	}
	s, err := settings.Load(path)
	switch {
	case err != nil:
		return nil, false, fmt.Errorf("the project's settings on the host do not read: %w", err)
	case s != nil && s.Clipboard == settings.ClipboardNo:
		return nil, false, errCopyOff
	}
	argv, err = clip()
	return argv, s != nil && s.Clipboard == settings.ClipboardQuiet, err
}

// bootIDFile is where Linux has the id of the boot it runs.
const bootIDFile = "/proc/sys/kernel/random/boot_id"

// machineBootID is bridge.Config.BootID for p's machine on b: the boot
// id as root reads it (b.Exec: on vm over ssh with the root key, in a
// container by the engine), which the machine's user cannot fake. A
// container shares the host's kernel: its boot id never changes (a
// container rebooted inside stops instead, rebootedStopped).
func machineBootID(ctx context.Context, b engine.Backend, p *project.Project) (string, error) {
	var out, errOut engine.HeadBuffer // the machine's: may not end
	if err := b.Exec(ctx, io.Discard, p.VM(), engine.ExecOptions{Command: []string{"cat", bootIDFile}, Stdout: &out, Stderr: &errOut}); err != nil {
		if e := strings.TrimSpace(errOut.String()); e != "" {
			err = fmt.Errorf("%w: %.200q", err, e)
		}
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

// forwardClaim is bridge.Config.Claim: a claim of the port in netd's
// registry (netd.Ports, engine.PortsDir), the one that keeps the ssh
// forwards out of the host alias' reach. Without the registry's dir,
// nil: no claims (said in the log).
func forwardClaim(say func(string, ...any)) func(int) (func(), error) {
	dir, err := engine.PortsDir()
	if err != nil {
		say("no registry of forward ports, forwards not claimed: %v", err)
		return nil
	}
	ports := netd.NewPorts(dir)
	return func(port int) (func(), error) { return ports.Claim(uint16(port)) }
}

// guestClock is bridge.Config.SetClock for p's machine m: a vm's runs
// `vmchamp internal guest settime <the host's clock>` in it as root, over ssh
// (b.Exec), which sets the guest's clock if it is off by more than
// guest.ClockSlack. A container has the host's clock (no
// Caps.OwnClock): nil.
func guestClock(m *engine.Machine, b engine.Backend, p *project.Project) func(context.Context) (time.Duration, bool, error) {
	if m == nil || !m.Caps().OwnClock {
		return nil
	}
	return func(ctx context.Context) (time.Duration, bool, error) {
		var out, errOut engine.HeadBuffer // the machine's: may not end
		argv := []string{plan.GuestBin, "internal", "guest", "settime", strconv.FormatInt(time.Now().UnixNano(), 10)}
		if err := b.Exec(ctx, io.Discard, p.VM(), engine.ExecOptions{Command: argv, Stdout: &out, Stderr: &errOut}); err != nil {
			if e := strings.TrimSpace(errOut.String()); e != "" {
				err = fmt.Errorf("%w: %.200q", err, e)
			}
			return 0, false, err
		}
		return guest.ParseSetTime(out.String())
	}
}

// startAgainArgs is the command line (after vmchamp) of startAgain for
// p: no terminal, so --detach (no ssh session, needSession) and --no
// (each question answered "keep it as it is", with its hint: a reboot
// inside never rebuilds nor replaces the machine).
func startAgainArgs(p *project.Project) []string {
	return append([]string{"start", "--detach", "--no"}, projectArgs(p)...)
}

// startAgain runs `vmchamp start` for p, detached like the bridge, its
// output to the bridge log at logPath: it stops the emptied machine and
// boots it (one back by itself it only sets up), and starts a new bridge.
func startAgain(p *project.Project, logPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	logf, err := openBridgeLog(logPath)
	if err != nil {
		return err
	}
	defer logf.Close()
	null, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	defer null.Close()
	cmd := exec.Command(exe, startAgainArgs(p)...)
	cmd.Dir = cmp.Or(p.Dir, "/")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = null, logf.File(), logf.File()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// bridgeSSH is the argv of the management ssh to alias: only vmchamp's
// entry conf, no terminal, no agent, no X11, never a question, and it gives
// start on a machine that no longer answers, nor hangs in the handshake
// with one that went away (a reboot). It runs vmchamp-open --serve, a
// fixed command line (bridge.Run adds the boot id to later sessions).
func bridgeSSH(ssh, conf, alias string) []string {
	return []string{
		ssh, "-F", conf, "-T", "-a", "-x",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-o", "ExitOnForwardFailure=yes",
		alias, plan.OpenCommand, "--serve",
	}
}

// fetchSSH is the argv of the ssh that reads what vmchamp-copy id wants
// copied: as bridgeSSH, running vmchamp-open --copied id (bridge.Config.Fetch;
// the id is digits only, Parse checked it).
func fetchSSH(ssh, conf, alias, id string) []string {
	argv := bridgeSSH(ssh, conf, alias)
	return append(argv[:len(argv)-1], "--copied", id)
}

// forwardSSH is the argv of the ssh of one vmchamp-forward: as bridgeSSH,
// but no command (-N), only the forward spec (bridge.Config.Forward). It
// fails at once if it cannot listen.
func forwardSSH(ssh, conf, alias, spec string) []string {
	return []string{
		ssh, "-F", conf, "-N", "-T", "-a", "-x",
		"-o", "BatchMode=yes",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-o", "ExitOnForwardFailure=yes",
		"-L", spec,
		alias,
	}
}

// sshAliveTimeout bounds sshAlive: the bridge asks it several times a
// second while the machine (re)boots, and its sshd answers in far less
// once up.
const sshAliveTimeout = 2 * time.Second

// sshAlive tells whether the sshd of the machine find returns answers
// with its banner (engine.SSHUp). The machine is looked up anew each
// time: one started again has a new port.
func sshAlive(ctx context.Context, find func(context.Context) (*engine.Machine, error)) bool {
	ctx, cancel := context.WithTimeout(ctx, sshAliveTimeout)
	defer cancel()
	m, err := find(ctx)
	if err != nil || m == nil || !m.Running() || !m.HasSSH() {
		return false
	}
	return engine.SSHUp(ctx, m, sshAliveTimeout) == nil
}

// openBridgeLog opens the bridge log at path for appending, only for the
// user, rotating at maxBridgeLog (bridge.LogFile).
func openBridgeLog(path string) (*bridge.LogFile, error) {
	return bridge.OpenLog(path, maxBridgeLog)
}

// ensureBridge starts the bridge of p's machine in the background unless
// one serves it, without a word, editor or not: it finds the editor for
// each vmchamp-open, which says what is missing. booted: this start
// booted or made the machine (see startBridge). A failure is only a
// warning on t's line: the terminal works without vmchamp-open.
func ensureBridge(t *ui.Task, p *project.Project, booted bool) {
	// Its own phase: its wait (up to bridgeReady) is not the check's
	// before it.
	t.Phase("starting the bridge")
	if _, err := startBridge(p, booted); err != nil {
		t.Warn("bridge not started: %v", err)
	}
}

// bridgeReady is how long startBridge waits for the bridge to be ready:
// one ssh to a machine that answers already.
var bridgeReady = 20 * time.Second

// bridgeTakeover is how long startBridge waits for a bridge that runs
// already to be ready, before it stops it and starts a new one: one that
// serves is ready at once, one that is not may wait for minutes (a
// backoff, a machine that did not answer) or hang.
var bridgeTakeover = 4 * time.Second

// startBridge starts `vmchamp internal bridge` for p, detached: its own session,
// in p.Dir, stdin /dev/null, its output to the bridge log, and waits until
// it is ready (bridgeReady): else vmchamp-open says "no bridge" just after
// start returned. A bridge that runs already is kept if it is ready (in
// bridgeTakeover), else it is stopped and a new one started; booted (the
// machine was booted or made since that bridge started: start holds the
// machine lock) it serves a machine that is gone, and is stopped at once.
// started is false if one ran and is kept.
func startBridge(p *project.Project, booted bool) (started bool, err error) {
	lockPath, err := p.BridgeLockFile()
	if err != nil {
		return false, err
	}
	logPath, err := p.BridgeLogFile()
	if err != nil {
		return false, err
	}
	if bridge.Running(lockPath) {
		why := "it serves the machine as it was before this start"
		if !booted {
			err := bridge.WaitReady(lockPath, bridgeTakeover, nil)
			if err == nil {
				return false, nil
			}
			why = "it is not ready after " + bridgeTakeover.String()
			if errors.Is(err, bridge.ErrGone) {
				why = ""
			}
		}
		if why != "" {
			who := holderText(lockPath)
			if err := bridge.Stop(lockPath); err != nil {
				return false, fmt.Errorf("the bridge that runs (%s) is not ready, and stopping it failed: %w; see %s", who, err, logPath)
			}
			bridgeNote(logPath, "start: stopped the bridge (%s): %s", who, why)
		}
	}
	exited, err := spawnBridgeProc(p, logPath)
	if err != nil {
		return false, err
	}
	return true, waitBridge(lockPath, logPath, exited)
}

// bridgeNote adds a line to the bridge log at logPath, as the bridge's own
// (with a time); failing to is no error.
func bridgeNote(logPath, f string, a ...any) {
	logf, err := openBridgeLog(logPath)
	if err != nil {
		return
	}
	defer logf.Close()
	fmt.Fprintf(logf, "%s %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(f, a...))
}

func waitBridge(lockPath, logPath string, exited <-chan struct{}) error {
	if err := bridge.WaitReady(lockPath, bridgeReady, exited); err != nil {
		return fmt.Errorf("%w; see %s", err, logPath)
	}
	return nil
}

// spawnBridgeProc is spawnBridge; tests start another process.
var spawnBridgeProc = spawnBridge

// spawnBridge starts the bridge process; exited closes once it ended.
func spawnBridge(p *project.Project, logPath string) (exited <-chan struct{}, err error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	logf, err := openBridgeLog(logPath)
	if err != nil {
		return nil, err
	}
	defer logf.Close()
	null, err := os.Open(os.DevNull)
	if err != nil {
		return nil, err
	}
	defer null.Close()
	cmd := exec.Command(exe, append([]string{"internal", "bridge"}, projectArgs(p)...)...)
	// Not the caller's directory: the bridge would keep it busy.
	cmd.Dir = cmp.Or(p.Dir, "/")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = null, logf.File(), logf.File()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	return done, nil
}

// stopBridge ends the bridge of p's machine, before the machine goes. A
// failure is only a warning: the bridge ends by itself once the machine
// no longer answers.
func stopBridge(t *ui.Task, p *project.Project) {
	lockPath, err := p.BridgeLockFile()
	if err == nil {
		err = bridge.Stop(lockPath)
	}
	if err != nil {
		t.Warn("bridge not stopped: %v", err)
	}
}

// removeCacheFiles removes p's files in the cache dir (rm), after
// stopBridge: the bridge's lock and log (both files), the build log
// and the machine lock, else they are leftovers of a project
// that is gone. A lock still held stays (engine.RemoveLock), and with
// the bridge's its log: a bridge that did not stop would go on holding a
// lock no new one sees. Failures are warnings.
func removeCacheFiles(t *ui.Task, p *project.Project) {
	bridgeHeld := false
	for _, l := range []struct {
		file func() (string, error)
		what string
		held *bool
	}{{p.BridgeLockFile, "the bridge's lock", &bridgeHeld}, {p.MachineLockFile, "the machine lock", nil}} {
		path, err := l.file()
		if err != nil {
			continue
		}
		held, err := engine.RemoveLock(path)
		switch {
		case err != nil:
			t.Warn("%v", err)
		case held:
			t.Warn("%s kept, a process holds it%s: %s", l.what, engine.HolderText(path), path)
		}
		if l.held != nil {
			*l.held = held
		}
	}
	files := []func() (string, error){p.BuildLogFile}
	if !bridgeHeld {
		files = append(files, p.BridgeLogFile, func() (string, error) {
			path, err := p.BridgeLogFile()
			return bridge.Old(path), err // its rotated part
		})
	}
	for _, f := range files {
		if path, err := f(); err == nil {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Warn("%v", err)
			}
		}
	}
}

// forwardsText is the forwards of p's machine for status, as its bridge
// recorded them (bridge.SetForwards): "http://NAME.localhost:H → P, …";
// "" for none, or no bridge.
func forwardsText(p *project.Project) string {
	lockPath, err := p.BridgeLockFile()
	if err != nil {
		return ""
	}
	h, ok, err := bridge.Holding(lockPath)
	if err != nil || !ok {
		return ""
	}
	var fs []string
	for _, f := range h.Forwards {
		fs = append(fs, fmt.Sprintf("%s → %d", bridge.ForwardURL(p.Name, f.HostPort), f.Port))
	}
	return strings.Join(fs, ", ")
}
