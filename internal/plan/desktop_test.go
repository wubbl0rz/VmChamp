package plan

import (
	"encoding/xml"
	"io"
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

// The menu is valid XML, and neither it nor the X resources have a
// single quote: both go into the single-quoted sh -c of the session.
func TestDesktopMenu(t *testing.T) {
	d := xml.NewDecoder(strings.NewReader(desktopMenu))
	for {
		if _, err := d.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("menu: %v", err)
		}
	}
	for name, s := range map[string]string{"menu": desktopMenu, "resources": desktopResources, "theme": desktopTheme} {
		if strings.Contains(s, "'") {
			t.Errorf("%s has a single quote", name)
		}
	}
	for _, want := range []string{`id="root-menu"`, "exec xterm", "Reconfigure"} {
		if !strings.Contains(desktopMenu, want) {
			t.Errorf("menu: no %q", want)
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
