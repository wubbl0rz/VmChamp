package main

// vmchamp auth codex status|login|refresh|logout: one login of OpenAI's
// Codex CLI for the user's machines (experimental, package codexauth,
// guide/auth.md), built as vmchamp auth claude is (auth.go) and on the
// same login machine, auth.
//
// Codex in the login machine is the only one that logs in, refreshes and
// logs out, and it alone keeps the login (with its refresh token): in
// ~/.codex/auth.json of its home, a dir on the host. vmchamp reads the
// access token from there (codexHostLogin: never the refresh token, the
// file read as a hostile one) and has vmchamp in each machine with auth =
// codex write Codex's login file in the mode chatgptAuthTokens with an
// empty refresh token (codexInstall). A token is on the host only where
// Codex put it, and in this process' memory for a hand-over. vmchamp never
// talks to OpenAI itself.
//
// The access token holds for 10 days and Codex renews it at any time,
// without a model request (guest codexauth refresh). It is renewed about
// once a day, when the login machine is up anyway (codexRide, from
// loginDone and the status commands), or by a start of its own for a
// running machine with auth = codex (authcodexrenew.go).
//
// The host notes only what the login machine's file cannot tell, without
// a secret (codexNotes): per machine what it has, a login that Codex
// there called ended, a renewal that fails, Codex's version and its last
// update.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/codexauth"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// codexNote is what the user reads before they use it (help, guide,
// login): authNote's words, for OpenAI.
const codexNote = "Experimental. May break with a Codex update. " +
	"I'm no lawyer: vmchamp hands your own login to your own machines, and only the unmodified Codex uses it. " +
	"OpenAI has not explicitly said whether this is allowed or not. Use at your own risk."

// codexEndsAll is the one thing to know of a logout.
const codexEndsAll = "A logout or revoke anywhere ends the login in all machines."

var codexCommands = claudeCommands

var codexSubDescs = map[string]string{
	"status":  "show the login, its token and the machines that get it",
	"login":   "log Codex in, in the login machine (made at first)",
	"refresh": "start the login machine, renew the token there, stop it",
	"logout":  "log Codex out there; ends the login in all machines",
}

// codexCmd is vmchamp auth codex what.
func codexCmd(ctx context.Context, w io.Writer, p *project.Project, what string) error {
	switch what {
	case "status":
		return codexStatus(ctx, w, p, time.Now())
	case "login":
		return codexLogin(ctx, w, p)
	case "refresh":
		return codexRefreshCmd(ctx, w)
	}
	return codexLogout(ctx, w, p)
}

// errCodexNoLogin: the login machine has no Codex login to hand on (logged
// out, or not yet, or there is no login machine); errCodexOtherLogin, one
// of those: Codex there is logged in another way.
var (
	errCodexNoLogin    = errors.New("Codex in the login machine is not logged in")
	errCodexOtherLogin = fmt.Errorf("%w with ChatGPT (an API key or another way)", errCodexNoLogin)
)

// errCodexNotLoggedIn is what the commands say for it.
var errCodexNotLoggedIn = errors.New("not logged in: vmchamp auth codex login")

// errCodexOwnLogin: the machine has a Codex login of its own; left alone.
var errCodexOwnLogin = errors.New("Codex in it has a login of its own: left alone")

// errCodexEnded: Codex in the login machine says its login was ended at
// OpenAI (a logout or revoke anywhere): only a new login helps.
var errCodexEnded = errors.New("Codex says its login was ended")

// codexHostLogin reads the login machine's Codex login from its home on
// the host, also while it is stopped: its token without the refresh token
// (codexauth.HostLogin). The token is in this process' memory for a
// hand-over and nowhere else on the host. errCodexNoLogin when the login
// machine has no login to hand on, or there is none.
func codexHostLogin() (codexauth.Login, error) {
	home, err := claudeLoginHome()
	if err != nil {
		return codexauth.Login{}, err
	}
	l, err := codexauth.HostLogin(home)
	switch {
	case errors.Is(err, codexauth.ErrNotChatGPT):
		return codexauth.Login{}, errCodexOtherLogin
	case errors.Is(err, codexauth.ErrNoLogin):
		return codexauth.Login{}, errCodexNoLogin
	case err != nil:
		return codexauth.Login{}, fmt.Errorf("the Codex login of the login machine: %w", err)
	}
	return l, nil
}

// codexEndNoted tells whether the login as the host reads it (l, lerr of
// codexHostLogin) is the one that was found ended, and when: its token is
// the noted one, or Codex has no login any more. A login with another
// token is a new one: the note says nothing of it.
func codexEndNoted(l codexauth.Login, lerr error) (found time.Time, ok bool) {
	e, ok := codexNotes.endLoad()
	if !ok || !errors.Is(lerr, errCodexNoLogin) && (lerr != nil || l.ID() != e.ID) {
		return time.Time{}, false
	}
	return e.Found, true
}

