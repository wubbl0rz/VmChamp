package main

// When the Codex login of vmchamp auth codex is renewed (authcodex.go), and
// the part of a machine's bridge in it.
//
// Codex's access token holds for 10 days, and Codex in the login machine
// renews it at any time. vmchamp has it renewed about once a day, so that
// a login machine that then stays off for days leaves the machines a token
// that holds, and so that it starts as seldom as it can:
//
//   - Whenever the login machine is up anyway with its lock held (a renewal
//     or a command of vmchamp auth claude, vmchamp auth codex status) and
//     the token was issued more than codexRideAge ago, it is renewed in
//     the same start: codexRide, called by the one end every user of the
//     login machine goes through (loginDone) and by the status commands.
//   - A start of its own only for a running machine with auth = codex: its
//     bridge (codexWatch), or its start (codexStartRenew), starts the login
//     machine when the token was issued more than codexOwnAge ago and
//     nobody else uses the login machine.
//   - With less than codexRenewLeft of the token left, it is due whatever
//     its age.
//
// A renewal that fails is noted for the status and tried again at a slow
// pace (codexFailWait): each try by a bridge is a start of the login
// machine, and the token holds for days. A login that Codex calls ended is noted
// (codexNotes.endNote): only a new login helps, and the bridges take the
// login out of the machines.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/codexauth"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// From which age of the token it is renewed when the login machine is up
// anyway (codexRideAge), and when it is worth a start of the login
// machine (codexOwnAge); below how much left of it it is due at any age.
var codexRideAge, codexOwnAge, codexRenewLeft = 20 * time.Hour, 26 * time.Hour, 48 * time.Hour

// codexDue tells whether the token of l is due for a renewal at now: it
// was issued more than age ago, or has less than codexRenewLeft left.
func codexDue(l codexauth.Login, now time.Time, age time.Duration) bool {
	return now.Sub(codexIssued(l)) > age || !l.Valid(now, codexRenewLeft)
}

// codexRideDue: due while the login machine is up anyway. codexOwnDue: due
// for a start of the login machine.
func codexRideDue(l codexauth.Login, now time.Time) bool { return codexDue(l, now, codexRideAge) }
func codexOwnDue(l codexauth.Login, now time.Time) bool  { return codexDue(l, now, codexOwnAge) }

// How long after a failed renewal the next try comes, and from when
// (codexFailSlowAfter of failing) at which slower pace.
var codexFailGap, codexFailSlowAfter, codexFailSlowGap = 15 * time.Minute, time.Hour, time.Hour

// codexFailWait is how long after f's last try the next one comes.
func codexFailWait(f claudeFail) time.Duration {
	if f.Last.Sub(f.Since) >= codexFailSlowAfter {
		return codexFailSlowGap
	}
	return codexFailGap
}

// codexOwnGap is the least time between two starts of the login machine
// for a renewal, however the first went: a renewal that works and leaves
// a token that is due again (a shorter life than codexRenewLeft), or one
// that ends before Codex was asked, starts no login machine every round.
var codexOwnGap = 15 * time.Minute

// codexOwnPaced tells whether the login machine was started for a renewal
// less than codexOwnGap ago (codexOwnTry notes it).
func codexOwnPaced(now time.Time) bool {
	t, ok := codexNotes.tried()
	return ok && now.Sub(t) < codexOwnGap && !t.After(now)
}

// codexOwnTry notes a start of the login machine for a renewal.
func codexOwnTry() { codexNotes.triedNote(time.Now()) }

// codexBackoff tells whether a renewal failed so lately that the next try
// has to wait (codexFailWait).
func codexBackoff(now time.Time) bool {
	f, ok := codexNotes.failLoad()
	return ok && now.Sub(f.Last) < codexFailWait(f)
}

// codexNews is what codexRide did.
type codexNews struct {
	l       codexauth.Login // the login after it; the zero one without a login
	renewed bool
	got     []string // the machines the new token was handed to
	warns   []string // those it did not reach
	updated string   // what an update of Codex changed
}

