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
// login on the host (Host.LoginWarns): no shared Claude login, no ssh
// agent.
func authLogins() map[string]string {
	ws := map[string]string{}
	if w := claudeLoginWarning(time.Now()); w != "" {
		ws["claude"] = w
	}
	return ws
}

// authToolMachine is a machine with auth = a tool.
type authToolMachine struct {
	name, state string
	p           *project.Project
}

// authMachines are the machines with auth = tool, by name, but the login
// machine; cerr is the container engine's error, if it did not answer
// (its machines are missing then).
var authMachines = func(ctx context.Context, tool string) (ams []authToolMachine, err, cerr error) {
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
		if on, err := projectAuth(p, tool); err != nil || !on {
			continue
		}
		ams = append(ams, authToolMachine{name: name, state: m.State, p: p})
	}
	slices.SortFunc(ams, func(a, b authToolMachine) int { return strings.Compare(a.name, b.name) })
	return ams, nil, cerr
}

// authProblem is a problem of the auth report, printed after the facts.
type authProblem struct{ kind, what, fix string }

// authReport collects the problems of vmchamp auth's parts: the output
// style puts them last, errors first, then warnings, then hints.
type authReport struct{ problems []authProblem }

func (r *authReport) add(kind, what, fix string) {
	r.problems = append(r.problems, authProblem{kind, what, fix})
}

// write prints r's problems after a blank line, if it has any.
func (r *authReport) write(w io.Writer) {
	if len(r.problems) == 0 {
		return
	}
	fmt.Fprintln(w)
	for _, k := range []string{ui.KindError, ui.KindWarning, ui.KindHint} {
		for _, p := range r.problems {
			if p.kind == k {
				ui.Problem(w, p.kind, p.what, p.fix)
			}
		}
	}
}

// authStatus is vmchamp auth: claude's part, ssh's, then their problems.
func authStatus(ctx context.Context, w io.Writer, p *project.Project, now time.Time) error {
	var r authReport
	if err := claudePart(ctx, w, &r, p, now); err != nil {
		return err
	}
	fmt.Fprintln(w)
	if err := sshOwnStatus(ctx, w, &r); err != nil {
		return err
	}
	r.write(w)
	return nil
}

// claudeStatus is vmchamp auth claude status: claude's part of vmchamp
// auth, then its problems.
func claudeStatus(ctx context.Context, w io.Writer, p *project.Project, now time.Time) error {
	var r authReport
	if err := claudePart(ctx, w, &r, p, now); err != nil {
		return err
	}
	r.write(w)
	return nil
}

// claudePart writes claude's part: a header with the login's state, the
// login machine, until when its token holds, when its sign-in ends, then
// the machines with auth = claude (claudeMachinesStatus); its problems go
// to r.
func claudePart(ctx context.Context, w io.Writer, r *authReport, p *project.Project, now time.Time) error {
	m, err := authMachine(ctx, p)
	if err != nil {
		return err
	}
	path, err := claudeTokenFile()
	if err != nil {
		return err
	}
	t, err := claudeauth.Load(path)
	have := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !have {
		t = claudeauth.Token{}
	}
	endsPath, err := claudeEndsFile()
	if err != nil {
		return err
	}
	ends, eerr := claudeauth.LoadEnds(endsPath)
	ended := eerr == nil && !ends.After(now)

	ams, err, cerr := authMachines(ctx, "claude")
	if err != nil {
		return err
	}
	// A machine with auth = claude runs: its bridge renews the token.
	renewing := slices.ContainsFunc(ams, func(a authToolMachine) bool { return a.state == "running" })
	fail, failing := claudeFailLoad()

	state := ui.Green("logged in")
	switch {
	case ended:
		state = ui.Red("sign-in ended")
		r.add(ui.KindError, "the Claude sign-in ended "+whenLong(ends)+" · "+ui.AgoAt(ends, now), "vmchamp auth claude login")
	case !have:
		state = ui.Yellow("not logged in")
		r.add(ui.KindWarning, "no shared Claude Code login yet", "vmchamp auth claude login")
	case failing && !t.Valid(now, claudeRenewBefore):
		// Tried and failed: said also when no machine runs to try again.
		kind, what := ui.KindWarning, "renewing the token fails since "+fail.Since.Local().Format("15:04")
		if !t.Valid(now, 0) {
			kind, what = ui.KindError, what+", it expired "+ui.AgoAt(t.Expires(), now)
		}
		if renewing {
			what += " · tried again every " + ui.Dur(claudeFailWait(fail))
		}
		r.add(kind, what+" · "+fail.What, "vmchamp auth claude refresh")
	case !t.Valid(now, 0) && renewing:
		r.add(ui.KindWarning, "the token expired "+ui.AgoAt(t.Expires(), now), "vmchamp auth claude refresh")
	}
	fmt.Fprintf(w, "%s  %s%s\n", ui.Bold("claude"), state, ui.Aside("experimental"))

	var kv ui.KVList
	switch {
	case m == nil:
		kv.Add("login machine", "%s", authName+ui.Aside("not made yet"))
	case m.State == "running":
		kv.Add("login machine", "%s", authName+ui.Aside(m.State)+ui.Aside("stops after the renewal"))
	default:
		kv.Add("login machine", "%s", authName+ui.Aside(m.State)+ui.Aside("starts to renew"))
	}
	if v := claudeVersionLine(now); v != "" && m != nil {
		kv.Add("claude code", "%s", v)
	}
	if have {
		v := untilText(t.Expires(), now)
		if !t.Valid(now, 0) {
			v = ui.Yellow("expired " + t.Expires().Format("15:04"))
		}
		if fi, err := os.Stat(path); err == nil {
			v += ui.Aside("renewed " + ui.AgoAt(fi.ModTime(), now))
		}
		if !t.Valid(now, 0) && !renewing && !ended {
			v += ui.Aside("renewed again when a machine with auth = claude starts")
		}
		kv.Add("token", "%s", v)
	}
	switch {
	case eerr != nil || !have && !ended:
	case ended:
		kv.Add("sign-in", "%s", ui.Red("ended "+whenLong(ends)))
	default:
		kv.Add("sign-in", "%s", untilText(ends, now))
	}
	kv.Write(w)
	claudeMachinesTable(w, r, ams, cerr, t)
	return nil
}

