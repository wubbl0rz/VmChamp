package bridge

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Config is what Run needs.
type Config struct {
	SSH   []string // argv of the management ssh, which runs `vmchamp-open --serve`
	Alias string   // ssh alias of the machine, for Editor.Args
	// OpenCheck tells why an editor must not go to Alias now (nil: it
	// may; nil func: always): e.g. the alias reaches another setup's
	// machine of the same name. Its error goes back to vmchamp-open.
	OpenCheck func() error
	// Editor finds the editor for each request, given its Editor (Pick
	// with EditorEnv): one installed after start counts.
	Editor func(want string) (ed Editor, prog string, choices []string, err error)
	// Running tells whether the machine still runs, also while it reboots
	// inside (nil: Run ends after the first session). An error means "not
	// known" (engine slow or failed), not "stopped": Run asks again with
	// backoff, up to StateWait (then ErrNoState).
	Running func() (bool, error)
	// Answers tells whether its sshd answers (nil: always): after a
	// session, Run waits for it before the next one, up to AnswerWait.
	Answers func() bool
	// Paused tells whether the machine is paused (nil: never): Run waits
	// for a paused one beyond AnswerWait. Running should be true for it.
	Paused func() bool
	Log    io.Writer // what happens, one line each, with a time
	// Now is the clock of the request rate limits (nil: time.Now). Tests
	// set it so the rates do not depend on machine speed or -race.
	Now func() time.Time
	// Forward is the argv of an ssh that forwards as `ssh -L spec` does
	// and runs until killed; nil refuses forwards.
	Forward func(spec string) []string
	// Fetch is the argv of an ssh that prints what vmchamp-copy id wants
	// copied (`vmchamp-open --copied id`). Clipboard finds the host command
	// that puts its stdin into the clipboard, and whether copies are quiet
	// (no Notice; setting clipboard quiet). Either nil refuses copies.
	Fetch     func(id string) []string
	Clipboard func() (argv []string, quiet bool, err error)
	// Ready, if set, is told when a session's --serve says it is ready
	// (true) and when that session ends (false).
	Ready func(bool)
	// SetClock, if set, sets the machine's clock to the host's when it is
	// off by more than a moment; it returns the offset (machine minus
	// host) and whether it set it. Run calls it when a session is ready,
	// after the host slept or its clock jumped, and every ClockEvery (see
	// clockWatch). Nil for a container: it shares the host's clock.
	SetClock func(ctx context.Context) (off time.Duration, set bool, err error)
	// ClockEvery is how often SetClock runs while a session serves and
	// nothing else made it run (0: ClockEvery).
	ClockEvery time.Duration
	// Net answers a net request (vmchamp-info filter): JSON of what it
	// asks for, read on the host only (an ask records an ask, never a rule); nil refuses them.
	Net func(ctx context.Context, req Request) (string, error)

	// Name is the machine's name for the host: the forwards' URLs
	// (ForwardURL) and the notices' titles (NoticeTitle).
	Name string
	// Notice, if set, shows a notice to the user (Desktop.Notice): of
	// vmchamp-notify, and that the machine set the clipboard (unless
	// Clipboard says quiet). It is the way it went (NoticeDBus,
	// NoticePty with the pty, NoticeNone) and, for none, why; it may
	// take a few seconds. Nil: nobody to tell.
	Notice func(title, body string) (way, why string)
	// Popup, if set, shows a notify request that asks for it in the
	// host's own window (Desktop.Popup): label and body are
	// NoticeLabel's and NoticeText's. It is NoticePopup once the window
	// shows, else NoticeNone and why (the request then goes to Notice);
	// done gets what the user did once the window is gone.
	Popup func(label, body string, done func(result string)) (way, why string)
	// Confirm answers a confirm request (vmchamp-confirm) with the code
	// typed: what became of it. nil: "none".
	Confirm func(code string) string
	// NotifyOn tells whether the machine's notices are on (setting
	// notify), asked at each; nil: on. An error is taken as off.
	NotifyOn func() (bool, error)
	// BootID, if set, reads the machine's boot id on the host side (as
	// root, through the engine), not from the bridge. Only if it changed
	// since the first session does a "rebooted" (or a "ready" with another
	// boot) end Run with ErrRebooted: any process of the machine's user can
	// write such a line, only a real reboot changes the boot id (audit B6,
	// LV-7). Nil: the machine's word is taken.
	BootID func(ctx context.Context) (string, error)
	// Claim, if set, claims a host port for a forward before its ssh
	// listens there (netd.Ports.Claim), so no machine reaches it through
	// netd's host alias (audit LV-1). release ends the claim after the
	// forward ended. An error refuses the forward.
	Claim func(port int) (release func(), err error)
	// OnForwards, if set, is told the forwards after each change (for
	// vmchamp status), by host port; the last call before Run returns.
	OnForwards func([]Fwd)
}

