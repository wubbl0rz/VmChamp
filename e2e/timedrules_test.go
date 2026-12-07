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
	// unattended filter: timed rule t1, the rule, until a minute on.
	if f := m.filterJSON(t); len(f.Timed) != 1 || f.Timed[0].Ref != "t1" || f.Timed[0].Text != rule || !untilAbout(f.Timed[0].Until, added.Add(time.Minute)) {
		t.Fatalf("unattended filter after filter add --for 1m %s: timed %+v", rule, f.Timed)
	}
	if got, _ := os.ReadFile(m.rulesFile()); string(got) != string(rulesBefore) {
		t.Errorf("filter add --for changed the rules file:\n%s", indent(string(got)))
	}
	time.Sleep(1500 * time.Millisecond) // netd looks at the timed file once a second
	if code, out := curl(t, m, "", cfg.denied); !okCode(code) {
		t.Errorf("%s a second after filter add --for 1m: %s", cfg.denied, out)
	}
	// The views name it; filter test allows it (exit 0) by t1.
	if out, err := m.run(t, cmdTimeout, "filter"); err != nil || !hasWords(out, "t1", rule) {
		t.Errorf("filter, the timed rule: %v\n%s", err, indent(out))
	}
	if out, err := m.run(t, cmdTimeout, "filter", "test", cfg.denied); err != nil || !hasWords(out, "t1") {
		t.Errorf("filter test %s: %v\n%s", cfg.denied, err, indent(out))
	}
	// In the machine: vmchamp-info --json has it, filter test there
	// allows it by t1.
	if in := m.infoJSON(t); in.Filter == nil || len(in.Filter.Timed) != 1 || in.Filter.Timed[0].Timed != "t1" || in.Filter.Timed[0].Text != rule {
		t.Errorf("vmchamp-info --json, the timed rule: %+v", in.Filter)
	}
	if nt, code := m.guestFilterTest(t, cfg.denied); code != 0 || !nt.Allowed || len(nt.Answers) == 0 || nt.Answers[0].Rule == nil || nt.Answers[0].Rule.Timed != "t1" {
		t.Errorf("vmchamp-info filter test %s: exit %d, %+v", cfg.denied, code, nt)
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
	// The bridge log: the timed rule's key, its start and its end.
	if _, ok := inOrder(m.bridgeSince(mark), regexp.QuoteMeta("timed rule "+rule+": "), regexp.QuoteMeta("timed rule "+rule+": ")+`ended\b`); !ok {
		t.Errorf("the bridge log of the timed rule:\n%s", indent(tail(m.bridgeSince(mark), 30)))
	}
	if f := m.filterJSON(t); len(f.Timed) != 0 {
		t.Errorf("unattended filter after the end still has a timed rule: %+v", f.Timed)
	}
	if in := m.infoJSON(t); in.Filter == nil || len(in.Filter.Timed) != 0 {
		t.Errorf("vmchamp-info --json after the end: %+v", in.Filter)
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
	if out, err := m.run(t, cmdTimeout, "filter", "rm", "t1"); err != nil || len(m.filterJSON(t).Timed) != 0 {
		t.Errorf("filter rm t1 (%s): %v, a timed rule is left\n%s", rule, err, indent(out))
	}
	time.Sleep(1500 * time.Millisecond) // netd looks at the timed file once a second
	if code, out := curl(t, m, "", cfg.denied); okCode(code) {
		t.Errorf("%s after filter rm t1: %s", cfg.denied, out)
	}
}

// untilAbout tells whether until (RFC 3339) is want, give or take 15
// seconds (minutes are whole on the clock).
func untilAbout(until string, want time.Time) bool {
	u, err := time.Parse(time.RFC3339, until)
	if err != nil {
		return false
	}
	d := u.Sub(want)
	return d > -15*time.Second && d < 15*time.Second
}
