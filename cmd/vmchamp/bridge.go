package main

// vmchamp-open: start runs a hidden `vmchamp internal bridge` per machine that
// holds a management ssh to it and opens what the machine asks for (package
// bridge). The machine is not trusted: everything but the path is decided here.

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
	"github.com/wubbl0rz/VmChamp/internal/hostproc"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// maxBridgeLog is the size at which the bridge log rotates to bridge.Old.
// VMCHAMP_TEST_BRIDGE_LOG_MAX overrides it for live tests.
var maxBridgeLog int64 = 5 << 20

// clockEvery is how often the bridge checks a vm's clock (0: bridge.ClockEvery).
// VMCHAMP_TEST_CLOCK_EVERY overrides it for live tests.
var clockEvery time.Duration

func init() {
	if n, err := strconv.ParseInt(os.Getenv("VMCHAMP_TEST_BRIDGE_LOG_MAX"), 10, 64); err == nil && n > 0 {
		maxBridgeLog = n
	}
	if d, err := time.ParseDuration(os.Getenv("VMCHAMP_TEST_CLOCK_EVERY")); err == nil && d > 0 {
		clockEvery = d
	}
}

// runBridge is `vmchamp internal bridge`: it serves vmchamp-open until the
// machine is gone, it gets SIGTERM, or another bridge holds the lock.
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
		// Another bridge serves the machine or hangs (startBridge stops a slow one).
		// Log it, else this one leaves no trace.
		bridgeNote(logPath, "bridge: pid %d not serving %s: another bridge (%s) holds the lock", os.Getpid(), p.Name, holderText(lockPath))
		return nil
	}
	defer release()
	logf, err := openBridgeLog(logPath)
	if err != nil {
		return err
	}
	defer logf.Close()
	// Started by spawnBridge, stdout and stderr (a panic, say) go to the log
	// too, so they must follow it when it rotates.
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
	// The backend of the machine start started; VM and Stop go there.
	var b engine.Backend = engine.VMBackend{}
	m := bridgeMachine(ctx, func(ctx context.Context) (*engine.Machine, error) {
		return findVM(ctx, p, savedBackend(p), io.Discard)
	}, say)
	if m != nil {
		b = engine.BackendOf(m)
	}
	say("serving %s (pid %d)", p.Name, os.Getpid())
	desk := bridge.NewDesktop()
	if m != nil && engine.HasNetd(m) {
		go watchNetd(ctx, b, p, netdWatch, say)
	}
	if m != nil {
		go watchKernel(ctx, b, p, say)
		// The setting devices, live; no notices (the log and status say it).
		dctx, cancel := context.WithCancel(ctx)
		ddone := make(chan struct{})
		go func() { defer close(ddone); watchDevices(dctx, b, p, say) }()
		defer func() { cancel(); <-ddone }()
		// auth claude (experimental): the login machine's token, or a
		// machine's copy of it (auth.go).
		actx, acancel := context.WithCancel(ctx)
		adone := make(chan struct{})
		go func() { defer close(adone); watchClaude(actx, b, p, say) }()
		defer func() { acancel(); <-adone }()
		// auth codex (experimental): the same for Codex's login
		// (authcodexrenew.go).
		xctx, xcancel := context.WithCancel(ctx)
		xdone := make(chan struct{})
		go func() { defer close(xdone); watchCodex(xctx, b, p, say) }()
		defer func() { xcancel(); <-xdone }()
	}
	// auth ssh: the machine's proxy of vmchamp's ssh agent.
	sctx, scancel := context.WithCancel(ctx)
	defer scancel()
	codes := serveSSHAgent(sctx, p, desk, say)
	var confirm func(string) string
	if codes != nil {
		confirm = codes.Try
	}
	if gitMounts(p, m) {
		// A Desktop of its own: the machine's notices do not replace these.
		gctx, cancel := context.WithCancel(ctx)
		gdone := make(chan struct{})
		go func() { defer close(gdone); watchGit(gctx, p, bridgeGitNotice(), say) }()
		defer func() { cancel(); <-gdone }()
	}
	err = bridge.Run(ctx, bridge.Config{
		SSH: bridgeSSH(ssh, conf, thisSetup().Alias(p.Name)),
		// Editors connect without the host's ssh agent (runcfg.OpenAlias).
		Alias:     thisSetup().OpenAlias(p.Name),
		OpenCheck: func() error { return openReach(home, sshSetup(home), p.Name) },
		Editor: func(want string) (bridge.Editor, string, []string, error) {
			return bridge.Pick(os.Getenv(bridge.EditorEnv), want)
		},
		// A vm's qemu keeps running across a reboot inside; a paused machine
		// resumes later. An engine timeout or failure is an error, not
		// "stopped": Run asks again.
		Running: func() (bool, error) {
			s, err := machineState(ctx, b, p)
			return engine.StateAlive(s), err
		},
		// Halted in any way (paused, QEMU paused it for a full disk): it
		// cannot answer, and stop ends it.
		Paused: func() bool { s, _ := machineState(ctx, b, p); return engine.StateAlive(s) && s != "running" },
		Answers: func() bool {
			return sshAlive(ctx, func(ctx context.Context) (*engine.Machine, error) { return b.VM(ctx, io.Discard, p.VM()) })
		},
		Log:       logf,
		Forward:   func(spec string) []string { return forwardSSH(ssh, conf, thisSetup().Alias(p.Name), spec) },
		Fetch:     func(id string) []string { return fetchSSH(ssh, conf, thisSetup().Alias(p.Name), id) },
		Clipboard: func() ([]string, bool, error) { return projectClipboard(p, bridge.Clipboard) },
		Name:      p.Name,
		Notice:    desk.Notice,
		Popup: func(label, body string, done func(string)) (string, string) {
			return desk.Popup(p.Name, label, body, done)
		},
		NotifyOn: func() (bool, error) { return projectNotify(p) },
		Confirm:  confirm,
		BootID:   func(ctx context.Context) (string, error) { return machineBootID(ctx, b, p) },
		Claim:    forwardClaim(say),
		OnForwards: func(fwds []bridge.Fwd) {
			if err := bridge.SetForwards(lockPath, fwds); err != nil {
				say("recording the forwards: %v", err)
			}
		},
		Ready: func(ready bool) {
			if err := bridge.SetReady(lockPath, ready); err != nil {
				say("marking ready: %v", err)
			}
		},
		SetClock:   guestClock(m, b, p),
		ClockEvery: clockEvery,
		// Answers vmchamp-info filter; the rules are computed on the host.
		// Asks (vmchamp-info filter ask) send no notice.
		Net: func(ctx context.Context, req bridge.Request) (string, error) {
			return netAnswer(ctx, p, req)
		},
	})
	again := false
	switch {
	case ctx.Err() != nil:
	case errors.Is(err, bridge.ErrRebooted):
		// Start's checks hold per boot, so a new boot gets a fresh start.
		say("machine rebooted inside: starting it again")
		again = true
	case errors.Is(err, bridge.ErrNoAnswer):
		say("machine does not answer, but it still runs: left alone")
	case errors.Is(err, bridge.ErrNoState):
		// It may have stopped to reboot meanwhile; shutDown asks again.
		say("%v", err)
		again = shutDown(ctx, b, p, say)
	case err != nil:
		say("ended: %v", err)
	default:
		again = shutDown(ctx, b, p, say)
	}
	if !again && ctx.Err() == nil && (err == nil || errors.Is(err, bridge.ErrNoState)) {
		// The machine stopped by itself: what was allowed until it stops
		// ends now, as at vmchamp stop.
		if s, serr := machineState(ctx, b, p); serr == nil && !engine.StateAlive(s) {
			gone, aerr := endAsks(p)
			for _, l := range gone {
				say("rule allowed until stop taken out: %s", l)
			}
			if aerr != nil {
				say("rules allowed until stop: %v", aerr)
			}
		}
	}
	if again && !waitRestart(ctx, started, say) {
		again = false
	}
	if again {
		// start runs a bridge of its own, so release this one's lock first.
		release()
		if err := startAgain(p, logPath); err != nil {
			say("starting it again: %v", err)
		}
	}
	say("ended")
	return nil
}

