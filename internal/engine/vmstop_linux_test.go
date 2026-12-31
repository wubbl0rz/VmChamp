package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Who is asked to power the guest off, in which order: its systemd first, the
// power button only when that fails, and never both once systemd took it.
func TestVMPowerOffOrder(t *testing.T) {
	noSSH := errors.New("no ssh")
	for _, c := range []struct {
		name string
		asks []error // systemd's answers; the last one repeats
		off  bool    // the guest goes off after a taken ask or a press
		time time.Duration
		cut  bool
		want []string
	}{
		{"systemd", []error{nil}, true, 20 * time.Second, false, []string{"ask"}},
		{"button", []error{noSSH}, true, 20 * time.Second, false, []string{"ask", "system_powerdown"}},
		{"systemd hangs", []error{nil}, false, time.Second, true, []string{"ask", "quit"}},
		{"button lost", []error{noSSH}, false, time.Second, true, []string{"ask", "system_powerdown", "quit"}},
		{"ssh late", []error{noSSH, nil}, false, 6 * time.Second, true, []string{"ask", "system_powerdown", "ask", "quit"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			q := fakeHelper(t, dir, qemuBin, qemuPidFile)
			var got []string // vmPowerOff does one thing after the other
			status := "running"
			haltedQMP(t, dir, &status, func(cmd string) {
				if cmd == "query-status" || cmd == "qmp_capabilities" {
					return
				}
				got = append(got, cmd)
				if cmd == "system_powerdown" && c.off {
					q.Process.Kill()
				}
			}, func() { q.Process.Kill() })
			asks := c.asks
			cut, err := vmPowerOff(context.Background(), dir, c.time, func(context.Context) error {
				got = append(got, "ask")
				err := asks[0]
				if len(asks) > 1 {
					asks = asks[1:]
				}
				if err == nil && c.off {
					q.Process.Kill()
				}
				return err
			})
			if err != nil || cut != c.cut {
				t.Errorf("cut %v, error %v; want cut %v", cut, err, c.cut)
			}
			if c.name == "button lost" || c.name == "button" {
				got = slices.Compact(got)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("did %v, want %v", got, c.want)
			}
			if _, ok := vmAlive(dir); ok {
				t.Error("qemu alive after the stop")
			}
		})
	}
}

// A guest that does not run is not asked: it could not answer.
func TestVMPowerOffHaltedNotAsked(t *testing.T) {
	dir := t.TempDir()
	q := fakeHelper(t, dir, qemuBin, qemuPidFile)
	status := "io-error"
	haltedQMP(t, dir, &status, nil, func() { q.Process.Kill() })
	cut, err := vmPowerOff(context.Background(), dir, 10*time.Second, func(context.Context) error {
		t.Error("asked a paused guest")
		return nil
	})
	if cut || err != nil {
		t.Errorf("cut %v, error %v", cut, err)
	}
}

// The power-off must not go through logind, where an inhibitor (Plasma's,
// a package manager's) refuses it or holds it up, and must not wait for its end.
func TestPoweroffCommand(t *testing.T) {
	if slices.Contains(poweroffCommand, "poweroff") || !slices.Contains(poweroffCommand, "poweroff.target") || !slices.Contains(poweroffCommand, "--no-block") {
		t.Errorf("command %v", poweroffCommand)
	}
}

func TestStopJobs(t *testing.T) {
	job := func(of, name string) string {
		return "\r\x1b[K[\x1b[0;31m*     \x1b[0m] " + of + "A stop job is running for " + name + " (20s / 1min 30s)"
	}
	for _, c := range []struct {
		name, log string
		want      []string
	}{
		{"none", "Debian GNU/Linux 13 web ttyS0\n\nweb login: ", nil},
		{"one", job("", "User Manager for UID 1000") + job("", "User Manager for UID 1000"), []string{"User Manager for UID 1000"}},
		{"now only the last", job("(1 of 2) ", "Docker") + job("(2 of 2) ", "User Manager for UID 1000") + job("", "Docker"), []string{"Docker"}},
		{"two", job("(1 of 2) ", "Docker") + job("(2 of 2) ", "PostgreSQL (main)"), []string{"PostgreSQL (main)", "Docker"}},
		{"systemd 257", "\r\x1b[K[ \x1b[0;31m*\x1b[0;1;31m*\x1b[0m\x1b[0;31m*  \x1b[0m] Job stubborn.service/stop running (1min 1s / 1min 29s)", []string{"stubborn.service"}},
		{"systemd 257, two", "\r[*] (1 of 2) Job a.service/stop running (8s / 45s)\r[*] (2 of 2) Job user@1000.service/stop running (9s / 20s)", []string{"user@1000.service", "a.service"}},
		{"a machine's escapes", job("", "x\x1b]0;hi\x07y"), []string{"xy"}},
	} {
		f := filepath.Join(t.TempDir(), "console.log")
		os.WriteFile(f, []byte(c.log), 0o600)
		if got := stopJobs(f); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if got := stopJobs(filepath.Join(t.TempDir(), "gone")); got != nil {
		t.Errorf("no console: %q", got)
	}
}

func TestCutText(t *testing.T) {
	if got, want := cutText(time.Minute, nil), "the machine did not shut down in 1m, ended it"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got := cutText(time.Minute, []string{"Docker", "x"}); !strings.Contains(got, "it still waited for Docker, x") {
		t.Errorf("%q", got)
	}
}

// guestSync's script runs in the machine's sh, bash or dash.
func TestSyncScriptParses(t *testing.T) {
	for _, sh := range []string{"sh", "bash", "dash"} {
		if _, err := exec.LookPath(sh); err != nil {
			continue
		}
		if out, err := exec.Command(sh, "-n", "-c", syncScript).CombinedOutput(); err != nil {
			t.Errorf("%s: %v: %s", sh, err, out)
		}
	}
}