// Net requests answered per second, after a burst of netBurst; how
// long one may take.
const netBurst, netRate, netWait = 30, 5, 10 * time.Second

// clipNotesQueue is how many clipboard notices wait to be shown; more
// are dropped.
const clipNotesQueue = 8

// Backoff between ssh runs, doubling from backoffMin. Only a session that
// served for stableSession after "ready" resets it, not a bare "ready" nor
// a quiet sshd: else the machine could end each session at once and make
// the bridge reconnect (log, ask the engine) as fast as it can (audit B6).
var backoffMin, backoffMax = 100 * time.Millisecond, 30 * time.Second

// stableSession is how long a session must have served
// to start the backoff over.
var stableSession = 30 * time.Second

// How often Run asks whether the machine answers again, and for how long.
var answerPoll, AnswerWait = 200 * time.Millisecond, 2 * time.Minute

// StateWait is how long Run asks again for a machine state it cannot
// learn (Config.Running fails: a slow or hung engine) before it ends with
// ErrNoState; the pause between two asks doubles from answerPoll up to
// stateRetryMax.
var StateWait, stateRetryMax = 2 * time.Minute, 5 * time.Second

// ErrRebooted ends Run once the machine's boot id changed since the first
// session; the caller sets it up again (vmchamp start) with a new bridge.
var ErrRebooted = errors.New("the machine rebooted inside")

// ErrNoAnswer is how Run ends when the machine still runs but its sshd
// does not answer for AnswerWait (hung, or booting for that long).
var ErrNoAnswer = errors.New("the machine runs but does not answer")

// ErrNoState is how Run ends when it could not learn whether the machine
// runs for StateWait: the caller looks again (it may have stopped to
// reboot).
var ErrNoState = errors.New("the machine state is not known")

// Codes of vmchamp-confirm taken per second, after a burst of
// ConfirmBurst: six a minute, more than a user types, far fewer than
// guessing a code needs (sshagent.Guard limits the guesses themselves).
const ConfirmBurst, ConfirmRate = 6, 0.1

// Editors started per second, after a burst of openBurst.
const openBurst, openRate = 3, 1

// stderrMax is how much of the ssh's stderr one run logs: the machine
// controls it.
const stderrMax = 16 << 10

