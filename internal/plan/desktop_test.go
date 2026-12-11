package plan

import (
	"os/exec"
	"strings"
	"testing"
)

// The desktop's scripts are valid sh, for every shell a machine may
// run them with.
func TestDesktopScriptsParse(t *testing.T) {
	for _, sh := range []string{"sh", "dash", "bash"} {
		if _, err := exec.LookPath(sh); err != nil {
			continue
		}
		for name, s := range map[string]string{"install": DesktopInstall, "session": DesktopSession} {
			c := exec.Command(sh, "-n")
			c.Stdin = strings.NewReader(s)
			if out, err := c.CombinedOutput(); err != nil {
				t.Errorf("%s -n %s: %v\n%s", sh, name, err, out)
			}
		}
	}
}

// Xvnc listens on the machine's localhost only, without TCP for X, on
// the port the host forwards to.
func TestDesktopSessionXvnc(t *testing.T) {
	for _, want := range []string{"Xvnc :20 ", "-localhost", "-rfbport 5920", "-SecurityTypes None"} {
		if !strings.Contains(DesktopSession, want) {
			t.Errorf("session: no %q", want)
		}
	}
}
