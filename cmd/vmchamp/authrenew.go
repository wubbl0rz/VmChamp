package main

// The login machine runs only while it is needed (vmchamp auth claude,
// auth.go): a renewal, the daily update of its Claude Code, a login, a
// logout. Nothing else starts it, and whoever used it stops it again.
//
// One user at a time (claudeLock). The bridge of each running machine with
// auth = claude runs watchClaudeRenew: claudeRenewBefore the host's token
// expires, one of them starts the login machine, so it is up when Claude
// Code can renew (claude doctor: in the token's last 5 minutes), and has it
// renew from claudeRefreshBefore on. A try that fails is noted for the
// status (claudeFail) and tried again, the login machine left up, until one
// works: the sign-in holds for weeks, only the token expires. Without such
// a machine running nothing happens; the next start of one renews
// (claudeStartRenew).

import (
	"cmp"
	"context"
	"encoding/json"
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

// claudeLockWait is how long a command waits for the login machine while
// another uses it.
var claudeLockWait = 3 * time.Minute

// errClaudeBusy: another process uses the login machine.
var errClaudeBusy = errors.New("the login machine is in use (a renewal, or another vmchamp auth claude command): try again in a minute")

// errNoLoginMachine: there is no login machine to renew in.
var errNoLoginMachine = fmt.Errorf("no login machine %s: vmchamp auth claude login", authName)

// claudeLock makes this process the one user of the login machine: an
// flock in the host's AuthDir, gone with the process. It waits up to wait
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
	p := authProject()
	m, err := authMachine(ctx, p)
	if err != nil || m == nil {
		return nil, false, err
	}
	if m.State != "running" {
		if err := vmchampSelf(ctx, "start", "-m", authName, "--detach"); err != nil {
			return nil, false, err
		}
		if m, err = authMachine(ctx, p); err != nil {
			return nil, false, err
		}
		if m == nil {
			return nil, false, fmt.Errorf("the login machine %s is not there after its start", authName)
		}
		started = true
	}
	return claudeRunner(engine.BackendOf(m), p), started, nil
}

// claudeStopWait bounds the login machine's stop.
const claudeStopWait = 2 * time.Minute

// claudeLoginStop stops the login machine; also when ctx has ended (a
// bridge that goes must not leave it running).
var claudeLoginStop = func(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), claudeStopWait)
	defer cancel()
	return vmchampSelfQuiet(ctx, "stop", "-m", authName)
}

// claudeEnded tells whether the sign-in has ended (claudeEndsFile): only a
// new login helps then, no renewal.
func claudeEnded(now time.Time) bool {
	path, err := claudeEndsFile()
	if err != nil {
		return false
	}
	ends, err := claudeauth.LoadEnds(path)
	return err == nil && !ends.After(now)
}

// claudeTakeBack removes the host's token and sign-in end: the login
// machine has no login any more, the machines' bridges take theirs out.
func claudeTakeBack() (had bool) {
	if path, err := claudeTokenFile(); err == nil {
		had = os.Remove(path) == nil
	}
	if path, err := claudeEndsFile(); err == nil {
		os.Remove(path)
	}
	return had
}

// claudeFail is a renewal that does not work, for the status: since when,
// the last try and what it said. No secret: errors never hold a token.
type claudeFail struct {
	Since time.Time `json:"since"`
	Last  time.Time `json:"last"`
	What  string    `json:"what"`
}

func claudeFailFile() (string, error) { return authFile("claude-renew-failed") }

