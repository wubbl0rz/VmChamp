package sshagent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Allowed is a key a machine may use: its record and whether each use
// asks first.
type Allowed struct {
	Record
	Confirm bool
}

// Question is what Confirm asks the user: machine wants to Use key.
type Question struct {
	Machine string
	Key     string // the key's name
	Use     Use
}

// Answer is the user's answer to a Question.
type Answer int

const (
	Deny Answer = iota
	Allow
	AllowFor // allow, and the same key for AllowWindow without asking
)

// AllowWindow is how long AllowFor lets a machine use a key without
// asking again (also until the bridge ends: the machine stopped).
const AllowWindow = 10 * time.Minute

// ConfirmWait is how long a question waits for its answer: time to read
// the notice, end the asking command and type the words.
const ConfirmWait = 2 * time.Minute

// CarryWindow is how long an answer that came after its asker left
// (Proxy.Late) allows the next use of the same kind with that key, once:
// run, read the notice, ^C, vmchamp-confirm WORDS, run again.
const CarryWindow = 2 * time.Minute

// ErrAskerGone is the cause a connection's context ends with when the
// machine's program closed it: nobody waits for the signature.
var ErrAskerGone = errors.New("the asking program is gone")

// carry is an answer kept for the next use (CarryWindow).
type carry struct {
	use   Use
	until time.Time
}

// Proxy is the ssh agent a machine sees: its bridge serves it on a socket
// the machine's ssh entry forwards. It lists only the machine's keys
// (Keys), signs only with them, asks first for those with Confirm, and
// refuses all else: adding, removing, locking, other extensions. The
// machine is not trusted: the upstream agent never sees a request the
// proxy did not check.
type Proxy struct {
	Machine  string
	Upstream Upstream
	// Keys are the keys the machine may use now (its setting ssh_keys,
	// read at each connection: a change needs no new machine).
	Keys func() ([]Allowed, error)
	// Confirm asks the user; it must give up (Deny) when ctx ends. One
	// question at a time per Proxy (Ask serializes them). When ctx ends
	// with ErrAskerGone it may keep the question open and give a later
	// answer to Late.
	Confirm func(ctx context.Context, q Question) Answer
	// HostName names a destination's host key for the question
	// ("github.com"), "" if unknown.
	HostName func(ssh.PublicKey) string
	// Log says what happened, one line per use; never data.
	Log func(format string, a ...any)
	// ConfirmWait bounds a question (0: ConfirmWait).
	ConfirmWait time.Duration
	// Guard limits the questions (lockout, gap): the one of the
	// machine's Codes, which counts the wrong codes (nil: one of its
	// own, in memory, which only knows the gap).
	Guard *Guard

	ask     sync.Mutex
	mu      sync.Mutex
	allowed map[string]time.Time // key name → AllowFor until
	carried map[string]carry     // key name → the answer kept for its next use
	now     func() time.Time
}

// MaxConns bounds a proxy's connections at once.
const MaxConns = 16

// Serve accepts on l until ctx ends, each connection served by a conn of
// its own (its session binding is its own).
func (p *Proxy) Serve(ctx context.Context, l net.Listener) error {
	go func() { <-ctx.Done(); l.Close() }()
	sem := make(chan struct{}, MaxConns)
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case sem <- struct{}{}:
		default:
			c.Close() // too many: the machine's ssh says so
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			defer c.Close()
			p.ServeConn(ctx, c)
		}()
	}
}

// ServeConn serves one connection of the machine's. The caller closes c
// after it (that ends ServeConn's reader). While a request is served (a
// question waits for the user), the connection is still read: when the
// machine's program closes it (^C), the request's context ends with
// ErrAskerGone, so its question does not hold up the next one.
func (p *Proxy) ServeConn(ctx context.Context, c io.ReadWriter) {
	cctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	pr, pw := io.Pipe()
	defer pr.Close()
	go func() {
		// The agent protocol is request, then answer: between them the
		// machine sends nothing, so a read that ends means it left.
		_, err := io.Copy(pw, c)
		cancel(ErrAskerGone)
		if err == nil {
			err = io.EOF
		}
		pw.CloseWithError(err)
	}()
	_ = agent.ServeAgent(&conn{p: p, ctx: cctx}, struct {
		io.Reader
		io.Writer
	}{pr, c})
}

