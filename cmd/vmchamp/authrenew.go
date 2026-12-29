package main

// The login machine runs only while it is needed (vmchamp auth claude,
// auth.go): a renewal, the daily update of its Claude Code, a login, a
// logout. Nothing else starts it, and whoever used it stops it again.
// Handing its token to a machine does not need it: the host reads the
// token from the login machine's home (claudeHostLogin).
//
// One user at a time (claudeLock). The bridge of each running machine with
// auth = claude runs watchClaudeMachine: claudeRenewBefore the login
// machine's token expires, one of them starts the login machine, so it is
// up when Claude Code can renew (claude doctor: in the token's last 5
// minutes), has it renew from claudeRefreshBefore on, and puts the new
// token into every running machine with auth = claude before it stops the
// login machine. A try that fails is noted for the status (claudeFail) and
// tried again, the login machine left up, until one works: the sign-in
// holds for weeks, only the token expires. Without such a machine running
// nothing happens; the next start of one renews (claudeStartRenew).

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// How often a machine's bridge looks whether the token needs a renewal; how
// long before the token's end the login machine is started; how long after
// a failed try the next one comes, and from when (claudeRenewSlowAfter of
// failing) at which slower pace.
var claudeRenewEvery, claudeRenewBefore = 30 * time.Second, 10 * time.Minute
var claudeRenewGap, claudeRenewSlowAfter, claudeRenewSlowGap = time.Minute, 30 * time.Minute, 5 * time.Minute

// The first tries come faster: after the host slept, the token has
// expired and the network needs some seconds, and until the renewal Claude
// Code in the machines says "Please run /login".
var claudeRenewFastFor, claudeRenewFastGap = 2 * time.Minute, 20 * time.Second

// claudeLockWait is how long a command waits for the login machine while
// another uses it.
var claudeLockWait = 3 * time.Minute

// errClaudeBusy: another process uses the login machine.
var errClaudeBusy = errors.New("the login machine is in use (a renewal, or another vmchamp auth command): try again in a minute")

// errNoLoginMachine: there is no login machine to renew in.
var errNoLoginMachine = fmt.Errorf("no login machine %s: vmchamp auth claude login", authName)