// Run serves requests until ctx ends or the machine is gone. It runs
// c.SSH, reads requests from its stdout (lines of at most MaxLine, see
// Parse), handles them rate limited without waiting for editors, and
// answers on the ssh's stdin. When the ssh ends while c.Running(), it
// starts it again once the machine answers, with backoff. The first
// session's boot goes along to every later one, so any reboot inside ends
// Run with ErrRebooted, also one ssh did not notice. ErrNoAnswer: see
// AnswerWait. Forwards end with Run. With SetClock it keeps the machine's
// clock in step (clockWatch).
func Run(ctx context.Context, c Config) error {
	if len(c.SSH) == 0 {
		return errors.New("bridge: no ssh command")
	}
	if c.Editor == nil {
		return errors.New("bridge: no editor lookup")
	}
	// Fail now, not on the first request.
	if !plainAlias(c.Alias) {
		return fmt.Errorf("bridge: %q is not a plain ssh alias", c.Alias)
	}
	if c.Log == nil {
		c.Log = io.Discard
	}
	s := &server{c: c, log: &logger{w: c.Log}, opens: newLimiter(openBurst, openRate), copies: newLimiter(CopyBurst, CopyRate),
		notices: newLimiter(NotifyBurst, NotifyRate), confirms: newLimiter(ConfirmBurst, ConfirmRate), nets: newLimiter(netBurst, netRate), bootChecks: newLimiter(bootBurst, bootRate), fwds: map[int]*forward{}, served: newGate()}
	defer s.log.close() // last: after the forwards ended
	if c.Notice != nil {
		// The clipboard's notices, in order, without holding up the copy.
		s.clipNotes = make(chan [2]string, clipNotesQueue)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for n := range s.clipNotes {
				c.Notice(n[0], n[1])
			}
		}()
		defer func() { close(s.clipNotes); <-done }()
	}
	var cancel context.CancelFunc
	s.fwdCtx, cancel = context.WithCancel(ctx)
	defer s.stopForwards(cancel)
	if c.SetClock != nil {
		s.clockKick = make(chan struct{}, 1)
		cctx, cancel := context.WithCancel(ctx)
		var wg sync.WaitGroup
		wg.Go(func() { s.clockWatch(cctx) })
		defer wg.Wait()
		defer cancel()
	}
	wait := backoffMin
	for {
		ready, rebooted, err := s.session(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if rebooted != "" {
			s.log.printf("machine rebooted inside (boot %.8s, was %.8s), bridge ends", rebooted, s.boot)
			return ErrRebooted
		}
		s.log.printf("ssh ended: %v", err)
		_, err = s.waitAnswer(ctx)
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, errGone):
			s.log.printf("machine gone, bridge ends")
			return nil
		case errors.Is(err, ErrNoState):
			s.log.printf("machine state not known for %s, bridge ends", StateWait)
			return err
		case err != nil:
			s.log.printf("machine runs but did not answer for %s, bridge ends", AnswerWait)
			return err
		}
		if ready && s.servedFor >= stableSession {
			wait = backoffMin
		}
		s.log.printf("reconnecting in %s", wait)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		wait = min(2*wait, backoffMax)
	}
}

// errGone: the machine no longer runs.
var errGone = errors.New("the machine is gone")

// waitAnswer waits after a session until the machine answers (Answers)
// while it runs (Running): errGone once it does not, ErrNoAnswer after
// AnswerWait. down tells whether it did not answer at first. An unknown
// state is asked again with backoff, up to StateWait (then ErrNoState);
// that time does not count against AnswerWait.
func (s *server) waitAnswer(ctx context.Context) (down bool, err error) {
	deadline := time.Now().Add(AnswerWait)
	paused := false
	var unknown time.Time // since when the state is not known; zero: known
	retry := answerPoll
	for {
		poll := answerPoll
		running, err := false, error(nil)
		if s.c.Running != nil {
			running, err = s.c.Running()
		}
		switch {
		case err != nil:
			if unknown.IsZero() {
				unknown = time.Now()
				retry = answerPoll
				s.log.printf("machine state not known (%v), asking again", err)
			}
			if time.Since(unknown) >= StateWait {
				return down, fmt.Errorf("%w: %w", ErrNoState, err)
			}
			poll = retry
			retry = min(2*retry, stateRetryMax)
		case !running:
			return down, errGone
		default:
			if !unknown.IsZero() {
				s.log.printf("machine state known again after %s: it runs", ui.Dur(time.Since(unknown)))
				deadline = deadline.Add(time.Since(unknown))
				unknown = time.Time{}
			}
			if s.c.Answers == nil || s.c.Answers() {
				if down {
					s.log.printf("machine answers again")
				}
				return down, nil
			}
			switch {
			case s.c.Paused != nil && s.c.Paused():
				if !paused {
					s.log.printf("machine is paused, waiting for it")
				}
				paused = true
				deadline = time.Now().Add(AnswerWait)
			case !down:
				s.log.printf("machine does not answer, waiting for it")
			}
			down = true
			if time.Now().After(deadline) {
				return down, ErrNoAnswer
			}
		}
		select {
		case <-ctx.Done():
			return down, ctx.Err()
		case <-time.After(poll):
		}
	}
}

