package main

// vmchamp internal netd: the user-mode network of one vm machine (package netd),
// or of a container in network mode internet or all. Hidden: not in docs,
// started per machine before its QEMU, or after its container started.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// runNetd is `vmchamp internal netd --socket S | --container NAME [--engine
// HOST] [--network NET] [--mode all|internet |
// --mode filtered] [--rules FILE] [--forward L=G]… [--forward-fd FD@L=G]… [--control C] [--log
// FILE] [--deny-log FILE] [--mtu N]`: it serves the VM that connects to S (QEMU's -netdev
// stream) until it disconnects, or the container NAME through its tap
// client (engine.ServeContainer) until the container stops. NET is the
// guest network (netd.Network), the engine's choice for the machine.
func runNetd(ctx context.Context, args []string) error {
	fl := newFlags("internal netd")
	sock := fl.String("socket", "", "the unix socket QEMU connects to")
	ctr := fl.String("container", "", "serve this container's tap client (vmchamp internal tap, exec'd through the engine) instead of --socket")
	host := fl.String("engine", "", "the engine's endpoint (with --container)")
	network := fl.String("network", netd.Default.String(), "the guest network, an IPv4 /24: netd at .1, the guest at .15")
	mode := fl.String("mode", "internet", "all (the host's 127.0.0.1 at the network's .254), internet (public addresses only) or filtered (by the rules; the host's 127.0.0.1 at .254 for rules for host)")
	ctl := fl.String("control", "", "a unix socket for adding and removing forwards")
	logPath := fl.String("log", "", "the log file, appended to (default stderr)")
	denyPath := fl.String("deny-log", "", "the log of refusals, appended to (default the log), as the project's bridge log")
	rulesPath := fl.String("rules", "", "the rules file of network filtered (--mode, or a switch to it later), read again when it changes")
	mtu := fl.Int("mtu", netd.MTU, "the guest's MTU (with QEMU's virtio-net host_mtu)")
	var forwardArgs []string
	fl.Func("forward", "LOCAL=GUEST, as 127.0.0.1:2222=22 or /path/ssh.sock=22; repeatable", func(s string) error {
		forwardArgs = append(forwardArgs, s)
		return nil
	})
	var forwardFDArgs []string
	fl.Func("forward-fd", "FD@LOCAL=GUEST, as 3@127.0.0.1:2222=22: forward the inherited TCP socket FD, which the caller bound to LOCAL (netd.BindLoopback); repeatable", func(s string) error {
		forwardFDArgs = append(forwardFDArgs, s)
		return nil
	})
	parseFlags(fl, args)
	if (*sock == "") == (*ctr == "") || fl.NArg() != 0 {
		commandError(fl.Name(), "want --socket or --container, and no arguments")
	}
	if *host != "" {
		engine.UseEndpoint(engine.Endpoint{Host: *host, Source: "--engine"})
	}
	gnet, err := netd.ParseNetwork(*network)
	if err != nil {
		commandError(fl.Name(), "%v", err)
	}
	var forwards []netd.Forward
	for _, s := range forwardArgs {
		f, err := netd.ParseForward(s, gnet)
		if err != nil {
			commandError(fl.Name(), "%v", err)
		}
		forwards = append(forwards, f)
	}
	type forwardFD struct {
		fd int
		f  netd.Forward
	}
	var forwardFDs []forwardFD
	for _, s := range forwardFDArgs {
		fd, f, err := netd.ParseForwardFD(s, gnet)
		if err != nil {
			commandError(fl.Name(), "%v", err)
		}
		forwardFDs = append(forwardFDs, forwardFD{fd, f})
	}
	cfg := netd.Config{MTU: *mtu, Network: gnet}
	// In every mode: the host alias of the others must not reach this
	// machine's ssh forward either.
	portsDir, err := engine.PortsDir()
	if err != nil {
		return fmt.Errorf("the registry of forward ports: %w", err)
	}
	cfg.Ports = netd.NewPorts(portsDir, engine.PortsDirs()...)
	switch *mode {
	case "all", "internet":
	case "filtered":
		if *rulesPath == "" {
			commandError(fl.Name(), "--mode filtered needs --rules")
		}
	default:
		commandError(fl.Name(), "--mode is all, internet or filtered")
	}

	var w io.Writer = os.Stderr
	if *logPath != "" {
		f, err := openAppend(*logPath)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}
	var mu sync.Mutex
	logTo := func(w io.Writer) func(string) {
		return func(s string) {
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintf(w, "%s netd: %s\n", time.Now().Format(time.RFC3339), s)
		}
	}
	cfg.Log = logTo(w)
	if *denyPath != "" {
		// The project's bridge log: it rotates as the bridge rotates it.
		f, err := bridge.OpenLog(*denyPath, maxBridgeLog)
		if err != nil {
			return err
		}
		defer f.Close()
		cfg.Deny = logTo(f)
	}
	var filterMu sync.Mutex
	var filter *egress.Filter // filtered's, made once it is first needed
	var files func() []string // how it goes by its files
	cfg.Files = func() []string {
		filterMu.Lock()
		f := files
		filterMu.Unlock()
		if f == nil {
			return nil
		}
		return f()
	}
	if *rulesPath != "" {
		// What the rules refuse, for vmchamp filter blocked, saved
		// beside them; in filtered only (also after a switch to it).
		cfg.Blocks = blocks.Open(blocks.Path(*rulesPath), denyOrLog(cfg))
		defer cfg.Blocks.Close()
	}
	// Each mode's policy, also for a switch of the running machine
	// (netd.Config.Modes, vmchamp setup or start).
	cfg.Modes = func(m string) (netd.Policy, bool, error) {
		switch m {
		case "all":
			return egress.All(), true, nil
		case "internet":
			return egress.Internet(), false, nil
		case "filtered":
			if *rulesPath == "" {
				return nil, false, errors.New("no rules file (--rules): network filtered needs a new start")
			}
			filterMu.Lock()
			defer filterMu.Unlock()
			if filter == nil {
				// Its reloads and errors where the refusals go: the bridge log.
				say := denyOrLog(cfg)
				srcs := rulesSourcesOf(*rulesPath)
				logf := func(f string, a ...any) { say(fmt.Sprintf(f, a...)) }
				rf := egress.WatchRules(*rulesPath, srcs, logf)
				filter = egress.NewFilter(timedRules(rf, project.TimedFileOfRules(*rulesPath), logf), netd.HostNetworks)
				files = func() []string {
					lines := []string{netd.FileLine("rules", rf.State().Good)}
					for _, s := range srcs {
						if g, ok := s.(*egress.GlobalGroups); ok {
							lines = append(lines, netd.FileLine("groups", g.State().Good))
						}
					}
					return lines
				}
			}
			return filter, true, nil // the host alias for rules for host
		}
		return nil, false, fmt.Errorf("network mode %q: all, internet or filtered (closed has no netd)", m)
	}
	cfg.Mode = *mode
	if cfg.Policy, cfg.HostAlias, err = cfg.Modes(*mode); err != nil {
		return err
	}
	logrus.SetOutput(w)
	logrus.SetLevel(logrus.WarnLevel)

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	n, err := netd.New(cfg)
	if err != nil {
		return err
	}
	defer n.Close()
	for _, f := range forwards {
		if err := n.AddForward(f); err != nil {
			return err
		}
	}
	for _, f := range forwardFDs {
		if err := n.AddForwardFD(f.fd, f.f); err != nil {
			return err
		}
	}
	if *ctl != "" {
		if err := n.ServeControl(ctx, *ctl); err != nil {
			return err
		}
		defer os.Remove(*ctl)
	}
	if *ctr != "" {
		cfg.Log("serving the container " + *ctr)
		err = engine.ServeContainer(ctx, n, *ctr, gnet, *mtu, cfg.Log)
		cfg.Log("done with the container")
		return err
	}
	cfg.Log("listening on " + *sock + ", network " + gnet.String())
	err = n.ListenAndServe(ctx, *sock)
	cfg.Log("the VM is gone")
	return err
}

// timedRules are the rules of rf with the timed rules of the file
// timedPath (vmchamp filter add --for) in force before them, by the
// wall clock at each decision: one ends by itself, no command needed.
func timedRules(rf *egress.RulesFile, timedPath string, log func(string, ...any)) func() *egress.Rules {
	tf := egress.WatchTimed(timedPath, log)
	return func() *egress.Rules { return tf.Apply(rf.Rules()) }
}

// denyOrLog is where cfg says refusals go: Deny, else Log.
func denyOrLog(cfg netd.Config) func(string) {
	if cfg.Deny != nil {
		return cfg.Deny
	}
	return cfg.Log
}

// openAppend opens the log at path for appending, made if needed.
func openAppend(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
}
