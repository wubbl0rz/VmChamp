package main

// vmchamp unattended: the commands for programs (agents, scripts, CI),
// which ask nothing. Not in the overview nor in the shell completion:
// only its own help page (vmchamp unattended --help, vmchamp help
// unattended) names them.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// unattendedCmd is a command of vmchamp unattended.
type unattendedCmd struct {
	name string
	run  func(context.Context, []string) error
}

// unattendedCmds are vmchamp unattended's commands, in the order of its
// help page.
var unattendedCmds = []unattendedCmd{
	{"status", unattendedStatus},
	{"ls", unattendedLs},
	{"blocked", unattendedBlocked},
	{"groups", unattendedGroups},
	{"filter", unattendedFilter},
	{"self", unattendedSelf},
}

// unattended is vmchamp unattended <command> [options] [name | dir].
func unattended(ctx context.Context, args []string) error {
	fl := newFlags("unattended")
	args = helpFirst("unattended", args)
	if len(args) == 0 {
		commandError(fl.Name(), "which command? One of %s", unattendedNames())
	}
	if isHelp(args[0]) {
		parseFlags(fl, args) // the help page, and exit
	}
	i := slices.IndexFunc(unattendedCmds, func(c unattendedCmd) bool { return c.name == args[0] })
	if i < 0 {
		commandError(fl.Name(), "unknown command %q, one of %s", args[0], unattendedNames())
	}
	return unattendedCmds[i].run(ctx, args[1:])
}

func unattendedNames() string {
	var names []string
	for _, c := range unattendedCmds {
		names = append(names, c.name)
	}
	return strings.Join(names, ", ")
}

// unattendedState is what vmchamp unattended status prints, as JSON.
// Fields are only added, none renamed or removed.
type unattendedState struct {
	Name    string `json:"name"`          // the project's machine name, its ssh alias
	Machine string `json:"machine"`       // the machine's own name (vmchamp-<name>)
	Dir     string `json:"dir,omitempty"` // the project dir; none for a scratch machine
	Scratch bool   `json:"scratch"`
	// Settings: saved (setup ran); without, start asks first (in a
	// terminal).
	Settings bool   `json:"settings"`
	Backend  string `json:"backend,omitempty"` // vm or container: the machine's, else the settings'
	Distro   string `json:"distro,omitempty"`  // the settings' Linux
	// State is none (no machine), running or stopped; unknown when the
	// engine of the container machine does not answer (Error says why).
	State string `json:"state"`
	// Error: why State is unknown, else none.
	Error *stateError `json:"error,omitempty"`
	// Outdated: what changed since the machine was made (settings,
	// features, image, ...); empty: current. A running one stays as it
	// is, start replaces a stopped one after asking (never without a
	// terminal).
	Outdated []string `json:"outdated"`
	// Resize: sizes the next start applies without a new machine.
	Resize []string `json:"resize"`
	// NewerBase: a newer base of the machine's image is ready (vmchamp
	// self rebuild); start in a terminal asks to rebuild the machine on
	// it, unless that was snoozed (NewerBaseSnoozed).
	NewerBase        bool `json:"newer_base"`
	NewerBaseSnoozed bool `json:"newer_base_snoozed,omitempty"`
	// MadeByNewer: the machine was made by a newer vmchamp (the
	// downgrade guard): this one neither starts nor replaces it, and
	// it is neither outdated nor resized.
	MadeByNewer *newerState `json:"made_by_newer,omitempty"`
	Network     string      `json:"network,omitempty"` // the machine's mode, else the settings'
	// NetworkTimed: a timed switch of the running machine (vmchamp
	// network --for): Mode until Until (RFC 3339), then Then by itself.
	NetworkTimed *timedState `json:"network_timed,omitempty"`
	SSH          struct {
		Aliases []string `json:"aliases"`        // the hosts of the ssh config entry
		User    string   `json:"user"`           // the user in the machine
		Port    int      `json:"port,omitempty"` // the forward on the host's 127.0.0.1, if it has one
		Config  string   `json:"config"`         // the entry, written by start
	} `json:"ssh"`
	Paths map[string]string `json:"paths"` // on the host, there or not (yet)
}

// newerState is unattended status's made_by_newer (newerError).
type newerState struct {
	By      string `json:"by,omitempty"` // the vmchamp that made it (version or dev-<commit>), if it says
	Kind    string `json:"kind"`         // machine or container: whose rev is newer
	Rev     int    `json:"rev"`          // the machine's rev
	ThisRev int    `json:"this_rev"`     // this vmchamp's rev of that kind
	Fix     string `json:"fix"`          // what to install
}

