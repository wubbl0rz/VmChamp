package sshagent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh/agent"

	"github.com/wubbl0rz/VmChamp/internal/hostproc"
)

// Upstream is vmchamp's ssh agent of one setup: OpenSSH's ssh-agent with
// its socket in Dir (vmchamp's runtime dir: gone with a reboot, as are
// the keys, which ssh-agent holds in memory only). Only vmchamp's
// proxies and vmchamp auth ssh talk to it; no machine sees its socket.
type Upstream struct{ Dir string }

// Sock is the agent's socket.
func (u Upstream) Sock() string { return filepath.Join(u.Dir, "agent.sock") }

// pidFile holds the agent's pid, for status.
func (u Upstream) pidFile() string { return filepath.Join(u.Dir, "agent.pid") }

// dialWait bounds a connection to the agent and one request.
var dialWait = 5 * time.Second

// Client is a connection to the agent, nil and an error if it does not
// answer. Close the conn when done.
func (u Upstream) Client() (agent.ExtendedAgent, net.Conn, error) {
	c, err := net.DialTimeout("unix", u.Sock(), dialWait)
	if err != nil {
		return nil, nil, err
	}
	_ = c.SetDeadline(time.Now().Add(dialWait))
	return agent.NewClient(c), c, nil
}

// Keys are the keys the agent holds; an agent that does not run has none
// and an error.
func (u Upstream) Keys() ([]*agent.Key, error) {
	a, c, err := u.Client()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return a.List()
}

// Alive tells whether the agent answers.
func (u Upstream) Alive() bool {
	_, err := u.Keys()
	return err == nil
}

// agentPid finds the pid in ssh-agent's output.
var agentPid = regexp.MustCompile(`SSH_AGENT_PID=([0-9]+);`)

// sshAgentCmd is ssh-agent's name; a var for tests.
var sshAgentCmd = "ssh-agent"