// lines are n's news for a log or the terminal, without "auth codex: ".
func (n codexNews) lines() []string {
	var ls []string
	if n.renewed {
		l := "new " + n.l.Token.String()
		if len(n.got) > 0 {
			l += ", handed on to " + strings.Join(n.got, ", ")
		}
		ls = append(ls, l)
	}
	if n.updated != "" {
		ls = append(ls, "Codex "+n.updated)
	}
	return append(ls, n.warns...)
}

// codexRide does for the Codex login what is due while the login machine
// runs and the caller holds its lock: Codex there renews the login when
// its token is due (codexRideDue and no fresh failure; force: now, whatever
// its age), the new token goes into every running machine with auth =
// codex, and Codex is updated when its daily update is due. Nothing
// without a Codex login (force: errCodexNoLogin), with one that was found
// ended, or when the login machine does not run. Its errors are for a
// warning: they never fail what the caller came for.
func codexRide(ctx context.Context, force bool) (n codexNews, err error) {
	return codexRideSay(ctx, force, nil)
}

// codexRideSay is codexRide that shows its steps (phase).
func codexRideSay(ctx context.Context, force bool, phase sayPhase) (n codexNews, err error) {
	l, lerr := codexHostLogin()
	if lerr != nil {
		if force {
			return n, lerr
		}
		return n, nil // none; one that is not readable is the status's
	}
	n.l = l
	now := time.Now()
	_, ended := codexEndNoted(l, nil)
	due := force || !ended && codexRideDue(l, now) && !codexBackoff(now)
	update := ctx.Err() == nil && codexUpdateDue(now)
	if !due && !update || ctx.Err() != nil {
		return n, nil
	}
	run, running, err := codexLoginRunner(ctx)
	if err == nil && !running && force {
		err = errNoCodexLoginMachine
	}
	if err != nil || !running {
		return n, err
	}
	if due {
		phase.say("renewing the Codex login in %s", authName)
		nl, rerr := codexRenewIn(ctx, run, l)
		if rerr != nil {
			err = fmt.Errorf("renewing the Codex login: %w", rerr)
		} else {
			n.l, n.renewed = nl, true
			phase.say("handing the new Codex login to the running machines")
			n.spread(ctx, nl.Token)
		}
	}
	if update && ctx.Err() == nil {
		phase.say("updating Codex in %s", authName)
		line, uerr := codexUpdateNow(ctx, run)
		if uerr != nil {
			err = errors.Join(err, fmt.Errorf("updating Codex in the login machine: %w", uerr))
		}
		n.updated = line
	}
	codexVersionNote(ctx, run)
	return n, err
}

// spread hands t to the running machines with auth = codex and notes in n
// which got it and which it did not reach.
func (n *codexNews) spread(ctx context.Context, t codexauth.Token) {
	res, err := codexSpread(ctx, t, "")
	if err != nil {
		n.warns = append(n.warns, err.Error()+" · their bridges hand it on")
	}
	for _, h := range res {
		switch {
		case errors.Is(h.err, errCodexOwnLogin):
		case h.err != nil:
			n.warns = append(n.warns, fmt.Sprintf("handing the login to %s: %v%s", h.name, h.err, triesAgain(h.err, " · ")))
		case h.changed:
			n.got = append(n.got, h.name)
		}
	}
}

// codexRenewIn has Codex in the running login machine (run) renew the
// login, which the host read as before, and returns the login as the host
// reads it then, noting how it went: a failure for the status and the
// back-off, a login that Codex calls ended (errCodexEnded), or that it
// works again.
func codexRenewIn(ctx context.Context, run claudeRun, before codexauth.Login) (codexauth.Login, error) {
	err := codexRefresh(ctx, run)
	now := time.Now()
	if errors.Is(err, errCodexEnded) {
		codexNotes.failClear()
		if nerr := codexNotes.endNote(before.ID(), now); nerr != nil {
			return before, errors.Join(err, nerr)
		}
		return before, err
	}
	var nl codexauth.Login
	if err == nil {
		nl, err = codexHostLogin()
	}
	if err == nil && nl.ID() == before.ID() {
		err = errors.New("Codex in the login machine left the token as it was")
	}
	if err != nil {
		if ctx.Err() == nil {
			codexNotes.failNote(err, now)
		}
		return before, err
	}
	codexNotes.failClear()
	codexNotes.endClear()
	codexNotes.event(authName, "renewed the token, "+tokenUntil(nl.Stamp()))
	return nl, nil
}

