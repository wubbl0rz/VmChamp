//go:build vmlive

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// blockedChecks: m is filtered and denied was refused by no rule. The
// blocks record (unattended blocked) lists it with a suggested rule and
// takes new refusals live, filter add without rule or terminal is a usage
// error, and the suggested rule lets denied through at once.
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

	// A new refusal shows up in the record with its suggestion: try new
	// (uncached) names, polling unattended blocked, for 30s at most.
	base, fresh, got := time.Now().UnixNano(), "", ""
	var asked []string
	deadline := time.Now().Add(30 * time.Second)
	for fresh == "" {
		for _, tg := range m.blockedJSON(t).Targets {
			for _, n := range asked {
				if tg.Target == n {
					fresh, got = n, tg.Suggest
				}
			}
		}
		if fresh != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Errorf("unattended blocked did not list any of %q", asked)
			break
		}
		n := fmt.Sprintf("follow-%d-%d.example.org", base, len(asked))
		asked = append(asked, n)
		m.ssh(t, sshTimeout, "getent hosts "+n)
		time.Sleep(500 * time.Millisecond)
	}
	if fresh != "" && got != "allow name/https "+fresh+":@https" {
		t.Errorf("unattended blocked: %s suggests %q", fresh, got)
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
