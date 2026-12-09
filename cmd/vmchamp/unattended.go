package main

// vmchamp unattended: commands for programs (agents, scripts, CI) that never
// ask. Hidden from the overview and completion; only its own --help names them.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/check"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

var unattendedCmds = []subcommand{
	{name: "status", run: unattendedStatus},
	{name: "ls", run: unattendedLs},
	{name: "blocked", run: unattendedBlocked},
	{name: "groups", run: unattendedGroups},
	{name: "filter", run: unattendedFilter},
	{name: "self", run: unattendedSelf},
}

func unattended(ctx context.Context, args []string) error {
	fl := newFlags("unattended")
	args = helpFirst("unattended", args)
	if len(args) == 0 {
		commandError(fl.Name(), "which command? One of %s", strings.Join(subcommandNames(unattendedCmds), ", "))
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
	// State is none, running or stopped; unknown when the container engine does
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
	// NetworkTimed: a timed switch (vmchamp network --for): Mode until Until
	// (RFC 3339), then Then.
	NetworkTimed *timedState `json:"network_timed,omitempty"`
	SSH          struct {
		Aliases []string `json:"aliases"`        // the hosts of the ssh config entry
		User    string   `json:"user"`           // the user in the machine
		Port    int      `json:"port,omitempty"` // the forward on the host's 127.0.0.1, if it has one
		Config  string   `json:"config"`         // the entry, written by start
	} `json:"ssh"`
	Paths map[string]string `json:"paths"` // on the host, there or not (yet)
	// GitRisky: the entries in the project's .git that make git on the host
	// run a program ("FILE KEY" for config, "FILE" for a hook), as start and
	// stop check them; without clone the machine can write them.
	GitRisky []string `json:"git_risky"`
	// Secrets: the host files the machine may ask to read (vmchamp
	// secret), by name and comment, never their paths or contents; what
	// it may read now without asking, and how many of its requests wait
	// for the user.
	Secrets secretsState `json:"secrets"`
}

type secretsState struct {
	Names   []secretName  `json:"names"`
	Grants  []secretGrant `json:"grants"`
	Pending int           `json:"pending"`
}

type secretName struct {
	Name    string `json:"name"`
	Comment string `json:"comment"`
}

type secretGrant struct {
	Name  string `json:"name"`
	Until string `json:"until"` // RFC 3339, or "stop": until the machine stops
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

type timedState struct {
	Mode  string `json:"mode"`
	Until string `json:"until"`
	Then  string `json:"then"`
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
	st.GitRisky = gitEntryNames(ctx, p)
	if m != nil {
		if ns, ok := netdState(ctx, m); ok && ns.Timed() {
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

func stateOf(p *project.Project, home string, s *settings.Settings, m *engine.Machine) (*unattendedState, error) {
	st := &unattendedState{Name: p.Name, Machine: p.VM(), Dir: p.Dir, Scratch: p.Dir == "", Settings: s != nil,
		State: "none", Outdated: []string{}, Resize: []string{}, Paths: map[string]string{}, GitRisky: []string{}}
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
	st.Secrets = secretsOf(p)
	st.SSH.Aliases = []string{runcfg.Alias(p.Name), runcfg.OpenAlias(p.Name)}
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

// secretsOf is p's secrets for unattended status.
func secretsOf(p *project.Project) secretsState {
	out := secretsState{Names: []secretName{}, Grants: []secretGrant{}}
	if _, es, err := loadSecrets(p); err == nil {
		for _, e := range es {
			out.Names = append(out.Names, secretName{e.Name, e.Comment})
		}
	}
	if st, ok := bridgeSecrets(p); ok {
		for _, g := range st.Grants {
			until := "stop"
			if !g.Stop {
				until = g.Until.Format(time.RFC3339)
			}
			out.Grants = append(out.Grants, secretGrant{g.Name, until})
		}
		out.Pending = len(st.Pending)
	}
	return out
}
