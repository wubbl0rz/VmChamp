package engine

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// In-process ssh to a machine's sshd (the vm backend's Exec, the
// builder's Docker transport): no ssh binary, no agent.

// SSHTarget is a machine's sshd: how to reach it, as whom, with which
// key. Its client is made on first use and reused by later runs until it
// drops; use it by pointer.
type SSHTarget struct {
	Dial    func(ctx context.Context) (net.Conn, error)
	User    string
	KeyFile string
	// HostKey is the sshd's pinned host key, an authorized_keys line
	// (HostKeyLabel): any other is refused (audit VM-F3). "" only with
	// AnyHostKey.
	HostKey string
	// AnyHostKey: the transport alone reaches the right sshd (a unix
	// socket in a 0700 dir: the builder's), any host key will do.
	AnyHostKey bool
	Name       string // the machine, for errors

	mu     sync.Mutex
	client *ssh.Client
}

// SSHError is a failure to reach or log in to an sshd, not a command's.
type SSHError struct {
	Stage string // "key", "dial", "login" or "session"
	Err   error
}

func (e *SSHError) Error() string { return "ssh " + e.Stage + ": " + e.Err.Error() }
func (e *SSHError) Unwrap() error { return e.Err }

const (
	sshHandshakeTimeout = 30 * time.Second
	sshKeepalive        = 15 * time.Second
)

// Client is t's client, connecting first if there is none or it dropped.
func (t *SSHTarget) Client(ctx context.Context) (*ssh.Client, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.client != nil {
		return t.client, nil
	}
	c, err := t.connect(ctx)
	if err != nil {
		return nil, err
	}
	t.client = c
	go func() {
		c.Wait()
		t.forget(c)
	}()
	go keepalive(c)
	return c, nil
}

// forget drops c if it is still t's client, and closes it.
func (t *SSHTarget) forget(c *ssh.Client) {
	t.mu.Lock()
	if t.client == c {
		t.client = nil
	}
	t.mu.Unlock()
	c.Close()
}

// Close closes t's client, if any; the next use connects again.
func (t *SSHTarget) Close() error {
	t.mu.Lock()
	c := t.client
	t.client = nil
	t.mu.Unlock()
	if c != nil {
		return c.Close()
	}
	return nil
}

func (t *SSHTarget) connect(ctx context.Context) (*ssh.Client, error) {
	pem, err := os.ReadFile(t.KeyFile)
	if err != nil {
		return nil, &SSHError{"key", err}
	}
	signer, err := ssh.ParsePrivateKey(pem)
	if err != nil {
		return nil, &SSHError{"key", fmt.Errorf("%s: %w", t.KeyFile, err)}
	}
	hostKey := ssh.InsecureIgnoreHostKey()
	if !t.AnyHostKey {
		k, err := parseHostKey(cmp.Or(t.Name, "the machine"), t.HostKey)
		if err != nil {
			return nil, &SSHError{"key", err}
		}
		hostKey = pinnedHostKey(cmp.Or(t.Name, "the machine"), k)
	}
	conn, err := t.Dial(ctx)
	if err != nil {
		return nil, &SSHError{"dial", err}
	}
	// The handshake ends with ctx, or after sshHandshakeTimeout.
	conn.SetDeadline(time.Now().Add(sshHandshakeTimeout))
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	cfg := &ssh.ClientConfig{
		User:            t.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: hostKey,
	}
	if !t.AnyHostKey {
		// Only the pinned key's type: no other key the sshd has
		// (ssh-keygen -A's) is even offered.
		cfg.HostKeyAlgorithms = []string{ssh.KeyAlgoED25519}
	}
	cc, chans, reqs, err := ssh.NewClientConn(conn, "machine", cfg)
	if canceled := !stop(); canceled || err != nil {
		conn.Close()
		if canceled {
			err = ctx.Err()
		}
		return nil, &SSHError{"login", err}
	}
	conn.SetDeadline(time.Time{})
	return ssh.NewClient(cc, chans, reqs), nil
}

// HostKeyMismatchError: the sshd showed another host key than the one
// pinned for the machine.
type HostKeyMismatchError struct{ Name string }

func (e *HostKeyMismatchError) Error() string {
	return e.Name + " answered with another ssh host key than the one vmchamp made for it: refused (something else may listen on its port)"
}

// pinnedHostKey accepts k only.
func pinnedHostKey(name string, k ssh.PublicKey) ssh.HostKeyCallback {
	want := k.Marshal()
	return func(_ string, _ net.Addr, got ssh.PublicKey) error {
		if !bytes.Equal(got.Marshal(), want) {
			return &HostKeyMismatchError{name}
		}
		return nil
	}
}