// claudeMachinesStatus writes claude's machines block (claudeMachinesTable)
// for the machines with auth = claude.
func claudeMachinesStatus(ctx context.Context, w io.Writer, r *authReport, cur claudeauth.Token, now time.Time) error {
	ams, err, cerr := authMachines(ctx, "claude")
	if err != nil {
		return err
	}
	claudeMachinesTable(w, r, ams, cerr, cur)
	return nil
}

// claudeMachinesTable writes claude's machines block: each machine with
// auth = claude (ams; cerr: the engine did not answer), its state, and
// whether it has the host's token (cur, zero without one), from its
// bridge's claudeMark.
func claudeMachinesTable(w io.Writer, r *authReport, ams []authToolMachine, cerr error, cur claudeauth.Token) {
	if cerr != nil {
		r.add(ui.KindWarning, "containers not listed: "+cerr.Error(), "")
	}
	if len(ams) == 0 {
		r.add(ui.KindHint, "no machine has auth = claude yet", "vmchamp auth add -m NAME claude")
		return
	}
	ui.Section(w, "machines")
	var rows [][]string
	for _, a := range ams {
		rows = append(rows, []string{a.name, stateCell(a.state), claudeMarkText(project.Scratch(a.name).VM(), a.state == "running", cur)})
	}
	ui.Table(w, []string{"name", "state", "login"}, rows)
}

// stateCell is a machine's state for a table: running green.
func stateCell(state string) string {
	if state == "running" {
		return ui.Green(state)
	}
	return state
}

// claudeMarkText says whether machine vm (running or not) has the host's
// token cur: up to date, update pending (running with another), at its
// next start (stopped), none yet, own login (left alone).
func claudeMarkText(vm string, running bool, cur claudeauth.Token) string {
	m, ok := claudeMarkLoad(vm)
	switch {
	case ok && m.Own:
		return ui.Dim("own login")
	case ok && cur.AccessToken != "" && m.ID == cur.ID():
		return ui.Green("up to date")
	case !running && cur.AccessToken != "":
		return ui.Dim("at its next start")
	case !ok:
		return ui.Yellow("none yet")
	case cur.AccessToken == "":
		return ui.Yellow("old token") // none on the host to update to
	}
	return ui.Yellow("update pending")
}

// untilText is "until 21:46 (7h12m left)", a day or more ahead "until
// Mon 11.01. (28 days left)".
func untilText(t, now time.Time) string {
	d := t.Sub(now).Round(time.Minute)
	when := t.Format("15:04")
	if d >= 24*time.Hour {
		when = t.Format("Mon 02.01.")
	}
	var left string
	switch {
	case d >= 48*time.Hour:
		left = fmt.Sprintf("%d days", int(d.Hours()/24))
	case d >= time.Hour && d%time.Hour == 0:
		left = fmt.Sprintf("%dh", int(d.Hours()))
	case d >= time.Hour:
		left = fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		left = fmt.Sprintf("%d min", int(d.Minutes()))
	}
	return "until " + when + " (" + left + " left)"
}
