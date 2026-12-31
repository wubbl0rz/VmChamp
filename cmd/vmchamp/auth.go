package main

// vmchamp auth, vmchamp auth claude login|refresh|logout: one Claude Code
// login for the user's machines (experimental, package claudeauth,
// guide/auth.md).
//
// The login machine is the scratch machine auth (network filtered,
// @claude-code only, no sudo). Claude Code in it is the only one that logs
// in and refreshes, and it alone keeps the login: in its home, which is a
// dir on the host as every machine's home is. vmchamp reads the access
// token from there (claudeHostLogin: never the refresh token, the file
// read as a hostile one) and has vmchamp in each machine with auth =
// claude write it into ~/.claude/.credentials.json (claudeInstall). The
// token is on the host only where Claude Code put it, and in this process'
// memory for a hand-over: vmchamp keeps no copy in a file.
//
// The login machine runs only while it is needed (authrenew.go): to renew
// (the bridge of a machine with auth = claude starts it shortly before the
// token's end, has Claude Code refresh there, puts the new token into
// every running machine with auth = claude and stops it; a start does so
// when the token has expired meanwhile), to install or update Claude
// Code, to log in and to log out. Handing a token that still holds to a
// machine needs no login machine. vmchamp never talks to Anthropic itself.
//
// The host notes only what the login machine's file cannot tell, without a
// secret: per machine what it has (claudeMark), the version of the login
// machine's Claude Code and its last update, a sign-in that Claude Code
// there called expired or revoked (claudeEnd; only vmchamp auth claude
// status asks: claudeAsk) (claudeDir: kept over a reboot, as the machines
// are), and a renewal that fails (authDir: the runtime dir, as the lock; a
// reboot ends that story).

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// authName is the login machine (project.Login): vmchamp's own, refused
// to the user's commands (target).
const authName = project.LoginName

// authNote is what the user reads before they use it (help, guide, login).
const authNote = "Experimental. May break with a Claude Code update. " +
	"I'm no lawyer: vmchamp hands your own login to your own machines, and only the unmodified Claude Code uses it. " +
	"Anthropic has not explicitly said whether this is allowed or not. Use at your own risk."

var authCommands = []string{"claude", "codex", "ssh", "add", "rm"}

var authSubDescs = map[string]string{
	"claude": "reuse one Claude Code login in your machines (experimental)",
	"codex":  "reuse one Codex login in your machines (experimental)",
	"ssh":    "the vmchamp ssh agent: chosen keys for machines, asks if you want",
	"add":    "give a machine the login of a tool: claude, codex, ssh",
	"rm":     "take the login of a tool out of a machine",
}

var claudeCommands = []string{"status", "login", "refresh", "logout"}

var claudeSubDescs = map[string]string{
	"status":  "show the login, its token and the machines that get it",
	"login":   "log Claude Code in, in the login machine (made at first)",
	"refresh": "start the login machine, renew the token there, stop it",
	"logout":  "log Claude Code out there; machines lose the login",
}

func authProject() *project.Project { return project.Login() }

// isAuthMachine tells whether p is the login machine (a project dir of
// that name is not).
func isAuthMachine(p *project.Project) bool { return p.IsLogin() }

// authDir is the host's runtime dir of vmchamp auth, 0700, gone with a
// reboot: the login machine's lock, a renewal that fails, the ssh agent's
// sockets. No token of a login is ever in it.
var authDir = engine.AuthDir

