package main

// vmchamp auth claude status, and the machines part of vmchamp auth: which
// machines have auth = claude and whether each has the current token. The
// login and its token it reads from the login machine's home on the host
// (claudeHostLogin), stopped or not. What a machine has is noted when it
// gets it and by its bridge (claudeMark: the token's fingerprint and
// expiry, when; never the token) in claudeDir, so the status asks no
// machine.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// claudeMark is what a machine holds, as last handed on or seen: no secret.
type claudeMark struct {
	ID      string    `json:"id,omitempty"`      // claudeauth.Token.ID
	Expires int64     `json:"expires,omitempty"` // Unix milliseconds
	Got     time.Time `json:"got"`               // when it was handed on
	Own     bool      `json:"own,omitempty"`     // a login of its own: left alone
}

// The notes of Claude's login (loginNotes, authnotes.go).
func claudeMarkFile(vm string) (string, error) { return claudeNotes.markFile(vm) }
func claudeMarkSave(vm string, t claudeauth.Stamp, own bool) error {
	return claudeNotes.markSave(vm, t, own)
}
func claudeMarkRemove(vm string) error             { return claudeNotes.markRemove(vm) }
func claudeMarkLoad(vm string) (claudeMark, bool)  { return claudeNotes.markLoad(vm) }
func claudeEndFile() (string, error)               { return claudeNotes.endFile() }
func claudeEndLoad() (claudeEnd, bool)             { return claudeNotes.endLoad() }
func claudeEndNote(id string, now time.Time) error { return claudeNotes.endNote(id, now) }
func claudeEndClear() error                        { return claudeNotes.endClear() }