// keepalive closes c once it stops answering, so that a dropped
// connection is noticed (and its target reconnects).
func keepalive(c *ssh.Client) {
	tick := time.NewTicker(sshKeepalive)
	defer tick.Stop()
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }()
	for {
		select {
		case <-done:
			return
		case <-tick.C:
		}
		answered := make(chan error, 1)
		go func() { _, _, err := c.SendRequest("keepalive@openssh.com", true, nil); answered <- err }()
		t := time.NewTimer(sshKeepalive)
		select {
		case err := <-answered:
			t.Stop()
			if err != nil {
				c.Close()
				return
			}
		case <-t.C:
			c.Close()
			return
		case <-done:
			t.Stop()
			return
		}
	}
}

// SSHRunOptions is a command run over ssh: ExecOptions (User "" is root),
// plus stdin and whether to run it as the login user without sudo.
type SSHRunOptions struct {
	ExecOptions
	Stdin  io.Reader // nil: empty
	NoSudo bool      // as the login user; User is then ignored
}

// sshCommand is the remote command line of o: `sudo -n [-u user] -- sh
// -c '<cd dir &&> exec <argv>'`, or without sudo just the sh -c. Logged
// in as root (root): the sh -c itself, or for another o.User through
// `runuser -u user --`; no sudo, which a machine may not have.
func sshCommand(o SSHRunOptions, root bool) string {
	var script strings.Builder
	if o.WorkDir != "" {
		script.WriteString("cd " + shq.Quote(o.WorkDir) + " && ")
	}
	script.WriteString("exec")
	for _, a := range o.Command {
		script.WriteString(" " + shq.Quote(a))
	}
	sh := "sh -c " + shq.Quote(script.String())
	switch {
	case o.NoSudo || root && (o.User == "" || o.User == "root"):
		return sh
	case root:
		return "runuser -u " + shq.Quote(o.User) + " -- " + sh
	}
	if o.User != "" {
		return "sudo -n -u " + shq.Quote(o.User) + " -- " + sh
	}
	return "sudo -n -- " + sh
}

// SSHRun runs o.Command on t. Its output streams to o.Stdout and
// o.Stderr; both nil, it is discarded but for stderr, which an ExecError
// carries. A command exiting non-zero (or killed: 128+signal) is an
// ExecError; not reaching or logging in to the sshd is an SSHError. ctx
// ending closes the session.
func SSHRun(ctx context.Context, t *SSHTarget, o SSHRunOptions) error {
	if len(o.Command) == 0 {
		return errors.New("ssh: no command")
	}
	s, err := newSession(ctx, t)
	if err != nil {
		return err
	}
	defer s.Close()
	var stderr HeadBuffer
	collect := o.Stdout == nil && o.Stderr == nil
	s.Stdout, s.Stderr = o.Stdout, o.Stderr
	if collect {
		s.Stderr = &stderr
	}
	// Copied here, not by the session, whose Wait would wait for a stdin
	// that never ends (a terminal) after the command exited.
	if o.Stdin != nil {
		w, err := s.StdinPipe()
		if err != nil {
			return &SSHError{"session", err}
		}
		go func() { io.Copy(w, o.Stdin); w.Close() }()
	}
	stop := context.AfterFunc(ctx, func() { s.Signal(ssh.SIGKILL); s.Close() })
	defer stop()
	err = s.Run(sshCommand(o, t.User == "root"))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var xe *ssh.ExitError
	if errors.As(err, &xe) {
		return &ExecError{Command: o.Command, Code: xe.ExitStatus(), Output: stderr.text()}
	}
	if err != nil {
		return &SSHError{"session", err}
	}
	return nil
}

// newSession opens a session on t's client, connecting again once if the
// client it had is dead.
func newSession(ctx context.Context, t *SSHTarget) (*ssh.Session, error) {
	for try := 0; ; try++ {
		c, err := t.Client(ctx)
		if err != nil {
			return nil, err
		}
		s, err := c.NewSession()
		if err == nil {
			return s, nil
		}
		t.forget(c)
		if try > 0 {
			return nil, &SSHError{"session", err}
		}
	}
}

// sshLoginPoll is SSHWaitLogin's pause between tries (a var: tests make
// it short).
var sshLoginPoll = 500 * time.Millisecond

// SSHWaitLogin waits up to timeout until a login on t runs `sudo -n
// true`, as root until there is no /run/nologin. A banner, or even a
// login, alone is not enough: the user's logins fail until
// systemd-user-sessions has run (root's do not), and sudo can lag
// behind. The error is the last attempt's.
func SSHWaitLogin(ctx context.Context, t *SSHTarget, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		try, cancelTry := context.WithTimeout(ctx, 10*time.Second)
		cmd := []string{"true"}
		if t.User == "root" {
			cmd = []string{"test", "!", "-e", "/run/nologin"}
		}
		err := SSHRun(try, t, SSHRunOptions{ExecOptions: ExecOptions{Command: cmd}})
		cancelTry()
		if err == nil {
			return nil
		}
		t.Close()
		select {
		case <-ctx.Done():
			return fmt.Errorf("no login in %s: %w", timeout, err)
		case <-time.After(sshLoginPoll):
		}
	}
}

// text is all that was written, trimmed.
func (h *HeadBuffer) text() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.TrimSpace(h.b.String())
}
