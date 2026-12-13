package main

// vmchamp auth claude status, and the machines part of vmchamp auth: which
// machines have auth = claude and whether each has the current token. A
// machine's bridge notes what it handed on (claudeMark: the token's
// fingerprint and expiry, when; never the token) in the host's AuthDir, so
// the status reads it without asking the machines.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// claudeMark is what a machine's bridge handed on last: no secret.
type claudeMark struct {
	ID      string    `json:"id,omitempty"`      // claudeauth.Token.ID
	Expires int64     `json:"expires,omitempty"` // Unix milliseconds
	Got     time.Time `json:"got"`               // when it was handed on
	Own     bool      `json:"own,omitempty"`     // a login of its own: left alone
}

// claudeMarksDir holds a claudeMark per machine, by its machine name.
func claudeMarksDir() (string, error) { return authFile("claude-machines") }

func claudeMarkFile(vm string) (string, error) {
	if vm == "" || vm != filepath.Base(vm) || strings.HasPrefix(vm, ".") {
		return "", fmt.Errorf("no machine name: %q", vm)
	}
	dir, err := claudeMarksDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, vm), nil
}

// claudeMarkSave notes that vm got t (own: has a login of its own).
// Nothing for vm "" (tests).
func claudeMarkSave(vm string, t claudeauth.Token, own bool) error {
	if vm == "" {
		return nil
	}
	path, err := claudeMarkFile(vm)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	m := claudeMark{Got: time.Now().UTC().Truncate(time.Second), Own: own}
	if !own {
		m.ID, m.Expires = t.ID(), t.ExpiresAt
	}
	b, _ := json.Marshal(m)
	return fsutil.WriteFile(path, append(b, '\n'), 0o600)
}

// claudeMarkRemove notes that vm has none of ours.
func claudeMarkRemove(vm string) error {
	if vm == "" {
		return nil
	}
	path, err := claudeMarkFile(vm)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// claudeMarkLoad is vm's claudeMark; ok is false without one.
func claudeMarkLoad(vm string) (m claudeMark, ok bool) {
	path, err := claudeMarkFile(vm)
	if err != nil {
		return m, false
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4<<10 {
		return m, false
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &m) != nil {
		return claudeMark{}, false
	}
	return m, true
}

// claudeNoLogin says why the host has no shared login to hand on, "" when
// it has one (also one that has expired: the login machine renews it): none
// yet (never logged in, logged out, or the host rebooted with the login
// machine stopped), or its sign-in ended.
func claudeNoLogin(now time.Time) string {
	if path, err := claudeEndsFile(); err == nil {
		if ends, err := claudeauth.LoadEnds(path); err == nil && !ends.After(now) {
			return "the sign-in ended " + whenLong(ends)
		}
	}
	path, err := claudeTokenFile()
	if err != nil {
		return err.Error()
	}
	if _, err := os.Lstat(path); err != nil {
		return "no shared login yet"
	}
	return ""
}

// claudeLoginWarning is the warning for a machine with auth = claude
// while claudeNoLogin: setup's logins row, auth add claude, a start.
func claudeLoginWarning(now time.Time) string {
	why := claudeNoLogin(now)
	if why == "" {
		return ""
	}
	return "claude: " + why + ": vmchamp auth claude login"
}

// authLogins are setup's warnings per tool of settings.AuthTools without a
// shared login (Host.Logins).
func authLogins() map[string]string {
	ws := map[string]string{}
	if w := claudeLoginWarning(time.Now()); w != "" {
		ws["claude"] = w
	}
	return ws
}

// authClaudeMachine is a machine with auth = claude.
type authClaudeMachine struct {
	name, state string
}

// claudeAuthMachines are the machines with auth = claude, by name, but the
// login machine; cerr is the container engine's error, if it did not
// answer (its machines are missing then).
var claudeAuthMachines = func(ctx context.Context) (ams []authClaudeMachine, err, cerr error) {
	ctx, cancel := context.WithTimeout(ctx, machinesTimeout)
	defer cancel()
	ms, err, cerr := installedMachines(ctx)
	if err != nil {
		return nil, err, cerr
	}
	for _, m := range ms {
		name := project.NameOf(m.Name)
		if name == m.Name {
			continue // not vmchamp's
		}
		p := project.Scratch(name)
		if d := m.Labels[engine.ProjectLabel]; d != "" {
			if project.NotOurs(d) {
				continue
			}
			p = project.At(d)
			p.Name = name
		}
		if isAuthMachine(p) {
			continue
		}
		if on, err := projectAuthClaude(p); err != nil || !on {
			continue
		}
		ams = append(ams, authClaudeMachine{name: name, state: m.State})
	}
	slices.SortFunc(ams, func(a, b authClaudeMachine) int { return strings.Compare(a.name, b.name) })
	return ams, nil, cerr
}

// claudeMachinesStatus writes status's machines part: each machine with
// auth = claude, its state, and whether it has the host's token (cur,
// zero without one), from its bridge's claudeMark.
func claudeMachinesStatus(ctx context.Context, w io.Writer, cur claudeauth.Token, now time.Time) error {
	ams, err, cerr := claudeAuthMachines(ctx)
	if err != nil {
		return err
	}
	if cerr != nil {
		ui.Warn(w, "containers not listed: %v", cerr)
	}
	if len(ams) == 0 {
		fmt.Fprintln(w, "  machines       none with auth = claude")
		fmt.Fprintln(w, ui.Dim(claudeGetsIt))
		return nil
	}
	fmt.Fprintf(w, "  machines       %d with auth = claude\n", len(ams))
	nw, sw := 0, 0
	for _, a := range ams {
		nw, sw = max(nw, len(a.name)), max(sw, len(a.state))
	}
	for _, a := range ams {
		state := fmt.Sprintf("%-*s", sw, a.state)
		if a.state == "running" {
			state = ui.Green(state)
		}
		fmt.Fprintf(w, "    %s  %s  %s\n", ui.Bold(fmt.Sprintf("%-*s", nw, a.name)), state, claudeMarkText(project.Scratch(a.name).VM(), a.state == "running", cur, now))
	}
	return nil
}

// claudeMarkText says whether machine vm (running or not) has the host's
// token cur, how old the one it has is.
func claudeMarkText(vm string, running bool, cur claudeauth.Token, now time.Time) string {
	m, ok := claudeMarkLoad(vm)
	switch {
	case ok && m.Own:
		return "a login of its own: left alone"
	case !ok && running:
		return ui.Yellow("no token") + ui.Aside("its bridge hands one on within seconds of a login")
	case !ok:
		return ui.Dim("no token · gets it at its start")
	}
	got := "got " + m.Got.Local().Format("15:04") + " (" + relTime(m.Got, now) + ")"
	if cur.AccessToken != "" && m.ID == cur.ID() {
		return ui.Green("current token") + ui.Aside(got)
	}
	exp := time.UnixMilli(m.Expires)
	old := "an older token"
	if cur.AccessToken == "" {
		old = "a token" // none on the host: none is current
	}
	if exp.After(now) {
		old += ", until " + exp.Format("15:04")
	} else {
		old += ", expired " + exp.Format("15:04")
	}
	if !running && cur.AccessToken != "" {
		return ui.Dim(old + " · " + got + " · its start hands on the current one")
	}
	return ui.Yellow(old) + ui.Aside(got)
}
