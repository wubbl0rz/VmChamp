//go:build sshlive

package sshagent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// With a real sshd and OpenSSH's agent forwarding between the asking
// ssh-add and the proxy, as in a machine (go test -tags sshlive): the
// proxy sees ssh-add end (SIGINT), keeps the question open, and the
// words typed after allow the next ssh-add -T without a question.
func TestLiveAskerLeft(t *testing.T) {
	up := testAgent(t)
	dir := shortDir(t)
	keyPath, mine, minePriv := newKey(t, dir, "mine")
	a, c, _ := up.Client()
	a.Add(agent.AddedKey{PrivateKey: minePriv})
	c.Close()
	run := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(dir, "host"))
	run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(dir, "login"))
	pub, _ := os.ReadFile(filepath.Join(dir, "login.pub"))
	os.WriteFile(filepath.Join(dir, "auth"), pub, 0o600)
	l0, _ := net.Listen("tcp", "127.0.0.1:0")
	port := fmt.Sprint(l0.Addr().(*net.TCPAddr).Port)
	l0.Close()
	cfg := filepath.Join(dir, "sshd_config")
	os.WriteFile(cfg, []byte("Port "+port+"\nListenAddress 127.0.0.1\nHostKey "+filepath.Join(dir, "host")+"\nAuthorizedKeysFile "+filepath.Join(dir, "auth")+
		"\nPidFile "+filepath.Join(dir, "pid")+"\nStrictModes no\nUsePAM no\nAllowAgentForwarding yes\nPasswordAuthentication no\n"), 0o600)
	sshd := exec.Command("/usr/sbin/sshd", "-D", "-e", "-f", cfg)
	var sshdOut strings.Builder
	sshd.Stderr = &sshdOut
	if err := sshd.Start(); err != nil {
		t.Skip("no sshd: ", err)
	}
	t.Cleanup(func() { sshd.Process.Kill(); sshd.Wait() })

	codes := &Codes{}
	asked := make(chan string, 8)
	ask := &Asker{Codes: codes, Notice: func(title, body string) (func(), bool) { asked <- title + " | " + body; return nil, true }}
	sock := filepath.Join(dir, "m.sock")
	l, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var logs []string
	px := &Proxy{Machine: "app", Upstream: up, Confirm: ask.Confirm,
		Keys: func() ([]Allowed, error) {
			return []Allowed{{Record: Record{Name: "mine", Fingerprint: Fingerprint(mine.PublicKey())}, Confirm: true}}, nil
		},
		Log: func(f string, a ...any) {
			mu.Lock()
			defer mu.Unlock()
			logs = append(logs, time.Now().Format("15:04:05.000 ")+fmt.Sprintf(f, a...))
		}}
	ask.Late, ask.Log = px.Late, px.Log
	ctx, cancel := context.WithCancel(context.Background())
	go px.Serve(ctx, l)
	t.Cleanup(cancel)
	me, _ := user.Current()
	sshRun := func(cmd string) string {
		c := exec.Command("ssh", "-F", "/dev/null", "-o", "IdentityAgent="+sock, "-o", "IdentitiesOnly=yes", "-i", filepath.Join(dir, "login"),
			"-o", "UserKnownHostsFile="+filepath.Join(dir, "kh"), "-o", "StrictHostKeyChecking=no", "-o", "BatchMode=yes",
			"-o", "ForwardAgent="+sock, "-p", port, me.Username+"@127.0.0.1", cmd)
		c.Stdin = nil
		out, _ := c.CombinedOutput()
		return string(out)
	}
	var out string
	for range 50 {
		if out = sshRun("echo up"); strings.Contains(out, "up") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(out, "up") {
		t.Skipf("no login to the test sshd: %s\n%s", out, sshdOut.String())
	}
	show := func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(logs, "\n")
	}
	start := time.Now()
	out = sshRun("timeout -s INT 2 ssh-add -T " + keyPath + ".pub; echo rc=$?")
	t.Logf("first run (%v):\n%s", time.Since(start).Round(time.Millisecond), out)
	var q string
	select {
	case q = <-asked:
	default:
		t.Fatalf("no question\n%s\nsshd:\n%s", show(), sshdOut.String())
	}
	t.Logf("notice: %s", q)
	code := q[strings.LastIndex(q, " ")+1:]
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(show(), "left · its question stays open") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := codes.Try(code); got != CodeOKLater {
		t.Fatalf("the words after ^C: %q\n%s", got, show())
	}
	out = sshRun("ssh-add -T " + keyPath + ".pub; echo rc=$?")
	t.Logf("second run:\n%s", out)
	if !strings.Contains(out, "rc=0") || len(asked) != 0 {
		t.Errorf("the second run: not signed or asked again (%d questions)", len(asked))
	}
	out = sshRun("timeout -s INT 2 ssh-add -T " + keyPath + ".pub; echo rc=$?")
	if len(asked) != 1 {
		t.Errorf("the third run was not asked: %s", out)
	}
	t.Logf("bridge log:\n%s", show())
}