// claudeNoLogin says why there is no login to hand on, "" when there is one
// (also one whose token has expired: the login machine renews it): none in
// the login machine (never logged in, or logged out), or its sign-in
// ended, by its date or as found (claudeEndNoted). Told from the login
// machine's home and the notes on the host: a reboot of the host changes
// nothing of it.
func claudeNoLogin(now time.Time) string {
	l, err := claudeHostLogin()
	_, noted := claudeEndNoted(l, err)
	switch {
	case noted:
		return "the sign-in ended, expired or revoked"
	case errors.Is(err, errNoLogin):
		return "no login yet"
	case err != nil:
		return err.Error()
	case claudeEnded(l, now):
		return "the sign-in ended " + whenLong(l.Ends)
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
	if w := codexLoginWarning(time.Now()); w != "" {
		ws["codex"] = w
	}
	return ws
}

// authToolMachine is a machine with auth = a tool.
type authToolMachine struct {
	name, state string
	p           *project.Project
	other       bool // otherHelper: it runs with the helper of another vmchamp
}

// authMachines are the machines with auth = tool, by name, but the login
// machine; cerr is the container engine's error, if it did not answer
// (its machines are missing then).
var authMachines = func(ctx context.Context, tool string) (ams []authToolMachine, err, cerr error) {
	return machinesWhere(ctx, func(p *project.Project) bool {
		on, err := projectAuth(p, tool)
		return err == nil && on
	})
}

// machinesWhere are vmchamp's machines that keep keeps, by name, but the
// login machine; err and cerr as authMachines'.
func machinesWhere(ctx context.Context, keep func(*project.Project) bool) (ams []authToolMachine, err, cerr error) {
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
		if !keep(p) {
			continue
		}
		ams = append(ams, authToolMachine{name: name, state: m.State, p: p, other: otherHelper(&m)})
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
	if p := (authProblem{kind, what, fix}); !slices.Contains(r.problems, p) {
		r.problems = append(r.problems, p) // one machine, two tools: said once
	}
}

// write prints r's problems after a blank line, if it has any.
func (r *authReport) write(w io.Writer) {
	if len(r.problems) == 0 {
		return
	}
	fmt.Fprintln(w)
	r.list(w)
}

// list prints r's problems, errors first, without a blank line before:
// after a command's result line.
func (r *authReport) list(w io.Writer) {
	for _, k := range []string{ui.KindError, ui.KindWarning, ui.KindHint} {
		for _, p := range r.problems {
			if p.kind == k {
				ui.Problem(w, p.kind, p.what, p.fix)
			}
		}
	}
}

// authStatus is vmchamp auth: claude's part, codex's, ssh's, then their
// problems.
func authStatus(ctx context.Context, w io.Writer, p *project.Project, now time.Time) error {
	var r authReport
	if err := claudePart(ctx, w, &r, p, now); err != nil {
		return err
	}
	fmt.Fprintln(w)
	if err := codexPart(ctx, w, &r, p, now); err != nil {
		return err
	}
	fmt.Fprintln(w)
	if err := sshOwnStatus(ctx, w, &r); err != nil {
		return err
	}
	r.write(w)
	return nil
}

// claudeStatus is vmchamp auth claude status: Claude Code in the login
// machine is asked whether the login is active (claudeAsk), then claude's
// part of vmchamp auth, then its problems.
func claudeStatus(ctx context.Context, w io.Writer, p *project.Project, now time.Time) error {
	var r authReport
	claudeAsk(ctx, w, &r, now)
	if err := claudePart(ctx, w, &r, p, now); err != nil {
		return err
	}
	claudeNotes.eventsTable(w)
	r.write(w)
	return nil
}

// claudeEnd notes a sign-in that Claude Code in the login machine called
// expired or revoked: when it was found, and the fingerprint of the token
// it had then (claudeauth.Token.ID). No secret.
type claudeEnd struct {
	Found time.Time `json:"found"`
	ID    string    `json:"id"`
}

// claudeEndNoted tells whether the login as the host reads it (l, lerr of
// claudeHostLogin) is the one whose sign-in was found ended, and when: its
// token is the noted one, or Claude Code has emptied it (errLoginEmptied,
// also without a note: then it was a renewal that was refused).
// A login with another token is a new one: the note says nothing of it.
func claudeEndNoted(l claudeauth.Login, lerr error) (found time.Time, ok bool) {
	e, ok := claudeEndLoad()
	if errors.Is(lerr, errLoginEmptied) && !ok {
		return l.Written, true // Claude Code found it, by a renewal
	}
	if !ok || !errors.Is(lerr, errNoLogin) && (lerr != nil || l.ID() != e.ID) {
		return time.Time{}, false
	}
	return e.Found, true
}

// What Claude Code in the login machine says of its login, as the host
// tells it from the guest tool's exit codes (claudeCheck).
var (
	errClaudeEndedSaid = errors.New("Claude Code says its login is expired or revoked")
	errClaudeUnknown   = errors.New("Claude Code did not say whether its login is active")
)

// claudeCheck asks Claude Code in the login machine run reaches whether
// its login is active (guest claudeauth check): nil when it is,
// errClaudeEndedSaid when it calls it expired or revoked, an error that
// says why for no answer.
func claudeCheck(ctx context.Context, run claudeRun) error {
	out := engine.HeadBuffer{Max: 64}
	err := run(ctx, []string{"check"}, nil, &out)
	switch exitCode(err) {
	case claudeAuthEnded:
		return errClaudeEndedSaid
	case claudeAuthUnknown:
		return errors.New(cmp.Or(claudeCheckWhy[strings.TrimSpace(out.String())], claudeCheckWhy["unclear"]))
	}
	return err
}

// authTask is the task of a command that reports on w: the spinner on the
// terminal, elsewhere a line per phase on w.
func authTask(w io.Writer, start time.Time) *ui.Task { return authTaskOf(authName, w, start) }

// authTaskOf is authTask for the machine name.
func authTaskOf(name string, w io.Writer, start time.Time) *ui.Task {
	if w == io.Writer(os.Stdout) {
		return ui.NewTask(name, start)
	}
	return ui.NewLineTask(name, start, w, w)
}

// authBridgeRuns tells whether the bridge of the running machine p does:
// without it nothing hands a login on or renews it. Tests replace it.
var authBridgeRuns = func(p *project.Project) bool {
	path, err := p.BridgeLockFile()
	return err != nil || bridge.Running(path)
}

// ownLogout is the command that ends a machine's own login of the tool.
var ownLogout = map[loginNotes]string{claudeNotes: "claude auth logout", codexNotes: "codex logout"}

// claudeAsk asks Claude Code in the login machine whether the login the
// host reads is still active, and notes what it says: expired or revoked,
// the sign-in has ended (claudeEndNote); active, no end (claudeEndClear).
// No answer changes nothing and is a warning in r. The login machine is
// started for it under claudeLock and stopped again if this started it;
// its phases show on w and end before this returns. Nothing without a
// login, or with one whose sign-in ended by its date.
func claudeAsk(ctx context.Context, w io.Writer, r *authReport, now time.Time) {
	l, err := claudeHostLogin()
	if err != nil || claudeEnded(l, now) {
		return
	}
	t := authTask(w, now)
	defer t.Stop()
	warn := func(what string, err error) {
		r.add(ui.KindWarning, "auth claude: "+what+": "+err.Error(), "")
	}
	unlock, err := claudeLock(ctx, 0)
	if errors.Is(err, errClaudeBusy) {
		t.Phase("waiting for the login machine")
		unlock, err = claudeLock(ctx, claudeLockWait)
	}
	if err != nil {
		warn("the login machine was not asked whether the login is active", err)
		return
	}
	defer unlock()
	t.Pause() // the login machine's start shows its own lines
	run, started, err := claudeLoginRun(ctx)
	if err == nil && run == nil {
		return // the status says that it is gone (loginGone)
	}
	if err != nil {
		if !loginProblem(r, err) {
			warn("the login machine was not asked whether the login is active", err)
		}
		return
	}
	// Another may have renewed it while this waited: that one is asked of.
	if nl, err := claudeHostLogin(); err == nil {
		l = nl
	}
	t.Phase("asking Claude Code whether the login is active")
	err = claudeCheck(ctx, run)
	// Up with the lock held: a Codex login that is due is renewed too.
	if _, cerr := codexRide(ctx, false); cerr != nil {
		r.add(ui.KindWarning, "auth codex: "+cerr.Error(), "")
	}
	if started {
		// Only its stop: a bridge that has it up to renew keeps it.
		t.Phase("stopping the machine")
		if err := claudeLoginStop(ctx); err != nil {
			r.add(ui.KindWarning, "auth claude: stopping the login machine: "+err.Error(), "")
		}
	}
	switch {
	case err == nil:
		err = claudeEndClear()
	case errors.Is(err, errClaudeEndedSaid):
		err = claudeEndNote(l.ID(), now)
	default:
		warn("Claude Code in the login machine did not say whether the login is active", err)
		return
	}
	if err != nil {
		warn("noting the login", err)
	}
}

// claudePart writes claude's part: a header with the login's state, the
// login machine, until when its token holds, when its sign-in ends or that
// it was found ended (claudeEndNoted), then the machines with auth =
// claude (claudeMachinesStatus); its problems go to r. It asks no machine.
func claudePart(ctx context.Context, w io.Writer, r *authReport, p *project.Project, now time.Time) error {
	m, merr := authMachine(ctx, p)
	if err := merr; err != nil && !loginProblem(r, err) {
		return err
	}
	l, lerr := claudeHostLogin()
	have := lerr == nil
	t, ends := l.Token, l.Ends
	ended := have && claudeEnded(l, now)
	// Found ended: its token is dead, or emptied by Claude Code already.
	found, noted := claudeEndNoted(l, lerr)
	if noted = noted && !ended; noted {
		have = false
	}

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
	case noted:
		state = ui.Red("sign-in ended")
		r.add(ui.KindError, "the Claude sign-in ended · Claude Code says expired or revoked · found "+ui.AgoAt(found, now), "vmchamp auth claude login")
	case !have && !errors.Is(lerr, errNoLogin):
		// Refused as it is (a symlink, not a plain file): nothing is handed on.
		state = ui.Red("login not readable")
		r.add(ui.KindError, lerr.Error(), "")
	case !have:
		state = ui.Yellow("not logged in")
		r.add(ui.KindWarning, "no Claude Code login yet", "vmchamp auth claude login")
	case failing && !t.Valid(now, claudeRenewBefore):
		// Tried and failed: said also when no machine runs to try again.
		kind, what := ui.KindWarning, "renewing the token fails since "+fail.Since.Local().Format("15:04")
		if !t.Valid(now, 0) {
			kind, what = ui.KindError, what+", it expired "+ui.AgoAt(t.Expires(), now)
		}
		if renewing {
			what += " · tried again " + everyText(claudeFailWait(fail))
		}
		r.add(kind, what+failWhat(merr, fail.What), "vmchamp auth claude refresh")
	case !t.Valid(now, 0) && renewing:
		r.add(ui.KindWarning, "the token expired "+ui.AgoAt(t.Expires(), now), "vmchamp auth claude refresh")
	}
	fmt.Fprintf(w, "%s  %s%s\n", ui.Bold("claude"), state, ui.Aside("experimental"))

	var kv ui.KVList
	kv.Add("login machine", "%s", loginMachineRow(p, m, merr, have && !ended))
	loginGone(r, p, "claude", m, merr, have && !ended)
	if v := claudeVersionLine(now); v != "" && m != nil {
		kv.Add("claude code", "%s", v)
	}
	if have {
		v := untilText(t.Expires(), now)
		if !t.Valid(now, 0) {
			v = ui.Yellow("expired " + t.Expires().Format("15:04"))
		}
		// When Claude Code last wrote its login: the renewal.
		v += ui.Aside("renewed " + ui.AgoAt(l.Written, now))
		if !t.Valid(now, 0) && !renewing && !ended {
			v += ui.Aside("renewed again when a machine with auth = claude starts")
		}
		kv.Add("token", "%s", v)
	}
	switch {
	case noted:
		kv.Add("sign-in", "%s", ui.Red("ended")+ui.Aside("found "+whenLong(found.Local())))
	case !have || ends.IsZero():
	case ended:
		kv.Add("sign-in", "%s", ui.Red("ended "+whenLong(ends)))
	default:
		kv.Add("sign-in", "%s", untilText(ends, now))
	}
	kv.Write(w)
	claudeMachinesTable(w, r, ams, cerr, t.Stamp(), have)
	return nil
}

