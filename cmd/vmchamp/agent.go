package main

// vmchamp agent login|status|logout: one Claude Code login for the user's
// machines (experimental, package agentlogin, guide/agent.md).
//
// The login machine is the scratch machine agent-login (network filtered,
// @claude-code only). Claude Code in it is the only one that logs in and
// refreshes. Its bridge reads its token without the refresh token
// (watchAgentSource) into the host's AgentLoginDir; the bridge of each
// machine with agent_login = yes puts it into the machine's
// ~/.claude/.credentials.json (watchAgentPush), start once before the
// session (startAgentLogin). vmchamp never talks to Anthropic itself.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/agentlogin"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// agentLoginName is the login machine, a scratch machine.
const agentLoginName = "agent-login"

// agentNote is what the user reads before they use it (help, guide, login).
const agentNote = "Experimental. Not supported by Anthropic; may break with a Claude Code update. " +
	"I'm no lawyer, but as I read Anthropic's terms this is OK: your own login, your own machines, the unmodified Claude Code."

var agentCommands = []string{"login", "status", "logout"}

var agentSubDescs = map[string]string{
	"login":  "start the login machine and log Claude Code in there",
	"status": "show the login machine and until when its login holds",
	"logout": "log Claude Code out there; machines lose the login",
}

func agentLoginProject() *project.Project { return project.Scratch(agentLoginName) }

// isAgentLogin tells whether p is the login machine (a project dir of that
// name is not).
func isAgentLogin(p *project.Project) bool { return p.Dir == "" && p.Name == agentLoginName }

// agentTokenFile is the host's copy of the login's token (access token
// only), 0600 in a 0700 dir.
var agentTokenFile = func() (string, error) {
	dir, err := engine.AgentLoginDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "token"), nil
}

// The guest tool's exit codes (agenttoken.go).
const agentExitOwnLogin, agentExitNoLogin = agentTokenOwnLogin, agentTokenNoLogin

// agentRun runs `vmchamp internal guest agenttoken args...` in a machine
// as its user, with in as stdin and its stdout to out.
type agentRun func(ctx context.Context, args []string, in io.Reader, out io.Writer) error

// agentTimeout bounds one agentRun.
var agentTimeout = 30 * time.Second

func agentRunner(b engine.Backend, p *project.Project) agentRun {
	return func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
		ctx, cancel := context.WithTimeout(ctx, agentTimeout)
		defer cancel()
		errOut := engine.HeadBuffer{Max: 4 << 10} // the machine's: may not end
		argv := append([]string{plan.GuestBin, "internal", "guest", "agenttoken"}, args...)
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

// agentRead reads the login machine's token (without its refresh token).
func agentRead(ctx context.Context, run agentRun) (agentlogin.Token, error) {
	out := engine.HeadBuffer{Max: agentlogin.MaxFile}
	if err := run(ctx, []string{"read"}, nil, &out); err != nil {
		if exitCode(err) == agentExitNoLogin {
			return agentlogin.Token{}, errNoLogin
		}
		return agentlogin.Token{}, err
	}
	return agentlogin.ParseForward([]byte(out.String()))
}

// errOwnLogin: the machine has a Claude login of its own; left alone.
var errOwnLogin = errors.New("Claude Code in it has a login of its own: left alone")

// agentInstall puts t into the machine run reaches.
// changed is false when the machine had it already.
func agentInstall(ctx context.Context, run agentRun, t agentlogin.Token) (changed bool, err error) {
	out := engine.HeadBuffer{Max: 64}
	err = run(ctx, []string{"install"}, strings.NewReader(string(t.Marshal())), &out)
	if exitCode(err) == agentExitOwnLogin {
		return false, errOwnLogin
	}
	return strings.TrimSpace(out.String()) == "installed", err
}

// agentRemove takes the login agentInstall put there out again.
func agentRemove(ctx context.Context, run agentRun) error {
	err := run(ctx, []string{"remove"}, nil, io.Discard)
	if exitCode(err) == agentExitOwnLogin {
		return nil // never ours
	}
	return err
}

// agentRefresh is the refresh trigger: run when the login's token is near
// its end, it makes the login machine's Claude Code refresh, without
// inference (agentRefreshArgs). One small part on purpose: whether an idle
// Claude Code refreshes by itself is not known yet; replace this when it
// is.
var agentRefresh = func(ctx context.Context, run agentRun) error {
	return run(ctx, []string{"refresh"}, nil, io.Discard)
}

// How often the login machine's bridge reads its token; how near its end
// it triggers a refresh, and at most how often.
var agentSourceEvery, agentRefreshBefore, agentRefreshGap = time.Minute, 10 * time.Minute, 5 * time.Minute

// How often a machine's bridge looks for a new token or a changed setting;
// how often it puts the same token there again: Claude Code may write
// over it after a 401 (expiresAt 0, seen in anthropics/claude-code#76561),
// and it would stay so until the next token.
var agentPushEvery, agentRecheckEvery = 10 * time.Second, time.Minute

// watchAgent runs the login machine's watchAgentSource or a machine's
// watchAgentPush until ctx ends.
func watchAgent(ctx context.Context, b engine.Backend, p *project.Project, say func(string, ...any)) {
	run := agentRunner(b, p)
	if isAgentLogin(p) {
		watchAgentSource(ctx, run, say)
		return
	}
	watchAgentPush(ctx, run, func() (bool, error) { return projectAgentLogin(p) }, say)
}

// projectAgentLogin reads the setting agent_login, live as notify.
func projectAgentLogin(p *project.Project) (bool, error) {
	path, err := p.SettingsFile()
	if err != nil {
		return false, err
	}
	s, err := settings.Load(path)
	if err != nil {
		return false, err
	}
	return s != nil && s.AgentLogin, nil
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
		o.say("agent login: %s", msg)
		o.last = msg
	}
}

