//go:build vmlive

package e2e

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// x11Forward: ssh -Y NAME gets a forwarded display (sshd's X11Forwarding,
// its listener on 127.0.0.1 without IPv6, xauth for the cookie). The
// host needs no X server: trusted forwarding without one sends fake
// cookie data, which sshd takes all the same; nothing connects to it.
func x11Forward(t *testing.T, m *machine) {
	ctx, cancel := context.WithTimeout(context.Background(), sshTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, "ssh", "-F", m.sshConf(), "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-v", "-Y", m.alias(), `echo "display=$DISPLAY"; xauth list`)
	// XAUTHORITY a file that is not there, in a dir ssh's xauth may
	// write: one in / (/nonexistent) makes xauth wait 20 s for the lock
	// it cannot make, and ssh with it.
	c.Env = append(append([]string{}, m.env...), "DISPLAY=:99", "XAUTHORITY="+filepath.Join(t.TempDir(), "Xauthority"))
	c.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	t0 := time.Now()
	err := c.Run()
	s := out.String()
	if err != nil || strings.Contains(s, "X11 forwarding request failed") {
		t.Fatalf("ssh -Y %s: %v\n%s", m.name, err, indent(tail(s, 30)))
	}
	d := regexp.MustCompile(`(?m)^display=localhost:(\d+)\.0\s*$`).FindStringSubmatch(s)
	if d == nil {
		t.Fatalf("ssh -Y %s: no DISPLAY localhost:N.0:\n%s", m.name, indent(tail(s, 30)))
	}
	if !regexp.MustCompile(`(?m)/unix:` + d[1] + `\s+MIT-MAGIC-COOKIE-1\s+[0-9a-f]+`).MatchString(s) {
		t.Errorf("ssh -Y %s: no cookie for display %s in xauth list:\n%s", m.name, d[1], indent(tail(s, 30)))
	}
	t.Logf("DISPLAY localhost:%s.0 with a cookie", d[1])
	if took := time.Since(t0); took > 10*time.Second {
		t.Errorf("ssh -Y took %v: something waits (xauth's lock?)", took.Round(100*time.Millisecond))
	}
}