// stateError is unattended status's error: the engine that does not
// answer.
type stateError struct {
	Engine  string `json:"engine"`  // the engine's host, as unix:///run/docker.sock
	Message string `json:"message"` // what is wrong, as status says it
	Hint    string `json:"hint"`    // what to do about it
}

// timedState is unattended status's network_timed.
type timedState struct {
	Mode  string `json:"mode"`
	Until string `json:"until"`
	Then  string `json:"then"`
}

// unattendedStatus is vmchamp unattended status [name | dir]: the
// project's machine as JSON, on the host. It only looks, as status:
// it makes, locks and changes nothing.
func unattendedStatus(ctx context.Context, args []string) error {
	fl := newFlags("unattended status")
	p, home, err := load(ctx, fl, args)
	if err != nil {
		return err
	}
	path, err := p.SettingsFile()
	if err != nil {
		return err
	}
	s, err := settings.Load(path)
	if err != nil {
		return err
	}
	_, _, m, mErr := statusMachine(ctx, p, s)
	// The engine the container machine is on does not answer: the
	// project and its settings all the same, the machine as unknown,
	// and exit 1 (as status).
	downEP, engineDown := engine.DownEndpoint(mErr)
	if mErr != nil && !engineDown {
		return mErr
	}
	st, err := stateOf(p, home, s, m)
	if err != nil {
		return err
	}
	if engineDown {
		st.State = "unknown"
		st.Error = &stateError{
			Engine:  downEP.Host,
			Message: downEP.Host + " (" + downEP.Source + ") does not answer (" + engine.DownReason(mErr) + ")",
			Hint:    check.DownHint(downEP, mErr),
		}
	}
	if m != nil {
		if ns, ok := engine.NetworkState(ctx, m); ok && ns.Timed() {
			st.NetworkTimed = &timedState{Mode: ns.Mode, Until: ns.Until.Format(time.RFC3339), Then: ns.After}
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(st); err != nil {
		return err
	}
	if st.Error != nil {
		os.Exit(1)
	}
	return nil
}

// stateOf is unattended status of p's machine m (nil: none) with the
// settings s (nil: none yet).
func stateOf(p *project.Project, home string, s *settings.Settings, m *engine.Machine) (*unattendedState, error) {
	st := &unattendedState{Name: p.Name, Machine: p.VM(), Dir: p.Dir, Scratch: p.Dir == "", Settings: s != nil,
		State: "none", Outdated: []string{}, Resize: []string{}, Paths: map[string]string{}}
	if s != nil {
		h := settings.DetectHost()
		s.Fit(h)
		s.TakeHost(h) // as start takes them
		st.Backend, st.Distro, st.Network = s.Backend, s.Linux().Name, s.Network
	}
	if m != nil {
		st.Backend = m.Backend
		st.State = "stopped"
		if m.Running() {
			st.State = "running"
		}
		if n := m.Labels[engine.SettingLabel("network")]; n != "" {
			st.Network = n
		}
		if s != nil {
			if why, rs, err := machineDiff(p, s, m); err == nil {
				st.Outdated = append(st.Outdated, why...)
				st.Resize = append(st.Resize, rs.what...)
			}
		}
		st.SSH.Port = m.SSHPort()
		if _, _, b, ok := newerBase(m.Labels); ok {
			st.NewerBase, st.NewerBaseSnoozed = true, snoozed(b, time.Now())
		}
		var newer *newerError
		if errors.As(madeByNewer(p.Name, m), &newer) {
			st.MadeByNewer = &newerState{By: newer.by, Kind: newer.kind, Rev: newer.rev, ThisRev: newer.own, Fix: newer.hint()}
		}
	}
	st.SSH.Aliases = []string{p.Name, runcfg.OpenAlias(p.Name)}
	st.SSH.User = userOf(p, m)
	st.SSH.Config = sshConfigPath(home, p.Name)

	add := func(key string, f func() (string, error)) {
		if v, err := f(); err == nil && v != "" {
			st.Paths[key] = v
		}
	}
	add("settings", p.SettingsFile)
	add("home", p.HomeDir)
	add("rules", p.RulesFile)
	add("bridge_log", p.BridgeLogFile)
	add("build_log", p.BuildLogFile)
	if cache, err := project.CacheDir(); err == nil {
		st.Paths["cache"] = cache
	}
	if st.Backend != "" {
		mm, eng := m, ""
		if mm == nil {
			mm = &engine.Machine{Name: p.VM(), Backend: st.Backend}
		} else {
			eng = m.Labels[engineLabel]
		}
		mp := engine.PathsOf(mm, eng)
		if mp.Dir != "" {
			st.Paths["machine"] = mp.Dir
		}
		if mp.Run != "" {
			st.Paths["runtime"] = mp.Run
		}
	}
	return st, nil
}