// claudeThere tells whether Claude Code was seen in the login machine.
func claudeThere() bool { return versionNoteWord(claudeVersionFile) != "" }

// loginNews is what loginDone did before the stop.
type loginNews struct {
	claude string    // what Claude Code's update changed
	codex  codexNews // what happened to the Codex login and to Codex
}

// loginDone ends a use of the running login machine (run: its claudeRun),
// the lock held; every user of the login machine goes through it before
// the stop, so what is due there is done in a start that happens anyway:
// the daily update of its Claude Code (claudeToo: Claude's own commands
// and renewals; else only when Claude Code was seen there) and its version
// noted, the renewal of the Codex login and Codex's update (codexRide).
// Then it stops. err is what failed of it: a warning for the caller.
func loginDone(ctx context.Context, run claudeRun, claudeToo bool, phase sayPhase) (n loginNews, err error) {
	if ctx.Err() == nil {
		if claudeToo || claudeThere() {
			line, uerr := claudeUpdateIfDue(ctx, run, phase)
			if uerr != nil {
				err = fmt.Errorf("updating Claude Code in the login machine: %w", uerr)
			}
			n.claude = line
			claudeVersionNote(ctx, run)
		}
		var cerr error
		if n.codex, cerr = codexRideSay(ctx, false, phase); cerr != nil {
			err = errors.Join(err, cerr)
		}
	}
	phase.say("stopping the login machine %s", authName)
	if serr := claudeLoginStop(ctx); serr != nil {
		err = errors.Join(err, fmt.Errorf("stopping the login machine: %w", serr))
	}
	return n, err
}

// sayLoginDone ends a command's use of the login machine (loginDone) and
// says on stderr what it did there and what failed.
func sayLoginDone(ctx context.Context, run claudeRun, claudeToo bool) {
	n, err := loginDone(ctx, run, claudeToo, nil)
	if n.claude != "" {
		fmt.Fprintf(os.Stderr, "Claude Code %s%s\n", n.claude, ui.Aside("in the login machine"))
	}
	if n.codex.updated != "" {
		fmt.Fprintf(os.Stderr, "Codex %s%s\n", n.codex.updated, ui.Aside("in the login machine"))
	}
	if err != nil {
		ui.Warn(os.Stderr, "auth: %v", err)
	}
}

// watchCodex keeps the Codex login in p's machine as its setting auth says
// (codexWatch) until ctx ends. Nothing for the login machine itself.
func watchCodex(ctx context.Context, b engine.Backend, p *project.Project, say func(string, ...any)) {
	if isAuthMachine(p) {
		return
	}
	watchCodexMachine(ctx, codexRunner(b, p), p.VM(), func() (bool, error) { return projectAuth(p, "codex") }, say)
}

// codexWatch is the part of a machine's bridge in vmchamp auth codex
// (watchCodexMachine).
type codexWatch struct {
	run claudeRun            // the machine's
	vm  string               // its machine name ("" in tests: no marks)
	on  func() (bool, error) // its setting auth has codex
	say func(string, ...any)
	o   sayOnce
	old authWatchOld // its helper is another vmchamp's: left alone

	first bool
	// checked: the machine was asked what it holds, or a file of ours
	// was taken out of it, since this bridge started.
	checked bool
	// have is what the machine holds, as looked at when the login
	// machine's token was seen.
	have    codexauth.Held
	looked  time.Time
	seen    codexauth.Stamp
	ownSaid bool
}