// claudeMachinesTable writes claude's machines block: each machine with
// auth = claude (ams; cerr: the engine did not answer), its state, and
// whether it has the login machine's token (cur; have: there is a login),
// from its claudeMark.
func claudeMachinesTable(w io.Writer, r *authReport, ams []authToolMachine, cerr error, cur claudeauth.Stamp, have bool) {
	claudeNotes.machinesTable(w, r, ams, cerr, cur, have)
}

// machinesTable is claudeMachinesTable for the tool of n.
func (n loginNotes) machinesTable(w io.Writer, r *authReport, ams []authToolMachine, cerr error, cur claudeauth.Stamp, have bool) {
	if cerr != nil {
		r.add(ui.KindWarning, "containers not listed: "+cerr.Error(), "")
	}
	if len(ams) == 0 {
		r.add(ui.KindHint, "no machine has auth = "+string(n)+" yet", "vmchamp auth add -m NAME "+string(n))
		return
	}
	if !have {
		cur = claudeauth.Stamp{}
	}
	ui.Section(w, "machines")
	var rows [][]string
	for _, a := range ams {
		vm := project.Scratch(a.name).VM()
		login := n.markText(vm, a.state == "running", cur)
		if n.authBehind(vm, a.other, cur) {
			login = ui.Yellow("after a restart")
			r.add(ui.KindWarning, a.name+" was started by another vmchamp version: it gets the login after a restart", restartCmd(hereOpt(a.p)))
		}
		switch m, _ := n.markLoad(vm); {
		case m.Own:
			r.add(ui.KindHint, a.name+" has a "+string(n)+" login of its own: left alone", ownLogout[n]+" · in the machine, then it gets this one")
		case a.state == "running" && a.p != nil && !authBridgeRuns(a.p):
			r.add(ui.KindWarning, "the bridge of "+a.name+" does not run: no login is handed on or renewed for it", "vmchamp start"+hereOpt(a.p))
		}
		rows = append(rows, []string{a.name, stateCell(a.state), login})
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

// claudeMarkText says whether machine vm (running or not) has the login
// machine's token cur (zero: no login): up to date, update pending
// (running with another: its bridge hands cur on), at its next start
// (stopped), none yet, own login (left alone).
func claudeMarkText(vm string, running bool, cur claudeauth.Stamp) string {
	return claudeNotes.markText(vm, running, cur)
}

// markText is claudeMarkText for the tool of n.
func (n loginNotes) markText(vm string, running bool, cur claudeauth.Stamp) string {
	m, ok := n.markLoad(vm)
	switch {
	case ok && m.Own:
		return ui.Dim("own login")
	case ok && cur.ID != "" && m.ID == cur.ID:
		return ui.Green("up to date")
	case !running && cur.ID != "":
		return ui.Dim("at its next start")
	case !ok:
		return ui.Yellow("none yet")
	case cur.ID == "":
		return ui.Yellow("old token") // no login to update to
	}
	return ui.Yellow("update pending")
}

// everyText is "every minute" or "every 5 minutes": how often a failing
// renewal is tried again.
func everyText(d time.Duration) string {
	if d >= time.Hour && d%time.Hour == 0 {
		if n := int(d / time.Hour); n > 1 {
			return fmt.Sprintf("every %d hours", n)
		}
		return "every hour"
	}
	if d < time.Minute {
		return fmt.Sprintf("every %d seconds", int(d/time.Second))
	}
	if n := int(d.Round(time.Minute) / time.Minute); n > 1 {
		return fmt.Sprintf("every %d minutes", n)
	}
	return "every minute"
}

// untilText is "until 21:46 (7h12m left)", a day or more ahead "until
// Mon 11.01. (28 days left)", the days to the nearest one.
func untilText(t, now time.Time) string {
	d := t.Sub(now).Round(time.Minute)
	when := t.Format("15:04")
	if d >= 24*time.Hour {
		when = t.Format("Mon 02.01.")
	}
	var left string
	switch {
	case d >= 48*time.Hour:
		// To the nearest day: 10 days are not 9 a minute later.
		left = fmt.Sprintf("%d days", int(d.Round(24*time.Hour).Hours()/24))
	case d >= time.Hour && d%time.Hour == 0:
		left = fmt.Sprintf("%dh", int(d.Hours()))
	case d >= time.Hour:
		left = fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		left = fmt.Sprintf("%d min", int(d.Minutes()))
	}
	return "until " + when + " (" + left + " left)"
}