// Start starts the agent unless it answers already: ssh-agent -a Sock,
// which goes into the background itself. -P none: no PKCS#11 or FIDO
// middleware is loaded into it, whoever asks.
func (u Upstream) Start(ctx context.Context) error {
	if u.Alive() {
		return nil
	}
	if err := os.MkdirAll(u.Dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(u.Dir, 0o700); err != nil {
		return err
	}
	// A socket left by an agent that is gone (killed): ssh-agent will
	// not bind over it.
	if err := os.Remove(u.Sock()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out, errb bytes.Buffer
	c := exec.CommandContext(ctx, sshAgentCmd, "-a", u.Sock(), "-P", "none")
	c.Stdin, c.Stdout, c.Stderr = nil, &out, &errb
	hostproc.InheritNothing()
	if err := c.Run(); err != nil {
		return fmt.Errorf("ssh-agent: %w: %s", err, bytes.TrimSpace(errb.Bytes()))
	}
	if m := agentPid.FindSubmatch(out.Bytes()); m != nil {
		_ = os.WriteFile(u.pidFile(), append(m[1], '\n'), 0o600)
	}
	if !u.Alive() {
		return errors.New("ssh-agent started but does not answer on " + u.Sock())
	}
	return nil
}

// Pid is the agent's pid as it was started, "" if unknown.
func (u Upstream) Pid() string {
	b, _ := os.ReadFile(u.pidFile())
	return string(bytes.TrimSpace(b))
}

// sshAddCmd is ssh-add's name; a var for tests.
var sshAddCmd = "ssh-add"

// ErrReplaced is Load's error for a key file whose key is not the one
// recorded.
var ErrReplaced = errors.New("holds another key than the one recorded")

// Load puts rec's key into the agent (started if needed) with ssh-add,
// which reads the key file and asks for its passphrase itself on stdin
// and stderr (a terminal; never a graphical askpass:
// SSH_ASKPASS_REQUIRE=never). Before: the public key beside it must have
// the recorded fingerprint. After: the agent must hold that key; any key
// it holds that no record of all has is taken out again (a private key
// file swapped under an old .pub). refuse, if set, refuses the path
// (MountCheck). stdin nil: no terminal; ssh-add runs in a session of its
// own then, without one to ask on, and a key with a passphrase fails.
func (u Upstream) Load(ctx context.Context, rec Record, all []Record, refuse func(string) error, stdin io.Reader, stdout, stderr io.Writer) error {
	if refuse != nil {
		if err := refuse(rec.Path); err != nil {
			return err
		}
	}
	pk, err := PublicKey(rec.Path)
	if err != nil {
		return err
	}
	if fp := Fingerprint(pk); fp != rec.Fingerprint {
		return fmt.Errorf("%s %w: %s, recorded %s", rec.Path, ErrReplaced, fp, rec.Fingerprint)
	}
	if err := u.Start(ctx); err != nil {
		return err
	}
	c := exec.CommandContext(ctx, sshAddCmd, "--", rec.Path)
	c.Env = append(slices.DeleteFunc(os.Environ(), func(e string) bool {
		return bytes.HasPrefix([]byte(e), []byte("SSH_AUTH_SOCK=")) || bytes.HasPrefix([]byte(e), []byte("SSH_ASKPASS"))
	}), "SSH_AUTH_SOCK="+u.Sock(), "SSH_ASKPASS_REQUIRE=never")
	c.Stdin, c.Stdout, c.Stderr = stdin, stdout, stderr
	if stdin == nil {
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	}
	if err := c.Run(); err != nil {
		return fmt.Errorf("ssh-add %s: %w", rec.Path, err)
	}
	foreign, has, err := u.prune(all)
	if err != nil {
		return err
	}
	if !has[rec.Fingerprint] {
		if foreign > 0 {
			return fmt.Errorf("%s %w (its .pub is still the old one): taken out again", rec.Path, ErrReplaced)
		}
		return fmt.Errorf("ssh-add loaded %s, but the agent does not hold it", rec.Path)
	}
	return nil
}

// prune takes every key out of the agent that no record of all has; it
// is how many, and the fingerprints the agent holds then.
func (u Upstream) prune(all []Record) (int, map[string]bool, error) {
	a, c, err := u.Client()
	if err != nil {
		return 0, nil, err
	}
	defer c.Close()
	keys, err := a.List()
	if err != nil {
		return 0, nil, err
	}
	known := map[string]bool{}
	for _, r := range all {
		known[r.Fingerprint] = true
	}
	has := map[string]bool{}
	n := 0
	for _, k := range keys {
		fp := Fingerprint(k)
		if known[fp] {
			has[fp] = true
			continue
		}
		n++
		if err := a.Remove(k); err != nil {
			return n, has, fmt.Errorf("taking %s out of the vmchamp ssh agent: %w", fp, err)
		}
	}
	return n, has, nil
}

// Unload takes the key of fingerprint fp out of the agent; one it does
// not hold, or an agent that does not run, is no error.
func (u Upstream) Unload(fp string) error {
	a, c, err := u.Client()
	if err != nil {
		return nil
	}
	defer c.Close()
	keys, err := a.List()
	if err != nil {
		return err
	}
	for _, k := range keys {
		if Fingerprint(k) == fp {
			return a.Remove(k)
		}
	}
	return nil
}

// UnloadAll takes every key out of the agent; one that does not run is no
// error.
func (u Upstream) UnloadAll() error {
	a, c, err := u.Client()
	if err != nil {
		return nil
	}
	defer c.Close()
	return a.RemoveAll()
}

// Stop ends the agent: its keys go out first (they do not outlive a kill
// that fails), then the process, its socket and its pid file. An agent
// that does not answer is left alone, as its pid file may name another
// process by now; one whose pid is unknown stays, without keys, and is an
// error.
func (u Upstream) Stop() error {
	defer func() {
		if !u.Alive() {
			os.Remove(u.Sock())
			os.Remove(u.pidFile())
		}
	}()
	if !u.Alive() {
		return nil
	}
	if err := u.UnloadAll(); err != nil {
		return err
	}
	pid, _ := strconv.Atoi(u.Pid())
	if pid <= 1 {
		return errors.New("its pid is not known: it runs on without keys")
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return err
	}
	for end := time.Now().Add(3 * time.Second); u.Alive(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			return fmt.Errorf("ssh-agent %d does not end: it runs on without keys", pid)
		}
	}
	return nil
}

// Loaded are the fingerprints the agent holds (none if it does not run).
func (u Upstream) Loaded() map[string]bool {
	keys, _ := u.Keys()
	m := map[string]bool{}
	for _, k := range keys {
		m[Fingerprint(k)] = true
	}
	return m
}