// watchCodexMachine keeps the Codex login in the machine vm (run) as its
// setting says (on), until ctx ends. Every claudePushEvery it reads the
// setting and the login machine's login from its home on the host
// (codexShared: a file read, no machine needed):
//
//   - Setting off, or no login there any more (a logout, the login
//     machine removed, a login found ended): a login file of ours goes out
//     of the machine.
//   - Setting on: it looks in the machine at what it holds, every
//     claudeRecheckEvery and at once when the login machine's token
//     changed, and puts that token there when the machine has another, or
//     none. A machine with a login of its own is left alone: never
//     overwritten, never removed.
//   - The login machine's token is due for a start of its own
//     (codexOwnDue): it takes the login machine's lock if it is free
//     (another bridge or a command has it: that one renews for every
//     machine), starts the login machine and ends its use as everyone does
//     (loginDone), which renews the login and puts the new token into
//     every running machine with auth = codex before the stop.
func watchCodexMachine(ctx context.Context, run claudeRun, vm string, on func() (bool, error), say func(string, ...any)) {
	w := &codexWatch{run: run, vm: vm, on: on, say: say, o: sayOnce{say: say, tool: "codex"}, first: true}
	for {
		w.round(ctx)
		w.first = false
		select {
		case <-ctx.Done():
			return
		case <-time.After(claudePushEvery):
		}
	}
}

// look asks the machine what it holds and notes it for the status.
func (w *codexWatch) look(ctx context.Context) bool {
	have, err := codexLook(ctx, w.run)
	if err != nil {
		if ctx.Err() == nil {
			w.old.note(err)
			w.o.err("looking for the login in the machine", err)
		}
		return false
	}
	w.o.err("looking for the login in the machine", nil)
	w.have, w.looked, w.checked = have, time.Now(), true
	w.mark()
	return true
}

// mark brings the machine's mark in line with what it holds.
func (w *codexWatch) mark() {
	if w.vm == "" {
		return
	}
	m, ok := codexNotes.markLoad(w.vm)
	var err error
	switch {
	case w.have.Own:
		if !ok || !m.Own {
			err = codexNotes.markSave(w.vm, codexauth.Stamp{}, true)
		}
	case w.have.ID == "":
		if ok {
			err = codexNotes.markRemove(w.vm)
		}
	case !ok || m.Own || m.ID != w.have.ID || m.Expires != w.have.ExpiresAt:
		err = codexNotes.markSave(w.vm, w.have.Stamp, false)
	}
	if err != nil {
		w.say("auth codex: noting it: %v", err)
	}
}

// takeOut takes a login file of ours out of the machine; one of its own
// stays (the machine's tool refuses).
func (w *codexWatch) takeOut(ctx context.Context) {
	removed, err := codexRemove(ctx, w.run)
	if err != nil {
		if ctx.Err() == nil {
			w.old.note(err)
			w.o.err("taking the login out", err)
		}
		return
	}
	w.o.err("taking the login out", nil)
	if removed {
		w.say("auth codex: taken out of the machine")
	}
	if w.vm != "" {
		if err := codexNotes.markRemove(w.vm); err != nil {
			w.say("auth codex: noting it: %v", err)
		}
	}
	w.have, w.ownSaid, w.seen, w.checked = codexauth.Held{}, false, codexauth.Stamp{}, true
}