// Listen makes the machine's socket at path (its dir 0700, made if
// needed; an old socket replaced) and listens on it.
func Listen(path string) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func (p *Proxy) logf(f string, a ...any) {
	if p.Log != nil {
		p.Log(f, a...)
	}
}

// errRefused is the answer to all a machine may not do.
var errRefused = errors.New("refused by vmchamp")

// conn is one connection of the machine's: agent.ExtendedAgent.
type conn struct {
	p    *Proxy
	ctx  context.Context
	bind *Binding
	host string
}

// keys are the machine's keys the agent holds now, by fingerprint.
func (c *conn) keys() (map[string]Allowed, []*agent.Key, error) {
	al, err := c.p.Keys()
	if err != nil {
		return nil, nil, err
	}
	by := map[string]Allowed{}
	for _, a := range al {
		by[a.Fingerprint] = a
	}
	if len(by) == 0 {
		// No key for this machine: vmchamp's agent need not run.
		return by, nil, nil
	}
	up, uc, err := c.p.Upstream.Client()
	if err != nil {
		return by, nil, err
	}
	defer uc.Close()
	ks, err := up.List()
	return by, ks, err
}

func (c *conn) List() ([]*agent.Key, error) {
	by, ks, err := c.keys()
	if err != nil {
		c.p.logf("ssh agent: listing keys: %v", err)
		return nil, nil
	}
	var out []*agent.Key
	for _, k := range ks {
		if a, ok := by[Fingerprint(k)]; ok {
			// The key's name, not its comment (a path, a mail address).
			out = append(out, &agent.Key{Format: k.Format, Blob: k.Blob, Comment: a.Name})
		}
	}
	return out, nil
}

func (c *conn) Sign(key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	return c.SignWithFlags(key, data, 0)
}

func (c *conn) SignWithFlags(key ssh.PublicKey, data []byte, flags agent.SignatureFlags) (*ssh.Signature, error) {
	p := c.p
	al, err := p.Keys()
	if err != nil {
		return nil, errRefused
	}
	fp := Fingerprint(key)
	var a *Allowed
	for i := range al {
		if al[i].Fingerprint == fp {
			a = &al[i]
		}
	}
	var sid, boundKey []byte
	if c.bind != nil {
		sid, boundKey = c.bind.SessionID, c.bind.HostKey.Marshal()
	}
	use := what(data, sid, boundKey, c.host)
	if a == nil {
		p.logf("ssh agent: refused to %s with a key not of this machine (%s)", use, fp)
		return nil, errRefused
	}
	// In a lockout no key with confirm signs, allowed before or not; the
	// guard logs, not each request.
	if a.Confirm && p.guard().refuseLocked() {
		return nil, errRefused
	}
	if a.Confirm && !p.allowedNow(a.Name) && !p.takeCarry(a.Name, use) {
		ans, asked := p.question(c.ctx, Question{Machine: p.Machine, Key: a.Name, Use: use})
		if !asked {
			return nil, errRefused
		}
		switch ans {
		case Deny:
			if errors.Is(context.Cause(c.ctx), ErrAskerGone) {
				p.logf("ssh agent: %s with %s · not signed: the asking program left before an answer", use, a.Name)
			} else {
				p.logf("ssh agent: %s with %s · denied", use, a.Name)
			}
			return nil, errRefused
		case AllowFor:
			p.allowFor(a.Name)
		}
	}
	up, uc, err := p.Upstream.Client()
	if err != nil {
		p.logf("ssh agent: the vmchamp agent does not answer: %v", err)
		return nil, errRefused
	}
	defer uc.Close()
	sig, err := up.SignWithFlags(key, data, flags)
	if err != nil {
		p.logf("ssh agent: %s with %s · the agent refused (not loaded? vmchamp auth ssh load)", use, a.Name)
		return nil, errRefused
	}
	p.logf("ssh agent: %s with %s · signed", use, a.Name)
	return sig, nil
}

