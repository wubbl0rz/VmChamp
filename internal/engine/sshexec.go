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

// In-process ssh to a machine's sshd (vm Exec, builder transport): no ssh binary, no agent.

// SSHTarget is a machine's sshd. Its client is made on first use and reused
// until it drops; use it by pointer.
type SSHTarget struct {
	Dial    func(ctx context.Context) (net.Conn, error)
	User    string
	KeyFile string
	// HostKey is the pinned host key (authorized_keys line); any other is
	// refused (audit VM-F3).
	HostKey string
	// AnyHostKey: the transport (a unix socket in a 0700 dir) already proves the peer.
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
	// Bound the handshake by ctx and sshHandshakeTimeout.
	conn.SetDeadline(time.Now().Add(sshHandshakeTimeout))
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	cfg := &ssh.ClientConfig{
		User:            t.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: hostKey,
	}
	if !t.AnyHostKey {
		// Only the pinned key's type, so the sshd's other keys are not offered.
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

// HostKeyMismatchError: the sshd showed a host key other than the pinned one.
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

// keepalive closes c once it stops answering, so the target reconnects.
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

// SSHRunOptions is a command run over ssh; User "" is root.
type SSHRunOptions struct {
	ExecOptions
	Stdin  io.Reader // nil: empty
	NoSudo bool      // as the login user; User is then ignored
}

// sshCommand is o's remote command line: `sudo -n [-u user] -- sh -c ...`.
// Logged in as root it uses runuser instead, as a machine may lack sudo.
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

// SSHRun runs o.Command on t. With o.Stdout and o.Stderr both nil, stderr is
// kept for the ExecError of a non-zero exit; ssh failures are SSHErrors.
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
	// Copied here: the session's Wait would wait for a stdin that never ends.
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

// newSession opens a session on t's client, reconnecting once if it is dead.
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

// sshLoginPoll is SSHWaitLogin's pause between tries (a var for tests):
// short, as a try ends at once while sshd is not up yet (refused).
var sshLoginPoll = 200 * time.Millisecond

// SSHWaitLogin waits until a login on t runs `sudo -n true` (as root: until
// /run/nologin is gone). A banner is not enough: user logins fail until
// systemd-user-sessions ran, and sudo can lag behind.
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
