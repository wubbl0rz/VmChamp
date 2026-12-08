//go:build vmlive

package e2e

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The prompt's colors, as ${PS1@P} renders them. The prompt itself is
// unit tests' (internal/plan); live: the feature machine's bashrc story
// (bash -i, per distro) and the timed network switch (netswitch_test.go).
const (
	promptInternet = "\x01\x1b[01;38;5;114m\x02"
	promptFiltered = "\x01\x1b[01;38;5;221m\x02"
)

// prompts runs script in an interactive bash of a login over ssh to
// host (m's alias, or its root alias) and returns the P: lines, raw.
func prompts(t *testing.T, m *machine, host, script string) []string {
	t.Helper()
	out, err := sshRaw(t, m, []string{host, "exec bash -li"}, script+"exit\n")
	if err != nil {
		t.Errorf("ssh %s bash -li: %v\n%q", host, err, out)
	}
	var ps []string
	for _, l := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(l, "P:"); ok {
			ps = append(ps, strings.TrimSuffix(p, "\r"))
		}
	}
	return ps
}

// sshRaw is ssh -F (m's entry) with args and stdin, its stdout as is.
func sshRaw(t testing.TB, m *machine, args []string, stdin string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), sshTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, "ssh", append([]string{"-F", m.sshConf(), "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}, args...)...)
	c.Env = m.env
	c.WaitDelay = 5 * time.Second
	c.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	c.Stdout = &out
	err := c.Run()
	return out.String(), err
}