// round is one look at the setting, the login machine's login and, when
// due, the machine.
func (w *codexWatch) round(ctx context.Context) {
	if w.old {
		return // until the restart, which ends this bridge
	}
	want, err := w.on()
	if err != nil {
		w.o.err("reading the setting", err)
		return
	}
	w.o.err("reading the setting", nil)
	l, err := codexShared()
	logged := err == nil
	if err != nil && !errors.Is(err, errCodexNoLogin) {
		// Not readable is not logged out: nothing is taken out for it.
		w.o.err("reading the login", err)
		return
	}
	w.o.err("reading the login", nil)
	if !want || !logged {
		// A stale one too, whatever the setting and the login say now:
		// both may have gone while the machine was stopped, or before
		// the first look at it worked.
		// So may one that auth add or a start handed on since that look:
		// its mark says so.
		if m, marked := codexNotes.markLoad(w.vm); w.have.ID != "" && !w.have.Own || !w.checked || marked && !m.Own {
			w.takeOut(ctx)
		}
		return
	}
	now := time.Now()
	if w.first || w.seen != l.Stamp() || now.Sub(w.looked) >= claudeRecheckEvery {
		if !w.look(ctx) {
			return
		}
		w.seen = l.Stamp()
	}
	switch {
	case w.have.Own:
		if !w.ownSaid {
			w.say("auth codex: %v", errCodexOwnLogin)
			w.ownSaid = true
		}
		return // nor a renewal for the others: their bridges do
	case l.Valid(now, 0) && w.have.Stamp != l.Stamp():
		w.hand(ctx, l.Token)
	}
	w.ownSaid = false
	w.renew(ctx, l)
}

// hand puts t, the login machine's token, into this machine.
func (w *codexWatch) hand(ctx context.Context, t codexauth.Token) {
	had := w.have
	changed, err := codexHand(ctx, w.run, w.vm, t)
	switch {
	case errors.Is(err, errCodexOwnLogin):
		w.have = codexauth.Held{Own: true} // said by the next round
	case err != nil:
		if ctx.Err() == nil {
			w.old.note(err)
			w.o.err("handing on the login", err)
		}
	default:
		w.o.err("handing on the login", nil)
		switch {
		case had.ID != t.ID():
			w.say("auth codex: %s handed on", t)
		case changed:
			w.say("auth codex: %s put back: the copy in the machine had changed", t)
		}
		w.have, w.looked = codexauth.Held{Stamp: t.Stamp()}, time.Now()
	}
}

// renew is the renewal's part of a round, l being the login machine's
// login: nothing until its token is due for a start of the login machine
// (codexOwnDue), after a fresh failure, or while another uses the login
// machine. Else the login machine is started and its use ended as everyone
// ends it (loginDone): that renews the login, hands the new token to every
// running machine with auth = codex and stops the login machine. A login
// machine that ran already is not stopped (codexRide alone).
func (w *codexWatch) renew(ctx context.Context, l codexauth.Login) {
	now := time.Now()
	if !codexOwnDue(l, now) || codexBackoff(now) || codexOwnPaced(now) {
		return
	}
	unlock, err := claudeLock(ctx, 0)
	if err != nil {
		// Busy: who has it renews what is due.
		if !errors.Is(err, errClaudeBusy) && ctx.Err() == nil {
			w.o.err("the lock of the login machine", err)
		}
		return
	}
	defer unlock()
	// Another bridge or a command may have renewed it meanwhile.
	if l, err = codexHostLogin(); err != nil || !codexOwnDue(l, time.Now()) || codexBackoff(time.Now()) || codexOwnPaced(time.Now()) {
		return
	}
	codexOwnTry()
	run, started, err := claudeLoginRun(ctx)
	if err == nil && run == nil {
		err = errNoCodexLoginMachine
	}
	if err != nil {
		if ctx.Err() == nil {
			err = fmt.Errorf("starting the login machine: %w", err)
			codexNotes.failNote(err, time.Now())
			w.o.err("renewing the login", err)
		}
		return
	}
	var n loginNews
	if started {
		w.say("auth codex: %s, due for its renewal: login machine started", l.Token)
		n, err = loginDone(ctx, run, false, nil)
	} else {
		n.codex, err = codexRide(ctx, false)
	}
	if n.claude != "" {
		w.say("auth claude: Claude Code %s", n.claude)
	}
	for _, line := range n.codex.lines() {
		w.say("auth codex: %s", line)
	}
	if ctx.Err() == nil {
		w.o.err("renewing the login", err)
	}
	if n.codex.renewed {
		w.seen = codexauth.Stamp{} // looked at again: the spread put it there
	}
}
