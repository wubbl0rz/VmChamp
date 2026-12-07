//go:build vmlive

package e2e

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// filteredTimed: m in filtered, cfg.denied refused by no rule. vmchamp
// filter add --for 1m lets it through at once without touching the
// rules file; filter, filter test, status and, in the machine,
// vmchamp-info and vmchamp-info filter (test) show the timed rule with
// its end; at its end netd refuses it again by itself, no command run.
// Then filter rm t1 ends another one early. Without expiry (the minute
// waited is the host side's: live only on the vm of hostSideDistro)
// filter rm t1 ends the first one early.
func filteredTimed(t *testing.T, m *machine, expiry bool) {
	denied := hostOf(cfg.denied)
	rule := "allow name/https " + denied + ":@https"
	if code, out := curl(t, m, "", cfg.denied); okCode(code) {
		t.Fatalf("%s before the timed rule: %s", cfg.denied, out)
	}
	rulesBefore, _ := os.ReadFile(m.rulesFile())
	mark := m.bridgeMark()
	out := addRule(t, m, append([]string{"--for", "1m"}, strings.Fields(rule)...)...)
	added := time.Now()
	// A failed check must not leave the timed allow in force for the
	// checks after this one (it goes before the rules file's rules).
	t.Cleanup(func() {
		if t.Failed() {
			m.run(t, cmdTimeout, append([]string{"filter", "rm"}, strings.Fields(rule)...)...)
		}
	})
	t.Logf("filter add --for 1m:\n%s", indent(out))
	um := regexp.MustCompile(`timed rule t1, until (\d\d:\d\d) \(`).FindStringSubmatch(out)
	if !strings.Contains(out, "allowed for 1m: "+rule) || um == nil {
		t.Fatalf("filter add --for 1m %s:\n%s", rule, indent(out))
	}
	if got, _ := os.ReadFile(m.rulesFile()); string(got) != string(rulesBefore) {
		t.Errorf("filter add --for changed the rules file:\n%s", indent(string(got)))
	}
	time.Sleep(1500 * time.Millisecond) // netd looks at the timed file once a second
	if code, out := curl(t, m, "", cfg.denied); !okCode(code) {
		t.Errorf("%s a second after filter add --for 1m: %s", cfg.denied, out)
	}
	if out, err := m.run(t, cmdTimeout, "filter"); err != nil || !regexp.MustCompile(`(?m)^\s+t1  `+regexp.QuoteMeta(rule)+`\s+.*timed · until `+um[1]+` \(1 min left\)$`).MatchString(out) {
		t.Errorf("filter, the timed rule: %v\n%s", err, indent(out))
	}
	if out, _ := m.run(t, cmdTimeout, "filter", "test", cfg.denied); !strings.Contains(out, "allowed by timed rule t1: "+rule) || !strings.Contains(out, "after it: denied, no rule of the file allows it") {
		t.Errorf("filter test %s:\n%s", cfg.denied, indent(out))
	}
	if out, _ := m.run(t, cmdTimeout, "status"); !regexp.MustCompile(`rules\s+\d+ rules? \+ 1 timed \(` + regexp.QuoteMeta(rule) + ` until ` + um[1]).MatchString(out) {
		t.Errorf("status with a timed rule:\n%s", indent(out))
	}
	info := m.sh(t, "vmchamp-info filter")
	t.Logf("vmchamp-info filter:\n%s", indent(info))
	if !regexp.MustCompile(`network rules · \d+ rules? \+ 1 timed`).MatchString(info) || !regexp.MustCompile(`(?m)^\s+t1  `+regexp.QuoteMeta(rule)+`\s+.*timed · until `+um[1]).MatchString(info) {
		t.Errorf("vmchamp-info filter with a timed rule:\n%s", indent(info))
	}
	if got := m.sh(t, "vmchamp-info"); !regexp.MustCompile(`filtered · \d+ rules? \+ 1 timed`).MatchString(got) {
		t.Errorf("vmchamp-info, the count:\n%s", indent(got))
	}
	if got := m.sh(t, "vmchamp-info filter test "+cfg.denied+"; echo rc=$?"); !strings.Contains(got, "allowed by timed rule t1: "+rule) || !strings.Contains(got, "rc=0") {
		t.Errorf("vmchamp-info filter test %s:\n%s", cfg.denied, indent(got))
	}

	if !expiry {
		filteredTimedRm(t, m)
		return
	}
	// Its end: nothing run on the host, netd refuses again.
	if wait := time.Until(added.Add(62 * time.Second)); wait > 0 {
		time.Sleep(wait)
	}
	waitUntil(t, 30*time.Second, cfg.denied+" refused again after the timed rule's end", func() (bool, string) {
		code, out := curl(t, m, "", cfg.denied)
		return !okCode(code), out
	})
	if log := m.bridgeSince(mark); !strings.Contains(log, "timed rule "+rule+": in force until") || !strings.Contains(log, "timed rule "+rule+": ended") {
		t.Errorf("the bridge log of the timed rule:\n%s", indent(tail(log, 30)))
	}
	if out, _ := m.run(t, cmdTimeout, "filter"); strings.Contains(out, "timed ·") {
		t.Errorf("filter after the end still shows a timed rule:\n%s", indent(out))
	}
	if got := m.sh(t, "vmchamp-info"); strings.Contains(got, "+ 1 timed") {
		t.Errorf("vmchamp-info after the end:\n%s", indent(got))
	}

	// Early: rm t1.
	addRule(t, m, append([]string{"--for", "10m"}, strings.Fields(rule)...)...)
	time.Sleep(1500 * time.Millisecond) // netd looks at the timed file once a second
	if code, out := curl(t, m, "", cfg.denied); !okCode(code) {
		t.Errorf("%s with a new timed rule: %s", cfg.denied, out)
	}
	filteredTimedRm(t, m)
}

// filteredTimedRm: filter rm t1 ends m's timed rule t1 (an allow of the
// denied name's HTTPS) early: netd refuses it again.
func filteredTimedRm(t *testing.T, m *machine) {
	rule := "allow name/https " + hostOf(cfg.denied) + ":@https"
	if out, err := m.run(t, cmdTimeout, "filter", "rm", "t1"); err != nil || !strings.Contains(out, "removed timed rule t1: "+rule) {
		t.Errorf("filter rm t1: %v\n%s", err, indent(out))
	}
	time.Sleep(1500 * time.Millisecond) // netd looks at the timed file once a second
	if code, out := curl(t, m, "", cfg.denied); okCode(code) {
		t.Errorf("%s after filter rm t1: %s", cfg.denied, out)
	}
}
