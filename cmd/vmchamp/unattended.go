package main

// vmchamp unattended: commands for programs (agents, scripts, CI) that never
// ask. Hidden from the overview and completion; only its own --help names them.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

var unattendedCmds = []subcommand{
	{name: "status", run: unattendedStatus},
	{name: "ls", run: unattendedLs},
	{name: "blocked", run: unattendedBlocked},
	{name: "groups", run: unattendedGroups},
	{name: "filter", run: unattendedFilter},
	{name: "self", run: unattendedSelf},
	{name: "desktop", run: unattendedDesktop},
}

func unattended(ctx context.Context, args []string) error {
	fl := newFlags("unattended")
	args = helpFirst("unattended", args)
	if len(args) == 0 {
		commandError(fl.Name(), "name a command: %s", orList(subcommandNames(unattendedCmds)))
	}
	if isHelp(args[0]) {
		parseFlags(fl, args) // the help page, and exit
	}
	return runSubcommand(ctx, fl.Name(), unattendedCmds, args)
}

// unattendedState is what vmchamp unattended status prints as JSON. Fields
// are only ever added, never renamed or removed.
type unattendedState struct {
	Name    string `json:"name"`          // the project's machine name, its ssh alias
	Machine string `json:"machine"`       // the machine's own name (vmchamp-<name>)
	Dir     string `json:"dir,omitempty"` // the project dir; none for a scratch machine
	Scratch bool   `json:"scratch"`
	// Settings: setup ran; without, start asks first (in a terminal).
	Settings bool   `json:"settings"`
	Backend  string `json:"backend,omitempty"` // vm or container: the machine's, else the settings'
	Distro   string `json:"distro,omitempty"`  // the settings' Linux
	// Template is the template the settings started from (setup --from).
	Template string `json:"template,omitempty"`
	// State is none, running or stopped, or what halts a machine that is
	// alive (paused, io-error, …); unknown when the container engine does
	// not answer (see Error).
	State string `json:"state"`
	// Error says why State is unknown.
	Error *stateError `json:"error,omitempty"`
	// Outdated: what changed since the machine was made; empty if current. Start
	// replaces a stopped one after asking (never without a terminal).
	Outdated []string `json:"outdated"`
	// Resize: sizes the next start applies in place.
	Resize []string `json:"resize"`
	// NewerBase: a newer base image is ready (vmchamp self rebuild); start in a
	// terminal offers to rebuild unless snoozed.
	NewerBase        bool `json:"newer_base"`
	NewerBaseSnoozed bool `json:"newer_base_snoozed,omitempty"`
	// MadeByNewer: made by a newer vmchamp (downgrade guard): this one neither
	// starts nor replaces it, and reports it neither outdated nor resized.
	MadeByNewer *newerState `json:"made_by_newer,omitempty"`
	Network     string      `json:"network,omitempty"` // the machine's mode, else the settings'
	// NetworkUntilStop: a switch until the machine stops (setup
	// network=internet-until-stop): Mode in force now, Then at its next start.
	NetworkUntilStop *untilStopState `json:"network_until_stop,omitempty"`
	SSH              struct {
		Aliases []string `json:"aliases"`        // the hosts of the ssh config entry
		User    string   `json:"user"`           // the user in the machine
		Port    int      `json:"port,omitempty"` // the forward on the host's 127.0.0.1, if it has one
		Config  string   `json:"config"`         // the entry, written by start
	} `json:"ssh"`
	Paths map[string]string `json:"paths"` // on the host, there or not (yet)
	// Disk: what the machine takes on the host; none without a machine.
	Disk *diskState `json:"disk,omitempty"`
	// GitRisky: the entries in the project's .git that make git on the host
	// run a program ("FILE KEY" for config, "FILE" for a hook), as start and
	// stop check them; without clone the machine can write them.
	GitRisky []string `json:"git_risky"`
	// AsksOpen: how many asks for network rules from the machine wait for
	// the user (vmchamp-info filter ask; decided in vmchamp filter).
	AsksOpen int `json:"asks_open"`
}

type newerState struct {
	By      string `json:"by,omitempty"` // the vmchamp that made it (version or dev-<commit>), if it says
	Kind    string `json:"kind"`         // machine or container: whose rev is newer
	Rev     int    `json:"rev"`          // the machine's rev
	ThisRev int    `json:"this_rev"`     // this vmchamp's rev of that kind
	Fix     string `json:"fix"`          // what to install
}

type stateError struct {
	Engine  string `json:"engine"`  // the engine's host, as unix:///run/docker.sock
	Message string `json:"message"` // what is wrong, as status says it
	Hint    string `json:"hint"`    // what to do about it
}

type untilStopState struct {
	Mode string `json:"mode"`
	Then string `json:"then"`
}

// unattendedStatus prints the project's machine as JSON. Like status it only
// looks: it creates, locks and changes nothing.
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
	// The container engine does not answer: report the project anyway, the
	// machine as unknown, and exit 1 like status.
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
		dir, _ := p.HomeDir()
		st.Disk = diskOf(ctx, *m, dir).state()
	}
	st.GitRisky = gitEntryNames(ctx, p)
	if now := untilStopNow(ctx, m); now != "" && s != nil {
		st.NetworkUntilStop = &untilStopState{Mode: now, Then: s.Network}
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

func stateOf(p *project.Project, home string, s *settings.Settings, m *engine.Machine) (*unattendedState, error) {
	st := &unattendedState{Name: p.Name, Machine: p.VM(), Dir: p.Dir, Scratch: p.Dir == "", Settings: s != nil,
		State: "none", Outdated: []string{}, Resize: []string{}, Paths: map[string]string{}, GitRisky: []string{},
		AsksOpen: len(openAsks(p))}
	if s != nil {
		h := settings.DetectHost()
		s.Fit(h)
		s.TakeHost(h) // as start takes them
		st.Backend, st.Distro, st.Network, st.Template = s.Backend, s.Linux().Name, s.Network, s.Template
	}
	if m != nil {
		st.Backend = m.Backend
		st.State = "stopped"
		if m.Alive() {
			// "running", or what halts it: "io-error", "paused", …
			st.State = m.State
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
	st.SSH.Aliases = []string{thisSetup().Alias(p.Name), thisSetup().OpenAlias(p.Name)}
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