// watchAgentSource keeps the host's token (agentTokenFile) the login
// machine's, and takes it back when the login machine has none.
func watchAgentSource(ctx context.Context, run agentRun, say func(string, ...any)) {
	path, err := agentTokenFile()
	if err != nil {
		say("agent login: no place for the token: %v", err)
		return
	}
	saved, _ := agentlogin.Load(path)
	var triggered time.Time
	o := &sayOnce{say: say}
	for {
		t, err := agentRead(ctx, run)
		switch {
		case errors.Is(err, errNoLogin):
			o.err("reading the login", nil)
			if err := os.Remove(path); err == nil {
				say("agent login: %v: token taken back from the machines", errNoLogin)
			}
			saved = agentlogin.Token{}
		case err != nil:
			o.err("reading the login", err)
		default:
			o.err("reading the login", nil)
			if !t.Same(saved) {
				if err := agentlogin.Save(path, t); err != nil {
					o.err("saving the token", err)
					break
				}
				say("agent login: new %s", t)
				saved = t
			}
			if time.Until(t.Expires()) < agentRefreshBefore && time.Since(triggered) > agentRefreshGap {
				triggered = time.Now()
				say("agent login: %s, near its end: triggering a refresh", t)
				o.err("refresh trigger", agentRefresh(ctx, run))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(agentSourceEvery):
		}
	}
}

// watchAgentPush puts the host's token into the machine while on() and
// takes it out when on() turns false or the login is gone. A machine with
// its own login is left alone. At its start, it takes out a stale one:
// with the setting off while a token is around, or on without a login.
func watchAgentPush(ctx context.Context, run agentRun, on func() (bool, error), say func(string, ...any)) {
	path, err := agentTokenFile()
	if err != nil {
		say("agent login: no place for the token: %v", err)
		return
	}
	var pushed agentlogin.Token // zero: none of ours known in the machine
	var checked time.Time       // when pushed was last put there
	own := false                // the machine has a login of its own (for pushed)
	first := true
	o := &sayOnce{say: say}
	for {
		want, serr := on()
		t, terr := agentlogin.Load(path)
		gone := errors.Is(terr, fs.ErrNotExist)
		switch {
		case serr != nil:
			o.err("reading the setting", serr)
		case want && terr == nil && t.Valid(time.Now(), 0) && (!t.Same(pushed) || !own && time.Since(checked) >= agentRecheckEvery):
			changed, err := agentInstall(ctx, run, t)
			switch {
			case errors.Is(err, errOwnLogin):
				if !own {
					say("agent login: %v", err)
				}
				pushed, own = t, true // not again until the next token
			case err != nil:
				o.err("handing on the login", err)
			default:
				o.err("handing on the login", nil)
				switch {
				case !t.Same(pushed):
					say("agent login: %s handed on", t)
				case changed:
					say("agent login: %s put back: the machine's copy had changed", t)
				}
				pushed, own, checked = t, false, time.Now()
			}
		case want && gone && (first || pushed.AccessToken != ""), !want && (pushed.AccessToken != "" || first && !gone):
			if err := agentRemove(ctx, run); err != nil {
				o.err("taking the login out", err)
				break
			}
			o.err("taking the login out", nil)
			if pushed.AccessToken != "" {
				say("agent login: taken out of the machine")
			}
			pushed, own = agentlogin.Token{}, false
		}
		first = false
		select {
		case <-ctx.Done():
			return
		case <-time.After(agentPushEvery):
		}
	}
}

// startAgentLogin hands the login to p's machine before the session, so
// Claude Code starts with a valid token (one that starts with an invalid
// one exits). Problems are warnings: the machine works without it.
func startAgentLogin(ctx context.Context, t *ui.Task, p *project.Project, s *settings.Settings, m *engine.Machine) {
	if !s.AgentLogin || isAgentLogin(p) {
		return
	}
	path, err := agentTokenFile()
	if err != nil {
		t.Warn("agent login: %v", err)
		return
	}
	tok, err := agentlogin.Load(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		t.Warn("agent_login = yes, but there is no login to hand on: vmchamp agent login")
		return
	case err != nil:
		t.Warn("agent login: %v", err)
		return
	case !tok.Valid(time.Now(), time.Minute):
		t.Warn("agent_login = yes, but the login expired %s: is the login machine running? vmchamp agent status", tok.Expires().Format("15:04"))
		return
	}
	_, err = agentInstall(ctx, agentRunner(engine.BackendOf(m), p), tok)
	switch {
	case errors.Is(err, errOwnLogin):
		t.Warn("agent login: %v (~/%s)", err, agentlogin.CredFile)
	case err != nil:
		t.Warn("agent login: handing on the login: %v", err)
	}
}

// agentCmd is vmchamp agent login|status|logout.
func agentCmd(ctx context.Context, args []string) error {
	fl := newFlags("agent")
	pos := parseInterspersed(fl, args)
	if len(pos) != 1 || !slices.Contains(agentCommands, pos[0]) {
		commandError(fl.Name(), "want one of login, status, logout")
	}
	p := agentLoginProject()
	switch pos[0] {
	case "login":
		return agentLogin(ctx, p)
	case "logout":
		return agentLogout(ctx, p)
	}
	return agentStatus(ctx, os.Stdout, p)
}

// agentMachine is the login machine and its backend; nil if there is none.
func agentMachine(ctx context.Context, p *project.Project) (*engine.Machine, error) {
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

// agentLoginArgs make the login machine: a container when an engine is
// there, else a vm; network filtered, which the @claude-code rule opens.
func agentLoginArgs(engineHere bool) []string {
	backend := engine.BackendVM
	if engineHere {
		backend = engine.BackendContainer
	}
	return []string{"scratch", "-m", agentLoginName, "--detach", "--yes", "backend=" + backend, "network=filtered"}
}

// agentRule allows what Claude Code needs (egress group @claude-code).
const agentRule = "allow name/https @claude-code:@https"

// agentEnsureRule adds agentRule to the login machine's rules unless it is
// there: also after a first agent login that stopped half way.
func agentEnsureRule(p *project.Project) error {
	_, b, err := readRulesFile(p)
	if err != nil {
		return err
	}
	if b != nil {
		rs, _ := egress.Parse(b, ruleSources(p))
		if r, err := rs.ParseLine(agentRule); err == nil && slices.ContainsFunc(rs.List(), func(o egress.Rule) bool { return o.Text == r.Text }) {
			return nil
		}
	}
	return rulesAdd(p, os.Stderr, agentRule, "", 0, false)
}

// agentInstallScript installs Claude Code with Anthropic's installer
// unless it is there; as the machine's user (HOME from passwd: runuser
// keeps root's).
const agentInstallScript = `set -e
home=$(getent passwd "$(id -un)" | cut -d: -f6)
export HOME="$home" PATH="$home/.local/bin:$PATH"
cd "$home"
command -v claude >/dev/null 2>&1 && exit 0
echo "installing Claude Code (https://claude.ai/install.sh)"
script=$(curl -fsSL https://claude.ai/install.sh)
printf '%s\n' "$script" | bash`

// agentLoginCommand is the browser login, over ssh with a terminal.
const agentLoginCommand = `PATH="$HOME/.local/bin:$PATH" exec claude auth login --claudeai`

func agentLogin(ctx context.Context, p *project.Project) error {
	fmt.Fprintln(os.Stderr, ui.Dim(agentNote))
	m, err := agentMachine(ctx, p)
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
			if err := vmchampSelf(ctx, "start", "-m", agentLoginName, "--detach"); err != nil {
				return err
			}
			break
		}
		if err := vmchampSelf(ctx, agentLoginArgs(engine.HasEngine())...); err != nil {
			return err
		}
	case m.State != "running":
		if err := vmchampSelf(ctx, "start", "-m", agentLoginName, "--detach"); err != nil {
			return err
		}
	}
	if err := agentEnsureRule(p); err != nil {
		return fmt.Errorf("the login machine's rule %s: %w", agentRule, err)
	}
	if m, err = agentMachine(ctx, p); err != nil {
		return err
	}
	if m == nil {
		return fmt.Errorf("the login machine %s is not there after its start", agentLoginName)
	}
	b := engine.BackendOf(m)
	if err := b.Exec(ctx, io.Discard, p.VM(), engine.ExecOptions{User: p.User, Command: []string{"sh", "-c", agentInstallScript}, Stdout: os.Stderr, Stderr: os.Stderr}); err != nil {
		return fmt.Errorf("installing Claude Code in the login machine: %w", err)
	}
	run := agentRunner(b, p)
	t, err := agentRead(ctx, run)
	if errors.Is(err, errNoLogin) {
		if !ui.Interactive() {
			return errors.New("no terminal for the browser login: run vmchamp agent login in a terminal")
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
		cmd := exec.CommandContext(ctx, ssh, "-F", sshConfigPath(home, p.Name), "-t", thisSetup().Alias(p.Name), agentLoginCommand)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("claude auth login in the login machine: %w", err)
		}
		t, err = agentRead(ctx, run)
	}
	if err != nil {
		return fmt.Errorf("reading the login: %w", err)
	}
	path, err := agentTokenFile()
	if err != nil {
		return err
	}
	if err := agentlogin.Save(path, t); err != nil {
		return err
	}
	fmt.Printf("%s  logged in · token until %s · the login machine refreshes it while it runs\n", ui.Bold(agentLoginName), t.Expires().Format("15:04"))
	fmt.Println(ui.Dim("a machine gets it with: vmchamp setup -m NAME agent_login=yes"))
	return nil
}