// restartGap is the least time between two restarts of a machine by its
// bridges: root in the machine can trigger reboots without end.
var restartGap = 10 * time.Second

// waitRestart reports false if ctx ended before the restart may happen.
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

// bridgeMachine finds the machine of a bridge that starts, asking again
// while the engine fails, for bridgeLookup in all: without it the bridge
// serves, but looks after none of the logins, devices and the network for
// as long as it lives. nil, and a line in the log, when it is not found.
func bridgeMachine(ctx context.Context, find func(context.Context) (*engine.Machine, error), say func(string, ...any)) *engine.Machine {
	ctx, cancel := context.WithTimeout(ctx, bridgeLookup)
	defer cancel()
	for wait := engineRetryMin; ; wait = min(2*wait, engineRetryMax) {
		m, err := find(ctx)
		if err == nil && m != nil {
			return m
		}
		if err == nil {
			err = errors.New("the engine does not list it")
		} else {
			select {
			case <-time.After(wait):
				continue
			case <-ctx.Done():
			}
		}
		say("machine not found: %v: its logins, devices and network are not looked after until the next vmchamp start", err)
		return nil
	}
}

// machineLockWait bounds the bridge's waits for the machine lock: start,
// stop or rm win (they may be waiting for this very bridge, startBridge).
var machineLockWait = 10 * time.Second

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