// codexShared is codexHostLogin for handing the login on: errCodexNoLogin
// also for a login that was found ended (codexEndNoted).
func codexShared() (codexauth.Login, error) {
	l, err := codexHostLogin()
	if _, ended := codexEndNoted(l, err); ended {
		return codexauth.Login{}, errCodexNoLogin
	}
	return l, err
}

// codexRunner is the claudeRun of the guest tool codexauth in p's machine.
func codexRunner(b engine.Backend, p *project.Project) claudeRun {
	return guestAuthRunner(b, p, "codexauth", func(what string) time.Duration {
		switch what {
		case "refresh", "check":
			return codexServerWait + 15*time.Second
		case "setup", "update":
			return codexMiseWait + 30*time.Second
		}
		return claudeTimeout
	})
}

// codexMachineRun is the codexRunner of p's machine; running is false when
// it does not run or is not there.
var codexMachineRun = func(ctx context.Context, p *project.Project) (run claudeRun, running bool, err error) {
	m, err := findVM(ctx, p, savedBackend(p), io.Discard)
	if err != nil || m == nil || !m.Running() {
		return nil, false, err
	}
	return codexRunner(engine.BackendOf(m), p), true, nil
}

// codexLoginRunner is the codexRunner of the login machine while it runs
// (running; it starts nothing: claudeLoginRun does).
var codexLoginRunner = func(ctx context.Context) (run claudeRun, running bool, err error) {
	p := authProject()
	m, err := authMachine(ctx, p)
	if err != nil || m == nil || m.State != "running" {
		return nil, false, err
	}
	return codexRunner(engine.BackendOf(m), p), true, nil
}

// codexLook asks the machine run reaches what its login file holds: none,
// one of ours (its fingerprint and expiry), or a login of its own. No
// secret comes back.
func codexLook(ctx context.Context, run claudeRun) (codexauth.Held, error) {
	out := engine.HeadBuffer{Max: 64}
	if err := run(ctx, []string{"look"}, nil, &out); err != nil {
		return codexauth.Held{}, err
	}
	return codexauth.ParseHeld(out.String())
}

// codexInstall puts t into the machine run reaches: vmchamp there writes
// the login file, as the machine's user. changed is false when the machine
// had it already.
func codexInstall(ctx context.Context, run claudeRun, t codexauth.Token) (changed bool, err error) {
	out := engine.HeadBuffer{Max: 64}
	err = run(ctx, []string{"install"}, strings.NewReader(string(t.Marshal())), &out)
	if exitCode(err) == claudeAuthOwnLogin {
		return false, errCodexOwnLogin
	}
	return strings.TrimSpace(out.String()) == "installed", err
}

// codexHand is codexInstall into the machine vm, noted for the status:
// what it has now, or that it has a login of its own.
func codexHand(ctx context.Context, target claudeRun, vm string, t codexauth.Token) (changed bool, err error) {
	changed, err = codexInstall(ctx, target, t)
	switch {
	case errors.Is(err, errCodexOwnLogin):
		codexNotes.markSave(vm, codexauth.Stamp{}, true)
	case err == nil:
		codexNotes.markSave(vm, t.Stamp(), false)
	}
	return changed, err
}

// codexRemove takes the login file codexInstall put there out again;
// removed is false when there was none of ours.
func codexRemove(ctx context.Context, run claudeRun) (removed bool, err error) {
	out := engine.HeadBuffer{Max: 16}
	err = run(ctx, []string{"remove"}, nil, &out)
	if exitCode(err) == claudeAuthOwnLogin {
		return false, nil // never ours
	}
	return err == nil && strings.TrimSpace(out.String()) == "removed", err
}

// codexSpread puts t into every running machine with auth = codex but the
// one named except (a machine name, "" for none), all at once, and returns
// what happened to each. One it does not reach is not lost: its bridge
// hands it on at its next round (codexWatch), a stopped one's start does.
func codexSpread(ctx context.Context, t codexauth.Token, except string) ([]claudeHanded, error) {
	return authSpread(ctx, "codex", except, func(ctx context.Context, p *project.Project) (changed, running bool, err error) {
		run, running, err := codexMachineRun(ctx, p)
		if err != nil || !running {
			return false, running, err
		}
		changed, err = codexHand(ctx, run, p.VM(), t)
		return changed, true, err
	})
}

var codexHTTPWord = regexp.MustCompile(`^http [45][0-9][0-9]$`)

// codexWhy is what the host says for the word the guest tool gave for no
// answer (codexCheckWhy, or "http NNN"); nothing else of it gets through.
func codexWhy(word string) string {
	word = strings.TrimSpace(word)
	if codexHTTPWord.MatchString(word) {
		return "Codex named the HTTP status " + strings.TrimPrefix(word, "http ")
	}
	return cmp.Or(codexCheckWhy[word], codexCheckWhy["unclear"])
}