func agentStatus(ctx context.Context, w io.Writer, p *project.Project) error {
	m, err := agentMachine(ctx, p)
	if err != nil {
		return err
	}
	state := "not made: vmchamp agent login"
	if m != nil {
		state = m.State + " (" + engine.BackendOf(m).Name() + ")"
	}
	fmt.Fprintf(w, "login machine  %s, %s\n", agentLoginName, state)
	path, err := agentTokenFile()
	if err != nil {
		return err
	}
	t, err := agentlogin.Load(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		fmt.Fprintln(w, "login          none")
	case err != nil:
		return err
	default:
		when := "valid until"
		if !t.Valid(time.Now(), 0) {
			when = "expired"
		}
		var got string
		if fi, err := os.Stat(path); err == nil {
			got = ", got " + fi.ModTime().Format("15:04")
		}
		fmt.Fprintf(w, "login          %s %s (%s)%s\n", when, t.Expires().Format("Mon 15:04"), ui.Dur(time.Until(t.Expires()).Abs()), got)
	}
	fmt.Fprintln(w, ui.Dim("a machine gets it with: vmchamp setup -m NAME agent_login=yes"))
	return nil
}

// agentRevokeURL is where claude.ai lists Claude Code's logins to revoke.
const agentRevokeURL = "https://claude.ai/settings/claude-code"