// claudeFailLoad is the noted failure; ok is false without one.
func claudeFailLoad() (f claudeFail, ok bool) {
	path, err := claudeFailFile()
	if err != nil {
		return f, false
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4<<10 {
		return f, false
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &f) != nil || f.Last.IsZero() {
		return claudeFail{}, false
	}
	return f, true
}

// claudeFailNote notes that a renewal failed with err at now. A failure
// noted long ago (no try since twice the slow pace) is another story: this
// one starts anew.
func claudeFailNote(err error, now time.Time) {
	path, perr := claudeFailFile()
	if perr != nil {
		return
	}
	f, ok := claudeFailLoad()
	if !ok || now.Sub(f.Last) > 2*claudeRenewSlowGap {
		f.Since = now.UTC()
	}
	f.Last = now.UTC()
	f.What = fmt.Sprintf("%.300s", err.Error())
	b, _ := json.Marshal(f)
	fsutil.WriteFile(path, append(b, '\n'), 0o600)
}

// claudeFailClear: the renewal works again.
func claudeFailClear() {
	if path, err := claudeFailFile(); err == nil {
		os.Remove(path)
	}
}

// claudeFailWait is how long after f's last try the next one comes.
func claudeFailWait(f claudeFail) time.Duration {
	if f.Last.Sub(f.Since) >= claudeRenewSlowAfter {
		return claudeRenewSlowGap
	}
	return claudeRenewGap
}

// claudeVersionFile is the version of the login machine's Claude Code as
// last seen (the status reads it: the login machine is stopped), 0600.
func claudeVersionFile() (string, error) { return authFile("claude-version") }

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
func claudeUpdateIfDue(ctx context.Context, run claudeRun) (line string, err error) {
	now := time.Now()
	if !claudeUpdateDue(now) || now.Sub(claudeUpdateTried) < claudeUpdateRetry {
		return "", nil
	}
	claudeUpdateTried = now
	return claudeUpdateNow(ctx, authProject(), run)
}

// claudeDone ends a use of the running login machine, the lock held: the
// daily update of its Claude Code if due (updated: what it changed), its
// version noted, then it stops. err is what failed of it.
func claudeDone(ctx context.Context, run claudeRun) (updated string, err error) {
	if ctx.Err() == nil {
		line, uerr := claudeUpdateIfDue(ctx, run)
		if uerr != nil {
			err = fmt.Errorf("updating Claude Code in the login machine: %w", uerr)
		}
		updated = line
		claudeVersionNote(ctx, run)
	}
	if serr := claudeLoginStop(ctx); serr != nil {
		err = errors.Join(err, fmt.Errorf("stopping the login machine: %w", serr))
	}
	return updated, err
}

// claudeRenewer is a machine's bridge's part in renewing the host's token
// (watchClaudeRenew).
type claudeRenewer struct {
	on  func() (bool, error) // the machine's setting auth has claude
	say func(string, ...any)
	// mine: this bridge started the login machine and it was not stopped
	// since, as far as it knows; it stops it when it goes.
	mine bool
	// ready is the token the login machine was last got ready for.
	ready claudeauth.Token
	o     sayOnce
}

// watchClaudeRenew has the login machine renew the host's token while a
// machine with auth = claude runs (on), until ctx ends.
func watchClaudeRenew(ctx context.Context, on func() (bool, error), say func(string, ...any)) {
	r := &claudeRenewer{on: on, say: say, o: sayOnce{say: say}}
	for {
		r.round(ctx)
		select {
		case <-ctx.Done():
			r.end(ctx)
			return
		case <-time.After(claudeRenewEvery):
		}
	}
}

// end stops the login machine if this bridge started it and it may still
// run: no other may be left to do it.
func (r *claudeRenewer) end(ctx context.Context) {
	if !r.mine {
		return
	}
	unlock, err := claudeLock(context.WithoutCancel(ctx), 10*time.Second)
	if err != nil {
		return // in use: its user stops it
	}
	defer unlock()
	if err := claudeLoginStop(ctx); err != nil {
		r.say("auth claude: stopping the login machine: %v", err)
	}
}

// failed notes a try that did not work, for the status and the log.
func (r *claudeRenewer) failed(err error) {
	claudeFailNote(err, time.Now())
	r.o.err("renewing the login", err)
}

// round is one look: nothing while the token has more than
// claudeRenewBefore left, the login machine started (and its Claude Code
// updated, if due) from then on, a renewal from claudeRefreshBefore on.
func (r *claudeRenewer) round(ctx context.Context) {
	if want, err := r.on(); err != nil || !want {
		return
	}
	path, err := claudeTokenFile()
	if err != nil {
		return
	}
	t, err := claudeauth.Load(path)
	now := time.Now()
	if err != nil || claudeEnded(now) {
		return // no login to renew: vmchamp auth claude login
	}
	if t.Valid(now, claudeRenewBefore) {
		r.mine = false // renewed: who did it stopped the login machine
		return
	}
	if t.Valid(now, claudeRefreshBefore) && r.ready.Same(t) {
		return // up, too early to renew
	}
	if f, ok := claudeFailLoad(); ok && now.Sub(f.Last) < claudeFailWait(f) {
		return
	}
	unlock, err := claudeLock(ctx, 0)
	if err != nil {
		if !errors.Is(err, errClaudeBusy) && ctx.Err() == nil {
			r.o.err("the login machine's lock", err)
		}
		return
	}
	defer unlock()
	// Another bridge or a command may have renewed it meanwhile.
	if t, err = claudeauth.Load(path); err != nil || t.Valid(time.Now(), claudeRenewBefore) {
		return
	}
	run, started, err := claudeLoginRun(ctx)
	if err == nil && run == nil {
		err = errNoLoginMachine
	}
	if err != nil {
		if ctx.Err() == nil {
			r.failed(fmt.Errorf("starting the login machine: %w", err))
		}
		return
	}
	if started {
		r.mine = true
		r.say("auth claude: %s, near its end: login machine started", t)
	}
	if t.Valid(time.Now(), claudeRefreshBefore) {
		// Up before Claude Code can renew; the time is the update's.
		r.ready = t
		claudeFailClear() // a start that failed before works now
		r.o.err("renewing the login", nil)
		switch line, err := claudeUpdateIfDue(ctx, run); {
		case err != nil:
			r.say("auth claude: updating Claude Code: %v", err)
		case line != "":
			r.say("auth claude: Claude Code %s", line)
		}
		return
	}
	tok, rerr, err := claudeRenewTry(ctx, run)
	switch {
	case errors.Is(err, errNoLogin):
		claudeFailClear()
		if claudeTakeBack() {
			r.say("auth claude: %v: token taken back from the machines", errNoLogin)
		}
		r.stop(ctx, run)
	case err != nil:
		if ctx.Err() == nil {
			r.failed(err)
		}
	case !tok.Valid(time.Now(), claudeRenewBefore):
		// The login machine stays up: the next try needs no start.
		r.failed(cmp.Or(rerr, fmt.Errorf("claude %s in the login machine left the token as it was", strings.Join(claudeRefreshArgs, " "))))
	default:
		claudeFailClear()
		r.o.err("renewing the login", nil)
		r.say("auth claude: new %s", tok)
		r.stop(ctx, run)
	}
}

// stop ends this renewal's use of the login machine (claudeDone).
func (r *claudeRenewer) stop(ctx context.Context, run claudeRun) {
	updated, err := claudeDone(ctx, run)
	if updated != "" {
		r.say("auth claude: Claude Code %s", updated)
	}
	if err != nil {
		r.say("auth claude: %v", err)
	}
	r.mine = false
}

// claudeStartRenew renews the login for a machine's start, in
// claudeStartWait: the login machine is started, renews, and stops again.
// Another's renewal meanwhile (a bridge's) is waited for and taken.
func claudeStartRenew(ctx context.Context, out startOut) (claudeauth.Token, error) {
	wctx, cancel := context.WithTimeout(ctx, claudeStartWait)
	defer cancel()
	resume := out.Pause() // the login machine's start shows its own lines
	defer resume()
	unlock, err := claudeLock(wctx, claudeStartWait)
	if err != nil {
		return claudeauth.Token{}, err
	}
	defer unlock()
	if path, err := claudeTokenFile(); err == nil {
		if t, err := claudeauth.Load(path); err == nil && t.Valid(time.Now(), claudeRefreshBefore) {
			return t, nil
		}
	}
	run, _, err := claudeLoginRun(wctx)
	if err != nil {
		return claudeauth.Token{}, err
	}
	if run == nil {
		return claudeauth.Token{}, errNoLoginMachine
	}
	defer func() {
		// What an update changed is the status's; a failure is said.
		if _, err := claudeDone(ctx, run); err != nil {
			out.Warn("auth claude: %v", err)
		}
	}()
	t, err := claudeRenew(wctx, run)
	switch {
	case errors.Is(err, errNoLogin):
		claudeTakeBack()
		return t, errNotLoggedIn
	case err != nil:
		claudeFailNote(err, time.Now())
	default:
		claudeFailClear()
	}
	return t, err
}
