//go:build vmlive

package e2e

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestFilterTUI: a filtered docker machine's refusals show live in the
// filter view (filter add in a terminal); Enter stages the rule, S saves
// it, and the machine reaches the target at once. Then filterTUIGroups.
//
//	DOCKER_HOST=unix:///var/run/docker.sock VMCHAMP_LIVE_BACKENDS=docker go test -tags vmlive -count=1 -v -timeout 40m -run TestFilterTUI ./e2e/
func TestFilterTUI(t *testing.T) {
	b := "docker"
	if !slices.Contains(cfg.backends, b) {
		t.Skipf("%s is not in %s", b, envBackends)
	}
	if why := engineReady(b); why != "" {
		t.Skipf("%s: %s", b, why)
	}
	needInternet(t)
	// Its own config, so the global groups it saves touch no other machine.
	m := newMachine(t, machineOpts{backend: b, distro: cfg.distros[0], role: "tui", network: "filtered", ownConfig: true})
	m.start(t, buildTimeout)
	denied := hostOf(cfg.denied)
	if code, out := curl(t, m, "", cfg.denied); okCode(code) {
		t.Fatalf("%s before any rule: %s", cfg.denied, out)
	}
	// The view opens on the rules; Tab to the blocked pane.
	tm := m.startTerm(t, 2*time.Minute, "filter")
	tm.expect(t, 30*time.Second, `blocked`)
	tm.expect(t, 30*time.Second, regexp.QuoteMeta(denied))
	tm.send("\t")
	// Enter right after the row under the cursor changed is refused
	// (enterGuard, 1s): wait it out.
	time.Sleep(1500 * time.Millisecond)
	tm.send("\r") // Enter: its rule, staged
	tm.expect(t, 10*time.Second, `added`)
	if b, _ := os.ReadFile(m.rulesFile()); strings.Contains(string(b), denied) {
		t.Errorf("the rule is in the file before Ctrl+S:\n%s", b)
	}
	tm.send("\x13") // Ctrl+S
	tm.expect(t, 10*time.Second, `saved`)
	tm.send("q")
	if err := tm.wait(30 * time.Second); err != nil {
		t.Errorf("filter view: %v\n%s", err, indent(tail(tm.text(), 30)))
	}
	b2, _ := os.ReadFile(m.rulesFile())
	if !strings.Contains(string(b2), "\nallow name/https "+denied+":@https\n") {
		t.Errorf("the rules file:\n%s", indent(string(b2)))
	}
	if code, out := curl(t, m, "", cfg.denied); !okCode(code) {
		t.Errorf("%s after the filter view added it: %s", cfg.denied, out)
	}
	t.Run("groups", func(t *testing.T) { filterTUIGroups(t, m) })
}

// filterTUIGroups: in the filter view, two new global groups (the allowed
// URL's host, port 443) and a rule using both, saved after confirming:
// the rules file has the rule, the global groups file the groups, and the
// machine reaches the URL at once.
func filterTUIGroups(t *testing.T, m *machine) {
	host := hostOf(allowedURL())
	hostG, portG := "@e2e-tui-h-"+strings.ToLower(m.name), "@e2e-tui-"+strings.ToLower(m.name)
	gfile := m.groupsFile()
	if code, out := curl(t, m, "", allowedURL()); okCode(code) {
		t.Fatalf("%s before its rule: %s", allowedURL(), out)
	}
	tm := m.startTerm(t, 3*time.Minute, "filter")
	key := func(k string) { // a key (or text) alone, as typed
		time.Sleep(150 * time.Millisecond)
		tm.send(k)
	}
	tm.expect(t, 30*time.Second, `rules`)
	key("@")
	tm.expect(t, 10*time.Second, `@allports`)
	// The group of the host.
	// n: a new group (a allows the one under the cursor).
	key("n")
	tm.expect(t, 10*time.Second, `global`) // asks the new group's name
	key(strings.TrimPrefix(hostG, "@"))
	key("\r")
	tm.expect(t, 10*time.Second, regexp.QuoteMeta(hostG)+`[^\n]*\bglobal\b`) // its view
	key(host)
	key("\r")
	// Wait for the entry's row, not a flash message: the screen redraws
	// only changed lines, so a repeated word would not show again.
	tm.expect(t, 10*time.Second, `\+ include `+regexp.QuoteMeta(host))
	key("\x1b")
	// The group of the port.
	// n: a new group (a allows the one under the cursor).
	key("n")
	tm.expect(t, 10*time.Second, `global`) // asks the new group's name
	key(strings.TrimPrefix(portG, "@"))
	key("\r")
	tm.expect(t, 10*time.Second, regexp.QuoteMeta(portG)+`[^\n]*\bglobal\b`)
	key("443")
	key("\r")
	tm.expect(t, 10*time.Second, `\+ include 443`)
	key("\x1b")
	// The rule, in the rules pane.
	key("@")
	tm.expect(t, 10*time.Second, `rules`)
	key("a")
	rule := "allow name/https " + hostG + ":" + portG
	key(rule)
	key("\r")
	tm.expect(t, 10*time.Second, `[0-9]+  `+regexp.QuoteMeta(rule)) // numbered: taken
	if b, _ := os.ReadFile(gfile); strings.Contains(string(b), hostG) {
		t.Errorf("the group is in the global groups file before Ctrl+S:\n%s", b)
	}
	key("\x13") // Ctrl+S
	// The confirmation names the global group and the one project using it.
	tm.expect(t, 10*time.Second, regexp.QuoteMeta(portG)+`[^\n]*\b1 project\b`)
	key("y")
	tm.expect(t, 10*time.Second, `saved`)
	key("q")
	if err := tm.wait(30 * time.Second); err != nil {
		t.Errorf("filter view: %v\n%s", err, indent(tail(tm.text(), 30)))
	}
	rb, _ := os.ReadFile(m.rulesFile())
	if !strings.Contains(string(rb), "\n"+rule+"\n") || regexp.MustCompile(`(?m)^\s*group\s`).Match(rb) {
		t.Errorf("the rules file lacks %q, or has a group:\n%s", rule, indent(string(rb)))
	}
	gb, err := os.ReadFile(gfile)
	for _, w := range []string{"group " + hostG + "\n  include " + host + "\n", "group " + portG + "\n  include 443\n"} {
		if err != nil || !strings.Contains(string(gb), w) {
			t.Errorf("the global groups file lacks %q: %v\n%s", w, err, indent(string(gb)))
		}
	}
	if code, out := curl(t, m, "", allowedURL()); !okCode(code) {
		t.Errorf("%s through %s after the filter view saved it: %s", allowedURL(), rule, out)
	}
}
