package engine

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	docker "github.com/fsouza/go-dockerclient"
)

// How vmchamp reaches a machine's sshd: a VM, or a container on netd's
// network, maps its port 22 to one on 127.0.0.1; a
// container in network mode closed has no network to map from, so its sshd
// runs, one per connection, in inetd mode through the engine's exec API.

// sshRoute is how DialSSH reaches the sshd of a machine.
type sshRoute int

const (
	sshNone  sshRoute = iota // not at all
	sshTCP                   // its port on 127.0.0.1 (SSHPort)
	sshExec                  // `sshd -i` exec'd in the container
	sshVsock                 // vsock port 22 of its vsock device (vm, no NIC)
)

// routeOf is how DialSSH reaches m's sshd.
func routeOf(m *Machine) sshRoute {
	switch {
	case m.SSHPort() != 0:
		return sshTCP
	case m.Vsock:
		return sshVsock
	case m.Caps().ClosedVia == ClosedExec && m.Isolated():
		return sshExec
	}
	return sshNone
}

// HasSSH tells whether DialSSH can reach m's sshd: m has an ssh port, or
// is an isolated container.
func (m *Machine) HasSSH() bool { return routeOf(m) != sshNone }

// sshdCommand is the sshd DialSSH execs in an isolated container: on
// stdin and stdout (-i), its log on stderr (-e).
//
// Each connection leaves one zombie "[sshd] <defunct>" under its
// "sshd-session [priv]" for as long as it lasts. That is OpenSSH (9.8 on)
// in inetd mode, not the exec: sshd -i forks a child that writes the
// config and host keys into a socketpair (send_rexec_state), then execs
// sshd-session in its own process, which reads them but never reaps a
// child it did not fork. When the session ends, the zombie goes to the
// container's init, which reaps it. No wrapper (env, setsid, an init)
// can reap it either, as it is not their child; one per live connection
// is harmless.
var sshdCommand = []string{"/usr/sbin/sshd", "-i", "-e"}

// ErrNotRunning and ErrNoContainer are why DialSSH could not exec sshd
// in a container: it is stopped (or paused), or there is none of that
// name.
var (
	ErrNotRunning  = errors.New("the container is not running")
	ErrNoContainer = errors.New("there is no such container")
)

// execError is the error of CreateExec err in the words of ErrNotRunning
// and ErrNoContainer, if it is one of them.
func execError(err error) error {
	var nsc *docker.NoSuchContainer
	var de *docker.Error
	switch {
	case errors.As(err, &nsc):
		return ErrNoContainer
	case errors.As(err, &de) && de.Status == http.StatusConflict:
		return ErrNotRunning
	}
	return err
}

// sshdStartTimeout is how long DialSSH waits for an exec'd sshd to say
// anything.
const sshdStartTimeout = 15 * time.Second

// DialSSH connects to the sshd of the running machine m: its port on
// 127.0.0.1, or for an isolated container an sshd exec'd as root through
// the engine (the container backend's client, see UseEndpoint). The exec
// lives as long as ctx and the connection; Close ends it. An sshd that
// exits before it says anything (as right after boot, until ssh.service
// made /run/sshd and the host keys are there) is an error with what it
// said.
func DialSSH(ctx context.Context, m *Machine) (io.ReadWriteCloser, error) {
	switch routeOf(m) {
	case sshTCP:
		var d net.Dialer
		return d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(m.SSHPort())))
	case sshVsock:
		return dialVMVsock(ctx, m.Name)
	case sshExec:
		cli, err := dockerClient(ctx)
		if err != nil {
			return nil, err
		}
		return execSSHD(ctx, cli, m.Name)
	}
	return nil, fmt.Errorf("%s has no ssh port", m.Name)
}

