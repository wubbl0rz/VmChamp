package main

// vmchamp internal netd-caged: the half of netd that handles the guest's
// traffic, started by the other (netd.go), confined. Its files are fds and
// copies the keeper made; what it writes goes over the wire.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/sirupsen/logrus"
	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

func runNetdCaged(ctx context.Context, args []string) error {
	// First of all: nothing here starts a program.
	if err := engine.NoExec(); err != nil {
		return err
	}
	fl := newFlags("internal netd-caged")
	network := fl.String("network", "", "the guest network")
	mode := fl.String("mode", "", "the network mode")
	mtu := fl.Int("mtu", netd.MTU, "the guest's MTU")
	logFD := fl.Int("log-fd", 2, "the log")
	sockFD := fl.Int("socket-fd", -1, "the unix socket the frames come on, listening")
	again := fl.Bool("again", false, "serve who connects to it one after the other (a container's tap clients)")
	ctlFD := fl.Int("control-fd", -1, "the control socket, listening")
	rulesPath := fl.String("rules", "", "the copy of the rules file, the other copies beside it")
	distro := fl.String("distro", "", "the machine's distro, for the group @distro")
	var portsDirs, listen []string
	fl.Func("ports", "a dir of the registry of forward ports, read only; repeatable", func(s string) error {
		portsDirs = append(portsDirs, s)
		return nil
	})
	fl.Func("listen", "FD@LOCAL=GUEST: forward what connects to the inherited listening socket FD; repeatable", func(s string) error {
		listen = append(listen, s)
		return nil
	})
	parseFlags(fl, args)
	gnet, err := netd.ParseNetwork(*network)
	if err != nil || *sockFD < 0 || len(portsDirs) == 0 || fl.NArg() != 0 {
		commandError(fl.Name(), "only vmchamp internal netd starts it")
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	wire := newNetdWire()
	go wire.answers(os.Stdin, cancel)

	w := os.NewFile(uintptr(*logFD), "log")
	cfg := netd.Config{MTU: *mtu, Network: gnet, Mode: *mode, Log: netdLogTo(w),
		Ports: netd.NewPorts(portsDirs[0], portsDirs[1:]...)}
	cfg.Deny = func(s string) { wire.send(netdMsgDeny, []byte(netdLogLine(s))) }
	logrus.SetOutput(w)
	logrus.SetLevel(logrus.WarnLevel)
	f := &netdFilter{rules: *rulesPath, distro: *distro, say: cfg.Deny, sync: func() { wire.sync(ctx.Done()) }}
	cfg.Files = f.files
	if *rulesPath != "" {
		// Refusals, for vmchamp filter's view, saved beside the rules;
		// filtered only (also after switching to it).
		cfg.Blocks = blocks.OpenVia(blocks.Path(*rulesPath), cfg.Deny,
			func(b []byte) error { return wire.send(netdMsgRecord, b) },
			func() error { return wire.send(netdMsgClear, nil) })
		defer cfg.Blocks.Close()
	}
	// Each mode's policy, also for switching a running machine
	// (netd.Config.Modes, via setup or start).
	cfg.Modes = func(m string) (netd.Policy, bool, error) {
		switch m {
		case "all":
			return egress.All(), true, nil
		case "internet":
			return egress.Internet(), false, nil
		case "filtered":
			p, err := f.policy()
			return p, err == nil, err // the host alias for rules for host
		}
		return nil, false, fmt.Errorf("network mode %q: all, internet or filtered (closed has no netd)", m)
	}
	if cfg.Policy, cfg.HostAlias, err = cfg.Modes(*mode); err != nil {
		return err
	}
	n, err := netd.New(cfg)
	if err != nil {
		return err
	}
	defer n.Close()
	for _, s := range listen {
		fd, rest, _ := strings.Cut(s, "@")
		fw, err := netd.ParseForward(rest, gnet)
		if err != nil {
			return err
		}
		i, err := strconv.Atoi(fd)
		if err != nil {
			return err
		}
		ln, err := inheritedListener(i)
		if err != nil {
			return fmt.Errorf("forward %s: %w", fw, err)
		}
		if err := n.AddForwardListener(fw, ln, nil); err != nil { // the keeper has the claim
			return err
		}
	}
	if *ctlFD >= 0 {
		ln, err := inheritedListener(*ctlFD)
		if err != nil {
			return fmt.Errorf("the control socket: %w", err)
		}
		n.ServeControlOn(ctx, ln)
	}
	ln, err := inheritedListener(*sockFD)
	if err != nil {
		return fmt.Errorf("the frames' socket: %w", err)
	}
	if err := wire.send(netdMsgReady, nil); err != nil {
		return err
	}
	return n.ServeListener(ctx, ln, *again)
}

func inheritedListener(fd int) (net.Listener, error) {
	f := os.NewFile(uintptr(fd), "listener")
	if f == nil {
		return nil, fmt.Errorf("fd %d: no such fd", fd)
	}
	defer f.Close()
	return net.FileListener(f)
}

// netdFilter is network mode filtered's policy, made once it is first
// needed.
type netdFilter struct {
	rules, distro string
	say           func(string) // reloads and errors go where refusals go: the bridge log
	sync          func()       // before each look at the files

	mu     sync.Mutex
	filter *egress.Filter
	lines  func() []string
}

func (f *netdFilter) policy() (netd.Policy, error) {
	if f.rules == "" {
		return nil, errors.New("no rules file (--rules): network filtered needs a new start")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.filter == nil {
		srcs := rulesSourcesOf(f.rules, plan.DistroByName(f.distro))
		rf := egress.WatchRules(f.rules, srcs, func(s string, a ...any) { f.say(fmt.Sprintf(s, a...)) })
		f.filter = egress.NewFilter(func() *egress.Rules {
			f.sync()
			return rf.Rules()
		}, netd.HostNetworks)
		f.lines = func() []string {
			f.sync()
			lines := []string{netd.FileLine("rules", rf.State().Good)}
			for _, s := range srcs {
				if g, ok := s.(*egress.GlobalGroups); ok {
					lines = append(lines, netd.FileLine("groups", g.State().Good))
				}
			}
			return lines
		}
	}
	return f.filter, nil
}

// files is how filtered goes by its files (netd.Config.Files).
func (f *netdFilter) files() []string {
	f.mu.Lock()
	lines := f.lines
	f.mu.Unlock()
	if lines == nil {
		return nil
	}
	return lines()
}
