//go:build vmlive

package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// clockPause is how long clockAfterPause stops the machine: longer than
// the bridge's ssh outlives a machine that stands still (its
// ServerAlive, 3×15s), so that the bridge sees it gone and back, as
// after a host's suspend.
const clockPause = 70 * time.Second

// clockAfterPause: a vm machine stopped (QMP stop) for clockPause comes
// back with its clock that much behind, as kvm-clock stood still too;
// the bridge waits for the paused machine (rather than ending) and,
// within half a minute after QMP cont, sets its clock to the host's.
func clockAfterPause(t *testing.T, m *machine) {
	if off, err := guestClockOff(t, m); err != nil || off.Abs() > 2*time.Second {
		t.Fatalf("%s: the clock before the pause: %v off, %v", m.name, off, err)
	}
	mark := m.bridgeMark()
	sock := filepath.Join(m.runtimeDir(), "qmp.sock")
	qmpCmd(t, sock, "stop")
	resumed := false
	defer func() {
		if !resumed {
			qmpCmd(t, sock, "cont")
		}
	}()
	t.Logf("%s paused for %v", m.name, clockPause)
	time.Sleep(clockPause)
	qmpCmd(t, sock, "cont")
	resumed = true
	cont := time.Now()
	waitUntil(t, 60*time.Second, "the machine's clock set to the host's", func() (bool, string) {
		off, err := guestClockOff(t, m)
		return err == nil && off.Abs() <= time.Second, fmt.Sprintf("off by %v (%v); bridge log:\n%s", off, err, indent(m.bridgeSince(mark)))
	})
	t.Logf("%s: clock right %v after cont", m.name, time.Since(cont).Round(time.Second))
	// The bridge set it (its log's keys: it saw the pause, then the
	// clock off by the pause's minute; the wording is
	// internal/bridge/clock_test.go's), and goes on serving.
	log := m.bridgeSince(mark)
	if _, ok := inOrder(log, `\bpaused\b`, `\bclock\b.*\b1m[0-9.]+s\b`); !ok {
		t.Errorf("the bridge log lacks the pause and the clock 1m off, in order:\n%s", indent(log))
	}
	if m.bridgePid() == 0 {
		t.Errorf("the bridge ended after the pause:\n%s", indent(log))
	}
	copyNow(t, m)
}

// guestClockOff is m's clock minus the host's, the host's taken halfway
// through the ssh that reads m's.
func guestClockOff(t *testing.T, m *machine) (time.Duration, error) {
	t0 := time.Now()
	out, err := m.ssh(t, sshTimeout, "date +%s%N")
	t1 := time.Now()
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("date said %q", out)
	}
	// The command runs at the end of the ssh, after its handshake: the
	// later half is the closer guess.
	host := t0.Add(t1.Sub(t0) * 3 / 4)
	return time.Unix(0, n).Sub(host), nil
}

// qmpCmd runs one QMP command without arguments on the qemu at sock.
func qmpCmd(t *testing.T, sock, cmd string) {
	t.Helper()
	c, err := net.DialTimeout("unix", sock, 5*time.Second)
	if err != nil {
		t.Fatalf("qmp %s: %v", cmd, err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(c)
	if _, err := r.ReadString('\n'); err != nil { // the greeting
		t.Fatalf("qmp %s: %v", cmd, err)
	}
	for _, e := range []string{"qmp_capabilities", cmd} {
		fmt.Fprintf(c, `{"execute":%q}`+"\n", e)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				t.Fatalf("qmp %s: %v", e, err)
			}
			var msg struct {
				Event  string          `json:"event"`
				Return json.RawMessage `json:"return"`
				Error  *struct {
					Desc string `json:"desc"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(line), &msg); err != nil {
				t.Fatalf("qmp %s: %v: %q", e, err, line)
			}
			if msg.Event != "" {
				continue
			}
			if msg.Error != nil {
				t.Fatalf("qmp %s: %s", e, msg.Error.Desc)
			}
			break
		}
	}
}