type server struct {
	c       Config
	log     *logger
	opens   *limiter // the editors and forwards started
	copies  *limiter // the copies into the clipboard
	notices *limiter // the notices of vmchamp-notify
	// noticesDropping: notices are dropped since the last one shown
	// (one log line for all of them).
	noticesDropping bool
	clipNotes       chan [2]string // the clipboard's notices, title and body, to show
	confirms        *limiter       // the codes of vmchamp-confirm taken
	nets            *limiter       // the net requests answered
	bootChecks      *limiter       // the boot ids read for a "rebooted" (confirmReboot)
	hostBoot        string         // the boot id BootID read at the first session's ready
	fwdNoteMu       sync.Mutex

	fwdCtx context.Context // the forwards' ssh run in it
	fwdMu  sync.Mutex
	fwds   map[int]*forward // by host port

	boot      string        // the machine's boot id, from the first session
	served    *gate         // open while a session serves the machine's boot
	readyAt   time.Time     // when the last session said it is ready
	servedFor time.Duration // how long it served, until its stdout ended
	clockKick chan struct{} // kickClock's, nil without SetClock
}

// gate is open or shut.
type gate struct {
	mu   sync.Mutex
	open bool
}

func newGate() *gate { return &gate{} }

func (g *gate) set(open bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.open = open
}

func (g *gate) isOpen() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.open
}

// session runs the ssh once and serves its stdout until it ends. ready
// tells whether --serve said it listens, rebooted the machine's new boot
// id if it booted anew since s.boot (then it served nothing).
func (s *server) session(ctx context.Context) (ready bool, rebooted string, err error) {
	argv := s.c.SSH
	if s.boot != "" {
		// ValidBoot: hex and dashes, nothing the remote shell takes apart.
		argv = append(slices.Clip(argv), s.boot)
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	// Open until the session ends: its EOF is what ends --serve.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return false, "", err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, "", err
	}
	cmd.Stderr = &stderrLog{log: s.log, left: stderrMax}
	// Something in the machine keeping the pipes open must not keep Wait.
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return false, "", err
	}
	s.log.printf("ssh started")
	aw := newAnswers(stdin, s.log)
	ready, rebooted = s.serve(stdout, aw)
	aw.close()
	s.servedFor = 0
	if ready {
		s.servedFor = time.Since(s.readyAt)
	}
	if ready {
		s.served.set(false)
		if s.c.Ready != nil {
			s.c.Ready(false)
		}
	}
	if rebooted != "" {
		// Its stdin's EOF ends --serve, if it serves at all.
		stdin.Close()
	}
	return ready, rebooted, cmd.Wait()
}

// serve reads requests from r until it ends, and answers them on w. It
// serves only after --serve said it is ready, in s.boot (the first
// session's): a machine that booted anew since ends it at once, rebooted
// is then its boot id.
func (s *server) serve(r io.Reader, w io.Writer) (ready bool, rebooted string) {
	br := bufio.NewReaderSize(r, MaxLine)
	tooLong := false // in a line longer than MaxLine, dropping it
	for {
		b, err := br.ReadSlice('\n')
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			if !tooLong {
				s.log.requestf("dropped a line longer than %d bytes", MaxLine)
			}
			tooLong = true
			continue
		case err != nil:
			// EOF or a read error; an unterminated last line is dropped.
			return ready, ""
		case tooLong:
			tooLong = false
			continue
		}
		line := string(b[:len(b)-1])
		req, err := Parse(line)
		switch {
		case errors.Is(err, ErrNoise):
			continue
		case err != nil:
			s.log.requestf("dropped %s: %v", quote(line), err)
		case req.Op == "rebooted" && s.boot != "",
			req.Op == "ready" && s.boot != "" && req.Boot != s.boot:
			if s.confirmReboot(req.Boot) {
				return ready, req.Boot
			}
			continue
		case req.Op == "rebooted":
			s.log.requestf("dropped %s: the first session has no boot to compare", quote(line))
			continue
		case req.Op == "ready":
			if !ready {
				first := s.boot == ""
				if first {
					s.boot = req.Boot
				}
				s.readyAt = time.Now()
				s.log.printf("connected to the machine")
				s.served.set(true)
				if s.c.Ready != nil {
					s.c.Ready(true)
				}
				s.kickClock()
				if first {
					// The host's own look, for confirmReboot; after Ready
					// so start need not wait. Later sessions pass it on
					// too: a "ready" forged by another process must not
					// stay the boot of record.
					s.hostBoot = s.readBoot()
					s.boot = cmp.Or(s.hostBoot, s.boot)
				}
			}
			ready = true
			continue
		case !ready:
			s.log.requestf("dropped %s: before ready", quote(line))
			continue
		case req.Op == "copy":
			err = s.copy(req.ID)
		case req.Op == "notify":
			var way string
			way, err = s.notify(req)
			if err == nil {
				w.Write([]byte(AnswerText(req.ID, way)))
				continue
			}
		case req.Op == "confirm":
			var text string
			text, err = s.confirm(req)
			if err == nil {
				w.Write([]byte(AnswerText(req.ID, text)))
				continue
			}
		case req.Op == "net":
			var text string
			text, err = s.net(req)
			if err == nil {
				w.Write([]byte(AnswerText(req.ID, text)))
				continue
			}
		case req.Op != "open":
			var text string
			text, err = s.forwardOp(req)
			if err == nil && text != "" {
				w.Write([]byte(AnswerText(req.ID, text)))
				continue
			}
		default:
			var choices []string
			choices, err = s.open(req)
			if choices != nil && req.ID != "" {
				w.Write([]byte(Choose(req.ID, choices)))
				continue
			}
		}
		if req.ID != "" {
			w.Write([]byte(Answer(req.ID, s.forMachine(req.ID, err))))
		}
	}
}

