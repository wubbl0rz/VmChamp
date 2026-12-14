package guest

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh/agent"
)

// No test reads the real session's agent.
func init() { sshAgentKeys = func() ([]string, bool) { return nil, false } }

// The names of the session's agent's keys; none: an empty list; no agent
// (unset, nobody listening): false.
func TestAgentKeyNames(t *testing.T) {
	dir, err := os.MkdirTemp("", "ik")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "a")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ring := agent.NewKeyring()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); agent.ServeAgent(ring, c) }()
		}
	}()
	t.Setenv("SSH_AUTH_SOCK", sock)
	if ks, ok := agentKeyNames(); !ok || ks == nil || len(ks) != 0 {
		t.Errorf("empty: %q %v", ks, ok)
	}
	for _, n := range []string{"github", "signing"} {
		_, priv, _ := ed25519.GenerateKey(rand.Reader)
		ring.Add(agent.AddedKey{PrivateKey: priv, Comment: n})
	}
	if ks, ok := agentKeyNames(); !ok || strings.Join(ks, ",") != "github,signing" {
		t.Errorf("keys: %q %v", ks, ok)
	}
	t.Setenv("SSH_AUTH_SOCK", filepath.Join(dir, "none"))
	if _, ok := agentKeyNames(); ok {
		t.Error("nobody listening: an agent")
	}
	t.Setenv("SSH_AUTH_SOCK", "")
	if _, ok := agentKeyNames(); ok {
		t.Error("unset: an agent")
	}

	var b strings.Builder
	in := &Info{Name: "app", Kind: KindVM, Distro: "Debian", Sudo: true, SSHKeys: []string{"github", "signing"}}
	if err := WriteInfo(&b, in, false, true, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "ssh keys") || !strings.Contains(b.String(), "github, signing") {
		t.Errorf("text:\n%s", b.String())
	}
}