// question asks Confirm, one question at a time, within ConfirmWait. Not
// asked: the guard lets no question open now (a lockout, or the gap
// after one that was not allowed); the answer is Deny, without a notice.
func (p *Proxy) question(ctx context.Context, q Question) (ans Answer, asked bool) {
	p.ask.Lock()
	defer p.ask.Unlock()
	// Allowed for a while by the question before, while this one waited.
	if p.allowedNow(q.Key) {
		return Allow, true
	}
	if p.Confirm == nil {
		return Deny, true
	}
	g := p.guard()
	id, ok := g.open()
	if !ok {
		return Deny, false
	}
	wait := p.ConfirmWait
	if wait == 0 {
		wait = ConfirmWait
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	ans = p.Confirm(ctx, q)
	// Also one whose asker left and that stays open: its answer, if it
	// comes, ends the gap again (Late). So run, ^C, the words, run again
	// meets no gap.
	g.ended(id, ans != Deny)
	return ans, true
}

// guard is p.Guard, made if nil.
func (p *Proxy) guard() *Guard {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Guard == nil {
		p.Guard = &Guard{Machine: p.Machine, Log: p.Log, now: p.clock}
	}
	return p.Guard
}

func (p *Proxy) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func (p *Proxy) allowedNow(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.clock().Before(p.allowed[key])
}

func (p *Proxy) allowFor(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.allowed == nil {
		p.allowed = map[string]time.Time{}
	}
	p.allowed[key] = p.clock().Add(AllowWindow)
}

// Late takes the answer to a question whose asker had left (Confirm
// kept it open): AllowFor counts as ever, Allow is kept for the next use
// of the same kind with that key within CarryWindow, once.
func (p *Proxy) Late(q Question, ans Answer) {
	if ans != Deny {
		p.guard().allowed()
	}
	switch ans {
	case AllowFor:
		p.allowFor(q.Key)
		p.logf("ssh agent: %s with %s · allowed for %s after the asking program left", q.Use, q.Key, ui.Dur(AllowWindow))
	case Allow:
		p.mu.Lock()
		if p.carried == nil {
			p.carried = map[string]carry{}
		}
		p.carried[q.Key] = carry{use: q.Use, until: p.clock().Add(CarryWindow)}
		p.mu.Unlock()
		p.logf("ssh agent: %s with %s · allowed after the asking program left: the next one within %s needs no question", q.Use, q.Key, ui.Dur(CarryWindow))
	default:
		p.logf("ssh agent: %s with %s · denied after the asking program left", q.Use, q.Key)
	}
}

// takeCarry uses up the answer Late kept for key, if it is for use and
// not too old.
func (p *Proxy) takeCarry(key string, use Use) bool {
	p.mu.Lock()
	c, ok := p.carried[key]
	if ok && !p.clock().Before(c.until) {
		delete(p.carried, key)
		ok = false
	}
	if ok = ok && c.use == use; ok {
		delete(p.carried, key)
	}
	p.mu.Unlock()
	if ok {
		p.logf("ssh agent: %s with %s · no question: allowed by the answer after the last try", use, key)
	}
	return ok
}

func (c *conn) Extension(typ string, contents []byte) ([]byte, error) {
	if typ != "session-bind@openssh.com" {
		return nil, agent.ErrExtensionUnsupported
	}
	b, err := ParseBind(contents)
	if err != nil {
		c.p.logf("ssh agent: %v", err)
		return nil, errRefused
	}
	// The first binding names the connection's destination: later ones
	// are hops further on, which the question does not follow.
	if c.bind == nil {
		c.bind = &b
		c.host = ""
		if c.p.HostName != nil {
			c.host = c.p.HostName(b.HostKey)
		}
		if c.host == "" {
			c.host = "host key " + shortFP(Fingerprint(b.HostKey))
		}
	}
	return []byte{agentSuccess}, nil
}

// agentSuccess is SSH_AGENT_SUCCESS, Extension's answer.
const agentSuccess = 6

// shortFP is a fingerprint cut for a question: SHA256:Xk3fA1b2…
func shortFP(fp string) string {
	if len(fp) > 19 {
		return fp[:19] + "…"
	}
	return fp
}

// refuse logs what the machine asked for and is errRefused.
func (c *conn) refuse(what string) error {
	c.p.logf("ssh agent: %s · refused", what)
	return errRefused
}

func (c *conn) Add(agent.AddedKey) error   { return c.refuse("adding a key") }
func (c *conn) Remove(ssh.PublicKey) error { return c.refuse("removing a key") }
func (c *conn) RemoveAll() error           { return c.refuse("removing all keys") }
func (c *conn) Lock([]byte) error          { return c.refuse("locking the agent") }
func (c *conn) Unlock([]byte) error        { return c.refuse("unlocking the agent") }
func (c *conn) Signers() ([]ssh.Signer, error) {
	return nil, fmt.Errorf("signers: %w", errRefused)
}