// The boot ids read for lines that say the machine rebooted
// (confirmReboot): bootBurst at once, then bootRate a second.
const bootBurst, bootRate = 3, 0.1

// bootWait bounds one Config.BootID.
var bootWait = 15 * time.Second

// readBoot is the machine's boot id by Config.BootID, "" without one or
// if it fails (logged).
func (s *server) readBoot() string {
	if s.c.BootID == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(s.fwdCtx, bootWait)
	defer cancel()
	id, err := s.c.BootID(ctx)
	if err == nil && !ValidBoot(id) {
		err = fmt.Errorf("not a boot id: %s", quote(id))
	}
	if err != nil {
		s.log.printf("reading the boot id of the machine: %v", err)
		return ""
	}
	return id
}

// confirmReboot tells whether the machine really booted anew, as a line
// from it claims: by Config.BootID, not the machine's word, which any of
// its processes can forge. Without BootID it takes the word. A line it
// does not believe is logged and ignored; the session goes on.
func (s *server) confirmReboot(claimed string) bool {
	if s.c.BootID == nil {
		return true
	}
	if !s.bootChecks.allow(s.now()) {
		s.log.requestf("machine says it rebooted (boot %.8s), not checked: too many such lines", claimed)
		return false
	}
	now := s.readBoot()
	was := cmp.Or(s.hostBoot, s.boot)
	switch {
	case now == "":
		s.log.requestf("machine says it rebooted (boot %.8s), but its boot id could not be read: not believed", claimed)
		return false
	case now == was:
		s.log.requestf("machine says it rebooted (boot %.8s), but its boot id is still %.8s: ignored", claimed, was)
		return false
	}
	return true
}

// answerQueue is how many answers wait for the machine to read them;
// more are dropped.
const answerQueue = 64

// answers writes to the ssh's stdin in its own goroutine, so a machine
// that stops reading loses answers but never blocks the serve loop: past
// answerQueue waiting, Write drops them, logged (audit B7).
type answers struct {
	ch   chan []byte
	log  *logger
	done chan struct{}
}

func newAnswers(w io.Writer, log *logger) *answers {
	a := &answers{ch: make(chan []byte, answerQueue), log: log, done: make(chan struct{})}
	go func() {
		defer close(a.done)
		for b := range a.ch {
			if _, err := w.Write(b); err != nil {
				for range a.ch {
				}
				return
			}
		}
	}()
	return a
}

// Write queues b, a whole answer; it never blocks.
func (a *answers) Write(b []byte) (int, error) {
	select {
	case a.ch <- b:
	default:
		a.log.requestf("dropped an answer: the machine does not read them (%d waiting)", answerQueue)
	}
	return len(b), nil
}