// execSSHD runs sshdCommand in the container name and returns its stdin
// and stdout, once it printed something.
func execSSHD(ctx context.Context, cli *docker.Client, name string) (io.ReadWriteCloser, error) {
	x, err := cli.CreateExec(docker.CreateExecOptions{
		Container: name, Cmd: sshdCommand, User: "root",
		AttachStdin: true, AttachStdout: true, AttachStderr: true, Context: ctx,
	})
	if err != nil {
		return nil, fmt.Errorf("sshd in %s: %w", name, execError(err))
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &execConn{in: inW, out: outR, done: make(chan struct{})}
	cw, err := cli.StartExecNonBlocking(x.ID, docker.StartExecOptions{
		InputStream: inR, OutputStream: outW, ErrorStream: &c.stderr, Context: ctx,
	})
	if err != nil {
		return nil, fmt.Errorf("sshd in %s: %w", name, execError(err))
	}
	c.cw = cw
	go func() {
		err := cw.Wait()
		outW.CloseWithError(cmpErr(err, io.EOF))
		close(c.done)
	}()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	c.stop = stop
	// The first byte, or the end: sshd sends its banner at once.
	c.br = bufio.NewReader(outR)
	peeked := make(chan error, 1)
	go func() { _, err := c.br.Peek(1); peeked <- err }()
	timer := time.NewTimer(sshdStartTimeout)
	defer timer.Stop()
	select {
	case err = <-peeked:
	case <-timer.C:
		err = errors.New("no answer")
	}
	if err != nil {
		c.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		why := c.stderr.firstLine()
		if why == "" {
			if in, ierr := cli.InspectExec(x.ID); ierr == nil && !in.Running {
				why = "exit " + strconv.Itoa(in.ExitCode)
			} else {
				why = err.Error()
			}
		}
		return nil, fmt.Errorf("sshd in %s: %s", name, why)
	}
	c.stderr.stop() // from now on, discarded
	return c, nil
}

func cmpErr(err, or error) error {
	if err != nil {
		return err
	}
	return or
}

// execConn is the stdin and stdout of an exec'd sshd.
type execConn struct {
	in     *io.PipeWriter
	out    *io.PipeReader
	br     *bufio.Reader
	cw     docker.CloseWaiter
	stop   func() bool
	stderr HeadBuffer
	done   chan struct{}
	once   sync.Once
}

func (c *execConn) Read(p []byte) (int, error)  { return c.br.Read(p) }
func (c *execConn) Write(p []byte) (int, error) { return c.in.Write(p) }

// Close ends sshd's stdin, and the attach with it: sshd exits.
func (c *execConn) Close() error {
	c.once.Do(func() {
		if c.stop != nil {
			c.stop()
		}
		c.in.Close()
		c.cw.Close()
		c.out.Close()
	})
	return nil
}

// HeadBuffer keeps the first Max bytes written to it (0: 4 KiB), until
// stop, and takes the rest without keeping it: for output of a machine,
// which may not end. Writes may come from two goroutines at once.
type HeadBuffer struct {
	Max     int
	mu      sync.Mutex
	b       bytes.Buffer
	stopped bool
}

func (h *HeadBuffer) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	max := cmp.Or(h.Max, 4096)
	if !h.stopped && h.b.Len() < max {
		h.b.Write(p[:min(len(p), max-h.b.Len())])
	}
	return len(p), nil
}

// String is what was kept.
func (h *HeadBuffer) String() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.b.String()
}

func (h *HeadBuffer) stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopped = true
	h.b.Reset()
}

// firstLine is the first line written, trimmed.
func (h *HeadBuffer) firstLine() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, _, _ := strings.Cut(strings.TrimSpace(h.b.String()), "\n")
	return strings.TrimSpace(s)
}

// SSHUp tells whether m's sshd answers with its "SSH-" banner within
// timeout: a port forward can accept connections before sshd is up, so an
// open port alone is not enough.
func SSHUp(ctx context.Context, m *Machine, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c, err := DialSSH(ctx, m)
	if err != nil {
		return err
	}
	// Closing it ends a read that hangs.
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	defer c.Close()
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil {
		if ctx.Err() != nil {
			return errors.New("no ssh banner")
		}
		return err
	}
	if string(buf) != "SSH-" {
		return fmt.Errorf("no ssh banner but %q", buf)
	}
	return nil
}
