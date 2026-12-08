package runcfg

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// testSSHD serves ssh on 127.0.0.1 with the host key hk, any client
// key, exec answering exit status 0; its port.
func testSSHD(t *testing.T, hk ssh.Signer) int {
	t.Helper()
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil }}
	cfg.AddHostKey(hk)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					c.Close()
					return
				}
				go ssh.DiscardRequests(reqs)
				for nch := range chans {
					ch, creqs, err := nch.Accept()
					if err != nil {
						continue
					}
					go func() {
						for r := range creqs {
							r.Reply(r.Type == "exec", nil)
							if r.Type == "exec" {
								ch.SendRequest("exit-status", false, ssh.Marshal(struct{ S uint32 }{0}))
								ch.Close()
							}
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func testSigner(t *testing.T) (ssh.Signer, []byte) {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	blk, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	return s, pem.EncodeToMemory(blk)
}

// VM-F3: ssh through vmchamp's entry takes only the machine's pinned host
// key (its own known_hosts, HostKeyAlias), whatever the user's "Host *"
// says after the Include; another key (whoever took the port) is
// refused before any login.
func TestSSHConfigHostKeyRefused(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	dir := t.TempDir()
	hk, _ := testSigner(t)
	_, clientKey := testSigner(t)
	key := filepath.Join(dir, "id")
	os.WriteFile(key, clientKey, 0o600)
	known := filepath.Join(dir, "proj.known_hosts")
	os.WriteFile(known, []byte("vmchamp-proj "+string(ssh.MarshalAuthorizedKey(hk.PublicKey()))), 0o600)
	run := func(port int) (string, error) {
		h := SSHHost{Name: "proj", User: "dev", Port: port, IdentityFile: key, HostKeyAlias: "vmchamp-proj", KnownHostsFile: known}
		if err := h.Check(); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, "proj.conf"), []byte(SSHConfig(h)), 0o600)
		user := filepath.Join(dir, "config")
		os.WriteFile(user, []byte("Include "+filepath.Join(dir, "*.conf")+"\nHost *\n  StrictHostKeyChecking no\n  UserKnownHostsFile /dev/null\n"), 0o600)
		out, err := exec.Command("ssh", "-F", user, "-o", "BatchMode=yes", "proj.vmchamp", "true").CombinedOutput()
		return string(out), err
	}
	if out, err := run(testSSHD(t, hk)); err != nil {
		t.Fatalf("the pinned key: %v\n%s", err, out)
	}
	other, _ := testSigner(t)
	out, err := run(testSSHD(t, other))
	if err == nil || !strings.Contains(out, "Host key verification failed") {
		t.Fatalf("another host key: %v\n%s", err, out)
	}
	// Not learned: the file still has the pinned key only.
	if b, _ := os.ReadFile(known); strings.Count(string(b), "\n") != 1 {
		t.Errorf("known_hosts changed:\n%s", b)
	}
}
