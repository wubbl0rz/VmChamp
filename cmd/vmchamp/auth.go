package main

// vmchamp auth, vmchamp auth claude login|refresh|logout: one Claude Code
// login for the user's machines (experimental, package claudeauth,
// guide/auth.md).
//
// The login machine is the scratch machine auth (network filtered,
// @claude-code only). Claude Code in it is the only one that logs in and
// refreshes. Its bridge reads its token without the refresh token, and
// when its sign-in ends (watchClaudeSource), into the host's AuthDir; it
// has Claude Code refresh in the token's last minutes (claudeRefresh). The
// bridge of each machine with auth = claude puts the token into the
// machine's ~/.claude/.credentials.json (watchClaudePush), a start once
// before the session (startClaudeAuth), renewed first when near its end.
// vmchamp never talks to Anthropic itself.

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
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

// authName is the login machine, a scratch machine.
const authName = "auth"

// authNote is what the user reads before they use it (help, guide, login).
const authNote = "Experimental. May break with a Claude Code update. " +
	"I'm no lawyer, but as I read Anthropic's terms this is OK: your own login, your own machines, the unmodified Claude Code."

var authCommands = []string{"claude", "add", "rm"}

var authSubDescs = map[string]string{
	"claude": "share one Claude Code login with your machines (experimental)",
	"add":    "give the project's machine a tool's login: claude",
	"rm":     "take a tool's login out of the project's machine",
}

var claudeCommands = []string{"status", "login", "refresh", "logout"}

var claudeSubDescs = map[string]string{
	"status":  "show the login, its token and the machines that get it",
	"login":   "start the login machine and log Claude Code in there",
	"refresh": "renew the token in the login machine and read it",
	"logout":  "log Claude Code out there; machines lose the login",
}

func authProject() *project.Project { return project.Scratch(authName) }

// isAuthMachine tells whether p is the login machine (a project dir of
// that name is not).
func isAuthMachine(p *project.Project) bool { return p.Dir == "" && p.Name == authName }

// authDir is the host's dir of the login's files, 0700.
var authDir = engine.AuthDir

// claudeTokenFile is the host's copy of the login's token (access token
// only), 0600.
func claudeTokenFile() (string, error) { return authFile("claude-token") }

// claudeEndsFile is when the login's sign-in ends (the refresh token's
// expiry, Unix milliseconds), 0600: no secret, never in a machine.
func claudeEndsFile() (string, error) { return authFile("claude-ends") }

