//go:build vmlive

package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer is a bytes.Buffer a command writes while the test reads.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// blockedChecks: m in filtered, denied refused by no rule so far. The
// record of blocks has it, with the line that would allow it
// (unattended blocked, filter blocked); a --follow started before sees
// a new refusal as it happens; filter add without a rule and without a
// terminal is a usage error; the suggested line, added, lets denied
// through at once (removed again after).
func blockedChecks(t *testing.T, m *machine, denied string) {
	t.Helper()
	type target struct {
		Target  string   `json:"target"`
		Kinds   []string `json:"kinds"`
		Count   int      `json:"count"`
		Suggest string   `json:"suggest"`
	}
	var rec struct {
		Live    bool     `json:"live"`
		Targets []target `json:"targets"`
	}
	out, err := m.run(t, cmdTimeout, "unattended", "blocked")
	if err != nil || json.Unmarshal([]byte(out), &rec) != nil {
		t.Fatalf("unattended blocked: %v\n%s", err, indent(out))
	}
	suggest := ""
	for _, tg := range rec.Targets {
		if tg.Target == denied {
			suggest = tg.Suggest
		}
	}
	if !rec.Live || suggest != "allow name/https "+denied+":@https" {
		t.Errorf("unattended blocked: live %v, %s suggests %q:\n%s", rec.Live, denied, suggest, indent(out))
	}
	if out, err := m.run(t, cmdTimeout, "filter", "blocked"); err != nil || !strings.Contains(out, "allow name/https "+denied+":@https") || !strings.Contains(out, "suggestion") {
		t.Errorf("filter blocked: %v\n%s", err, indent(out))
	}

	// --follow, started before: a new refusal shows up.
	cmd := exec.Command(live.bin, "filter", "blocked", "--follow")
	cmd.Dir, cmd.Env = m.dir, m.env
	var follow syncBuffer
	cmd.Stdout, cmd.Stderr = &follow, &follow
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	// Only once it follows: a refusal before is one of the "earlier" it
	// counts, and netd records the same name again only after
	// blocks.Repeat, so the stream would never show it.
	deadline := time.Now().Add(30 * time.Second)
	for !strings.Contains(follow.String(), "following what the rules refuse") && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	fresh := fmt.Sprintf("follow-%d.example.org", time.Now().UnixNano())
	deadline = time.Now().Add(30 * time.Second)
	for !strings.Contains(follow.String(), fresh) {
		if time.Now().After(deadline) {
			t.Errorf("filter blocked --follow did not show %s:\n%s", fresh, indent(follow.String()))
			break
		}
		m.ssh(t, sshTimeout, "getent hosts "+fresh)
		time.Sleep(500 * time.Millisecond)
	}
	if !strings.Contains(follow.String(), "allow name/https "+fresh+":@https") {
		t.Errorf("--follow without the suggestion:\n%s", indent(follow.String()))
	}

	// No terminal, no rule: a usage error.
	out, err = m.run(t, cmdTimeout, "filter", "add")
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 || !strings.Contains(out, "which rule?") {
		t.Errorf("filter add without a rule and terminal: %v\n%s", err, indent(out))
	}

	// The suggestion lets it through at once.
	addRule(t, m, strings.Fields(suggest)...)
	if code, out := curl(t, m, "", cfg.denied); !okCode(code) {
		t.Errorf("%s after filter add %s: %s", cfg.denied, suggest, out)
	}
	if out, err := m.run(t, cmdTimeout, "filter", "rm", suggest); err != nil {
		t.Fatalf("filter rm %s: %v\n%s", suggest, err, indent(out))
	}
	if code, out := curl(t, m, "", cfg.denied); okCode(code) {
		t.Errorf("%s after filter rm %s: %s", cfg.denied, suggest, out)
	}
}