// close ends the writer once the queued answers are written, or their
// pipe closes (the session's end closes it): it does not wait.
func (a *answers) close() { close(a.ch) }

// open starts the editor for path without waiting for it: in its own
// session, so that it outlives the bridge, and with nothing of the
// bridge's stdio. The error is for vmchamp-open; choices, the editors to
// choose from, mean nothing was started.
func (s *server) open(req Request) (choices []string, err error) {
	path := req.Path
	ed, prog, choices, err := s.c.Editor(req.Editor)
	if err != nil {
		s.log.requestf("not opening %q: %v", path, err)
		return nil, err
	}
	if choices != nil {
		s.log.requestf("asking which editor for %q: %s", path, strings.Join(choices, ", "))
		return choices, nil
	}
	if s.c.OpenCheck != nil {
		if err := s.c.OpenCheck(); err != nil {
			s.log.requestf("not opening %q: %v", path, err)
			return nil, err
		}
	}
	argv, err := ed.Args(prog, s.c.Alias, path)
	if err != nil {
		s.log.requestf("not opening %q: %v", path, err)
		return nil, err
	}
	// Only starts count: a refusal or a choice starts nothing.
	if !s.opens.allow(s.now()) {
		err = errors.New("too many requests, try again in a moment")
		s.log.requestf("dropped open %q: %v", path, err)
		return nil, err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	// Stdin, Stdout and Stderr stay nil: /dev/null.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		s.log.requestf("starting %s: %v", argv[0], err)
		return nil, fmt.Errorf("cannot start %s on the host; vmchamp logs --bridge there says why", ed.Name)
	}
	s.log.requestf("opened %q in %s: %q", path, ed.Name, argv)
	go cmd.Wait() // reaps it
	return nil, nil
}

// confirm answers a confirm request with what became of its code
// (Config.Confirm): at most ConfirmBurst, then ConfirmRate a second. One
// over that is refused before its code is looked at.
func (s *server) confirm(req Request) (string, error) {
	if !s.confirms.allow(s.now()) {
		err := errors.New("too many requests, try again in a moment")
		s.log.requestf("dropped confirm request %s: %v", req.ID, err)
		return "", err
	}
	text := "none"
	if s.c.Confirm != nil {
		text = s.c.Confirm(req.Text)
	}
	s.log.requestf("confirm: %s", text)
	return text, nil
}

// net answers a net request with c.Net's JSON: at most netBurst, then
// netRate a second, each within netWait, at most MaxNetAnswer bytes.
func (s *server) net(req Request) (string, error) {
	if s.c.Net == nil {
		return "", errors.New("this vmchamp on the host has no network views")
	}
	if !s.nets.allow(s.now()) {
		err := errors.New("too many requests, try again in a moment")
		s.log.requestf("dropped net %s request %s: %v", req.Net, req.ID, err)
		return "", err
	}
	ctx, cancel := context.WithTimeout(s.fwdCtx, netWait)
	defer cancel()
	text, err := s.c.Net(ctx, req)
	switch {
	case err != nil:
		s.log.requestf("net %s request %s: %v", req.Net, req.ID, err)
		return "", err
	case len(text) > MaxNetAnswer:
		s.log.requestf("net %s request %s: %d bytes, more than %d", req.Net, req.ID, len(text), MaxNetAnswer)
		return "", errors.New("the answer is too long")
	}
	return text, nil
}

// forMachine is err as the machine gets it (ForMachine); when that
// leaves something out, the log has it in full.
func (s *server) forMachine(id string, err error) error {
	if err == nil {
		return nil
	}
	m := ForMachine(err.Error())
	if m == err.Error() {
		return err
	}
	s.log.requestf("request %s failed: %v", id, err)
	return errors.New(m)
}

// quote quotes a line from the machine for the log, cut short.
func quote(s string) string {
	const max = 120
	if len(s) > max {
		return fmt.Sprintf("%q…", s[:max])
	}
	return fmt.Sprintf("%q", s)
}