// codexGuestAsk runs refresh or check of the guest tool in the login
// machine run reaches: nil for a result, errCodexEnded when Codex says the
// login was ended, an error that says why for all else.
func codexGuestAsk(ctx context.Context, run claudeRun, what string) error {
	out := engine.HeadBuffer{Max: 64}
	err := run(ctx, []string{what}, nil, &out)
	switch exitCode(err) {
	case claudeAuthEnded:
		return errCodexEnded
	case claudeAuthUnknown:
		return errors.New(codexWhy(out.String()))
	}
	return err
}

// codexRefresh has Codex in the login machine run reaches renew its login
// now (guest codexauth refresh: codex app-server, no model request). One
// small part on purpose: replace it when Codex changes.
var codexRefresh = func(ctx context.Context, run claudeRun) error {
	return codexGuestAsk(ctx, run, "refresh")
}

// codexCheck asks Codex in the login machine run reaches whether its login
// is active (guest codexauth check: it reads the plan's rate limits, no
// model request).
var codexCheck = func(ctx context.Context, run claudeRun) error {
	return codexGuestAsk(ctx, run, "check")
}

// codexIssued is when the token of l was issued: what the token says, else
// when Codex last refreshed or wrote the file.
func codexIssued(l codexauth.Login) time.Time {
	if t := l.Issued(); !t.IsZero() {
		return t
	}
	if t, err := time.Parse(time.RFC3339Nano, l.LastRefresh); err == nil {
		return t
	}
	return l.Written
}

// codexSummary is "token until Fri 25.12. 13:10".
func codexSummary(l codexauth.Login) string {
	return "token until " + whenLong(l.Expires())
}

// codexRule allows what Codex needs to log in, refresh and log out, in the
// login machine (egress group @codex). codexRunRule is what a machine that
// only gets the login needs: the model, no sign-in (@codex-run).
const (
	codexRule    = "allow name/https @codex:@https"
	codexRunRule = "allow name/https @codex-run:@https"
)

// codexTempNote marks the login machine's temporary rules while mise
// installs or updates Codex (authWithTempRules).
const codexTempNote = "vmchamp auth: while installing Codex"

// codexAddHints are the hints after auth add codex: the rule Codex needs
// in network mode filtered (never added here; @codex has it too), and the
// login when the host has none yet. They go to r.
func codexAddHints(r *authReport, p *project.Project, s *settings.Settings) {
	if s.Network == engine.NetFiltered && !hasGroupRule(p, "@codex-run") && !hasGroupRule(p, "@codex") {
		r.add(ui.KindHint, "Codex in it reaches OpenAI only with a rule (network filtered): "+
			ui.Cyan("vmchamp filter add"+machineOpt(p.Name)+" "+codexRunRule), "")
	}
	if warn := codexLoginWarning(time.Now()); warn != "" {
		r.add(ui.KindWarning, warn, "")
	}
}

// codexNoLogin says why there is no login to hand on, "" when there is one
// (also one whose token has expired: the login machine renews it).
func codexNoLogin() string {
	l, err := codexHostLogin()
	_, noted := codexEndNoted(l, err)
	switch {
	case noted:
		return "the login was ended"
	case errors.Is(err, errCodexOtherLogin):
		return "Codex in the login machine is not logged in with ChatGPT"
	case errors.Is(err, errCodexNoLogin):
		return "no login yet"
	case err != nil:
		return err.Error()
	}
	return ""
}

// codexLoginWarning is the warning for a machine with auth = codex while
// codexNoLogin: setup's logins row, auth add codex, a start.
func codexLoginWarning(time.Time) string {
	why := codexNoLogin()
	if why == "" {
		return ""
	}
	return "codex: " + why + ": vmchamp auth codex login"
}

// startCodexAuth sees before the session that p's machine has the login
// (codexStart). Problems are warnings: the machine works without it.
func startCodexAuth(ctx context.Context, t *ui.Task, p *project.Project, s *settings.Settings, m *engine.Machine) {
	if !s.AuthCodex() || isAuthMachine(p) {
		return
	}
	codexStart(ctx, t, codexRunner(engine.BackendOf(m), p), p.VM())
}