func authFile(name string) (string, error) {
	dir, err := authDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// claudeRun runs `vmchamp internal guest claudeauth args...` in a machine
// as its user, with in as stdin and its stdout to out.
type claudeRun func(ctx context.Context, args []string, in io.Reader, out io.Writer) error

// claudeTimeout bounds one claudeRun; a refresh gets the guest's own
// bound and a little more.
var claudeTimeout = 30 * time.Second

func claudeRunner(b engine.Backend, p *project.Project) claudeRun {
	return func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
		wait := claudeTimeout
		switch {
		case len(args) == 0:
		case args[0] == "refresh":
			wait = claudeRefreshWait + 15*time.Second
		case args[0] == "setup" || args[0] == "update":
			wait = claudeMiseWait + 30*time.Second
		}
		ctx, cancel := context.WithTimeout(ctx, wait)
		defer cancel()
		errOut := engine.HeadBuffer{Max: 4 << 10} // the machine's: may not end
		argv := append([]string{plan.GuestBin, "internal", "guest", "claudeauth"}, args...)
		err := b.Exec(ctx, io.Discard, p.VM(), engine.ExecOptions{User: p.User, Command: argv, Stdin: in, Stdout: out, Stderr: &errOut})
		if err != nil {
			if e := strings.TrimSpace(errOut.String()); e != "" {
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

// errNoLogin: the login machine has no login (logged out, or not yet).
var errNoLogin = errors.New("Claude Code in the login machine is not logged in")

// errNotLoggedIn is what the commands say for it.
var errNotLoggedIn = errors.New("not logged in: vmchamp auth claude login")

// claudeRead reads the login machine's token (without its refresh token).
func claudeRead(ctx context.Context, run claudeRun) (claudeauth.Token, error) {
	out := engine.HeadBuffer{Max: claudeauth.MaxFile}
	if err := run(ctx, []string{"read"}, nil, &out); err != nil {
		if exitCode(err) == claudeAuthNoLogin {
			return claudeauth.Token{}, errNoLogin
		}
		return claudeauth.Token{}, err
	}
	return claudeauth.ParseForward([]byte(out.String()))
}

// errNoEnds: the login machine's login has no sign-in end, or there is
// no login.
var errNoEnds = errors.New("no sign-in end in the login machine")

// claudeReadEnds reads when the login machine's sign-in ends.
func claudeReadEnds(ctx context.Context, run claudeRun) (time.Time, error) {
	out := engine.HeadBuffer{Max: 64}
	if err := run(ctx, []string{"ends"}, nil, &out); err != nil {
		if exitCode(err) == claudeAuthNoLogin {
			return time.Time{}, errNoEnds
		}
		return time.Time{}, err
	}
	return claudeauth.ParseEnds(out.String())
}

// claudeSaveEnds saves the login machine's sign-in end on the host; none
// known removes the host's.
func claudeSaveEnds(ctx context.Context, run claudeRun) error {
	path, err := claudeEndsFile()
	if err != nil {
		return err
	}
	ends, err := claudeReadEnds(ctx, run)
	if errors.Is(err, errNoEnds) {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err != nil {
		return err
	}
	return claudeauth.SaveEnds(path, ends)
}

// errOwnLogin: the machine has a Claude login of its own; left alone.
var errOwnLogin = errors.New("Claude Code in it has a login of its own: left alone")

// claudeInstall puts t into the machine run reaches.
// changed is false when the machine had it already.
func claudeInstall(ctx context.Context, run claudeRun, t claudeauth.Token) (changed bool, err error) {
	out := engine.HeadBuffer{Max: 64}
	err = run(ctx, []string{"install"}, strings.NewReader(string(t.Marshal())), &out)
	if exitCode(err) == claudeAuthOwnLogin {
		return false, errOwnLogin
	}
	return strings.TrimSpace(out.String()) == "installed", err
}

// claudeRemove takes the login claudeInstall put there out again.
func claudeRemove(ctx context.Context, run claudeRun) error {
	err := run(ctx, []string{"remove"}, nil, io.Discard)
	if exitCode(err) == claudeAuthOwnLogin {
		return nil // never ours
	}
	return err
}

// claudeRefresh is the refresh trigger: run in the token's last minutes
// (claudeRefreshBefore), it makes the login machine's Claude Code renew
// its login, without inference (claudeRefreshArgs: claude doctor). One
// small part on purpose: replace it when Claude Code changes.
var claudeRefresh = func(ctx context.Context, run claudeRun) error {
	return run(ctx, []string{"refresh"}, nil, io.Discard)
}

// claudeRenew has the login machine (run) renew its login, then saves its
// token and sign-in end on the host. errNoLogin when it has none. A failed
// refresh is an error only when the token it leaves has expired.
func claudeRenew(ctx context.Context, run claudeRun) (claudeauth.Token, error) {
	if _, err := claudeRead(ctx, run); err != nil {
		return claudeauth.Token{}, err
	}
	rerr := claudeRefresh(ctx, run)
	t, err := claudeRead(ctx, run)
	if err != nil {
		return claudeauth.Token{}, err
	}
	path, err := claudeTokenFile()
	if err != nil {
		return claudeauth.Token{}, err
	}
	if err := claudeauth.Save(path, t); err != nil {
		return claudeauth.Token{}, err
	}
	if err := claudeSaveEnds(ctx, run); err != nil {
		return t, fmt.Errorf("reading the sign-in end: %w", err)
	}
	if rerr != nil && !t.Valid(time.Now(), 0) {
		return t, fmt.Errorf("claude %s in the login machine: %w", strings.Join(claudeRefreshArgs, " "), rerr)
	}
	return t, nil
}

// How often the login machine's bridge reads its token; within how much
// of its end it triggers a refresh (claude doctor renews it at 5 minutes
// or less), and at most how often.
var claudeSourceEvery, claudeRefreshBefore, claudeRefreshGap = time.Minute, 4 * time.Minute, time.Minute

// How often a machine's bridge looks for a new token or a changed setting;
// how often it puts the same token there again: Claude Code may write
// over it after a 401 (expiresAt 0, seen in anthropics/claude-code#76561),
// and it would stay so until the next token.
var claudePushEvery, claudeRecheckEvery = 10 * time.Second, time.Minute

// watchClaude runs the login machine's watchClaudeSource or a machine's
// watchClaudePush until ctx ends.
func watchClaude(ctx context.Context, b engine.Backend, p *project.Project, say func(string, ...any)) {
	run := claudeRunner(b, p)
	if isAuthMachine(p) {
		watchClaudeSource(ctx, p, run, say)
		return
	}
	watchClaudePush(ctx, run, p.VM(), func() (bool, error) { return projectAuthClaude(p) }, say)
}

// projectAuthClaude reads whether the setting auth has claude, live as
// notify.
func projectAuthClaude(p *project.Project) (bool, error) {
	path, err := p.SettingsFile()
	if err != nil {
		return false, err
	}
	s, err := settings.Load(path)
	if err != nil {
		return false, err
	}
	return s != nil && s.AuthClaude(), nil
}

// sayOnce logs a problem once, until it changes or goes.
type sayOnce struct {
	say  func(string, ...any)
	last string
}

func (o *sayOnce) err(what string, err error) {
	if err == nil {
		o.last = ""
		return
	}
	if msg := what + ": " + err.Error(); msg != o.last {
		o.say("auth claude: %s", msg)
		o.last = msg
	}
}

// watchClaudeSource keeps the host's token (claudeTokenFile) and sign-in
// end (claudeEndsFile) the login machine's, has it refresh in the token's
// last minutes, and takes them back when the login machine has none. It
// takes out temporary rules a crash left in p's rules (the login machine's)
// and updates Claude Code there once a day (claudeUpdateDue), never in the
// same round as a refresh trigger.
func watchClaudeSource(ctx context.Context, p *project.Project, run claudeRun, say func(string, ...any)) {
	path, err := claudeTokenFile()
	if err == nil {
		_, err = claudeEndsFile()
	}
	if err != nil {
		say("auth claude: no place for the token: %v", err)
		return
	}
	if n, err := claudeTempRulesRemove(p); err != nil {
		say("auth claude: taking out temporary rules: %v", err)
	} else if n > 0 {
		say("auth claude: took out %d temporary rules left from an install or update", n)
	}
	saved, _ := claudeauth.Load(path)
	endsRead := false // since the last new token
	started := time.Now()
	var triggered, updateTried time.Time
	o := &sayOnce{say: say}
	oe := &sayOnce{say: say}
	or := &sayOnce{say: say}
	ou := &sayOnce{say: say}
	for {
		next := claudeSourceEvery
		t, err := claudeRead(ctx, run)
		switch {
		case errors.Is(err, errNoLogin):
			o.err("reading the login", nil)
			if err := os.Remove(path); err == nil {
				say("auth claude: %v: token taken back from the machines", errNoLogin)
			}
			if ends, err := claudeEndsFile(); err == nil {
				os.Remove(ends)
			}
			saved, endsRead = claudeauth.Token{}, false
		case err != nil:
			o.err("reading the login", err)
		default:
			o.err("reading the login", nil)
			if !t.Same(saved) {
				if err := claudeauth.Save(path, t); err != nil {
					o.err("saving the token", err)
					break
				}
				say("auth claude: new %s", t)
				saved, endsRead = t, false
			}
			if !endsRead {
				err := claudeSaveEnds(ctx, run)
				oe.err("reading the sign-in end", err)
				endsRead = err == nil
			}
			if !t.Valid(time.Now(), claudeRefreshBefore) && time.Since(triggered) >= claudeRefreshGap {
				triggered = time.Now()
				say("auth claude: %s, near its end: triggering a refresh", t)
				or.err("refresh trigger", claudeRefresh(ctx, run))
				next = 0 // read what it left at once
			}
		}
		if next != 0 && time.Since(started) >= claudeUpdateDelay && time.Since(updateTried) >= claudeUpdateRetry && claudeUpdateDue(time.Now()) {
			updateTried = time.Now()
			line, err := claudeUpdateNow(ctx, p, run)
			ou.err("updating Claude Code", err)
			if err == nil {
				say("auth claude: Claude Code %s", line)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

// watchClaudePush puts the host's token into the machine while on() and
// takes it out when on() turns false or the login is gone. A machine with
// its own login is left alone. At its start, it takes out a stale one:
// with the setting off while a token is around, or on without a login. It
// notes what the machine vm has (claudeMark) for the status.
func watchClaudePush(ctx context.Context, run claudeRun, vm string, on func() (bool, error), say func(string, ...any)) {
	path, err := claudeTokenFile()
	if err != nil {
		say("auth claude: no place for the token: %v", err)
		return
	}
	var pushed claudeauth.Token // zero: none of ours known in the machine
	var checked time.Time       // when pushed was last put there
	own := false                // the machine has a login of its own (for pushed)
	first := true
	o := &sayOnce{say: say}
	for {
		want, serr := on()
		t, terr := claudeauth.Load(path)
		gone := errors.Is(terr, fs.ErrNotExist)
		switch {
		case serr != nil:
			o.err("reading the setting", serr)
		case want && terr == nil && t.Valid(time.Now(), 0) && (!t.Same(pushed) || !own && time.Since(checked) >= claudeRecheckEvery):
			changed, err := claudeInstall(ctx, run, t)
			switch {
			case errors.Is(err, errOwnLogin):
				if !own {
					say("auth claude: %v", err)
					o.err("noting it", claudeMarkSave(vm, t, true))
				}
				pushed, own = t, true // not again until the next token
			case err != nil:
				o.err("handing on the login", err)
			default:
				o.err("handing on the login", nil)
				switch {
				case !t.Same(pushed):
					say("auth claude: %s handed on", t)
				case changed:
					say("auth claude: %s put back: the machine's copy had changed", t)
				}
				pushed, own, checked = t, false, time.Now()
				o.err("noting it", claudeMarkSave(vm, t, false))
			}
		case want && gone && (first || pushed.AccessToken != ""), !want && (pushed.AccessToken != "" || first && !gone):
			if err := claudeRemove(ctx, run); err != nil {
				o.err("taking the login out", err)
				break
			}
			o.err("taking the login out", nil)
			if pushed.AccessToken != "" {
				say("auth claude: taken out of the machine")
			}
			o.err("noting it", claudeMarkRemove(vm))
			pushed, own = claudeauth.Token{}, false
		}
		first = false
		select {
		case <-ctx.Done():
			return
		case <-time.After(claudePushEvery):
		}
	}
}

// startOut is where a machine's start says what happened: its ui.Task.
type startOut interface {
	Warn(f string, a ...any)
	Hint(f string, a ...any)
	Pause() (resume func())
}

// startClaudeAuth hands the login to p's machine before the session, so
// Claude Code starts with a valid token (one that starts with an invalid
// one exits). Problems are warnings: the machine works without it.
func startClaudeAuth(ctx context.Context, t *ui.Task, p *project.Project, s *settings.Settings, m *engine.Machine) {
	if !s.AuthClaude() || isAuthMachine(p) {
		return
	}
	tok, ok := claudeStartToken(ctx, t)
	if !ok {
		return
	}
	_, err := claudeInstall(ctx, claudeRunner(engine.BackendOf(m), p), tok)
	switch {
	case errors.Is(err, errOwnLogin):
		t.Warn("auth claude: %v (~/%s)", err, claudeauth.CredFile)
		claudeMarkSave(p.VM(), tok, true)
	case err != nil:
		t.Warn("auth claude: handing on the login: %v", err)
	default:
		claudeMarkSave(p.VM(), tok, false) // the status; its bridge notes it again
	}
}

// claudeStartWait bounds what a machine's start does in the login machine
// (start it, renew the login).
var claudeStartWait = 3 * time.Minute

// claudeStartToken is the token a machine's start hands on: the host's,
// renewed first in the login machine when it is within claudeRefreshBefore
// of its end or expired. It says when the sign-in ends soon (claudeEndsSay).
// ok is false when there is none to hand on (said).
func claudeStartToken(ctx context.Context, out startOut) (tok claudeauth.Token, ok bool) {
	path, err := claudeTokenFile()
	if err != nil {
		out.Warn("auth claude: %v", err)
		return tok, false
	}
	tok, err = claudeauth.Load(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		out.Warn("auth %s", cmp.Or(claudeLoginWarning(time.Now()), "claude: no shared login yet: vmchamp auth claude login"))
		return tok, false
	case err != nil:
		out.Warn("auth claude: %v", err)
		return tok, false
	}
	if !tok.Valid(time.Now(), claudeRefreshBefore) {
		if t, err := claudeStartRenew(ctx, out); err != nil {
			out.Warn("auth claude: renewing the login: %v", err)
		} else {
			tok = t
		}
	}
	claudeEndsSay(out, time.Now())
	if !tok.Valid(time.Now(), time.Minute) {
		out.Warn("auth = claude, but the login expired %s: vmchamp auth claude refresh", tok.Expires().Format("15:04"))
		return tok, false
	}
	return tok, true
}

// claudeStartRenew renews the login in the login machine, which it starts
// when it is stopped, in claudeStartWait.
func claudeStartRenew(ctx context.Context, out startOut) (claudeauth.Token, error) {
	ctx, cancel := context.WithTimeout(ctx, claudeStartWait)
	defer cancel()
	resume := out.Pause() // the login machine's start shows its own lines
	defer resume()
	run, err := claudeLoginRun(ctx)
	if err != nil {
		return claudeauth.Token{}, err
	}
	if run == nil {
		return claudeauth.Token{}, fmt.Errorf("no login machine %s: vmchamp auth claude login", authName)
	}
	t, err := claudeRenew(ctx, run)
	if errors.Is(err, errNoLogin) {
		return t, errNotLoggedIn
	}
	return t, err
}

// claudeLoginRun is the login machine's claudeRun, started first when it
// is stopped; nil when there is no login machine.
var claudeLoginRun = func(ctx context.Context) (claudeRun, error) {
	p := authProject()
	m, err := authMachine(ctx, p)
	if err != nil || m == nil {
		return nil, err
	}
	if m.State != "running" {
		if err := vmchampSelf(ctx, "start", "-m", authName, "--detach"); err != nil {
			return nil, err
		}
		if m, err = authMachine(ctx, p); err != nil {
			return nil, err
		}
		if m == nil {
			return nil, fmt.Errorf("the login machine %s is not there after its start", authName)
		}
	}
	return claudeRunner(engine.BackendOf(m), p), nil
}

// claudeEndsSoon: within this of the sign-in's end, a machine's start
// says so.
const claudeEndsSoon = 3 * 24 * time.Hour

// claudeEndsSay says at a machine's start when the sign-in ends within
// claudeEndsSoon (a hint) or has ended (a warning): only a new login on the
// host renews it; a /login in a machine makes a login of its own.
func claudeEndsSay(out startOut, now time.Time) {
	path, err := claudeEndsFile()
	if err != nil {
		return
	}
	ends, err := claudeauth.LoadEnds(path)
	if err != nil {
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
// with the host's sign-in end if known.
func claudeSummary(t claudeauth.Token) string {
	s := "token until " + t.Expires().Format("15:04")
	if path, err := claudeEndsFile(); err == nil {
		if ends, err := claudeauth.LoadEnds(path); err == nil {
			s += " · sign-in ends " + whenLong(ends)
		}
	}
	return s
}

// authComplete completes vmchamp auth's words: claude, add, rm, then
// claude's commands, or the tools the project lacks (add) or has (rm); -m
// as features add's.
func authComplete(ctx context.Context, w io.Writer, words []string) {
	words, machine, done := machineComplete(ctx, w, words)
	if done {
		return
	}
	cur, prev := words[len(words)-1], words[:len(words)-1]
	var pos []string
	for _, a := range prev {
		if !strings.HasPrefix(a, "-") {
			pos = append(pos, a)
		}
	}
	var cs []cand
	switch {
	case strings.HasPrefix(cur, "-"):
		if len(pos) > 0 && (pos[0] == "add" || pos[0] == "rm") {
			cs = append(cs, machineOptCand)
		}
		cs = append(cs, cand{"--help", "show help"})
	case len(pos) == 0:
		for _, c := range authCommands {
			cs = append(cs, cand{c, authSubDescs[c]})
		}
	case len(pos) == 1 && pos[0] == "claude":
		for _, c := range claudeCommands {
			cs = append(cs, cand{c, claudeSubDescs[c]})
		}
	case pos[0] == "add" || pos[0] == "rm":
		cs = authToolCands(completeProject(ctx, machine), pos[0] == "add", pos[1:])
	}
	writeCands(w, cs, cur)
}

// authToolDescs say what each tool of settings.AuthTools hands on.
var authToolDescs = map[string]string{"claude": "Claude Code gets the login of vmchamp auth claude"}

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

func authFlags() (*flag.FlagSet, *string) {
	fl := newFlags("auth")
	return fl, machineFlag(fl)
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
	changed, err := changeAuth(w, p, s, add, tools)
	if err != nil || !changed {
		return err
	}
	if err := saveSettings(p, s); err != nil {
		return err
	}
	if add && s.AuthClaude() {
		claudeAddHints(w, p, s)
	}
	return nil
}

// changeAuth adds tools to s's setting auth (add) or removes them,
// reporting on w; s is nil without settings. An unknown tool is an error;
// one already there, or not there to remove, is only reported.
func changeAuth(w io.Writer, p *project.Project, s *settings.Settings, add bool, tools []string) (changed bool, err error) {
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
	if add {
		fmt.Fprintf(w, "%s  auth: %s added %s its bridge hands the login on within seconds (no restart)\n", ui.Bold(p.Name), strings.Join(done, ", "), ui.Dim("·"))
	} else {
		fmt.Fprintf(w, "%s  auth: %s removed %s its bridge takes the login out within seconds\n", ui.Bold(p.Name), strings.Join(done, ", "), ui.Dim("·"))
	}
	return true, nil
}

// claudeAddHints are the hints after auth add claude: the rule Claude Code
// needs in network mode filtered (never added here), and the login when
// the host has none yet.
func claudeAddHints(w io.Writer, p *project.Project, s *settings.Settings) {
	if s.Network == engine.NetFiltered && !hasClaudeRule(p) {
		ui.Hint(w, "Claude Code in it reaches Anthropic only with a rule (network filtered): %s",
			ui.Cyan("vmchamp filter add"+machineOpt(p.Name)+" "+claudeRule))
	}
	if warn := claudeLoginWarning(time.Now()); warn != "" {
		ui.Warn(w, "%s", warn)
	}
}

// hasClaudeRule tells whether p's rules allow the group @claude-code.
func hasClaudeRule(p *project.Project) bool {
	_, b, err := readRulesFile(p)
	if err != nil || b == nil {
		return false
	}
	rs, _ := egress.Parse(b, ruleSources(p))
	return slices.ContainsFunc(rs.List(), func(r egress.Rule) bool { return r.Allow && r.Target == "@claude-code" })
}

// authCmd is vmchamp auth [claude login|refresh|logout].
func authCmd(ctx context.Context, args []string) error {
	fl, machine := authFlags()
	pos := parseInterspersed(fl, args)
	if len(pos) > 0 && (pos[0] == "add" || pos[0] == "rm") {
		if len(pos) < 2 {
			commandError(fl.Name(), "which tool? As in: vmchamp auth %s claude", pos[0])
		}
		return authChange(ctx, os.Stdout, pos[0] == "add", *machine, pos[1:])
	}
	if *machine != "" {
		commandError(fl.Name(), "-m is add's and rm's: vmchamp auth add -m NAME claude")
	}
	switch {
	case len(pos) == 0:
		return authStatus(ctx, os.Stdout, authProject(), time.Now())
	case pos[0] != "claude":
		commandError(fl.Name(), "unknown %q: one of %s", pos[0], strings.Join(authCommands, ", "))
	case len(pos) != 2 || !slices.Contains(claudeCommands, pos[1]):
		commandError(fl.Name()+" claude", "want one of %s", strings.Join(claudeCommands, ", "))
	}
	p := authProject()
	switch pos[1] {
	case "status":
		return claudeStatus(ctx, os.Stdout, p, time.Now())
	case "login":
		return claudeLogin(ctx, p)
	case "refresh":
		return claudeRefreshCmd(ctx)
	}
	return claudeLogout(ctx, p)
}

// authMachine is the login machine and its backend; nil if there is none.
func authMachine(ctx context.Context, p *project.Project) (*engine.Machine, error) {
	return findVM(ctx, p, savedBackend(p), io.Discard)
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

// authMachineArgs make the login machine: a container when an engine is
// there, else a vm; network filtered, which the @claude-code rule opens;
// mise, which installs and updates Claude Code (claudeauth setup, update).
func authMachineArgs(engineHere bool) []string {
	backend := engine.BackendVM
	if engineHere {
		backend = engine.BackendContainer
	}
	return []string{"scratch", "-m", authName, "--detach", "--yes", "backend=" + backend, "network=filtered", "features=mise"}
}

// claudeRule allows what Claude Code needs (egress group @claude-code).
const claudeRule = "allow name/https @claude-code:@https"

// claudeEnsureRule adds claudeRule to the login machine's rules unless it
// is there: also after a first login that stopped half way.
func claudeEnsureRule(p *project.Project) error {
	_, b, err := readRulesFile(p)
	if err != nil {
		return err
	}
	if b != nil {
		rs, _ := egress.Parse(b, ruleSources(p))
		if r, err := rs.ParseLine(claudeRule); err == nil && slices.ContainsFunc(rs.List(), func(o egress.Rule) bool { return o.Text == r.Text }) {
			return nil
		}
	}
	return rulesAdd(p, os.Stderr, claudeRule, "", 0, false)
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
	defer func() {
		if _, rerr := claudeTempRulesRemove(p); rerr != nil && err == nil {
			err = fmt.Errorf("taking out the temporary rules: %w", rerr)
		}
	}()
	for _, r := range claudeTempRules {
		if hasRule(p, r) {
			continue // the user's: stays, as it is
		}
		if err := rulesAdd(p, io.Discard, r, claudeTempNote, 0, false); err != nil {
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

// claudeTempRulesRemove takes the rules with the note claudeTempNote out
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
		if _, note, ok := strings.Cut(lines[r.Line-1], "#"); ok && strings.TrimSpace(note) == claudeTempNote {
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
func claudeUpdatedFile() (string, error) { return authFile("claude-updated") }

// How often the login machine's bridge updates Claude Code; how long after
// its start it does the first one (not into a first install of vmchamp
// auth claude login, which runs then), and how soon after a failed one it
// tries again.
var claudeUpdateEvery, claudeUpdateDelay, claudeUpdateRetry = 24 * time.Hour, 5 * time.Minute, time.Hour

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
	return strings.TrimSpace(out.String()), nil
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

func claudeLogin(ctx context.Context, p *project.Project) error {
	fmt.Fprintln(os.Stderr, ui.Dim(authNote))
	m, err := authMachine(ctx, p)
	if err != nil {
		return err
	}
	switch {
	case m == nil:
		path, err := p.SettingsFile()
		if err != nil {
			return err
		}
		if _, err := os.Stat(path); err == nil {
			// Settings, no machine (removed, or the first try stopped): start makes it.
			if err := vmchampSelf(ctx, "start", "-m", authName, "--detach"); err != nil {
				return err
			}
			break
		}
		fmt.Fprintf(os.Stderr, "first time: making the login machine %s (an image build the first time: a few minutes)\n", authName)
		if err := vmchampSelf(ctx, authMachineArgs(engine.HasEngine())...); err != nil {
			return err
		}
	case m.State != "running":
		if err := vmchampSelf(ctx, "start", "-m", authName, "--detach"); err != nil {
			return err
		}
	}
	if err := claudeEnsureRule(p); err != nil {
		return fmt.Errorf("the login machine's rule %s: %w", claudeRule, err)
	}
	if m, err = authMachine(ctx, p); err != nil {
		return err
	}
	if m == nil {
		return fmt.Errorf("the login machine %s is not there after its start", authName)
	}
	b := engine.BackendOf(m)
	run := claudeRunner(b, p)
	if err := claudeWithTempRules(p, func() error { return run(ctx, []string{"setup"}, nil, os.Stderr) }); err != nil {
		return fmt.Errorf("installing Claude Code in the login machine: %w", err)
	}
	t, err := claudeRead(ctx, run)
	if errors.Is(err, errNoLogin) {
		if !ui.Interactive() {
			return errors.New("no terminal for the browser login: run vmchamp auth claude login in a terminal")
		}
		home, herr := os.UserHomeDir()
		if herr != nil {
			return herr
		}
		ssh, herr := exec.LookPath("ssh")
		if herr != nil {
			return herr
		}
		fmt.Fprintln(os.Stderr, "Log in with your browser: open the URL Claude Code shows, then paste the code here.")
		cmd := exec.CommandContext(ctx, ssh, "-F", sshConfigPath(home, p.Name), "-t", thisSetup().Alias(p.Name), claudeLoginCommand)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("claude auth login in the login machine: %w", err)
		}
		t, err = claudeRead(ctx, run)
	}
	if err != nil {
		return fmt.Errorf("reading the login: %w", err)
	}
	path, err := claudeTokenFile()
	if err != nil {
		return err
	}
	if err := claudeauth.Save(path, t); err != nil {
		return err
	}
	if err := claudeSaveEnds(ctx, run); err != nil {
		ui.Warn(os.Stderr, "auth claude: reading the sign-in end: %v", err)
	}
	fmt.Printf("%s  logged in · %s · the login machine refreshes it while it runs\n", ui.Bold(authName), claudeSummary(t))
	fmt.Println(ui.Dim(claudeGetsIt))
	return nil
}

// claudeRefreshCmd is vmchamp auth claude refresh: the login machine
// (started if stopped) renews its login, the host reads it.
func claudeRefreshCmd(ctx context.Context) error {
	run, err := claudeLoginRun(ctx)
	if err != nil {
		return err
	}
	if run == nil {
		return errNotLoggedIn
	}
	t, err := claudeRenew(ctx, run)
	if errors.Is(err, errNoLogin) {
		return errNotLoggedIn
	}
	if err != nil {
		return err
	}
	fmt.Printf("%s  %s\n", ui.Bold(authName), claudeSummary(t))
	return nil
}

// authStatus is vmchamp auth: each tool's status, today claude's.
func authStatus(ctx context.Context, w io.Writer, p *project.Project, now time.Time) error {
	return claudeStatus(ctx, w, p, now)
}

// claudeStatus is vmchamp auth claude status: the login machine, until
// when its token holds, when its sign-in ends, and the machines with
// auth = claude (claudeMachinesStatus).
func claudeStatus(ctx context.Context, w io.Writer, p *project.Project, now time.Time) error {
	m, err := authMachine(ctx, p)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "%s  %s\n", ui.Bold("claude"), ui.Dim(authSubDescs["claude"]))
	state := "not made: vmchamp auth claude login"
	if m != nil {
		state = m.State + " (" + engine.BackendOf(m).Name() + ")"
	}
	fmt.Fprintf(w, "  login machine  %s, %s\n", authName, state)
	if m != nil && m.State == "running" {
		if line := claudeVersionLine(ctx, claudeRunner(engine.BackendOf(m), p), now); line != "" {
			fmt.Fprintf(w, "  Claude Code    %s\n", line)
		}
	}
	path, err := claudeTokenFile()
	if err != nil {
		return err
	}
	t, err := claudeauth.Load(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		t = claudeauth.Token{}
		fmt.Fprintln(w, "  token          none")
	case err != nil:
		return err
	default:
		when := "valid until"
		if !t.Valid(now, 0) {
			when = "expired"
		}
		var got string
		if fi, err := os.Stat(path); err == nil {
			got = ", got " + fi.ModTime().Format("15:04")
		}
		fmt.Fprintf(w, "  token          %s %s (%s)%s\n", when, t.Expires().Format("Mon 15:04"), ui.Dur(t.Expires().Sub(now).Abs()), got)
		endsPath, err := claudeEndsFile()
		if err != nil {
			return err
		}
		ends, err := claudeauth.LoadEnds(endsPath)
		switch {
		case err != nil:
			fmt.Fprintln(w, "  sign-in ends   not known")
		case !ends.After(now):
			fmt.Fprintf(w, "  sign-in ended  %s (%s): vmchamp auth claude login\n", whenLong(ends), relTime(ends, now))
		default:
			fmt.Fprintf(w, "  sign-in ends   %s (%s)\n", whenLong(ends), relTime(ends, now))
		}
	}
	return claudeMachinesStatus(ctx, w, t, now)
}

// claudeVersionWait bounds the overview's look at Claude Code's version:
// it leaves the line out rather than be slow.
var claudeVersionWait = time.Second

// claudeVersionLine is "2.1.346 · updated Sun 12:00 (3 h ago)": the login
// machine's Claude Code (guest claudeauth version) and its last update
// (claudeUpdatedFile); "" when the version takes longer than
// claudeVersionWait or fails.
func claudeVersionLine(ctx context.Context, run claudeRun, now time.Time) string {
	ctx, cancel := context.WithTimeout(ctx, claudeVersionWait)
	defer cancel()
	out := engine.HeadBuffer{Max: 64}
	if err := run(ctx, []string{"version"}, nil, &out); err != nil {
		return ""
	}
	v := strings.TrimSpace(out.String())
	if v == "" || !versionWord(v) {
		return ""
	}
	if path, err := claudeUpdatedFile(); err == nil {
		if last, ok := claudeLastUpdate(path); ok {
			v += " · updated " + last.Format("Mon 15:04") + " (" + relTime(last, now) + ")"
		}
	}
	return v
}

// claudeRevokeURL is where claude.ai lists Claude Code's logins to revoke.
const claudeRevokeURL = "https://claude.ai/settings/claude-code"

func claudeLogout(ctx context.Context, p *project.Project) error {
	m, err := authMachine(ctx, p)
	if err != nil {
		return err
	}
	if m != nil && m.State != "running" {
		// Claude Code's logout revokes the login at Anthropic: only in it.
		if err := vmchampSelf(ctx, "start", "-m", authName, "--detach"); err != nil {
			return err
		}
		if m, err = authMachine(ctx, p); err != nil {
			return err
		}
	}
	if m != nil && m.State == "running" {
		script := `PATH="$(getent passwd "$(id -un)" | cut -d: -f6)/.local/bin:$PATH" HOME="$(getent passwd "$(id -un)" | cut -d: -f6)" exec claude auth logout`
		if err := engine.BackendOf(m).Exec(ctx, io.Discard, p.VM(), engine.ExecOptions{User: p.User, Command: []string{"sh", "-c", script}, Stdout: os.Stderr, Stderr: os.Stderr}); err != nil {
			return fmt.Errorf("claude auth logout in the login machine: %w", err)
		}
	}
	for _, f := range []func() (string, error){claudeTokenFile, claudeEndsFile} {
		path, err := f()
		if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	fmt.Println("logged out · the machines' bridges take the login out of them")
	fmt.Println(ui.Dim("unless Claude Code said the login is revoked, or a token got out: revoke it at " + claudeRevokeURL))
	if m != nil {
		fmt.Println(ui.Dim("the login machine stays: vmchamp rm -m " + authName))
	}
	return nil
}
