//go:build vmlive

package e2e

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// sshAs runs ssh -F (m's entry) with args, as sshRoot and m.ssh do.
func sshAs(t testing.TB, m *machine, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), sshTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, "ssh", append([]string{"-F", m.sshConf(), "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}, args...)...)
	c.Env = m.env
	c.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	return clean(out.String()), err
}

// rootLogin: ssh root.NAME.vmchamp is root, with the root key from
// vmchamp's keys dir (not ~/.ssh) and never the ssh agent; root takes no
// other key: not the user's from the host, not one the user makes in
// the machine (ssh root@localhost).
func rootLogin(t *testing.T, m *machine) {
	stdioLatency(t, m)
	if out, err := sshAs(t, m, m.rootAlias(), "id -u"); err != nil || strings.TrimSpace(out) != "0" {
		t.Errorf("ssh %s id -u: %v\n%s", m.rootAlias(), err, indent(out))
	}
	g, err := exec.Command("ssh", "-G", "-F", m.sshConf(), m.rootAlias()).Output()
	if err != nil {
		t.Fatalf("ssh -G %s: %v", m.rootAlias(), err)
	}
	key := filepath.Join(live.data, "vmchamp", "keys", "root_ed25519")
	for _, want := range []string{"\nuser root\n", "\nforwardagent no\n", "\nidentitiesonly yes\n", "\nidentityfile " + key + "\n"} {
		if !strings.Contains(string(g), want) {
			t.Errorf("ssh -G %s lacks %q:\n%s", m.rootAlias(), strings.TrimSpace(want), indent(string(g)))
		}
	}
	// The user's entry (the user's key) as root: refused.
	if out, err := sshAs(t, m, "-l", "root", m.alias(), "id -u"); err == nil || !strings.Contains(out, "Permission denied") {
		t.Errorf("root with the user's key: %v\n%s", err, indent(out))
	}
	// In the machine, the user with a key of its own: refused.
	in := `command -v ssh >/dev/null || { echo no-ssh-client; exit 0; }
d=$(mktemp -d) && ssh-keygen -q -t ed25519 -N '' -f "$d/k" &&
ssh -i "$d/k" -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o ConnectTimeout=10 root@127.0.0.1 true; echo "exit $?"; rm -rf "$d"`
	out, _ := m.ssh(t, sshTimeout, in)
	switch {
	case strings.Contains(out, "no-ssh-client"):
		t.Logf("no ssh client in the machine: root@127.0.0.1 not tried")
	case strings.Contains(out, "exit 0"):
		t.Errorf("root@127.0.0.1 from inside with the user's own key got in:\n%s", indent(out))
	case !strings.Contains(out, "Permission denied") && !strings.Contains(out, "Connection refused"):
		t.Errorf("root@127.0.0.1 from inside:\n%s", indent(out))
	default:
		t.Logf("root@127.0.0.1 from inside: %s", strings.TrimSpace(tail(out, 2)))
	}
}

// rootID: ssh root.NAME.vmchamp id -u is 0 (also over a ProxyCommand: closed
// containers' sshd -i, closed vms' vsock).
func rootID(t *testing.T, m *machine) {
	stdioLatency(t, m)
	if out, err := sshAs(t, m, m.rootAlias(), "id -u"); err != nil || strings.TrimSpace(out) != "0" {
		t.Errorf("ssh %s id -u: %v\n%s", m.rootAlias(), err, indent(out))
	}
}

// stdioStopped: ssh-stdio on m, stopped, fails with one line, the error
// and what to run (editors show it in a popup).
func stdioStopped(t *testing.T, m *machine) {
	out, err := m.run(t, cmdTimeout, "internal", "ssh-stdio", m.vmName())
	want := "error: " + m.name + " is not running · vmchamp start " + m.name
	if err == nil || strings.TrimSpace(out) != want {
		t.Errorf("ssh-stdio on the stopped machine: %v, want the line %q:\n%s", err, want, indent(out))
	}
}

// stdioLatency logs what the ProxyCommand costs a connection: from
// starting vmchamp internal ssh-stdio to sshd's first byte (the banner), the
// fastest and slowest of 5.
func stdioLatency(t *testing.T, m *machine) {
	var times []time.Duration
	for range 5 {
		c := exec.Command(live.bin, "internal", "ssh-stdio", m.vmName())
		c.Env = m.env
		out, err := c.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		in, _ := c.StdinPipe()
		t0 := time.Now()
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 4)
		_, rerr := io.ReadFull(out, b)
		d := time.Since(t0)
		in.Close()
		c.Process.Kill()
		c.Wait()
		if rerr != nil || string(b) != "SSH-" {
			t.Errorf("ssh-stdio %s: %q, %v", m.vmName(), b, rerr)
			return
		}
		times = append(times, d)
	}
	slices.Sort(times)
	t.Logf("ssh-stdio to sshd's banner: %v to %v", times[0].Round(time.Millisecond), times[len(times)-1].Round(time.Millisecond))
}

// transfers: scp and git over ssh work through the entry (its
// ProxyCommand), as root too for scp.
func transfers(t *testing.T, m *machine) {
	f := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(f, []byte("vmchamp-scp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dst := range []string{m.alias() + ":scp-test", m.rootAlias() + ":/root/scp-test"} {
		c := exec.Command("scp", "-F", m.sshConf(), "-o", "BatchMode=yes", f, dst)
		c.Env = m.env
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("scp to %s: %v\n%s", dst, err, indent(string(out)))
		}
	}
	if out := m.sh(t, "cat scp-test && rm scp-test"); !strings.Contains(out, "vmchamp-scp") {
		t.Errorf("scp-test: %q", out)
	}
	if out, err := sshAs(t, m, m.rootAlias(), "cat /root/scp-test && rm /root/scp-test"); err != nil || !strings.Contains(out, "vmchamp-scp") {
		t.Errorf("/root/scp-test: %v %q", err, out)
	}
	m.sh(t, "rm -rf git-test.git && git init -q --bare git-test.git")
	c := exec.Command("git", "ls-remote", m.alias()+":git-test.git")
	c.Env = append(append([]string{}, m.env...), "GIT_SSH_COMMAND=ssh -F "+m.sshConf()+" -o BatchMode=yes")
	if out, err := c.CombinedOutput(); err != nil {
		t.Errorf("git ls-remote: %v\n%s", err, indent(string(out)))
	}
	m.sh(t, "rm -rf git-test.git")
}