// codexStart is startCodexAuth for the machine vm that run reaches. A
// machine with a login of its own is left alone. Else it gets the login
// machine's token, read from its home on the host, unless it has it; when
// that token is due for a start of its own (codexOwnDue: older than
// codexOwnAge, or near its end) the login machine is started to renew it
// first (codexStartRenew).
func codexStart(ctx context.Context, out startOut, run claudeRun, vm string) {
	l, err := codexShared()
	switch {
	case errors.Is(err, errCodexNoLogin):
		out.Warn("auth %s", cmp.Or(codexLoginWarning(time.Now()), "codex: no login yet: vmchamp auth codex login"))
		return
	case err != nil:
		out.Warn("auth codex: %v", err)
		return
	}
	have, err := codexLook(ctx, run)
	switch {
	case err != nil:
		out.Warn("auth codex: looking for the login in the machine: %v", err)
		return
	case have.Own:
		out.Warn("auth codex: %v (~/%s)", errCodexOwnLogin, codexauth.AuthFile)
		codexNotes.markSave(vm, codexauth.Stamp{}, true)
		return
	}
	if now := time.Now(); codexOwnDue(l, now) && !codexBackoff(now) && (!codexOwnPaced(now) || !l.Valid(now, time.Minute)) {
		if nl, err := codexStartRenew(ctx, out, l); err != nil {
			out.Warn("auth codex: renewing the login: %v", err)
		} else {
			l = nl
		}
	}
	if !l.Valid(time.Now(), time.Minute) {
		out.Warn("auth = codex, but the login expired %s: vmchamp auth codex refresh", whenLong(l.Expires()))
		return
	}
	if have.Stamp == l.Stamp() {
		codexNotes.markSave(vm, have.Stamp, false) // the status; its bridge notes it again
		return
	}
	switch _, err := codexHand(ctx, run, vm, l.Token); {
	case errors.Is(err, errCodexOwnLogin):
		out.Warn("auth codex: %v (~/%s)", errCodexOwnLogin, codexauth.AuthFile)
	case err != nil:
		out.Warn("auth codex: handing on the login: %v", err)
	}
}

// codexStartRenew renews the login l for the start of a machine, in
// claudeStartWait: the login machine is started, Codex there renews, the
// new token goes into the running machines with auth = codex (codexRide),
// and it stops again. While another uses the login machine nothing is
// done, unless l has expired: then it is waited for. It returns the login
// as it is then.
func codexStartRenew(ctx context.Context, out startOut, l codexauth.Login) (codexauth.Login, error) {
	wctx, cancel := context.WithTimeout(ctx, claudeStartWait)
	defer cancel()
	wait := time.Duration(0)
	if !l.Valid(time.Now(), time.Minute) {
		wait = claudeStartWait
	}
	s := newStartSteps(out)
	unlock, err := s.lock(wctx, wait, func() bool {
		nl, err := codexHostLogin()
		return err == nil && !codexOwnDue(nl, time.Now())
	})
	if errors.Is(err, errRenewedMeanwhile) {
		return codexHostLogin()
	}
	if errors.Is(err, errClaudeBusy) && wait == 0 {
		return l, nil // who has it renews what is due; this token still holds
	}
	if err != nil {
		return l, s.gaveUp(wctx, err)
	}
	defer unlock()
	if nl, err := codexHostLogin(); err != nil || !codexOwnDue(nl, time.Now()) {
		return nl, err
	}
	codexOwnTry()
	run, started, err := s.loginRun(wctx)
	if err == nil && run == nil {
		err = errNoCodexLoginMachine
	}
	if err != nil {
		// Noted as a bridge does: the next start waits (codexBackoff).
		if wctx.Err() == nil {
			codexNotes.failNote(fmt.Errorf("starting the login machine: %w", err), time.Now())
		}
		return l, s.gaveUp(wctx, err)
	}
	var rerr error
	if started {
		_, rerr = loginDone(wctx, run, false, s.phase)
	} else {
		_, rerr = codexRideSay(wctx, false, s.phase)
	}
	nl, err := codexHostLogin()
	if err != nil {
		return l, err
	}
	if rerr != nil && codexOwnDue(nl, time.Now()) {
		return nl, s.gaveUp(wctx, rerr)
	}
	return nl, nil
}

// errNoCodexLoginMachine: there is no login machine to renew in.
var errNoCodexLoginMachine = fmt.Errorf("no login machine %s: vmchamp auth codex login", authName)

// codexLoginCommand is Codex's device-code login, over ssh with a
// terminal, with mise's shims on PATH.
const codexLoginCommand = `PATH="$HOME/` + claudeShims + `:$HOME/.local/bin:$PATH" exec codex login --device-auth`

// codexLoginTerminal runs Codex's device-code login in the login machine p
// on the user's terminal.
var codexLoginTerminal = func(ctx context.Context, p *project.Project) error {
	if !ui.Interactive() {
		return errors.New("no terminal for the login: run vmchamp auth codex login in a terminal")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Log in with your browser: open the URL Codex shows and enter its code there.")
	fmt.Fprintln(os.Stderr, ui.Dim(`ChatGPT may need "device code login" allowed in its security settings.`))
	cmd := exec.CommandContext(ctx, ssh, "-F", sshConfigPath(home, p.Name), "-t", thisSetup().Alias(p.Name), codexLoginCommand)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("codex login --device-auth in the login machine: %w", err)
	}
	return nil
}

