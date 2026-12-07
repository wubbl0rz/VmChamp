package main

// vmchamp filter in a terminal: the full-screen view (package
// filtertui) of the project's rules and what its machine's network
// refused, live, and of the groups (@). filter add without a rule opens
// it on the blocks, filter rm without one on the rules; filter groups
// on the groups alone, no project needed.

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/filtertui"
	"github.com/wubbl0rz/VmChamp/internal/netd"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// tuiTerminal tells whether the view can run: stdin and stdout are a
// terminal.
func tuiTerminal() bool {
	fi, err := os.Stdout.Stat()
	return ui.Interactive() && err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// tuiEnv is filtertui.Env for p: its rules file, its timed rules, the
// record of its machine's blocks (st, kept current by the follower),
// the global groups file. p nil: the global groups alone.
type tuiEnv struct {
	p  *project.Project
	mu sync.Mutex
	st *blocks.State
}

func (e *tuiEnv) ReadRules() ([]byte, error) {
	if e.p == nil {
		return nil, nil
	}
	_, b, err := readRulesFile(e.p)
	return b, err
}

func (e *tuiEnv) WriteRules(b []byte) error {
	if e.p == nil {
		return errors.New("no project")
	}
	path, err := e.p.SafeRulesFile()
	if err != nil {
		return err
	}
	return writeRules(path, b)
}

func (e *tuiEnv) ReadGlobal() ([]byte, error) {
	path, err := project.GroupsFile()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

func (e *tuiEnv) WriteGlobal(b []byte) error {
	path, err := project.GroupsFile()
	if err != nil {
		return err
	}
	return writeRules(path, b)
}

func (e *tuiEnv) GroupUsers(names []string) map[string][]string {
	return projectGroupUses(names)
}

func (e *tuiEnv) Timed() []egress.TimedRule {
	if e.p == nil {
		return nil
	}
	return projectTimed(e.p)
}

func (e *tuiEnv) EndTimed(texts []string) error {
	for _, t := range texts {
		if _, err := timedRm(e.p, io.Discard, nil, t); err != nil {
			return err
		}
	}
	return nil
}

// Blocks are the targets refused that a rule would allow and no rule
// allows by now (as filter blocked decides it), by the rules on disk.
func (e *tuiEnv) Blocks() []blocks.Target {
	if e.p == nil {
		return nil
	}
	_, b, _ := readRulesFile(e.p)
	rs, _ := parseRules(e.p, b)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st == nil {
		return nil
	}
	return blockedList(rs, e.st, blocks.View{Offers: true}, time.Now(), func(t blocks.Target) bool { return t.Allow != "" && !t.AllowedNow() })
}

// fixedSources are the levels of groups the view shows only, for
// distro d (nil: no @distro): vmchamp's and the features'.
func fixedSources(d *plan.Distro) []egress.GroupSource {
	fd, _ := project.FeaturesDir()
	own := ""
	if d != nil {
		own = distroGroup(d)
	}
	return []egress.GroupSource{egress.Shipped(distroGroups(), own), featureSource(fd)}
}

// globalGroupsTUI opens the view on the groups alone (filter groups):
// the global ones to change, the features' and vmchamp's; no project,
// no rules.
func globalGroupsTUI(ctx context.Context) error {
	m, err := filtertui.New(filtertui.Config{
		Fixed:      fixedSources(nil),
		GlobalHead: globalGroupsHead,
		LAN:        netd.HostNetworks(),
		Global:     true,
	}, &tuiEnv{})
	if err != nil {
		return err
	}
	none := make(chan struct{})
	close(none)
	return filtertui.Run(ctx, m, none)
}

// filterModes are the network modes m offers in p's view: its
// backend's on this host; none without settings, why then.
func filterModes(p *project.Project) (modes []string, why string) {
	path, err := p.SettingsFile()
	if err != nil {
		return nil, err.Error()
	}
	s, err := settings.Load(path)
	switch {
	case err != nil:
		return nil, err.Error()
	case s == nil:
		return nil, noSettingsYet(p).Error()
	}
	return backendNetworks(s.Backend, engine.HasVsock()), ""
}

// filterTUI opens the view of p's rules, in pane focus.
func filterTUI(ctx context.Context, p *project.Project, focus filtertui.Pane) error {
	src, err := blockedSourceOf(ctx, p)
	if err != nil {
		return err
	}
	fctx, cancel := context.WithCancel(ctx)
	defer cancel()
	env := &tuiEnv{p: p}
	changed := make(chan struct{}, 1)
	if st, msgs, err := src.follow(fctx); err == nil {
		env.st = st
		go func() {
			defer close(changed)
			for m := range msgs {
				env.mu.Lock()
				if m.Clear {
					env.st = &blocks.State{}
				} else {
					env.st.Add(*m.Event)
				}
				env.mu.Unlock()
				select {
				case changed <- struct{}{}:
				default:
				}
			}
		}()
	} else {
		close(changed)
	}
	modes, noModes := filterModes(p)
	m, err := filtertui.New(filtertui.Config{
		Name:       p.Name,
		Mode:       projectNetwork(p),
		Running:    src.ctl != "",
		Template:   rulesTemplate(p),
		Fixed:      fixedSources(projectDistro(p)),
		GlobalHead: globalGroupsHead,
		LAN:        netd.HostNetworks(),
		Focus:      focus,
		Modes:      modes,
		ModeNotes:  networkModeDescs,
		NoModes:    noModes,
		SwitchMode: func(mode string, w io.Writer) (string, error) {
			err := switchNetwork(ctx, quietOut(w), p, mode)
			return projectNetwork(p), err
		},
	}, env)
	if err != nil {
		return err
	}
	return filtertui.Run(ctx, m, changed)
}
