package engine

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
)

// fakeSSHD is an in-process sshd: exec runs handle, direct-streamlocal
// dials the local unix socket of that path.
type fakeSSHD struct {
	t       *testing.T
	key     string // the client's private key file
	pub     ssh.PublicKey
	hostKey string // its host key, an authorized_keys line
	cfg     *ssh.ServerConfig
	handle  func(cmd string, in io.Reader, out, errw io.Writer) uint32
	logins  atomic.Int32 // successful
	refuse  atomic.Int32 // logins to refuse first
	clients chan *ssh.ServerConn
}

func newFakeSSHD(t *testing.T) *fakeSSHD {
	f := &fakeSSHD{t: t, clients: make(chan *ssh.ServerConn, 16)}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	blk, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	f.key = filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(f.key, pem.EncodeToMemory(blk), 0o600); err != nil {
		t.Fatal(err)
	}
	f.pub, _ = ssh.NewPublicKey(pub)
	_, hpriv, _ := ed25519.GenerateKey(rand.Reader)
	hs, _ := ssh.NewSignerFromKey(hpriv)
	f.hostKey = string(ssh.MarshalAuthorizedKey(hs.PublicKey()))
	f.cfg = &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if f.refuse.Add(-1) >= 0 {
			return nil, errors.New("System is booting up.")
		}
		if !bytes.Equal(k.Marshal(), f.pub.Marshal()) {
			return nil, errors.New("wrong key")
		}
		return nil, nil
	}}
	f.cfg.AddHostKey(hs)
	return f
}

func (f *fakeSSHD) target() *SSHTarget {
	return &SSHTarget{User: "vmchamp", KeyFile: f.key, HostKey: f.hostKey, Dial: func(context.Context) (net.Conn, error) {
		c, s, err := connPair()
		if err != nil {
			return nil, err
		}
		go f.serve(s)
		return c, nil
	}}
}

// connPair is two connected sockets (net.Pipe would deadlock the version
// exchange: both sides write first).
func connPair() (net.Conn, net.Conn, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|testCloexec, 0)
	if err != nil {
		return nil, nil, err
	}
	var cs [2]net.Conn
	for i, fd := range fds {
		f := os.NewFile(uintptr(fd), "pair")
		cs[i], err = net.FileConn(f)
		f.Close()
		if err != nil {
			return nil, nil, err
		}
	}
	return cs[0], cs[1], nil
}

func (f *fakeSSHD) serve(nc net.Conn) {
	sc, chans, reqs, err := ssh.NewServerConn(nc, f.cfg)
	if err != nil {
		nc.Close()
		return
	}
	f.logins.Add(1)
	f.clients <- sc
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		switch nch.ChannelType() {
		case "session":
			ch, creqs, _ := nch.Accept()
			go f.session(ch, creqs)
		case "direct-streamlocal@openssh.com":
			var p struct {
				Path string
				R0   string
				R1   uint32
			}
			ssh.Unmarshal(nch.ExtraData(), &p)
			uc, err := net.Dial("unix", p.Path)
			if err != nil {
				nch.Reject(ssh.ConnectionFailed, err.Error())
				continue
			}
			ch, creqs, _ := nch.Accept()
			go ssh.DiscardRequests(creqs)
			go func() {
				done := make(chan struct{})
				go func() { io.Copy(ch, uc); ch.CloseWrite(); close(done) }()
				io.Copy(uc, ch)
				uc.(*net.UnixConn).CloseWrite()
				<-done
				ch.Close()
				uc.Close()
			}()
		default:
			nch.Reject(ssh.UnknownChannelType, "no")
		}
	}
}

func (f *fakeSSHD) session(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	for r := range reqs {
		if r.Type != "exec" {
			r.Reply(false, nil)
			continue
		}
		var p struct{ Cmd string }
		ssh.Unmarshal(r.Payload, &p)
		r.Reply(true, nil)
		code := f.handle(p.Cmd, ch, ch, ch.Stderr())
		ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{code}))
		return
	}
}

func TestSSHCommand(t *testing.T) {
	for _, c := range []struct {
		o    SSHRunOptions
		want string
	}{
		{SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"true"}}}, `sudo -n -- sh -c 'exec '\''true'\'''`},
		{SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"echo", "a b", "it's"}, WorkDir: "/w d"}},
			`sudo -n -- sh -c 'cd '\''/w d'\'' && exec '\''echo'\'' '\''a b'\'' '\''it'\''\'\'''\''s'\'''`},
		{SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"id"}, User: "dev"}}, `sudo -n -u 'dev' -- sh -c 'exec '\''id'\'''`},
		{SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"id"}, User: "dev"}, NoSudo: true}, `sh -c 'exec '\''id'\'''`},
	} {
		if got := sshCommand(c.o, false); got != c.want {
			t.Errorf("sshCommand(%v) =\n%s\nwant\n%s", c.o.Command, got, c.want)
		}
	}
	// Logged in as root (a vm machine): no sudo, which it may not have.
	for _, c := range []struct {
		o    SSHRunOptions
		want string
	}{
		{SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"true"}}}, `sh -c 'exec '\''true'\'''`},
		{SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"true"}, User: "root"}}, `sh -c 'exec '\''true'\'''`},
		{SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"id"}, User: "dev", WorkDir: "/w"}}, `runuser -u 'dev' -- sh -c 'cd '\''/w'\'' && exec '\''id'\'''`},
	} {
		if got := sshCommand(c.o, true); got != c.want {
			t.Errorf("as root, sshCommand(%v) =\n%s\nwant\n%s", c.o.Command, got, c.want)
		}
	}
}