// How watchNetd restarts a netd: looked for every netdWatch, at most netdTries
// times in a row, waiting twice as long before each; one that ran for
// netdStable starts the count anew.
const (
	netdWatch  = 5 * time.Second
	netdTries  = 6
	netdStable = time.Minute
)

// netdRetry counts the restarts of a netd that does not stay up.
type netdRetry struct {
	every, stable time.Duration

	n    int       // restarts in a row
	next time.Time // the earliest next one
	up   time.Time // since when it runs; zero: it does not
	quit bool      // given up, and said so
}

// alive notes that netd runs.
func (r *netdRetry) alive(now time.Time) {
	if r.up.IsZero() {
		r.up = now
	}
	if now.Sub(r.up) >= r.stable {
		r.n, r.next, r.quit = 0, time.Time{}, false
	}
}

// due tells whether to restart a netd that is gone, and with last, once,
// that it was tried often enough.
func (r *netdRetry) due(now time.Time) (due, last bool) {
	r.up = time.Time{}
	if r.n >= netdTries {
		last = !r.quit && !now.Before(r.next)
		r.quit = r.quit || last
		return false, last
	}
	return !now.Before(r.next), false
}

// tried notes a restart.
func (r *netdRetry) tried(now time.Time) {
	r.n++
	r.next = now.Add(r.every << r.n)
}

// watchNetd restarts the netd of p's machine when it is gone while the
// machine runs, under the machine lock (so no stop or start runs meanwhile).
// The ssh forward gets a new port, which ssh looks up at each connect.
func watchNetd(ctx context.Context, b engine.Backend, p *project.Project, every time.Duration, say func(string, ...any)) {
	// look is p's running machine, nil if not known.
	look := func() *engine.Machine {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		m, err := b.VM(ctx, io.Discard, p.VM())
		if err != nil || m == nil || !m.Running() {
			return nil
		}
		return m
	}
	r := &netdRetry{every: every, stable: netdStable}
	lost := false
	why := "" // the last end or error
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		m := look()
		if m == nil {
			continue
		}
		if !m.NetdDown {
			r.alive(time.Now())
			continue
		}
		if m.NetdLost {
			if !lost {
				say("its network (netd) is gone, and the machine takes no new one while it runs: vmchamp stop%s, then start", projectOpt(p))
			}
			lost = true
			continue
		}
		due, last := r.due(time.Now())
		if last {
			if s := netdEnd(ctx, m); s != "" {
				why = " (" + oneLogLine(s) + ")"
			}
			say("its network (netd) did not stay up in %d tries: not started again%s · vmchamp start%s tries once more", r.n, why, projectOpt(p))
		}
		if !due {
			continue
		}
		// A start, stop or rm holds the lock and deals with it; retry next tick.
		unlock, err := lockMachineBriefly(ctx, p)
		if err != nil {
			continue
		}
		if m := look(); m != nil && m.NetdDown && !m.NetdLost {
			why = ""
			if s := netdEnd(ctx, m); s != "" {
				why = " (" + oneLogLine(s) + ")"
			}
			if err := netdRestart(ctx, m); err != nil {
				why = " (" + oneLogLine(err.Error()) + ")"
				say("its network (netd) is gone, starting it again: %v", err)
			} else {
				say("its network (netd) was gone%s: started it again", why)
			}
			r.tried(time.Now())
		}
		unlock()
	}
}