func agentLogout(ctx context.Context, p *project.Project) error {
	m, err := agentMachine(ctx, p)
	if err != nil {
		return err
	}
	if m != nil && m.State != "running" {
		// Claude Code's logout revokes the login at Anthropic: only in it.
		if err := vmchampSelf(ctx, "start", "-m", agentLoginName, "--detach"); err != nil {
			return err
		}
		if m, err = agentMachine(ctx, p); err != nil {
			return err
		}
	}
	if m != nil && m.State == "running" {
		script := `PATH="$(getent passwd "$(id -un)" | cut -d: -f6)/.local/bin:$PATH" HOME="$(getent passwd "$(id -un)" | cut -d: -f6)" exec claude auth logout`
		if err := engine.BackendOf(m).Exec(ctx, io.Discard, p.VM(), engine.ExecOptions{User: p.User, Command: []string{"sh", "-c", script}, Stdout: os.Stderr, Stderr: os.Stderr}); err != nil {
			return fmt.Errorf("claude auth logout in the login machine: %w", err)
		}
	}
	path, err := agentTokenFile()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	fmt.Println("logged out · the machines' bridges take the login out of them")
	fmt.Println(ui.Dim("unless Claude Code said the login is revoked, or a token got out: revoke it at " + agentRevokeURL))
	if m != nil {
		fmt.Println(ui.Dim("the login machine stays: vmchamp rm -m " + agentLoginName))
	}
	return nil
}