// logger writes timestamped lines to w from several goroutines. Both
// kinds are rate limited, as the machine can trigger either: printf for
// lifecycle (ssh started/ended, reconnects; ~100 a minute), requestf for
// what the machine asks (requests, stderr; one a second past a burst).
// Drops are counted and noted at most every dropNoteEvery.
type logger struct {
	mu   sync.Mutex
	w    io.Writer
	life drops // printf's
	req  drops // requestf's
	note *time.Timer
}

// drops is one kind of line of a logger: its limiter and what it dropped.
type drops struct {
	lim     *limiter
	dropped int       // since the last note
	since   time.Time // the first of them
}

// The burst and rate of requestf.
const logBurst, logRate = 20, 1

// The burst and rate of printf, the lifecycle lines: ~100 a minute.
var lifeBurst, lifeRate = 100.0, 100.0 / 60

var dropNoteEvery = 10 * time.Second

func (l *logger) printf(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.life.lim == nil {
		l.life.lim = newLimiter(lifeBurst, lifeRate)
	}
	l.limited(&l.life, fmt.Sprintf(format, a...))
}

func (l *logger) requestf(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.req.lim == nil {
		l.req.lim = newLimiter(logBurst, logRate)
	}
	l.limited(&l.req, fmt.Sprintf(format, a...))
}

// limited writes text if d's limiter lets it through, else counts it in
// d and sees that a note comes.
func (l *logger) limited(d *drops, text string) {
	now := time.Now()
	if d.lim.allow(now) {
		l.line(now, text)
		return
	}
	if d.dropped == 0 {
		d.since = now
	}
	d.dropped++
	if l.note == nil {
		l.note = time.AfterFunc(dropNoteEvery, l.flush)
	}
}

// flush writes the notes on the lines dropped, if any.
func (l *logger) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.note = nil
	l.dropNotes(time.Now())
}

// close writes the last notes and stops their timer.
func (l *logger) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.note != nil {
		l.note.Stop()
		l.note = nil
	}
	l.dropNotes(time.Now())
}

func (l *logger) dropNotes(now time.Time) {
	for _, k := range []struct {
		d    *drops
		what string
	}{{&l.life, "bridge"}, {&l.req, "request"}} {
		if k.d.dropped == 0 {
			continue
		}
		l.line(now, fmt.Sprintf("(%d %s log lines dropped since %s)", k.d.dropped, k.what, k.d.since.Format(time.TimeOnly)))
		k.d.dropped = 0
	}
}

func (l *logger) line(now time.Time, text string) {
	fmt.Fprintf(l.w, "%s %s\n", now.Format(time.RFC3339), text)
}

// stderrLog logs what the ssh writes to stderr, line by line, quoted, up
// to left bytes.
type stderrLog struct {
	log  *logger
	left int
	buf  []byte
}

func (e *stderrLog) Write(p []byte) (int, error) {
	n := len(p)
	if e.left <= 0 {
		return n, nil
	}
	if len(p) > e.left {
		p = p[:e.left]
	}
	e.left -= len(p)
	e.buf = append(e.buf, p...)
	for {
		i := strings.IndexByte(string(e.buf), '\n')
		if i < 0 && len(e.buf) < 512 && e.left > 0 {
			break
		}
		if i < 0 {
			i = len(e.buf)
		}
		e.log.requestf("ssh: %s", quote(string(e.buf[:i])))
		e.buf = e.buf[min(i+1, len(e.buf)):]
		if len(e.buf) == 0 {
			break
		}
	}
	if e.left <= 0 {
		e.log.requestf("ssh: more on stderr, not logged")
	}
	return n, nil
}

// now is the time on the rates' clock (Config.Now).
func (s *server) now() time.Time {
	if s.c.Now != nil {
		return s.c.Now()
	}
	return time.Now()
}

// limiter is a token bucket: burst at once, then rate a second.
type limiter struct {
	tokens, burst, rate float64
	last                time.Time
}

func newLimiter(burst, rate float64) *limiter {
	return &limiter{tokens: burst, burst: burst, rate: rate}
}

func (l *limiter) allow(now time.Time) bool {
	if !l.last.IsZero() {
		l.tokens = min(l.burst, l.tokens+now.Sub(l.last).Seconds()*l.rate)
	}
	l.last = now
	if l.tokens < 1 {
		return false
	}
	l.tokens--
	return true
}