// shutDown runs once bridge.Run ended because p's machine stopped and reports
// whether to start it again. A container stops when it reboots inside (a vm
// comes back by itself). A container that still runs may be stopping for its
// reboot, so it is watched for settleWait; one that keeps running was started
// by someone else, whose bridge serves it. Unknown states are left alone.
func shutDown(ctx context.Context, b engine.Backend, p *project.Project, say func(string, ...any)) (again bool) {
	state := func(ctx context.Context) (string, error) { return machineState(ctx, b, p) }
	s, err := engineAsk(ctx, "the machine state", state, say)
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
		s, err := engineAsk(ctx, "the machine state", state, say)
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

// settleWait is how long shutDown watches a still-running container (one
// stopping to reboot exits within its stop timeout).
var settleWait, settlePoll = 2 * time.Minute, time.Second

// mayStop: a container's shutdown runs until its init exits; Podman reports
// "stopping" meanwhile.
func mayStop(state string) bool { return state == "running" || state == "stopping" }

var engineWait, engineRetryMin, engineRetryMax = 2 * time.Minute, 250 * time.Millisecond, 5 * time.Second

var engineAskTimeout = 10 * time.Second

// engineAsk retries ask with backoff for up to engineWait: a slow or hung
// engine (an image commit) fails for a while, and that is "not known", never
// "no".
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

// rebootedStopped tells whether p's stopped machine is a container that
// rebooted inside (engine.RebootStopper) and should start again. It checks
// again under the machine lock, so a stop, start or rm meanwhile wins.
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
		// A start or stop holds it, and wins.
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

// machineState is the state of p's machine, "" if there is none. An error
// means the engine did not tell, which is not "stopped".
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

var errCopyOff = errors.New("copying to the host's clipboard is off; on the host: vmchamp setup clipboard=yes")

// projectClipboard is bridge.Config.Clipboard for p. Settings are read at
// each copy so changes apply at once; unreadable settings refuse the copy.
func projectClipboard(p *project.Project, clip func() ([]string, error)) (argv []string, quiet bool, err error) {
	path, err := p.SettingsFile()
	if err != nil {
		return nil, false, err
	}
	s, err := settings.Load(path)
	switch {
	case err != nil:
		return nil, false, fmt.Errorf("cannot read the project settings on the host: %w", err)
	case s != nil && s.Clipboard == settings.ClipboardNo:
		return nil, false, errCopyOff
	}
	argv, err = clip()
	return argv, s != nil && s.Clipboard == settings.ClipboardQuiet, err
}

// projectNotify is bridge.Config.NotifyOn for p: whether the setting
// notify lets the machine's notices through. Read at each notice, so
// changes apply at once.
func projectNotify(p *project.Project) (bool, error) {
	path, err := p.SettingsFile()
	if err != nil {
		return false, err
	}
	s, err := settings.Load(path)
	if err != nil {
		return false, fmt.Errorf("cannot read the project settings on the host: %w", err)
	}
	return s == nil || !s.NoNotify, nil
}

const bootIDFile = "/proc/sys/kernel/random/boot_id"

// machineBootID reads the boot id as root (b.Exec), which the machine's user
// cannot fake. A container's never changes (it shares the host's kernel); a
// container rebooted inside stops instead (rebootedStopped).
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

// forwardClaim claims ports in netd's registry (netd.Ports), which keeps the
// ssh forwards out of the host alias' reach. nil without the registry dir.
func forwardClaim(say func(string, ...any)) func(int) (func(), error) {
	dir, err := engine.PortsDir()
	if err != nil {
		say("no registry of forward ports, forwards not claimed: %v", err)
		return nil
	}
	ports := netd.NewPorts(dir)
	return func(port int) (func(), error) { return ports.Claim(uint16(port)) }
}

// guestClock is bridge.Config.SetClock: it runs `vmchamp internal guest
// settime` as root in a vm. nil for containers, which share the host's clock.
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

// startAgainArgs: no terminal, so --detach, and --no so that a reboot inside
// never rebuilds or replaces the machine.
func startAgainArgs(p *project.Project) []string {
	return append([]string{"start", "--detach", "--no"}, projectArgs(p)...)
}

// startAgain runs a detached `vmchamp start` for p with output to the bridge
// log; that start also starts a new bridge.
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
	hostproc.InheritNothing()
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// bridgeSSH is the argv of the management ssh: no terminal, agent or X11,
// never a question, and keepalives so it neither hangs on a machine that went
// away nor in the handshake. The remote command is fixed (bridge.Run adds the
// boot id to later sessions).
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

// fetchSSH is the ssh that reads what vmchamp-copy wants copied (the id is
// digits only, Parse checked it).
func fetchSSH(ssh, conf, alias, id string) []string {
	argv := bridgeSSH(ssh, conf, alias)
	return append(argv[:len(argv)-1], "--copied", id)
}

// forwardSSH is the ssh of one vmchamp-forward; it fails at once if it
// cannot listen.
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

// sshAliveTimeout is short: the bridge asks several times a second while the
// machine boots, and a booted sshd answers far faster.
const sshAliveTimeout = 2 * time.Second

// sshAlive looks the machine up anew each time: one started again has a new
// port.
func sshAlive(ctx context.Context, find func(context.Context) (*engine.Machine, error)) bool {
	ctx, cancel := context.WithTimeout(ctx, sshAliveTimeout)
	defer cancel()
	m, err := find(ctx)
	if err != nil || m == nil || !m.Running() || !m.HasSSH() {
		return false
	}
	return engine.SSHUp(ctx, m, sshAliveTimeout) == nil
}

func openBridgeLog(path string) (*bridge.LogFile, error) {
	return bridge.OpenLog(path, maxBridgeLog)
}

// ensureBridge starts p's bridge unless one serves it. A failure stops
// start (user 2026-12-11): without it vmchamp-open, -forward and -notify
// fail, so something is broken; the machine keeps running.
func ensureBridge(t *ui.Task, p *project.Project, booted bool) error {
	// A phase of its own: its wait is not the previous check's.
	t.Phase("connecting the helpers to the host")
	if _, err := bridgeStart(p, booted); err != nil {
		return fmt.Errorf("vmchamp-open, -forward and -notify cannot reach the host: their host side did not start: %w", err)
	}
	return nil
}

// bridgeStart is startBridge; tests without a bridge process replace it.
var bridgeStart = startBridge

var bridgeReady = 20 * time.Second

// bridgeTakeover is how long startBridge waits for a running bridge to be
// ready before replacing it: a serving one is ready at once, others may be
// in a backoff for minutes or hang.
var bridgeTakeover = 4 * time.Second

// startBridge starts a detached bridge for p and waits until it is ready,
// else vmchamp-open says "no bridge" right after start returns. A running
// bridge is kept if it gets ready within bridgeTakeover, unless booted (it
// then serves a machine that is gone). started is false if one is kept.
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

// bridgeNote appends a timestamped line to the bridge log; errors are ignored.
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

// spawnBridgeProc is a seam for tests.
var spawnBridgeProc = spawnBridge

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
	hostproc.InheritNothing()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	return done, nil
}

// stopBridge ends p's bridge. A failure is only a warning: the bridge ends
// by itself once the machine no longer answers.
func stopBridge(t *ui.Task, p *project.Project) {
	lockPath, err := p.BridgeLockFile()
	if err == nil {
		err = bridge.Stop(lockPath)
	}
	if err != nil {
		t.Warn("bridge not stopped: %v", err)
	}
}

// removeCacheFiles removes p's lock and log files from the cache dir (rm).
// A lock still held stays, and with the bridge's lock also its log: a bridge
// that did not stop would hold a lock no new one sees. Failures are warnings.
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

// forwardsText is the forwards p's bridge recorded, for status; "" for none.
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