// A login of a real ssh to a real sshd through the proxy (go test -tags
// sshlive): OpenSSH 8.9 and later sign the hostbound request
// (publickey-hostbound-v00@openssh.com), and the question names the
// user and the host of the checked binding as for a plain publickey one.
func TestLiveHostbound(t *testing.T) {
	up := testAgent(t)
	dir := shortDir(t)
	keyPath, mine, minePriv := newKey(t, dir, "mine")
	a, c, _ := up.Client()
	a.Add(agent.AddedKey{PrivateKey: minePriv})
	c.Close()
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(dir, "host")).CombinedOutput(); err != nil {
		t.Skipf("no ssh-keygen: %v %s", err, out)
	}
	hostPub, _ := os.ReadFile(filepath.Join(dir, "host.pub"))
	hostKey, _, _, _, err := ssh.ParseAuthorizedKey(hostPub)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "auth"), ssh.MarshalAuthorizedKey(mine.PublicKey()), 0o600)
	l0, _ := net.Listen("tcp", "127.0.0.1:0")
	port := fmt.Sprint(l0.Addr().(*net.TCPAddr).Port)
	l0.Close()
	cfg := filepath.Join(dir, "sshd_config")
	os.WriteFile(cfg, []byte("Port "+port+"\nListenAddress 127.0.0.1\nHostKey "+filepath.Join(dir, "host")+"\nAuthorizedKeysFile "+filepath.Join(dir, "auth")+
		"\nPidFile "+filepath.Join(dir, "pid")+"\nStrictModes no\nUsePAM no\nPasswordAuthentication no\n"), 0o600)
	sshd := exec.Command("/usr/sbin/sshd", "-D", "-e", "-f", cfg)
	var sshdOut strings.Builder
	sshd.Stderr = &sshdOut
	if err := sshd.Start(); err != nil {
		t.Skip("no sshd: ", err)
	}
	t.Cleanup(func() { sshd.Process.Kill(); sshd.Wait() })

	var mu sync.Mutex
	var asked []Question
	sock := filepath.Join(dir, "m.sock")
	l, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	px := &Proxy{Machine: "app", Upstream: up,
		Confirm: func(_ context.Context, q Question) Answer {
			mu.Lock()
			defer mu.Unlock()
			asked = append(asked, q)
			return Allow
		},
		Keys: func() ([]Allowed, error) {
			return []Allowed{{Record: Record{Name: "mine", Fingerprint: Fingerprint(mine.PublicKey())}, Confirm: true}}, nil
		},
		HostName: func(pk ssh.PublicKey) string {
			if bytes.Equal(pk.Marshal(), hostKey.Marshal()) {
				return "test.host"
			}
			return ""
		},
		Log: t.Logf}
	ctx, cancel := context.WithCancel(context.Background())
	go px.Serve(ctx, l)
	t.Cleanup(cancel)
	// A relay in front of the proxy that keeps what ssh sends: the test
	// wants to see the method it signed.
	var sent bytes.Buffer
	relay := filepath.Join(dir, "r.sock")
	rl, err := net.Listen("unix", relay)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rl.Close() })
	go func() {
		for {
			in, err := rl.Accept()
			if err != nil {
				return
			}
			go func() {
				defer in.Close()
				out, err := net.Dial("unix", sock)
				if err != nil {
					return
				}
				defer out.Close()
				go io.Copy(in, out)
				buf := make([]byte, 32<<10)
				for {
					n, err := in.Read(buf)
					mu.Lock()
					sent.Write(buf[:n])
					mu.Unlock()
					if _, werr := out.Write(buf[:n]); err != nil || werr != nil {
						return
					}
				}
			}()
		}
	}()
	me, _ := user.Current()
	var out []byte
	for range 50 {
		out, _ = exec.Command("ssh", "-F", "/dev/null", "-o", "IdentityAgent="+relay, "-o", "IdentitiesOnly=yes", "-i", keyPath,
			"-o", "UserKnownHostsFile="+filepath.Join(dir, "kh"), "-o", "StrictHostKeyChecking=no", "-o", "BatchMode=yes",
			"-p", port, me.Username+"@127.0.0.1", "echo up").CombinedOutput()
		if strings.Contains(string(out), "up") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(string(out), "up") {
		t.Skipf("no login to the test sshd: %s\n%s", out, sshdOut.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if !bytes.Contains(sent.Bytes(), []byte(hostboundMethod)) {
		t.Skipf("this ssh did not sign a hostbound request (before OpenSSH 8.9?): asked %+v", asked)
	}
	if len(asked) == 0 {
		t.Fatal("no question")
	}
	q := asked[len(asked)-1]
	if title, _ := QuestionText(q, "x"); title != "app · log in as "+me.Username+"@test.host with mine" {
		t.Errorf("title %q, question %+v", title, q)
	}
}