// codexGetsIt says how a machine gets the login.
const codexGetsIt = "next: turn it on for a machine with  vmchamp auth add -m NAME codex"

// codexToldCmd is codexSpread for a command: the machines that got the
// token, and the warnings for those it did not reach.
type codexToldCmd struct {
	got   []string
	warns []string
}

func (c *codexToldCmd) spread(ctx context.Context, t codexauth.Token) {
	res, err := codexSpread(ctx, t, "")
	if err != nil {
		c.warns = append(c.warns, "auth codex: "+err.Error())
	}
	for _, h := range res {
		switch {
		case errors.Is(h.err, errCodexOwnLogin):
		case h.err != nil:
			c.warns = append(c.warns, fmt.Sprintf("auth codex: handing the login to %s: %v%s", h.name, h.err, triesAgain(h.err, " · ")))
		case h.changed:
			c.got = append(c.got, h.name)
		}
	}
}

// aside is " · handed on to api, web", "" when no machine got it.
func (c *codexToldCmd) aside() string {
	if len(c.got) == 0 {
		return ""
	}
	return ui.Aside("handed on to " + strings.Join(c.got, ", "))
}

// codexLoginUp is the login machine p for vmchamp auth codex login, made
// at first or started when it is stopped: its claudeRun (for the shared
// end, loginDone) and its codexRunner.
var codexLoginUp = func(ctx context.Context, p *project.Project) (claude, codex claudeRun, err error) {
	m, _, err := loginMachineUp(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	b := engine.BackendOf(m)
	return claudeRunner(b, p), codexRunner(b, p), nil
}

// codexLogin is vmchamp auth codex login: the login machine is made or
// started, Codex installed and logged in there, its token put into the
// running machines with auth = codex, and the login machine stopped again.
func codexLogin(ctx context.Context, w io.Writer, p *project.Project) error {
	fmt.Fprintln(os.Stderr, ui.Dim(codexNote+" "+codexEndsAll))
	unlock, err := claudeLock(ctx, claudeLockWait)
	if err != nil {
		return err
	}
	defer unlock()
	run, crun, err := codexLoginUp(ctx, p)
	if err != nil {
		return err
	}
	var c codexToldCmd
	// Stopped again whatever happens: it runs only while it is needed.
	defer func() {
		sayLoginDone(ctx, run, false)
		for _, warn := range c.warns {
			ui.Warn(os.Stderr, "%s", warn)
		}
	}()
	if err := authEnsureRule(p, codexRule); err != nil {
		return fmt.Errorf("the rule %s of the login machine: %w", codexRule, err)
	}
	if err := authWithTempRules(p, codexTempNote, func() error { return crun(ctx, []string{"setup"}, nil, os.Stderr) }); err != nil {
		return fmt.Errorf("installing Codex in the login machine: %w", err)
	}
	codexUpdatedNote()
	codexVersionNote(ctx, crun)
	// A login that was found ended is none, also while its file is there.
	l, err := codexShared()
	if errors.Is(err, errCodexNoLogin) {
		if err := codexLoginTerminal(ctx, p); err != nil {
			return err
		}
		l, err = codexHostLogin()
	}
	if err != nil {
		return fmt.Errorf("reading the login: %w", err)
	}
	if _, ended := codexEndNoted(l, nil); ended {
		return errors.New("Codex in the login machine still has the login that was ended")
	}
	codexNotes.endClear()
	codexNotes.failClear()
	if l.Valid(time.Now(), time.Minute) {
		c.spread(ctx, l.Token)
	}
	fmt.Fprintf(w, "%s  logged in · %s%s%s\n", ui.Bold(authName), codexSummary(l), c.aside(), ui.Aside("the login machine stops now and starts to renew"))
	fmt.Fprintln(w, ui.Dim(codexGetsIt))
	return nil
}

// codexRefreshCmd is vmchamp auth codex refresh: the login machine is
// started, Codex there renews its login now, the token goes into the
// running machines with auth = codex, and it stops again.
func codexRefreshCmd(ctx context.Context, w io.Writer) error {
	unlock, err := claudeLock(ctx, claudeLockWait)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := codexHostLogin(); errors.Is(err, errCodexNoLogin) {
		return errCodexNotLoggedIn
	}
	run, _, err := claudeLoginRun(ctx)
	if err != nil {
		return err
	}
	if run == nil {
		return errCodexNotLoggedIn
	}
	var n codexNews
	defer func() {
		sayLoginDone(ctx, run, false)
		for _, warn := range n.warns {
			ui.Warn(os.Stderr, "%s", warn)
		}
	}()
	n, err = codexRide(ctx, true)
	switch {
	case errors.Is(err, errCodexNoLogin):
		return errCodexNotLoggedIn
	case errors.Is(err, errCodexEnded):
		return fmt.Errorf("%w: vmchamp auth codex login", err)
	case err != nil:
		return err
	}
	aside := ""
	if len(n.got) > 0 {
		aside = ui.Aside("handed on to " + strings.Join(n.got, ", "))
	}
	fmt.Fprintf(w, "%s  renewed · %s%s\n", ui.Bold(authName), codexSummary(n.l), aside)
	return nil
}

// codexLogoutScript logs Codex out as the login machine's user, with
// mise's shims on PATH.
const codexLogoutScript = `h="$(getent passwd "$(id -un)" | cut -d: -f6)"; PATH="$h/` + claudeShims + `:$h/.local/bin:$PATH" HOME="$h" exec codex logout`

// codexLogoutIn runs Codex's logout in the running login machine m of p,
// its words on the user's terminal.
var codexLogoutIn = func(ctx context.Context, p *project.Project, m *engine.Machine) error {
	return engine.BackendOf(m).Exec(ctx, io.Discard, p.VM(), engine.ExecOptions{User: p.User, Command: []string{"sh", "-c", codexLogoutScript}, Stdout: os.Stderr, Stderr: os.Stderr})
}

// codexLogout is vmchamp auth codex logout: Codex's logout in the login
// machine (started for it, stopped after), which revokes the login at
// OpenAI and removes it from its home: OpenAI refuses the tokens of the
// machines at once, and the bridges of the running machines take the
// login files out of them, a stopped one's bridge at its next start.
func codexLogout(ctx context.Context, w io.Writer, p *project.Project) error {
	unlock, err := claudeLock(ctx, claudeLockWait)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := authMachine(ctx, p)
	if err != nil {
		return err
	}
	_, lerr := codexHostLogin()
	if m == nil && lerr == nil {
		// Removed outside vmchamp: its home still holds the login, which
		// the bridges hand on.
		return loginLeftError("codex")
	}
	if m == nil || errors.Is(lerr, errCodexNoLogin) && !errors.Is(lerr, errCodexOtherLogin) {
		// Nothing for Codex to log out of; a note of an ended login goes.
		codexNotes.endClear()
		codexNotes.failClear()
		fmt.Fprintln(w, "already logged out")
		return nil
	}
	// Codex's logout revokes the login at OpenAI: only in it.
	if _, _, err := claudeLoginRun(ctx); err != nil {
		return err
	}
	err = codexLogoutIn(ctx, p, m)
	if serr := claudeLoginStop(ctx); serr != nil {
		ui.Warn(os.Stderr, "auth codex: stopping the login machine: %v", serr)
	}
	if err != nil {
		return fmt.Errorf("codex logout in the login machine: %w", err)
	}
	// Codex removes its login file; if a login is still there, so is the
	// login in the machines.
	if _, err := codexHostLogin(); !errors.Is(err, errCodexNoLogin) || errors.Is(err, errCodexOtherLogin) {
		return errors.New("Codex in the login machine is still logged in after its logout")
	}
	codexNotes.endClear()
	codexNotes.failClear()
	fmt.Fprintln(w, "logged out · OpenAI refuses the tokens of the machines at once · their bridges take the login out of them")
	fmt.Fprintln(w, ui.Dim("the login machine stays, stopped · vmchamp self repair removes it"))
	return nil
}

// codexVersionFile is the version of the login machine's Codex as last
// seen (the status reads it: the login machine is stopped);
// codexUpdatedFile is when it was last installed or updated (RFC 3339).
// Both 0600.
func codexVersionFile() (string, error) { return claudeNoteFile("codex-version") }
func codexUpdatedFile() (string, error) { return claudeNoteFile("codex-updated") }

// codexThere tells whether Codex was seen in the login machine: only then
// is it updated there.
func codexThere() bool { return versionNoteWord(codexVersionFile) != "" }

// versionNoteWord is the version word in the note file names, "" without one.
func versionNoteWord(file func() (string, error)) string {
	path, err := file()
	if err != nil {
		return ""
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 64 {
		return ""
	}
	b, err := os.ReadFile(path)
	v := strings.TrimSpace(string(b))
	if err != nil || !versionWord(v) {
		return ""
	}
	return v
}

// codexVersionNote reads the version of the login machine's Codex and
// notes it on the host.
func codexVersionNote(ctx context.Context, run claudeRun) {
	out := engine.HeadBuffer{Max: 64}
	if err := run(ctx, []string{"version"}, nil, &out); err != nil {
		return
	}
	v := strings.TrimSpace(out.String())
	if v == "" || !versionWord(v) {
		return
	}
	if path, err := codexVersionFile(); err == nil {
		fsutil.WriteFile(path, []byte(v+"\n"), 0o600)
	}
}

// codexUpdatedNote notes that Codex was installed or updated now.
func codexUpdatedNote() error {
	path, err := codexUpdatedFile()
	if err != nil {
		return err
	}
	return fsutil.WriteFile(path, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600)
}

// codexVersionLine is "0.174.0 · updated 3h ago"; "" when none was noted
// yet.
func codexVersionLine(now time.Time) string {
	v := versionNoteWord(codexVersionFile)
	if v == "" {
		return ""
	}
	if path, err := codexUpdatedFile(); err == nil {
		if last, ok := claudeLastUpdate(path); ok {
			v += ui.Aside("updated " + ui.AgoAt(last, now))
		}
	}
	return v
}

// codexUpdateTried is this process's last try to update Codex.
var codexUpdateTried time.Time

// codexUpdateDue tells whether Codex in the login machine is due for its
// daily update (claudeUpdateEvery): it was seen there (codexThere), its
// last update is that long ago and this process did not just fail at it.
func codexUpdateDue(now time.Time) bool {
	if !codexThere() || now.Sub(codexUpdateTried) < claudeUpdateRetry {
		return false
	}
	path, err := codexUpdatedFile()
	if err != nil {
		return false
	}
	last, ok := claudeLastUpdate(path)
	return !ok || now.Sub(last) >= claudeUpdateEvery
}

// codexUpdate updates Codex in the login machine (guest codexauth update:
// mise) and returns its line: "0.174.0 → 0.175.0" or "0.175.0 up to date".
var codexUpdate = func(ctx context.Context, run claudeRun) (string, error) {
	out := engine.HeadBuffer{Max: 200}
	if err := run(ctx, []string{"update"}, nil, &out); err != nil {
		return "", err
	}
	return updateLine(out.String())
}

// codexUpdateNow runs codexUpdate with the temporary rules and, when it
// worked, saves the time. line is what changed, "" when nothing did.
func codexUpdateNow(ctx context.Context, run claudeRun) (line string, err error) {
	codexUpdateTried = time.Now()
	err = authWithTempRules(authProject(), codexTempNote, func() (err error) {
		line, err = codexUpdate(ctx, run)
		return err
	})
	if err != nil {
		return "", err
	}
	if strings.HasSuffix(line, " up to date") {
		line = ""
	}
	return line, codexUpdatedNote()
}

// codexMachines are the machines with auth = codex, for the status.
func codexMachines(ctx context.Context) ([]authToolMachine, error, error) {
	return authMachines(ctx, "codex")
}

// codexStatus is vmchamp auth codex status: Codex in the login machine is
// asked whether the login is active (codexAsk), then codex's part of
// vmchamp auth, then its problems.
func codexStatus(ctx context.Context, w io.Writer, p *project.Project, now time.Time) error {
	var r authReport
	codexAsk(ctx, w, &r, now)
	if err := codexPart(ctx, w, &r, p, now); err != nil {
		return err
	}
	r.write(w)
	return nil
}

// codexAsk asks Codex in the login machine whether the login the host
// reads is still active, and notes what it says: ended (a 401 from
// OpenAI), the login has ended (the bridges then take it out of the
// machines); active, no end. No answer changes nothing and is a warning in
// r. The login machine is started for it under claudeLock; while it is up
// a renewal that is due is done too (codexRide), and it is stopped again
// if this started it. Nothing without a login.
func codexAsk(ctx context.Context, w io.Writer, r *authReport, now time.Time) {
	l, err := codexHostLogin()
	if err != nil {
		return
	}
	t := authTask(w, now)
	defer t.Stop()
	warn := func(what string, err error) {
		r.add(ui.KindWarning, "auth codex: "+what+": "+err.Error(), "")
	}
	const notAsked = "the login machine was not asked whether the login is active"
	unlock, err := claudeLock(ctx, 0)
	if errors.Is(err, errClaudeBusy) {
		t.Phase("waiting for the login machine")
		unlock, err = claudeLock(ctx, claudeLockWait)
	}
	if err != nil {
		warn(notAsked, err)
		return
	}
	defer unlock()
	t.Pause() // the login machine's start shows its own lines
	run, started, err := claudeLoginRun(ctx)
	if err == nil && run == nil {
		err = fmt.Errorf("no login machine %s", authName)
	}
	var crun claudeRun
	if err == nil {
		var running bool
		if crun, running, err = codexLoginRunner(ctx); err == nil && !running {
			err = fmt.Errorf("the login machine %s does not run", authName)
		}
	}
	if err != nil {
		warn(notAsked, err)
		return
	}
	// Another may have renewed it while this waited: that one is asked of.
	if nl, err := codexHostLogin(); err == nil {
		l = nl
	}
	t.Phase("asking Codex whether the login is active")
	err = codexCheck(ctx, crun)
	switch {
	case err == nil:
		err = codexNotes.endClear()
	case errors.Is(err, errCodexEnded):
		err = codexNotes.endNote(l.ID(), now)
	default:
		warn("Codex in the login machine did not say whether the login is active", err)
		err = nil
	}
	if err != nil {
		warn("noting the login", err)
	}
	// Up with the lock held: what is due is done in the same start.
	var rerr error
	if started {
		t.Phase("stopping the machine")
		_, rerr = loginDone(ctx, run, false, nil)
	} else {
		// A bridge that has it up to renew keeps it.
		_, rerr = codexRide(ctx, false)
	}
	if rerr != nil {
		r.add(ui.KindWarning, "auth codex: "+rerr.Error(), "")
	}
}

// codexPart writes codex's part of vmchamp auth: a header with the login's
// state, the login machine, Codex's version, until when its token holds
// and when it was renewed, then the machines with auth = codex; its
// problems go to r. It asks no machine.
func codexPart(ctx context.Context, w io.Writer, r *authReport, p *project.Project, now time.Time) error {
	m, err := authMachine(ctx, p)
	if err != nil && !loginTaken(r, err) {
		return err
	}
	l, lerr := codexHostLogin()
	have := lerr == nil
	found, noted := codexEndNoted(l, lerr)
	if noted {
		have = false
	}
	ams, err, cerr := codexMachines(ctx)
	if err != nil {
		return err
	}
	// A machine with auth = codex runs: its bridge renews the token.
	renewing := slices.ContainsFunc(ams, func(a authToolMachine) bool { return a.state == "running" })
	fail, failing := codexNotes.failLoad()

	const login, refresh = "vmchamp auth codex login", "vmchamp auth codex refresh"
	state := ui.Green("logged in")
	switch {
	case noted:
		state = ui.Red("login ended")
		r.add(ui.KindError, "the Codex login was ended · Codex says OpenAI refuses it · found "+ui.AgoAt(found, now), login)
	case errors.Is(lerr, errCodexOtherLogin):
		state = ui.Yellow("not logged in")
		r.add(ui.KindWarning, "Codex in the login machine is not logged in with ChatGPT (an API key or another way): nothing is handed on", login)
	case !have && !errors.Is(lerr, errCodexNoLogin):
		// Refused as it is (a symlink, not a plain file): nothing is handed on.
		state = ui.Red("login not readable")
		r.add(ui.KindError, lerr.Error(), "")
	case !have:
		state = ui.Yellow("not logged in")
		r.add(ui.KindWarning, "no Codex login yet", login)
	case failing && codexRideDue(l, now):
		// Tried and failed: said also when no machine runs to try again.
		kind, what := ui.KindWarning, "renewing the token fails since "+fail.Since.Local().Format("15:04")
		if !l.Valid(now, 0) {
			kind, what = ui.KindError, what+", it expired "+ui.AgoAt(l.Expires(), now)
		}
		if renewing {
			what += " · tried again " + everyText(codexFailWait(fail))
		}
		r.add(kind, what+" · "+fail.What, refresh)
	case !l.Valid(now, 0):
		r.add(ui.KindWarning, "the token expired "+ui.AgoAt(l.Expires(), now), refresh)
	}
	fmt.Fprintf(w, "%s  %s%s\n", ui.Bold("codex"), state, ui.Aside("experimental"))

	var kv ui.KVList
	switch {
	case m == nil:
		kv.Add("login machine", "%s", authName+ui.Aside("not made yet"))
	case m.State == "running":
		kv.Add("login machine", "%s", authName+ui.Aside(m.State)+ui.Aside("stops after the renewal"))
	case !have:
		// Nothing to renew: it starts for the next login.
		kv.Add("login machine", "%s", authName+ui.Aside(m.State))
	default:
		kv.Add("login machine", "%s", authName+ui.Aside(m.State)+ui.Aside("starts to renew"))
	}
	if v := codexVersionLine(now); v != "" && m != nil {
		kv.Add("codex", "%s", v)
	}
	switch {
	case have:
		v := untilText(l.Expires(), now)
		if !l.Valid(now, 0) {
			v = ui.Yellow("expired " + whenLong(l.Expires()))
		}
		v += ui.Aside("renewed " + ui.AgoAt(codexIssued(l), now))
		// Only when it is due and no running machine has it renewed.
		if !renewing && codexOwnDue(l, now) {
			v += ui.Aside("renewed again when a machine with auth = codex starts")
		}
		kv.Add("token", "%s", v)
	case noted:
		kv.Add("login", "%s", ui.Red("ended")+ui.Aside("found "+whenLong(found.Local())))
	}
	kv.Write(w)
	cur := codexauth.Stamp{}
	if have {
		cur = l.Stamp()
	}
	codexNotes.machinesTable(w, r, ams, cerr, cur, have)
	return nil
}