func authFile(name string) (string, error) {
	dir, err := authDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// claudeDir is the host's dir of claude's notes: no secrets, kept over a
// reboot, as the machines they describe are.
var claudeDir = project.AuthDir

func claudeNoteFile(name string) (string, error) {
	dir, err := claudeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// claudeLoginHome is the login machine's home on the host (a bind mount
// in a container, virtiofs in a vm): where Claude Code there keeps its
// login.
var claudeLoginHome = func() (string, error) { return authProject().HomeDir() }

// claudeHostLogin reads the login machine's login from its home on the
// host, also while it is stopped: its token without the refresh token,
// its sign-in end (claudeauth.HostLogin). The token is in this process'
// memory for a hand-over and nowhere else on the host. errNoLogin when the
// login machine has no login, or there is none; errLoginEmptied, one of
// them, when Claude Code there emptied it.
func claudeHostLogin() (claudeauth.Login, error) {
	home, err := claudeLoginHome()
	if err != nil {
		return claudeauth.Login{}, err
	}
	l, err := claudeauth.HostLogin(home)
	if errors.Is(err, claudeauth.ErrEmptied) {
		return l, errLoginEmptied
	}
	if errors.Is(err, claudeauth.ErrNoLogin) {
		return claudeauth.Login{}, errNoLogin
	}
	if err != nil {
		return claudeauth.Login{}, fmt.Errorf("the login of the login machine: %w", err)
	}
	return l, nil
}

// claudeShared is claudeHostLogin for handing the login on: errNoLogin
// also for a login that was found ended (claudeEndNoted).
func claudeShared() (claudeauth.Login, error) {
	l, err := claudeHostLogin()
	if _, ended := claudeEndNoted(l, err); ended {
		return claudeauth.Login{}, errNoLogin
	}
	return l, err
}

// claudeRun runs `vmchamp internal guest claudeauth args...` in a machine
// as its user, with in as stdin and its stdout to out.
type claudeRun func(ctx context.Context, args []string, in io.Reader, out io.Writer) error

// claudeTimeout bounds one claudeRun; a refresh gets the guest's own
// bound and a little more.
var claudeTimeout = 30 * time.Second

func claudeRunner(b engine.Backend, p *project.Project) claudeRun {
	return guestAuthRunner(b, p, "claudeauth", func(what string) time.Duration {
		switch what {
		case "refresh":
			return claudeRefreshWait + 15*time.Second
		case "check":
			return claudeAskWait + 15*time.Second
		case "setup", "update":
			return claudeMiseWait + 30*time.Second
		}
		return claudeTimeout
	})
}

// guestAuthRunner is the claudeRun of the guest tool (claudeauth,
// codexauth) in p's machine; wait bounds what it is asked to do. An error
// holds what the tool said on stderr, but only its exit code when it was
// given something on stdin (a token).
func guestAuthRunner(b engine.Backend, p *project.Project, tool string, wait func(what string) time.Duration) claudeRun {
	return func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
		bound := claudeTimeout
		if len(args) > 0 {
			bound = wait(args[0])
		}
		ctx, cancel := context.WithTimeout(ctx, bound)
		defer cancel()
		errOut := engine.HeadBuffer{Max: 4 << 10} // the machine's: may not end
		argv := append([]string{plan.GuestBin, "internal", "guest", tool}, args...)
		o := engine.ExecOptions{User: p.User, Command: argv, Stdin: in, Stdout: out, Stderr: &errOut}
		if in != nil {
			// A token is on its stdin, and the machine may print it back:
			// nothing it says gets into the error, which a bridge logs.
			o.Stderr = io.Discard
		}
		err := b.Exec(ctx, io.Discard, p.VM(), o)
		if xe, ok := errors.AsType[*engine.ExecError](err); ok && in != nil {
			return &engine.ExecError{Command: argv, Code: xe.Code}
		}
		if err != nil {
			e := strings.TrimSpace(errOut.String())
			if herr := helperError(ctx, p, err, e); herr != err {
				return herr // a helper of another vmchamp (oldhelper.go)
			}
			if e != "" {
				err = fmt.Errorf("%w: %.200q", err, e)
			}
		}
		return err
	}
}

func exitCode(err error) int {
	if xe, ok := errors.AsType[*engine.ExecError](err); ok {
		return xe.Code
	}
	return -1
}

// errNoLogin: the login machine has no login (logged out, or not yet), or
// there is no login machine.
var errNoLogin = errors.New("Claude Code in the login machine is not logged in")

// errLoginEmptied is the errNoLogin of a sign-in that ended: Anthropic
// refused to renew it, and Claude Code emptied its login.
var errLoginEmptied = fmt.Errorf("%w: its sign-in ended", errNoLogin)

// errNotLoggedIn and errSignInEnded are what the commands say for them
// (notLoggedIn).
var errNotLoggedIn = errors.New("not logged in: vmchamp auth claude login")
var errSignInEnded = errors.New("the Claude sign-in ended, expired or revoked: vmchamp auth claude login")

// notLoggedIn is what a command says for err, an errNoLogin.
func notLoggedIn(err error) error {
	if errors.Is(err, errLoginEmptied) {
		return errSignInEnded
	}
	return errNotLoggedIn
}

// claudeLook asks the machine run reaches what its credentials file holds:
// no token, one of ours (its fingerprint and expiry), or a login of its
// own. No secret comes back.
func claudeLook(ctx context.Context, run claudeRun) (claudeauth.Held, error) {
	out := engine.HeadBuffer{Max: 64}
	if err := run(ctx, []string{"look"}, nil, &out); err != nil {
		return claudeauth.Held{}, err
	}
	return claudeauth.ParseHeld(out.String())
}

// errOwnLogin: the machine has a Claude login of its own; left alone.
var errOwnLogin = errors.New("Claude Code in it has a login of its own: left alone")

// claudeOwnFix is how such a machine gets the one of vmchamp auth.
const claudeOwnFix = "to use the login of vmchamp auth, run in the machine: claude auth logout"

// Why the login could not be written in a machine, by install's exit code.
var (
	errClaudeNoRight  = errors.New("the user of the machine may not write ~/" + claudeauth.CredFile + " (it or ~/.claude belongs to root?): sudo chown -R \"$USER\" ~/.claude in the machine")
	errClaudeNotPlain = errors.New("~/" + claudeauth.CredFile + " in the machine is a symlink or no file: left alone")
)

// claudeInstall puts t into the machine run reaches: vmchamp there writes
// it, as the machine's user. changed is false when the machine had it
// already.
func claudeInstall(ctx context.Context, run claudeRun, t claudeauth.Token) (changed bool, err error) {
	out := engine.HeadBuffer{Max: 64}
	err = run(ctx, []string{"install"}, strings.NewReader(string(t.Marshal())), &out)
	switch exitCode(err) {
	case claudeAuthOwnLogin:
		return false, errOwnLogin
	case claudeAuthNoRight:
		return false, errClaudeNoRight
	case claudeAuthNotPlain:
		return false, errClaudeNotPlain
	}
	return strings.TrimSpace(out.String()) == "installed", err
}

// claudeHand is claudeInstall into the machine vm, noted for the status
// (claudeMark): what it has now, or that it has a login of its own.
func claudeHand(ctx context.Context, target claudeRun, vm string, t claudeauth.Token) (changed bool, err error) {
	changed, err = claudeInstall(ctx, target, t)
	switch {
	case errors.Is(err, errOwnLogin):
		claudeMarkSave(vm, claudeauth.Stamp{}, true)
	case err == nil:
		claudeMarkSave(vm, t.Stamp(), false)
	}
	return changed, err
}

// claudeMachineRun is the claudeRun of p's machine; running is false when
// it does not run or is not there.
var claudeMachineRun = func(ctx context.Context, p *project.Project) (run claudeRun, running bool, err error) {
	// ownVM: a login goes into no other project's machine of the name.
	m, err := ownVM(ctx, p, io.Discard)
	if err != nil || m == nil || !m.Running() {
		return nil, false, err
	}
	return claudeRunner(engine.BackendOf(m), p), true, nil
}

// claudeHanded is what claudeSpread did with one machine.
type claudeHanded struct {
	name    string
	changed bool  // it had another token, or none
	err     error // errOwnLogin: left alone
}

// claudeSpread puts t into every running machine with auth = claude but
// the one named except (a machine name, "" for none), all at once, and
// returns what happened to each. One it does not reach is not lost: its
// bridge hands it on at its next round (claudeWatch), a stopped one's
// start does. err is the listing's.
func claudeSpread(ctx context.Context, t claudeauth.Token, except string) (res []claudeHanded, err error) {
	return authSpread(ctx, "claude", except, func(ctx context.Context, p *project.Project) (changed, running bool, err error) {
		run, running, err := claudeMachineRun(ctx, p)
		if err != nil || !running {
			return false, running, err
		}
		changed, err = claudeHand(ctx, run, p.VM(), t)
		return changed, true, err
	})
}

// authSpread has hand put a login into every running machine with auth =
// tool but the one named except, all at once, and returns what happened to
// each (hand says running false for one that does not run after all: its
// next start). err is the listing's.
func authSpread(ctx context.Context, tool, except string, hand func(ctx context.Context, p *project.Project) (changed, running bool, err error)) (res []claudeHanded, err error) {
	ams, err, _ := authMachines(ctx, tool)
	if err != nil {
		return nil, fmt.Errorf("listing the machines: %w", err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, a := range ams {
		if a.state != "running" || a.p == nil || a.p.VM() == except {
			continue
		}
		wg.Go(func() {
			h := claudeHanded{name: a.name}
			changed, running, err := hand(ctx, a.p)
			if err == nil && !running {
				return // its next start
			}
			h.changed, h.err = changed, err
			mu.Lock()
			res = append(res, h)
			mu.Unlock()
		})
	}
	wg.Wait()
	slices.SortFunc(res, func(a, b claudeHanded) int { return strings.Compare(a.name, b.name) })
	return res, nil
}

// claudeRemove takes the login claudeInstall put there out again; removed
// is false when there was none of ours.
func claudeRemove(ctx context.Context, run claudeRun) (removed bool, err error) {
	out := engine.HeadBuffer{Max: 16}
	err = run(ctx, []string{"remove"}, nil, &out)
	if exitCode(err) == claudeAuthOwnLogin {
		return false, nil // never ours
	}
	return err == nil && strings.TrimSpace(out.String()) == "removed", err
}

// claudeRefresh is the refresh trigger: run in the token's last minutes
// (claudeRefreshBefore), it makes the login machine's Claude Code renew
// its login, without inference (claudeRefreshArgs: claude doctor). One
// small part on purpose: replace it when Claude Code changes.
var claudeRefresh = func(ctx context.Context, run claudeRun) error {
	return run(ctx, []string{"refresh"}, nil, io.Discard)
}

// claudeRefreshGrace is how long a refresh may still take once its caller
// was stopped.
var claudeRefreshGrace = 10 * time.Second

// claudeRenewTry has the login machine (run, running) renew its login and
// returns the login as the host reads it then. errNoLogin when it has
// none. rerr is what the refresh trigger said, if it failed: the token may
// be renewed all the same, or as it was. When ctx ends meanwhile, the
// refresh gets claudeRefreshGrace to finish: the caller stops the login
// machine next, and a renewal cut off between Anthropic's answer and Claude
// Code's write loses the login (a refresh token works once).
func claudeRenewTry(ctx context.Context, run claudeRun) (l claudeauth.Login, rerr, err error) {
	before, err := claudeHostLogin()
	if err != nil {
		return l, nil, err
	}
	rctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer context.AfterFunc(ctx, func() {
		select {
		case <-rctx.Done():
		case <-time.After(claudeRefreshGrace):
			cancel()
		}
	})()
	if rerr = claudeRefresh(rctx, run); rerr != nil {
		rerr = fmt.Errorf("claude %s in the login machine: %w", strings.Join(claudeRefreshArgs, " "), rerr)
	}
	l, err = claudeHostLogin()
	switch {
	case errors.Is(err, errLoginEmptied):
		claudeNotes.event(authName, "the renewal was refused: the sign-in ended")
	case err == nil && l.ID() != before.ID():
		claudeNotes.event(authName, "renewed the token, "+tokenUntil(l.Stamp()))
	}
	return l, rerr, err
}

// claudeRenew is claudeRenewTry for a command or a start: a failed refresh
// is an error only when the token it leaves has expired.
func claudeRenew(ctx context.Context, run claudeRun) (claudeauth.Login, error) {
	l, rerr, err := claudeRenewTry(ctx, run)
	if err == nil && rerr != nil && !l.Valid(time.Now(), 0) {
		err = rerr
	}
	return l, err
}

// Within how much of the token's end a refresh is triggered (claude doctor
// renews it at 5 minutes or less).
var claudeRefreshBefore = 4 * time.Minute

// How often a machine's bridge reads the setting and the host's notes (a
// changed setting, a new login, a logout); how often it looks into the
// machine at what its credentials file holds: the token ends, or Claude
// Code wrote over it after a 401 (expiresAt 0, seen in
// anthropics/claude-code#76561).
var claudePushEvery, claudeRecheckEvery = 10 * time.Second, time.Minute

// watchClaude keeps the login in p's machine as its setting auth says
// (claudeWatch, authrenew.go) until ctx ends. The login machine's own
// bridge only takes out temporary rules a crash left in its rules.
func watchClaude(ctx context.Context, b engine.Backend, p *project.Project, say func(string, ...any)) {
	if isAuthMachine(p) {
		claudeLeftovers(p, say)
		return
	}
	watchClaudeMachine(ctx, claudeRunner(b, p), p.VM(), func() (bool, error) { return projectAuthClaude(p) }, say)
}

// claudeLeftovers takes temporary rules a crash left out of p's rules (the
// login machine's), by their note only.
func claudeLeftovers(p *project.Project, say func(string, ...any)) {
	if n, err := claudeTempRulesRemove(p); err != nil {
		say("auth: taking out temporary rules: %v", err)
	} else if n > 0 {
		say("auth: took out %d temporary rules left from an install or update", n)
	}
}

// projectAuthClaude reads whether the setting auth has claude, live as
// notify.
func projectAuthClaude(p *project.Project) (bool, error) { return projectAuth(p, "claude") }

// projectAuth reads whether the setting auth has tool.
func projectAuth(p *project.Project, tool string) (bool, error) {
	path, err := p.SettingsFile()
	if err != nil {
		return false, err
	}
	s, err := settings.Load(path)
	if err != nil {
		return false, err
	}
	return s != nil && slices.Contains(s.Auth, tool), nil
}

// sayOnce logs a problem once, until it changes or goes.
type sayOnce struct {
	say  func(string, ...any)
	last string
	tool string
}

// tool is whose problems these are, as said: "claude" unless set.
func (o *sayOnce) err(what string, err error) {
	if err == nil {
		// what works again: another problem stays said.
		if strings.HasPrefix(o.last, what+": ") {
			o.last = ""
		}
		return
	}
	if msg := what + ": " + err.Error(); msg != o.last {
		o.say("auth %s: %s", cmp.Or(o.tool, "claude"), msg)
		o.last = msg
	}
}

// startOut is where a machine's start says what happened: its ui.Task.
type startOut interface {
	Warn(f string, a ...any)
	Hint(f string, a ...any)
	Phase(f string, a ...any)
	Pause() (resume func())
}

// startClaudeAuth sees before the session that p's machine has a login
// that holds, so Claude Code starts with a valid token (one that starts
// with an invalid one exits): claudeStart. Problems are warnings: the
// machine works without it.
func startClaudeAuth(ctx context.Context, t *ui.Task, p *project.Project, s *settings.Settings, m *engine.Machine, had map[loginNotes]bool) {
	if !s.AuthClaude() || isAuthMachine(p) {
		return
	}
	claudeStart(ctx, t, claudeRunner(engine.BackendOf(m), p), p.VM())
	startToolHint(ctx, t, claudeNotes, had[claudeNotes], p, s, m)
	if _, ok := claudeNotes.markLoad(p.VM()); ok && !had[claudeNotes] && claudeNeedsRule(p, s) {
		// Its first start asks api.anthropic.com, and ends without an answer.
		t.Hint("%s", claudeRuleHint(p))
	}
}

// claudeStartWait bounds what a machine's start does in the login machine
// (start it, renew the login, stop it: claudeStartRenew).
var claudeStartWait = 3 * time.Minute

// claudeStart is startClaudeAuth for the machine vm that run reaches. It
// looks in the machine: the login machine's token stays as it is there,
// any other is replaced by it, read from its home on the host (one that
// holds by its date may be of a login that was ended since). Only when
// both are within claudeRefreshBefore of their end or expired, the login
// machine is started to renew it first (claudeStartRenew). It says when the sign-in ends soon
// (claudeEndsSay).
func claudeStart(ctx context.Context, out startOut, run claudeRun, vm string) {
	now := time.Now()
	l, err := claudeShared()
	switch {
	case errors.Is(err, errNoLogin):
		out.Warn("auth %s", cmp.Or(claudeLoginWarning(now), "claude: no login yet: vmchamp auth claude login"))
		return
	case err != nil:
		out.Warn("auth claude: %v", err)
		return
	}
	have, err := claudeLook(ctx, run)
	switch {
	case err != nil:
		out.Warn("auth claude: looking for the login in the machine: %v", err)
		return
	case have.Own:
		out.Warn("auth claude: %v · %s", errOwnLogin, claudeOwnFix)
		claudeMarkSave(vm, claudeauth.Stamp{}, true)
		return
	}
	if !have.Valid(now, claudeRefreshBefore) || have.Stamp != l.Stamp() && l.Valid(now, claudeRefreshBefore) {
		// After the sign-in's end no renewal helps.
		if !l.Valid(now, claudeRefreshBefore) && !claudeEnded(l, now) {
			if f, ok := claudeFailLoad(); ok && now.Sub(f.Last) < min(claudeFailWait(f), claudeRenewGap) {
				// It failed just now (a start, a bridge): the login machine is
				// not started at every start. Never the bridges' slow pace:
				// whoever starts a machine wants to work in it now.
				out.Warn("auth claude: renewing the login fails since %s · not tried again at this start · %s", f.Since.Local().Format("15:04"), f.What)
			} else if nl, err := claudeStartRenew(ctx, out, vm); err != nil {
				out.Warn("auth claude: renewing the login: %v", err)
			} else {
				l = nl
			}
		}
		if l.Valid(time.Now(), time.Minute) {
			_, err := claudeHand(ctx, run, vm, l.Token)
			switch {
			case errors.Is(err, errOwnLogin):
				out.Warn("auth claude: %v · %s", errOwnLogin, claudeOwnFix)
				return
			case err != nil:
				out.Warn("auth claude: handing on the login: %v", err)
			default:
				have.Stamp = l.Stamp()
			}
		}
	}
	claudeEndsSay(out, l, time.Now())
	switch {
	case have.Valid(time.Now(), time.Minute):
		claudeMarkSave(vm, have.Stamp, false) // the status; its bridge notes it again
	case !l.Valid(time.Now(), time.Minute):
		out.Warn("auth = claude, but the login expired %s: vmchamp auth claude refresh", l.Expires().Format("15:04"))
	}
}

// claudeStartRenew renews the login for the start of the machine vm, in
// claudeStartWait: the login machine is started, renews, its new token
// goes into the other running machines with auth = claude (the caller
// hands it to vm), and it stops again. Another's renewal meanwhile (a
// bridge's) is waited for and taken.
func claudeStartRenew(ctx context.Context, out startOut, vm string) (claudeauth.Login, error) {
	wctx, cancel := context.WithTimeout(ctx, claudeStartWait)
	defer cancel()
	s := newStartSteps(out)
	renewed := func() bool {
		l, err := claudeHostLogin()
		return err == nil && l.Valid(time.Now(), claudeRefreshBefore)
	}
	unlock, err := s.lock(wctx, claudeStartWait, renewed)
	if errors.Is(err, errRenewedMeanwhile) {
		return claudeHostLogin()
	}
	if err != nil {
		return claudeauth.Login{}, s.gaveUp(wctx, err)
	}
	defer unlock()
	if renewed() {
		return claudeHostLogin()
	}
	run, _, err := s.loginRun(wctx)
	if err == nil && run == nil {
		err = errNoLoginMachine
	}
	if err != nil {
		if wctx.Err() == nil {
			claudeFailNote(fmt.Errorf("starting the login machine: %w", err), time.Now())
		}
		return claudeauth.Login{}, s.gaveUp(wctx, err)
	}
	defer func() {
		// What an update changed is the status's; a failure is said.
		if _, err := loginDone(ctx, run, true, s.phase); err != nil {
			out.Warn("auth claude: %v", err)
		}
	}()
	s.phase("renewing the Claude login in %s", authName)
	l, err := claudeRenew(wctx, run)
	switch {
	case errors.Is(err, errNoLogin):
		return l, notLoggedIn(err)
	case err != nil:
		claudeFailNote(err, time.Now())
		return l, s.gaveUp(wctx, err)
	}
	if !l.Valid(time.Now(), claudeRefreshBefore) {
		// Not renewed: noted as a bridge does, the next start waits.
		claudeFailNote(fmt.Errorf("claude %s in the login machine left the token as it was", strings.Join(claudeRefreshArgs, " ")), time.Now())
		return l, nil
	}
	claudeFailClear()
	if l.Valid(time.Now(), claudeRenewBefore) {
		// New: the other running machines get it now, before the stop.
		s.phase("handing the new login to the running machines")
		if _, err := claudeSpread(wctx, l.Token, vm); err != nil {
			out.Warn("auth claude: %v", err)
		}
	}
	return l, nil
}

// claudeEndsSoon: within this of the sign-in's end, a machine's start
// says so.
const claudeEndsSoon = 3 * 24 * time.Hour

// claudeEndsSay says at a machine's start when the sign-in ends within
// claudeEndsSoon (a hint) or has ended (a warning): only a new login on the
// host renews it; a /login in a machine makes a login of its own.
func claudeEndsSay(out startOut, l claudeauth.Login, now time.Time) {
	ends := l.Ends
	if ends.IsZero() {
		return
	}
	const fix = "vmchamp auth claude login on the host (not /login in the machine)"
	switch {
	case !ends.After(now):
		out.Warn("the Claude sign-in ended %s (%s): %s", whenLong(ends), relTime(ends, now), fix)
	case ends.Sub(now) <= claudeEndsSoon:
		out.Hint("the Claude sign-in ends %s (%s): %s", whenLong(ends), relTime(ends, now), fix)
	}
}

// whenLong is t as "Mon 11.01. 13:10".
func whenLong(t time.Time) string { return t.Format("Mon 02.01. 15:04") }

// relTime is t from now in words: "in 28 days", "in 3 h", "2 days ago".
func relTime(t, now time.Time) string {
	d := t.Sub(now)
	past := d < 0
	d = d.Abs().Round(time.Minute)
	var s string
	switch {
	case d >= 48*time.Hour:
		s = fmt.Sprintf("%d days", int(d.Hours()/24))
	case d >= 24*time.Hour:
		s = "1 day"
	case d >= time.Hour:
		s = fmt.Sprintf("%d h", int(d.Hours()))
	default:
		s = fmt.Sprintf("%d min", int(d.Minutes()))
	}
	if past {
		return s + " ago"
	}
	return "in " + s
}

// claudeSummary is "token until 21:46 · sign-in ends Mon 11.01. 13:10",
// the sign-in end if the login has one.
func claudeSummary(l claudeauth.Login) string {
	s := "token until " + l.Expires().Format("15:04")
	if !l.Ends.IsZero() {
		s += " · sign-in ends " + whenLong(l.Ends)
	}
	return s
}

// authComplete completes vmchamp auth's words: claude, ssh, add, rm, then
// claude's and ssh's commands, or the tools the project lacks (add) or has
// (rm); ssh add's key file (the shell's, pathCands), ssh rm's key names;
// -m as features add's.
func authComplete(ctx context.Context, w io.Writer, words []string) {
	words, machine, done := machineComplete(ctx, w, words)
	if done {
		return
	}
	cur, prev := words[len(words)-1], words[:len(words)-1]
	var pos []string
	for i := 0; i < len(prev); i++ {
		switch a := prev[i]; {
		case a == "--name" || a == "-name":
			i++ // its value is no positional
		case !strings.HasPrefix(a, "-"):
			pos = append(pos, a)
		}
	}
	var cs []cand
	switch {
	case len(prev) > 0 && (prev[len(prev)-1] == "--name" || prev[len(prev)-1] == "-name"):
		// --name's value: a name of the user's own.
	case strings.HasPrefix(cur, "-"):
		if len(pos) > 0 && (pos[0] == "add" || pos[0] == "rm") || len(pos) > 1 && pos[0] == "ssh" && (pos[1] == "add" || pos[1] == "rm") {
			cs = append(cs, machineOptCand)
		}
		if len(pos) > 1 && pos[0] == "ssh" && pos[1] == "add" {
			cs = append(cs, cand{"--confirm", "ask before each use of the key"}, cand{"--name", "the name of the key"})
		}
		cs = append(cs, cand{"--help", "show help"})
	case len(pos) == 0:
		for _, c := range authCommands {
			cs = append(cs, cand{c, authSubDescs[c]})
		}
	case len(pos) == 1 && pos[0] == "ssh":
		for _, c := range sshCommands {
			cs = append(cs, cand{c, sshSubDescs[c]})
		}
	case len(pos) == 2 && pos[0] == "ssh" && pos[1] == "add":
		cs = pathCands(compKeyFiles)
	case len(pos) == 2 && pos[0] == "ssh" && pos[1] == "rm":
		if s := machineSettings(completeProject(ctx, machine)); s != nil {
			for _, k := range s.Keys() {
				cs = append(cs, cand{k.Name, "a key of the machine"})
			}
		}
	case len(pos) == 1 && pos[0] == "claude":
		for _, c := range claudeCommands {
			cs = append(cs, cand{c, claudeSubDescs[c]})
		}
	case len(pos) == 1 && pos[0] == "codex":
		for _, c := range codexCommands {
			cs = append(cs, cand{c, codexSubDescs[c]})
		}
	case pos[0] == "add" || pos[0] == "rm":
		cs = authToolCands(completeProject(ctx, machine), pos[0] == "add", pos[1:])
	}
	writeCands(w, cs, cur)
}

// authToolDescs say what each tool of settings.AuthTools hands on.
var authToolDescs = map[string]string{
	"claude": "Claude Code gets the login of vmchamp auth claude",
	"codex":  "Codex gets the login of vmchamp auth codex",
	"ssh":    "chosen keys of the vmchamp ssh agent (vmchamp auth ssh add)",
}

// authToolCands are the tools p lacks (add) or has (rm), but those typed.
func authToolCands(p *project.Project, add bool, typed []string) []cand {
	if p == nil {
		return nil
	}
	path, err := p.SettingsFile()
	if err != nil {
		return nil
	}
	s, err := settings.Load(path)
	if err != nil || s == nil {
		return nil
	}
	var cs []cand
	for _, t := range settings.AuthTools {
		if slices.Contains(s.Auth, t) != add && !slices.Contains(typed, t) {
			cs = append(cs, cand{t, authToolDescs[t]})
		}
	}
	return cs
}

func authFlags() (*flag.FlagSet, *string, sshFlags) {
	fl := newFlags("auth")
	return fl, machineFlag(fl), addSSHFlags(fl)
}

// authChange is vmchamp auth add|rm [-m NAME|DIR] TOOL...: the setting
// auth, which the machine's bridge reads live.
func authChange(ctx context.Context, w io.Writer, add bool, machine string, tools []string) error {
	p, err := target(ctx, machine)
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
	old := map[string]bool{}
	changed, err := changeAuth(w, p, s, add, tools, func(tool string) bool {
		old[tool] = add && authAddOld(ctx, p, tool)
		return old[tool]
	})
	if err != nil || !changed {
		return err
	}
	if err := saveSettings(p, s); err != nil {
		return err
	}
	if !add {
		return nil
	}
	// The problems of all tools come last: warnings, then hints.
	var r authReport
	authHandNow(ctx, w, &r, p, slices.DeleteFunc(slices.Clone(tools), func(t string) bool { return old[t] }))
	loginAddHints(&r, p, s, tools)
	if slices.Contains(tools, "ssh") {
		sshAddHints(&r, p, s)
	}
	r.list(w)
	toolMissingHints(ctx, w, p, s, tools)
	return nil
}

// loginAddHints are claude's and codex's hints after they were turned on
// (tools), to r.
func loginAddHints(r *authReport, p *project.Project, s *settings.Settings, tools []string) {
	if s.AuthClaude() && slices.Contains(tools, "claude") {
		claudeAddHints(r, p, s)
	}
	if s.AuthCodex() && slices.Contains(tools, "codex") {
		codexAddHints(r, p, s)
	}
}

// setupLogins hands the logins that setup just turned on (s, cur before) to
// p's machine if it runs, as auth add does (authHandNow): the same
// Claude Code may be started right after it. say prints the problems, for
// the end of setup. A machine that does not run gets all that at its start.
func setupLogins(ctx context.Context, w io.Writer, p *project.Project, cur, s *settings.Settings) (say func()) {
	var tools []string
	for _, t := range s.Auth {
		if t != "ssh" && (cur == nil || !slices.Contains(cur.Auth, t)) {
			tools = append(tools, t)
		}
	}
	var r authReport
	if len(tools) == 0 || !authHandNow(ctx, w, &r, p, tools) {
		return func() {}
	}
	loginAddHints(&r, p, s, tools)
	return func() {
		r.list(w)
		toolMissingHints(ctx, w, p, s, tools)
	}
}

// addOut is where authHandNow says what a start says: the steps on its
// task, the problems last, with the report's.
type addOut struct {
	*ui.Task
	r *authReport
}

func (o addOut) Warn(f string, a ...any) { o.r.add(ui.KindWarning, fmt.Sprintf(f, a...), "") }
func (o addOut) Hint(f string, a ...any) { o.r.add(ui.KindHint, fmt.Sprintf(f, a...), "") }

// authHandNow hands the logins of tools, just turned on, to p's machine if
// it runs, as a start does (an expired token is renewed first), before the
// command returns. Its bridge would do it too, but only within seconds, or
// a minute with a renewal: a Claude Code started meanwhile in a new home
// asks for a login and does not see the token that comes later.
// It tells whether the machine runs, as far as it was asked: without a login
// to hand on it is not.
func authHandNow(ctx context.Context, w io.Writer, r *authReport, p *project.Project, tools []string) (runs bool) {
	hand := func(n loginNotes, noLogin string, reach func(context.Context, *project.Project) (claudeRun, bool, error), start func(context.Context, startOut, claudeRun, string)) {
		if !slices.Contains(tools, string(n)) || noLogin != "" {
			return // without a login the hints say so
		}
		run, running, err := reach(ctx, p)
		if err != nil || !running {
			return // its next start, or its bridge
		}
		runs = true
		t := authTaskOf(p.Name, w, time.Now())
		start(ctx, addOut{t, r}, run, p.VM())
		t.Stop()
		if m, ok := n.markLoad(p.VM()); ok && !m.Own {
			st := claudeauth.Stamp{ID: m.ID, ExpiresAt: m.Expires}
			if st.Valid(time.Now(), 0) {
				fmt.Fprintf(w, "%s  auth: %s login handed on%s\n", ui.Bold(p.Name), n, ui.Aside("token "+tokenUntil(st)))
			}
		}
	}
	hand(claudeNotes, claudeNoLogin(time.Now()), claudeMachineRun, claudeStart)
	hand(codexNotes, codexLoginWarning(time.Now()), codexMachineRun, codexStart)
	return runs
}

// changeAuth adds tools to s's setting auth (add) or removes them,
// reporting on w; s is nil without settings. An unknown tool is an error;
// one already there, or not there to remove, is only reported.
func changeAuth(w io.Writer, p *project.Project, s *settings.Settings, add bool, tools []string, old func(tool string) bool) (changed bool, err error) {
	if s == nil {
		return false, fmt.Errorf("%s has no settings yet: %s first", p.Name, ui.Cyan(setupCommand(p)))
	}
	for _, t := range tools {
		if !slices.Contains(settings.AuthTools, t) {
			return false, fmt.Errorf("no tool %q for vmchamp auth: %s", t, strings.Join(settings.AuthTools, ", "))
		}
	}
	have := slices.Clone(s.Auth)
	var done, noop []string
	for _, t := range tools {
		switch {
		case slices.Contains(have, t) == add, slices.Contains(done, t):
			noop = append(noop, t)
		case add:
			have = append(have, t)
			done = append(done, t)
		default:
			have = slices.DeleteFunc(have, func(o string) bool { return o == t })
			done = append(done, t)
		}
	}
	for _, t := range slices.Compact(noop) {
		if add {
			fmt.Fprintf(w, "%s has auth %s already\n", p.Name, t)
		} else {
			fmt.Fprintf(w, "%s has no auth %s\n", p.Name, t)
		}
	}
	if len(done) == 0 {
		return false, nil
	}
	slices.Sort(have)
	s.Auth = slices.Compact(have)
	if len(s.Auth) == 0 {
		s.Auth = nil
	}
	verb := map[bool]string{true: "added", false: "removed"}[add]
	for _, t := range done {
		fmt.Fprintf(w, "%s  auth: %s %s%s\n", ui.Bold(p.Name), t, verb, ui.Aside(authApplies(p, t, add, old != nil && old(t))))
	}
	return true, nil
}

// authApplies says when tool t's change (add or rm) reaches p's machine:
// claude's bridge, live; ssh's entry, written by the next start (a running
// machine needs no restart).
func authApplies(p *project.Project, t string, add, old bool) string {
	switch {
	case old:
		// authAddOld: the helper in the running machine does not know t.
		return "it was started by another vmchamp version and gets the login after " + ui.Cyan(restartCmd(hereOpt(p)))
	case t == "ssh" && add:
		return "the next " + ui.Cyan("vmchamp start"+hereOpt(p)) + " writes it into its ssh entry, no restart"
	case t == "ssh":
		return "it has no keys any more · the next " + ui.Cyan("vmchamp start"+hereOpt(p)) + " takes the agent out of its ssh entry"
	case add:
		return "a running machine gets the login now, no restart"
	}
	return "its bridge takes the login out within seconds"
}

// claudeAddHints are the hints after auth add claude: the rule Claude Code
// needs in network mode filtered (never added here), and the login when
// the host has none yet. They go to r.
func claudeAddHints(r *authReport, p *project.Project, s *settings.Settings) {
	if claudeNeedsRule(p, s) {
		r.add(ui.KindHint, claudeRuleHint(p), "")
	}
	if warn := claudeLoginWarning(time.Now()); warn != "" {
		r.add(ui.KindWarning, warn, "")
	}
}

// claudeNeedsRule: p is in network mode filtered, and no rule lets Claude
// Code out (claudeRuleHint says which).
func claudeNeedsRule(p *project.Project, s *settings.Settings) bool {
	return s.Network == engine.NetFiltered && !hasClaudeRule(p)
}

func claudeRuleHint(p *project.Project) string {
	return "Claude Code in it reaches Anthropic only with a rule (network filtered): " +
		ui.Cyan("vmchamp filter add"+machineOpt(p.Name)+" "+claudeRule)
}

// hasClaudeRule tells whether p's rules allow the group @claude-code.
func hasClaudeRule(p *project.Project) bool { return hasGroupRule(p, "@claude-code") }

// hasGroupRule tells whether p's rules allow the group (with its @).
func hasGroupRule(p *project.Project, group string) bool {
	_, b, err := readRulesFile(p)
	if err != nil || b == nil {
		return false
	}
	rs, _ := egress.Parse(b, ruleSources(p))
	return slices.ContainsFunc(rs.List(), func(r egress.Rule) bool { return r.Allow && r.Target == group })
}

// authCmd is vmchamp auth [claude|ssh COMMAND], auth add|rm TOOL.
func authCmd(ctx context.Context, args []string) error {
	fl, machine, sf := authFlags()
	pos := parseInterspersed(fl, args)
	if len(pos) > 0 && pos[0] == "ssh" {
		return sshCmd(ctx, os.Stdout, fl, *machine, sf, pos[1:])
	}
	if *sf.confirm || *sf.name != "" {
		commandError(fl.Name(), "--confirm and --name are options of auth ssh add: vmchamp auth ssh add --confirm ~/.ssh/KEY")
	}
	if len(pos) > 0 && (pos[0] == "add" || pos[0] == "rm") {
		if len(pos) < 2 {
			commandError(fl.Name(), "which tool? As in: vmchamp auth %s claude", pos[0])
		}
		return authChange(ctx, os.Stdout, pos[0] == "add", *machine, pos[1:])
	}
	if *machine != "" {
		commandError(fl.Name(), "-m is an option of add and rm: vmchamp auth add -m NAME claude")
	}
	switch {
	case len(pos) == 0:
		return authStatus(ctx, os.Stdout, authProject(), time.Now())
	case pos[0] != "claude" && pos[0] != "codex":
		commandError(fl.Name(), "unknown %q: one of %s", pos[0], strings.Join(authCommands, ", "))
	case len(pos) != 2 || !slices.Contains(claudeCommands, pos[1]):
		commandError(fl.Name()+" "+pos[0], "want one of %s", strings.Join(claudeCommands, ", "))
	}
	p := authProject()
	if pos[0] == "codex" {
		return codexCmd(ctx, os.Stdout, p, pos[1])
	}
	switch pos[1] {
	case "status":
		return claudeStatus(ctx, os.Stdout, p, time.Now())
	case "login":
		return claudeLogin(ctx, os.Stdout, p)
	case "refresh":
		return claudeRefreshCmd(ctx, os.Stdout)
	}
	return claudeLogout(ctx, os.Stdout, p)
}

// authMachine is the login machine and its backend; nil if there is none.
// A machine of its name that is not the scratch machine of this setup (a
// project in a directory named auth, made before the first login) is a
// loginTakenError: no login is run, read or ended in a project machine.
// One on an engine that does not answer is a loginEngineError, not none.
var authMachine = func(ctx context.Context, p *project.Project) (*engine.Machine, error) {
	m, err := findLogin(ctx, p)
	if err != nil || m == nil {
		return nil, err
	}
	if who := takenBy(p, m); who != "" {
		return nil, &loginTakenError{who: who, dir: m.Labels[engine.ProjectLabel]}
	}
	return m, nil
}

// loginTakenError: the machine with the name of the login machine belongs
// to who (dir: its project directory, "" when it has none).
type loginTakenError struct{ who, dir string }

// what is the problem, fix the command that solves it ("" when vmchamp
// has none).
func (e *loginTakenError) what() string {
	return fmt.Sprintf("the login machine needs the name %s, taken by %s", authName, e.who)
}

func (e *loginTakenError) fix() string {
	if e.dir == "" {
		return ""
	}
	return "vmchamp rm" + machineOpt(e.dir)
}

func (e *loginTakenError) Error() string {
	if e.fix() == "" {
		return e.what() + ": remove that machine, then run this again"
	}
	return e.what() + ": " + ui.Cyan(e.fix()) + " · removes that machine, then run this again"
}

// vmchampSelf runs this vmchamp with args, on the user's terminal.
var vmchampSelf = func(ctx context.Context, args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("vmchamp %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// vmchampSelfQuiet runs this vmchamp with args without its stdout (its
// result line); what it says on stderr comes with an error.
var vmchampSelfQuiet = func(ctx context.Context, args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	errOut := engine.HeadBuffer{Max: 4 << 10}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		if e := strings.TrimSpace(errOut.String()); e != "" {
			return fmt.Errorf("vmchamp %s: %w: %.200q", strings.Join(args, " "), err, e)
		}
		return fmt.Errorf("vmchamp %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// authCPUs and authMemory are the login machine's size as a vm: it runs
// Claude Code for seconds, and mise once a day (a container has no size).
const authCPUs, authMemory = "1", "1G"

// authMachineArgs make the login machine: a container when an engine is
// there, else a small vm; network filtered, which the @claude-code rule
// opens; mise, which installs and updates Claude Code (claudeauth setup,
// update); no sudo: it holds the refresh token and needs root for nothing.
func authMachineArgs(engineHere bool) []string {
	args := []string{"internal", "login-make"}
	if engineHere {
		args = append(args, "backend="+engine.BackendContainer)
	} else {
		args = append(args, "backend="+engine.BackendVM, "cpus="+authCPUs, "memory="+authMemory)
	}
	return append(args, "network=filtered", "features=mise", "sudo=no")
}

// claudeRule allows what Claude Code needs (egress group @claude-code).
const claudeRule = "allow name/https @claude-code:@https"

// claudeEnsureRule adds claudeRule to the login machine's rules unless it
// is there: also after a first login that stopped half way.
func claudeEnsureRule(p *project.Project) error { return authEnsureRule(p, claudeRule) }

// authEnsureRule adds rule to p's rules (the login machine's) unless it is
// there.
func authEnsureRule(p *project.Project, rule string) error {
	_, b, err := readRulesFile(p)
	if err != nil {
		return err
	}
	if b != nil {
		rs, _ := egress.Parse(b, ruleSources(p))
		if r, err := rs.ParseLine(rule); err == nil && slices.ContainsFunc(rs.List(), func(o egress.Rule) bool { return o.Text == r.Text }) {
			return nil
		}
	}
	return rulesAdd(p, os.Stderr, rule, "", 0, false)
}

// claudeLoginCommand is the browser login, over ssh with a terminal: with
// mise's shims on PATH and Claude Code's auto-updater off (claudeEnv).
const claudeLoginCommand = `PATH="$HOME/` + claudeShims + `:$HOME/.local/bin:$PATH" DISABLE_AUTOUPDATER=1 exec claude auth login --claudeai`

// claudeTempNote marks the login machine's temporary rules (claudeTempRules).
const claudeTempNote = "vmchamp auth: while installing Claude Code"

// claudeTempRules open what mise needs to install or update Claude Code:
// its version lists (@mise) and GitHub's releases (@github). Only while
// mise runs (claudeWithTempRules): the login machine holds the refresh
// token, and GitHub takes uploads. Its one rule for good is claudeRule.
var claudeTempRules = []string{"allow name/https @mise:@https", "allow name/https @github:@https"}

// claudeWithTempRules runs f with claudeTempRules in p's rules (the login
// machine's), each with claudeTempNote unless p has it already; they go
// again after f, also when it fails.
func claudeWithTempRules(p *project.Project, f func() error) (err error) {
	return authWithTempRules(p, claudeTempNote, f)
}

// authWithTempRules is claudeWithTempRules with note at the rules (a note
// of authTempNotes).
func authWithTempRules(p *project.Project, note string, f func() error) (err error) {
	defer func() {
		if _, rerr := claudeTempRulesRemove(p); rerr != nil && err == nil {
			err = fmt.Errorf("taking out the temporary rules: %w", rerr)
		}
	}()
	for _, r := range claudeTempRules {
		if hasRule(p, r) {
			continue // the user's: stays, as it is
		}
		if err := rulesAdd(p, io.Discard, r, note, 0, false); err != nil {
			return fmt.Errorf("adding the temporary rule %s: %w", r, err)
		}
	}
	return f()
}

// hasRule tells whether p's rules have rule (as written).
func hasRule(p *project.Project, rule string) bool {
	_, b, err := readRulesFile(p)
	if err != nil || b == nil {
		return false
	}
	rs, _ := egress.Parse(b, ruleSources(p))
	r, err := rs.ParseLine(rule)
	return err == nil && slices.ContainsFunc(rs.List(), func(o egress.Rule) bool { return o.Text == r.Text })
}

// authTempNotes mark the login machine's temporary rules: Claude Code's
// and Codex's install and update.
var authTempNotes = []string{claudeTempNote, codexTempNote}

// claudeTempRulesRemove takes the rules with a note of authTempNotes out
// of p's rules, and no other; n is how many.
func claudeTempRulesRemove(p *project.Project) (n int, err error) {
	path, b, err := readRulesFile(p)
	if err != nil || b == nil {
		return 0, err
	}
	srcs := ruleSources(p)
	rs, _ := egress.Parse(b, srcs)
	lines := strings.Split(string(b), "\n")
	var nums []int
	for _, r := range rs.List() {
		if r.Line < 1 || r.Line > len(lines) {
			continue
		}
		if _, note, ok := strings.Cut(lines[r.Line-1], "#"); ok && slices.Contains(authTempNotes, strings.TrimSpace(note)) {
			nums = append(nums, r.Num)
		}
	}
	if len(nums) == 0 {
		return 0, nil
	}
	return len(nums), writeRules(path, removeRules(b, nums, srcs))
}

// claudeUpdatedFile is when Claude Code in the login machine was last
// updated (RFC 3339), 0600.
func claudeUpdatedFile() (string, error) { return claudeNoteFile("claude-updated") }

// How often Claude Code in the login machine is updated (at a start of
// it that falls due: claudeUpdateIfDue), and how soon after a failed
// update a process tries again.
var claudeUpdateEvery, claudeUpdateRetry = 24 * time.Hour, time.Hour

// claudeUpdateDue tells whether the last update (claudeUpdatedFile) is
// claudeUpdateEvery ago, or there is none.
func claudeUpdateDue(now time.Time) bool {
	path, err := claudeUpdatedFile()
	if err != nil {
		return false
	}
	last, ok := claudeLastUpdate(path)
	return !ok || now.Sub(last) >= claudeUpdateEvery
}

// claudeLastUpdate reads claudeUpdatedFile at path.
func claudeLastUpdate(path string) (time.Time, bool) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 64 {
		return time.Time{}, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	return t, err == nil
}

// claudeUpdate updates Claude Code in the login machine (guest claudeauth
// update: mise) and returns its line: "2.1.346 → 2.1.350" or "2.1.350 up
// to date".
var claudeUpdate = func(ctx context.Context, run claudeRun) (string, error) {
	out := engine.HeadBuffer{Max: 200}
	if err := run(ctx, []string{"update"}, nil, &out); err != nil {
		return "", err
	}
	return updateLine(out.String())
}

// updateLine is the line of an update as the login machine's tool said it
// ("2.1.346 → 2.1.350", "0.175.0 up to date"), for the terminal and the
// log: one line of plain characters, else an error that quotes it. The
// login machine is not trusted with the host's terminal.
func updateLine(said string) (string, error) {
	line := strings.TrimSpace(said)
	if strings.ContainsFunc(line, func(r rune) bool { return (r < ' ' || r > '~') && r != '→' }) {
		return "", fmt.Errorf("the update said %.200q", line)
	}
	return line, nil
}

// claudeUpdateNow runs claudeUpdate with the temporary rules and, when it
// worked, saves the time.
func claudeUpdateNow(ctx context.Context, p *project.Project, run claudeRun) (string, error) {
	var line string
	err := claudeWithTempRules(p, func() (err error) {
		line, err = claudeUpdate(ctx, run)
		return err
	})
	if err != nil {
		return "", err
	}
	path, err := claudeUpdatedFile()
	if err != nil {
		return line, err
	}
	return line, fsutil.WriteFile(path, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600)
}

// claudeGetsIt says how a machine gets the login.
const claudeGetsIt = "next: turn it on for a machine with  vmchamp auth add -m NAME claude"

// claudeSayDone ends a command's use of the login machine (loginDone) and
// says on stderr what its updates did and what failed.
func claudeSayDone(ctx context.Context, run claudeRun) { sayLoginDone(ctx, run, true) }

// loginMake is vmchamp internal login-make KEY=VALUE...: the login
// machine's first start, with the settings authMachineArgs give (scratch
// --detach --yes as for any machine; the user's scratch refuses its name).
func loginMake(ctx context.Context, args []string) error {
	_, pairs := splitPairs(args)
	if len(pairs) != len(args) || len(pairs) == 0 {
		return errors.New("usage: vmchamp internal login-make KEY=VALUE...")
	}
	checkPairs("internal login-make", pairs)
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	p := authProject()
	engine.SetLockOwner("start " + p.Name)
	startPairs, startYes, detach = pairs, true, true
	return startProject(ctx, p, home, false)
}

// loginStop is vmchamp internal login-stop: the stop of the login machine
// as vmchamp runs it after a login or a renewal.
func loginStop(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return errors.New("usage: vmchamp internal login-stop")
	}
	p := authProject()
	// Its engine, also when this run's does not answer.
	if ep, ok := loginEngine(p); ok {
		engine.UseEndpoint(ep)
	}
	engine.SetLockOwner("stop " + p.Name)
	return stopProject(ctx, p)
}

// loginStart is vmchamp internal login-start: the start --detach of the
// login machine as vmchamp runs it for a login or a renewal (startLogin:
// no question).
func loginStart(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return errors.New("usage: vmchamp internal login-start")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	p := authProject()
	path, err := p.SettingsFile()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		if m, err := authMachine(ctx, p); err != nil || m == nil {
			return cmp.Or(err, errNoLoginMachine)
		}
	}
	useSavedEngine(p)
	engine.SetLockOwner("start " + p.Name)
	startLogin, detach, startPairs = true, true, nil
	return startProject(ctx, p, home, false)
}

// loginMachineBoot starts the stopped login machine (loginStart).
func loginMachineBoot(ctx context.Context) error {
	return vmchampSelf(ctx, "internal", "login-start")
}

// loginMachineUp makes the login machine p at first, or starts it when it
// is stopped, and returns it running; started is false when it ran already.
func loginMachineUp(ctx context.Context, p *project.Project) (m *engine.Machine, started bool, err error) {
	if m, err = authMachine(ctx, p); err != nil {
		return nil, false, err
	}
	halted := m != nil && m.Halted()
	switch {
	case m == nil:
		path, err := p.SettingsFile()
		if err != nil {
			return nil, false, err
		}
		if _, err := os.Stat(path); err == nil {
			// Settings, no machine (removed, or the first try stopped): start makes it.
			if err := loginMachineBoot(ctx); err != nil {
				return nil, false, err
			}
			break
		}
		fmt.Fprintf(os.Stderr, "first time: making the login machine %s (an image build the first time: a few minutes)\n", authName)
		if err := vmchampSelf(ctx, authMachineArgs(engine.HasEngine())...); err != nil {
			return nil, false, err
		}
	case m.State != "running":
		if err := loginMachineBoot(ctx); err != nil {
			return nil, false, err
		}
	default:
		m, err = loginCurrent(ctx, p, m)
		return m, false, err
	}
	if m, err = authMachine(ctx, p); err != nil {
		return nil, false, err
	}
	if m == nil {
		return nil, false, fmt.Errorf("the login machine %s is not there after its start", authName)
	}
	if halted {
		// Continued, not booted: it has the helper it was started with.
		m, err = loginCurrent(ctx, p, m)
	}
	return m, true, err
}

// claudeLoginUp is the login machine p's claudeRun for vmchamp auth claude
// login: the machine is made at first, or started when it is stopped.
var claudeLoginUp = func(ctx context.Context, p *project.Project) (claudeRun, error) {
	m, _, err := loginMachineUp(ctx, p)
	if err != nil {
		return nil, err
	}
	return claudeRunner(engine.BackendOf(m), p), nil
}

// claudeLoginTerminal runs Claude Code's browser login in the login
// machine p on the user's terminal.
var claudeLoginTerminal = func(ctx context.Context, p *project.Project) error {
	if !ui.Interactive() {
		return errors.New("no terminal for the browser login: run vmchamp auth claude login in a terminal")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Log in with your browser: open the URL Claude Code shows, then paste the code here.")
	cmd := exec.CommandContext(ctx, ssh, "-F", sshConfigPath(home, p.Name), "-t", thisSetup().Alias(p.Name), claudeLoginCommand)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("claude auth login in the login machine: %w", err)
	}
	return nil
}

// claudeToldCmd is claudeSpread for a command: the machines that got the
// token, and the warnings for those it did not reach.
type claudeToldCmd struct {
	got   []string
	warns []string
}

func (c *claudeToldCmd) spread(ctx context.Context, t claudeauth.Token) {
	res, err := claudeSpread(ctx, t, "")
	if err != nil {
		c.warns = append(c.warns, "auth claude: "+err.Error())
	}
	for _, h := range res {
		switch {
		case errors.Is(h.err, errOwnLogin):
		case h.err != nil:
			c.warns = append(c.warns, fmt.Sprintf("auth claude: handing the login to %s: %v%s", h.name, h.err, triesAgain(h.err, " · ")))
		case h.changed:
			c.got = append(c.got, h.name)
		}
	}
}

// aside is " · handed on to api, web", "" when no machine got it.
func (c *claudeToldCmd) aside() string {
	if len(c.got) == 0 {
		return ""
	}
	return ui.Aside("handed on to " + strings.Join(c.got, ", "))
}

// claudeLogin is vmchamp auth claude login: the login machine is made or
// started, Claude Code installed and logged in there, its token put into
// the running machines with auth = claude, and the login machine stopped
// again.
func claudeLogin(ctx context.Context, w io.Writer, p *project.Project) error {
	fmt.Fprintln(os.Stderr, ui.Dim(authNote))
	unlock, err := claudeLock(ctx, claudeLockWait)
	if err != nil {
		return err
	}
	defer unlock()
	run, err := claudeLoginUp(ctx, p)
	if err != nil {
		return err
	}
	var c claudeToldCmd
	// Stopped again whatever happens: it runs only while it is needed.
	defer func() {
		claudeSayDone(ctx, run)
		for _, warn := range c.warns {
			ui.Warn(os.Stderr, "%s", warn)
		}
	}()
	if err := claudeEnsureRule(p); err != nil {
		return fmt.Errorf("the rule %s of the login machine: %w", claudeRule, err)
	}
	if err := claudeWithTempRules(p, func() error { return run(ctx, []string{"setup"}, nil, os.Stderr) }); err != nil {
		return fmt.Errorf("installing Claude Code in the login machine: %w", err)
	}
	// A login that was found ended is none, also while its file is there.
	l, err := claudeShared()
	if err == nil && !l.Valid(time.Now(), claudeRefreshBefore) {
		// There, but its token has expired: "logged in" would not help the
		// machines. Refused, it is no login any more.
		l, err = claudeRenew(ctx, run)
	}
	if errors.Is(err, errNoLogin) {
		if err := claudeLoginTerminal(ctx, p); err != nil {
			return err
		}
		l, err = claudeHostLogin()
	}
	if err != nil {
		return fmt.Errorf("reading the login: %w", err)
	}
	if !l.Valid(time.Now(), 0) {
		return errors.New("logged in, but Claude Code did not renew the token, which has expired: vmchamp auth claude refresh tries again")
	}
	if _, ended := claudeEndNoted(l, nil); ended {
		return errors.New("Claude Code in the login machine still has the login that ended")
	}
	claudeEndClear()
	claudeFailClear()
	if l.Valid(time.Now(), time.Minute) {
		c.spread(ctx, l.Token)
	}
	fmt.Fprintf(w, "%s  logged in · %s%s%s\n", ui.Bold(authName), claudeSummary(l), c.aside(), ui.Aside("the login machine stops now and starts to renew"))
	fmt.Fprintln(w, ui.Dim(claudeGetsIt))
	return nil
}

// claudeRefreshCmd is vmchamp auth claude refresh: the login machine is
// started, renews its login, the token goes into the running machines with
// auth = claude, and it stops again.
func claudeRefreshCmd(ctx context.Context, w io.Writer) error {
	unlock, err := claudeLock(ctx, claudeLockWait)
	if err != nil {
		return err
	}
	defer unlock()
	run, _, err := claudeLoginRun(ctx)
	if err != nil {
		return err
	}
	if run == nil {
		if _, err := claudeHostLogin(); err == nil {
			return errNoLoginMachine // gone, its login is not
		}
		return errNotLoggedIn
	}
	var c claudeToldCmd
	defer func() {
		claudeSayDone(ctx, run)
		for _, warn := range c.warns {
			ui.Warn(os.Stderr, "%s", warn)
		}
	}()
	l, err := claudeRenew(ctx, run)
	if errors.Is(err, errNoLogin) {
		return notLoggedIn(err)
	}
	if err != nil {
		claudeFailNote(err, time.Now())
		return err
	}
	claudeFailClear()
	c.spread(ctx, l.Token)
	fmt.Fprintf(w, "%s  %s%s\n", ui.Bold(authName), claudeSummary(l), c.aside())
	return nil
}

// claudeVersionLine is "2.1.346 · updated 3h ago": the login machine's
// Claude Code as last seen there (claudeVersionFile) and its last update
// (claudeUpdatedFile); "" when none was noted yet.
func claudeVersionLine(now time.Time) string {
	path, err := claudeVersionFile()
	if err != nil {
		return ""
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 64 {
		return ""
	}
	b, err := os.ReadFile(path)
	v := strings.TrimSpace(string(b))
	if err != nil || v == "" || !versionWord(v) {
		return ""
	}
	if path, err := claudeUpdatedFile(); err == nil {
		if last, ok := claudeLastUpdate(path); ok {
			v += ui.Aside("updated " + ui.AgoAt(last, now))
		}
	}
	return v
}

// claudeRevokeURL is where claude.ai lists Claude Code's logins to revoke.
const claudeRevokeURL = "https://claude.ai/settings/claude-code"

// claudeLogoutScript logs Claude Code out as the login machine's user,
// with mise's shims on PATH (claudeEnv).
const claudeLogoutScript = `h="$(getent passwd "$(id -un)" | cut -d: -f6)"; PATH="$h/` + claudeShims + `:$h/.local/bin:$PATH" HOME="$h" DISABLE_AUTOUPDATER=1 exec claude auth logout`

// claudeLogoutIn runs Claude Code's logout in the running login machine m
// of p, its words on the user's terminal.
var claudeLogoutIn = func(ctx context.Context, p *project.Project, m *engine.Machine) error {
	return engine.BackendOf(m).Exec(ctx, io.Discard, p.VM(), engine.ExecOptions{User: p.User, Command: []string{"sh", "-c", claudeLogoutScript}, Stdout: os.Stderr, Stderr: os.Stderr})
}

// loginLeftError: there is no login machine, but its home on the host
// still holds the login of tool (claude, codex). Only the tool in the
// login machine can end it.
func loginLeftError(tool string) error {
	home, err := claudeLoginHome()
	if err != nil {
		return err
	}
	return fmt.Errorf("the login in %s is still there but the login machine %s is gone: %s · makes it again, then log out",
		tildePath(home), authName, ui.Cyan("vmchamp auth "+tool+" login"))
}

// claudeLogout is vmchamp auth claude logout: Claude Code's logout in the
// login machine (started for it, stopped after), which removes the login
// from its home: the bridges of the running machines then take the login
// out of them, a stopped one's bridge at its next start.
func claudeLogout(ctx context.Context, w io.Writer, p *project.Project) error {
	unlock, err := claudeLock(ctx, claudeLockWait)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := authMachine(ctx, p)
	if err != nil {
		return err
	}
	if m == nil {
		// Removed outside vmchamp: its home may still hold the login, which
		// the bridges hand on.
		if _, err := claudeHostLogin(); err == nil {
			return loginLeftError("claude")
		}
	}
	if m != nil {
		// Claude Code's logout revokes the login at Anthropic: only in it.
		if _, _, err := claudeLoginRun(ctx); err != nil {
			return err
		}
		err := claudeLogoutIn(ctx, p, m)
		if serr := claudeLoginStop(ctx); serr != nil {
			ui.Warn(os.Stderr, "auth claude: stopping the login machine: %v", serr)
		}
		if err != nil {
			return fmt.Errorf("claude auth logout in the login machine: %w", err)
		}
		// Claude Code removes its login; if it is still there, so is the
		// login in the machines.
		if _, err := claudeHostLogin(); err == nil {
			return errors.New("Claude Code in the login machine is still logged in after its logout")
		}
	}
	claudeEndClear()
	claudeFailClear()
	fmt.Fprintln(w, "logged out · the bridges of the machines take the login out of them")
	fmt.Fprintln(w, ui.Dim("unless Claude Code said the login is revoked, or a token got out: revoke it at "+claudeRevokeURL))
	if m != nil {
		fmt.Fprintln(w, ui.Dim("the login machine stays, stopped · vmchamp self repair removes it"))
	}
	return nil
}