func TestSSHRun(t *testing.T) {
	f := newFakeSSHD(t)
	f.handle = func(cmd string, in io.Reader, out, errw io.Writer) uint32 {
		switch {
		case strings.Contains(cmd, "cat"):
			io.Copy(out, in)
			return 0
		case strings.Contains(cmd, "fail"):
			io.WriteString(errw, "it broke\n")
			return 3
		}
		io.WriteString(out, cmd)
		return 0
	}
	tg := f.target()
	defer tg.Close()
	ctx := context.Background()

	var out bytes.Buffer
	if err := SSHRun(ctx, tg, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"echo", "hi"}, Stdout: &out}}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "sudo -n -- sh -c") {
		t.Errorf("ran %q", out.String())
	}

	err := SSHRun(ctx, tg, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"fail"}}})
	var xe *ExecError
	if !errors.As(err, &xe) || xe.Code != 3 || xe.Output != "it broke" {
		t.Errorf("fail: %#v", err)
	}

	out.Reset()
	if err := SSHRun(ctx, tg, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"cat"}, Stdout: &out}, Stdin: strings.NewReader("in put")}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "in put" {
		t.Errorf("cat: %q", out.String())
	}
	if n := f.logins.Load(); n != 1 {
		t.Errorf("%d logins, want 1 reused", n)
	}

	// The server drops the connection: the next run connects again.
	(<-f.clients).Close()
	for range 100 {
		tg.mu.Lock()
		gone := tg.client == nil
		tg.mu.Unlock()
		if gone {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := SSHRun(ctx, tg, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"x"}, Stdout: io.Discard}}); err != nil {
		t.Fatal(err)
	}
	if n := f.logins.Load(); n != 2 {
		t.Errorf("%d logins, want 2", n)
	}
}

func TestSSHRunErrors(t *testing.T) {
	f := newFakeSSHD(t)
	f.handle = func(string, io.Reader, io.Writer, io.Writer) uint32 { return 0 }
	ctx := context.Background()
	var se *SSHError

	bad := f.target()
	bad.KeyFile = filepath.Join(t.TempDir(), "none")
	if err := SSHRun(ctx, bad, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"true"}}}); !errors.As(err, &se) || se.Stage != "key" {
		t.Errorf("no key: %v", err)
	}

	nodial := f.target()
	nodial.Dial = func(context.Context) (net.Conn, error) { return nil, errors.New("connection refused") }
	if err := SSHRun(ctx, nodial, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"true"}}}); !errors.As(err, &se) || se.Stage != "dial" {
		t.Errorf("no dial: %v", err)
	}

	f.refuse.Store(1)
	if err := SSHRun(ctx, f.target(), SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"true"}}}); !errors.As(err, &se) || se.Stage != "login" {
		t.Errorf("refused: %v", err)
	}
}

func TestSSHWaitLogin(t *testing.T) {
	defer func(d time.Duration) { sshLoginPoll = d }(sshLoginPoll)
	sshLoginPoll = 10 * time.Millisecond
	f := newFakeSSHD(t)
	sudoOK := atomic.Bool{}
	f.handle = func(cmd string, _ io.Reader, _, errw io.Writer) uint32 {
		if !sudoOK.Swap(true) {
			io.WriteString(errw, "sudo: unable to resolve host\n")
			return 1
		}
		return 0
	}
	f.refuse.Store(2) // booting
	tg := f.target()
	defer tg.Close()
	if err := SSHWaitLogin(context.Background(), tg, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if n := f.logins.Load(); n != 2 {
		t.Errorf("%d logins, want 2 (one sudo failed)", n)
	}

	f.refuse.Store(1 << 30)
	err := SSHWaitLogin(context.Background(), f.target(), 100*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "no login in 100ms") {
		t.Errorf("timeout: %v", err)
	}
}

// The sshd must show the host key pinned for the machine (audit VM-F3):
// another one (whoever took its port) gets no login, and no command
// runs; none pinned is no connection at all.
func TestSSHRunHostKeyPinned(t *testing.T) {
	f := newFakeSSHD(t)
	ran := atomic.Int32{}
	f.handle = func(string, io.Reader, io.Writer, io.Writer) uint32 { ran.Add(1); return 0 }
	tg := f.target()
	if err := SSHRun(context.Background(), tg, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"true"}}}); err != nil {
		t.Fatalf("pinned key: %v", err)
	}
	tg.Close()

	other, _, err := newHostKey("other")
	if err != nil {
		t.Fatal(err)
	}
	sk, err := ssh.ParsePrivateKey(other)
	if err != nil {
		t.Fatal(err)
	}
	tg = f.target()
	tg.HostKey = string(ssh.MarshalAuthorizedKey(sk.PublicKey()))
	tg.Name = "vmchamp-p"
	err = SSHRun(context.Background(), tg, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"true"}}})
	var mm *HostKeyMismatchError
	if !errors.As(err, &mm) || !strings.Contains(err.Error(), "vmchamp-p answered with another ssh host key") {
		t.Fatalf("another host key: %v", err)
	}
	if ran.Load() != 1 || f.logins.Load() != 1 {
		t.Errorf("ran %d, logins %d: want 1, 1", ran.Load(), f.logins.Load())
	}

	tg = f.target()
	tg.HostKey = ""
	if err := SSHRun(context.Background(), tg, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"true"}}}); err == nil || !strings.Contains(err.Error(), "no pinned ssh host key") {
		t.Fatalf("none pinned: %v", err)
	}
	tg.AnyHostKey = true // the builder's unix socket
	if err := SSHRun(context.Background(), tg, SSHRunOptions{ExecOptions: ExecOptions{Command: []string{"true"}}}); err != nil {
		t.Fatalf("any host key: %v", err)
	}
}
