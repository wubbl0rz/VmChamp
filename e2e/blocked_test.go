//go:build vmlive

package e2e

import (
	"bytes"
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
	rec := m.blockedJSON(t)
	suggest := ""
	for _, tg := range rec.Targets {
		if tg.Target == denied {
			suggest = tg.Suggest
		}
	}
	if !rec.Live || suggest != "allow name/https "+denied+":@https" {
		t.Errorf("unattended blocked: live %v, %s suggests %q: %+v", rec.Live, denied, suggest, rec.Targets)
	}
	// The view names the target with its suggested rule.
	if out, err := m.run(t, cmdTimeout, "filter", "blocked"); err != nil || !hasWords(out, denied, "allow name/https "+denied+":@https") {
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
	// A refusal before it follows is one of the "earlier" it counts,
	// not shown: a new name each try (none cached in the machine) until
	// the stream shows one.
	base, fresh := time.Now().UnixNano(), ""
	var asked []string
	deadline := time.Now().Add(30 * time.Second)
	for fresh == "" {
		for _, n := range asked {
			if strings.Contains(follow.String(), n) {
				fresh = n
			}
		}
		if fresh != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Errorf("filter blocked --follow did not show any of %q:\n%s", asked, indent(follow.String()))
			break
		}
		n := fmt.Sprintf("follow-%d-%d.example.org", base, len(asked))
		asked = append(asked, n)
		m.ssh(t, sshTimeout, "getent hosts "+n)
		time.Sleep(500 * time.Millisecond)
	}
	if fresh != "" && !strings.Contains(follow.String(), "allow name/https "+fresh+":@https") {
		t.Errorf("--follow without the suggestion:\n%s", indent(follow.String()))
	}

	// No terminal, no rule: a usage error.
	out, err := m.run(t, cmdTimeout, "filter", "add")
	wantExit(t, "filter add without a rule and terminal", out, err, 2)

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