// claudeLock makes this process the one user of the login machine: an
// flock in the host's runtime dir (authDir), gone with the process. It waits up to wait
// for another's; errClaudeBusy after it.
func claudeLock(ctx context.Context, wait time.Duration) (unlock func(), err error) {
	path, err := authFile("claude-login.lock")
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	for end := time.Now().Add(wait); ; {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, err
		}
		if !time.Now().Before(end) {
			f.Close()
			return nil, errClaudeBusy
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// claudeLoginRun is the login machine's claudeRun, started first when it
// is stopped (started); nil when there is no login machine.
var claudeLoginRun = func(ctx context.Context) (run claudeRun, started bool, err error) {
	m, started, err := loginMachineStart(ctx)
	if err != nil || m == nil {
		return nil, false, err
	}
	return claudeRunner(engine.BackendOf(m), authProject()), started, nil
}

// loginMachineStart is the login machine running, started first when it is
// stopped (started); nil when there is none.
func loginMachineStart(ctx context.Context) (m *engine.Machine, started bool, err error) {
	p := authProject()
	m, err = authMachine(ctx, p)
	if err != nil || m == nil {
		return nil, false, err
	}
	if m.State != "running" {
		halted := m.Halted()
		if err := loginMachineBoot(ctx); err != nil {
			return nil, false, err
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
	m, err = loginCurrent(ctx, p, m)
	return m, false, err
}

// claudeStopWait bounds the login machine's stop.
const claudeStopWait = 2 * time.Minute

// claudeLoginStop stops the login machine; also when ctx has ended (a
// bridge that goes must not leave it running).
var claudeLoginStop = func(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), claudeStopWait)
	defer cancel()
	// Not a project machine that has its name (authMachine).
	if _, err := authMachine(ctx, authProject()); err != nil {
		return err
	}
	return vmchampSelfQuiet(ctx, "internal", "login-stop")
}

// claudeEnded tells whether the sign-in of the login l has ended: only a
// new login helps then, no renewal.
func claudeEnded(l claudeauth.Login, now time.Time) bool {
	return !l.Ends.IsZero() && !l.Ends.After(now)
}

// claudeFail is a renewal that does not work, for the status: since when,
// the last try and what it said. No secret: errors never hold a token.
type claudeFail struct {
	Since time.Time `json:"since"`
	Last  time.Time `json:"last"`
	What  string    `json:"what"`
}

func claudeFailFile() (string, error)    { return claudeNotes.failFile() }
func claudeFailLoad() (claudeFail, bool) { return claudeNotes.failLoad() }

// claudeFailNote notes that a renewal failed with err at now. A failure
// noted long ago (no try since twice the slow pace) is another story: this
// one starts anew.
func claudeFailNote(err error, now time.Time) { claudeNotes.failNote(err, now) }

// claudeFailClear: the renewal works again.
func claudeFailClear() { claudeNotes.failClear() }

// claudeFailWait is how long after f's last try the next one comes.
func claudeFailWait(f claudeFail) time.Duration {
	if f.Last.Sub(f.Since) >= claudeRenewSlowAfter {
		return claudeRenewSlowGap
	}
	if f.Last.Sub(f.Since) < claudeRenewFastFor {
		return min(claudeRenewFastGap, claudeRenewGap)
	}
	return claudeRenewGap
}

// claudeVersionFile is the version of the login machine's Claude Code as
// last seen (the status reads it: the login machine is stopped), 0600.
func claudeVersionFile() (string, error) { return claudeNoteFile("claude-version") }

// claudeVersionNote reads the version of the login machine's Claude Code
// and notes it on the host.
func claudeVersionNote(ctx context.Context, run claudeRun) {
	out := engine.HeadBuffer{Max: 64}
	if err := run(ctx, []string{"version"}, nil, &out); err != nil {
		return
	}
	v := strings.TrimSpace(out.String())
	if v == "" || !versionWord(v) {
		return
	}
	if path, err := claudeVersionFile(); err == nil {
		fsutil.WriteFile(path, []byte(v+"\n"), 0o600)
	}
}

// claudeUpdateTried is this process's last try to update Claude Code.
var claudeUpdateTried time.Time

// claudeUpdateIfDue updates Claude Code in the running login machine when
// the daily update is due (claudeUpdateDue) and this process did not just
// fail at it (claudeUpdateRetry). line is what changed, "" when none ran.
func claudeUpdateIfDue(ctx context.Context, run claudeRun, phase sayPhase) (line string, err error) {
	now := time.Now()
	if !claudeUpdateDue(now) || now.Sub(claudeUpdateTried) < claudeUpdateRetry {
		return "", nil
	}
	claudeUpdateTried = now
	phase.say("updating Claude Code in %s", authName)
	return claudeUpdateNow(ctx, authProject(), run)
}

// claudeDone ends a use of the running login machine, the lock held: the
// daily update of its Claude Code if due (updated: what it changed), its
// version noted, then it stops. err is what failed of it. It is loginDone
// (authcodexrenew.go), which also does what is due for a Codex login.
func claudeDone(ctx context.Context, run claudeRun) (updated string, err error) {
	n, err := loginDone(ctx, run, true, nil)
	return n.claude, err
}

// claudeWatch is the part of a machine's bridge in vmchamp auth claude
// (watchClaudeMachine): it keeps the login in its machine as the setting
// auth says, and gets the login machine to renew it.
type claudeWatch struct {
	run claudeRun            // the machine's
	vm  string               // its machine name ("" in tests: no marks)
	on  func() (bool, error) // its setting auth has claude
	say func(string, ...any)
	o   sayOnce
	old authWatchOld // its helper is another vmchamp's: left alone

	first bool
	// checked: the machine was asked what it holds, or a file of ours
	// was taken out of it, since this bridge started.
	checked bool
	// have is what the machine holds, as looked at when the login
	// machine's token was seen.
	have    claudeauth.Held
	looked  time.Time
	seen    claudeauth.Stamp
	ownSaid bool
	// mine: this bridge started the login machine and it was not stopped
	// since, as far as it knows; it stops it when it goes.
	mine bool
	// ready is the token the login machine was last got ready for.
	ready claudeauth.Stamp
}

// watchClaudeMachine keeps the login in the machine vm (run) as its
// setting says (on), until ctx ends. Every claudePushEvery it reads the
// setting and the login machine's login from its home on the host
// (claudeHostLogin: a file read, no machine needed):
//
//   - Setting off, or no login there any more (a logout, a sign-in found
//     ended: claudeShared): a login of ours goes out of the machine.
//   - Setting on: it looks in the machine at what it holds, every
//     claudeRecheckEvery and at once when the login machine's token
//     changed, and puts that token there when the machine has another, or
//     none. A machine with a login of its own is left alone.
//   - The login machine's token ends within claudeRenewBefore: it takes
//     the login machine's lock if it is free (another bridge or a command
//     has it: that one serves every machine), starts the login machine,
//     has it renew from claudeRefreshBefore on, puts the new token into
//     every running machine with auth = claude and stops the login
//     machine.
//
// A renewal that fails is noted for the status (claudeFail) and tried
// again, the login machine left up, until one works: the sign-in holds for
// weeks, only the token expires.
func watchClaudeMachine(ctx context.Context, run claudeRun, vm string, on func() (bool, error), say func(string, ...any)) {
	w := &claudeWatch{run: run, vm: vm, on: on, say: say, o: sayOnce{say: say}, first: true}
	for {
		w.round(ctx)
		w.first = false
		select {
		case <-ctx.Done():
			w.end(ctx)
			return
		case <-time.After(claudePushEvery):
		}
	}
}

// end stops the login machine if this bridge started it and it may still
// run: no other may be left to do it.
func (w *claudeWatch) end(ctx context.Context) {
	if !w.mine {
		return
	}
	unlock, err := claudeLock(context.WithoutCancel(ctx), 10*time.Second)
	if err != nil {
		return // in use: its user stops it
	}
	defer unlock()
	if err := claudeLoginStop(ctx); err != nil {
		w.say("auth claude: stopping the login machine: %v", err)
	}
}

// failed notes a try that did not work, for the status and the log.
func (w *claudeWatch) failed(err error) {
	claudeFailNote(err, time.Now())
	w.o.err("renewing the login", err)
}

// look asks the machine what it holds and notes it for the status.
func (w *claudeWatch) look(ctx context.Context) bool {
	have, err := claudeLook(ctx, w.run)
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

// mark brings the machine's claudeMark in line with what it holds.
func (w *claudeWatch) mark() {
	if w.vm == "" {
		return
	}
	m, ok := claudeMarkLoad(w.vm)
	var err error
	switch {
	case w.have.Own:
		if !ok || !m.Own {
			err = claudeMarkSave(w.vm, claudeauth.Stamp{}, true)
		}
	case w.have.ID == "":
		if ok {
			err = claudeMarkRemove(w.vm)
		}
	case !ok || m.Own || m.ID != w.have.ID || m.Expires != w.have.ExpiresAt:
		err = claudeMarkSave(w.vm, w.have.Stamp, false)
	}
	if err != nil {
		w.say("auth claude: noting it: %v", err)
	}
}

// takeOut takes a login of ours out of the machine.
func (w *claudeWatch) takeOut(ctx context.Context) {
	removed, err := claudeRemove(ctx, w.run)
	if err != nil {
		if ctx.Err() == nil {
			w.old.note(err)
			w.o.err("taking the login out", err)
		}
		return
	}
	w.o.err("taking the login out", nil)
	if removed {
		w.say("auth claude: taken out of the machine")
	}
	if w.vm != "" {
		if err := claudeMarkRemove(w.vm); err != nil {
			w.say("auth claude: noting it: %v", err)
		}
	}
	w.have, w.ownSaid, w.seen, w.checked = claudeauth.Held{}, false, claudeauth.Stamp{}, true
}

// round is one look at the setting, the login machine's login and, when
// due, the machine.
func (w *claudeWatch) round(ctx context.Context) {
	if w.old {
		return // until the restart, which ends this bridge
	}
	want, err := w.on()
	if err != nil {
		w.o.err("reading the setting", err)
		return
	}
	w.o.err("reading the setting", nil)
	l, err := claudeShared()
	logged := err == nil
	if err != nil && !errors.Is(err, errNoLogin) {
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
		if m, marked := claudeNotes.markLoad(w.vm); w.have.ID != "" && !w.have.Own || !w.checked || marked && !m.Own {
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
			w.say("auth claude: %v", errOwnLogin)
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
func (w *claudeWatch) hand(ctx context.Context, t claudeauth.Token) {
	had := w.have
	changed, err := claudeHand(ctx, w.run, w.vm, t)
	switch {
	case errors.Is(err, errOwnLogin):
		w.have = claudeauth.Held{Own: true} // said by the next round
	case err != nil:
		if ctx.Err() == nil {
			w.old.note(err)
			w.o.err("handing on the login", err)
		}
	default:
		w.o.err("handing on the login", nil)
		switch {
		case had.ID != t.ID():
			w.say("auth claude: %s handed on", t)
		case changed:
			w.say("auth claude: %s put back: the copy in the machine had changed", t)
		}
		w.have, w.looked = claudeauth.Held{Stamp: t.Stamp()}, time.Now()
	}
}

// renew is the renewal's part of a round, l being the login machine's
// login: nothing while its token has more than claudeRenewBefore left, the
// login machine started (and its Claude Code updated, if due) from then
// on, a renewal from claudeRefreshBefore on, and the new token into every
// running machine before the login machine stops.
func (w *claudeWatch) renew(ctx context.Context, l claudeauth.Login) {
	now := time.Now()
	if l.Valid(now, claudeRenewBefore) {
		w.mine = false // renewed: who did it stopped the login machine
		return
	}
	if claudeEnded(l, now) {
		return // only a new login helps: vmchamp auth claude login
	}
	if l.Valid(now, claudeRefreshBefore) && w.ready == l.Stamp() {
		return // up, too early to renew
	}
	if f, ok := claudeFailLoad(); ok && now.Sub(f.Last) < claudeFailWait(f) {
		return
	}
	unlock, err := claudeLock(ctx, 0)
	if err != nil {
		// Busy: who has it renews for every machine.
		if !errors.Is(err, errClaudeBusy) && ctx.Err() == nil {
			w.o.err("the lock of the login machine", err)
		}
		return
	}
	defer unlock()
	// Another bridge or a command may have renewed it meanwhile.
	if l, err = claudeHostLogin(); err != nil || l.Valid(time.Now(), claudeRenewBefore) {
		return
	}
	run, started, err := claudeLoginRun(ctx)
	if err == nil && run == nil {
		err = errNoLoginMachine
	}
	if err != nil {
		if ctx.Err() == nil {
			w.failed(fmt.Errorf("starting the login machine: %w", err))
		}
		return
	}
	if started {
		w.mine = true
		w.say("auth claude: %s, near its end: login machine started", l.Token)
	}
	if l.Valid(time.Now(), claudeRefreshBefore) {
		// Up before Claude Code can renew; the time is the update's.
		w.ready = l.Stamp()
		claudeFailClear() // a start that failed before works now
		w.o.err("renewing the login", nil)
		switch line, err := claudeUpdateIfDue(ctx, run, nil); {
		case err != nil:
			w.say("auth claude: updating Claude Code: %v", err)
		case line != "":
			w.say("auth claude: Claude Code %s", line)
		}
		return
	}
	nl, rerr, err := claudeRenewTry(ctx, run)
	switch {
	case errors.Is(err, errNoLogin):
		// Logged out there: every bridge takes its machine's out.
		claudeFailClear()
		w.say("auth claude: %v: login taken back from the machines", err)
		w.stop(ctx, run)
	case err != nil:
		if ctx.Err() == nil {
			w.failed(err)
		}
	case !nl.Valid(time.Now(), claudeRenewBefore):
		// The login machine stays up: the next try needs no start.
		w.failed(cmp.Or(rerr, fmt.Errorf("claude %s in the login machine left the token as it was", strings.Join(claudeRefreshArgs, " "))))
	default:
		claudeFailClear()
		w.o.err("renewing the login", nil)
		w.say("auth claude: new %s", nl.Token)
		w.seen = nl.Stamp()
		w.hand(ctx, nl.Token)
		res, err := claudeSpread(ctx, nl.Token, w.vm)
		if err != nil && ctx.Err() == nil {
			w.say("auth claude: %v: their bridges hand it on", err)
		}
		for _, h := range res {
			switch {
			case errors.Is(h.err, errOwnLogin):
			case h.err != nil:
				w.say("auth claude: handing the login to %s: %v%s", h.name, h.err, triesAgain(h.err, ": "))
			case h.changed:
				w.say("auth claude: %s handed on to %s", nl.Token, h.name)
			}
		}
		w.stop(ctx, run)
	}
}

// stop ends this bridge's use of the login machine (loginDone).
func (w *claudeWatch) stop(ctx context.Context, run claudeRun) {
	n, err := loginDone(ctx, run, true, nil)
	if n.claude != "" {
		w.say("auth claude: Claude Code %s", n.claude)
	}
	for _, line := range n.codex.lines() {
		w.say("auth codex: %s", line)
	}
	if err != nil {
		w.say("auth claude: %v", err)
	}
	w.mine = false
}
