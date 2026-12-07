//go:build vmlive

package e2e

// The live tests check what vmchamp does, not how it words it: exit
// codes, the JSON of vmchamp unattended and vmchamp-info --json, the
// files it writes, and the effect in the machine. The wording of its
// messages is the unit tests' (cmd/vmchamp: help goldens, output
// tests), which run in seconds and regenerate; a reworded message must
// not fail a nightly run. Where nothing else tells, a check takes a
// short keyword that names the thing (a machine, a rule, a mode, a
// path, the tag error:), never a sentence.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// exitCode is the exit code of a command run's err: 0 for nil, -1 if
// it did not exit (a timeout, not started).
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.Exited() {
		return ee.ExitCode()
	}
	return -1
}

// wantExit fails t (not fatally) if err is not an exit with code; what
// names the command, out is its output for the log.
func wantExit(t testing.TB, what, out string, err error, code int) bool {
	t.Helper()
	if got := exitCode(err); got != code {
		t.Errorf("%s: exit %d (%v), want %d:\n%s", what, got, err, code, indent(out))
		return false
	}
	return true
}

// refusedErr is how vmchamp refuses: exit 1 with a line tagged error:.
// It tells whether out and err are that.
func refusedErr(out string, err error) bool {
	return exitCode(err) == 1 && hasTag(out, "error")
}

// wantRefused fails t (not fatally) unless out and err are a refusal
// (refusedErr) that names each of words (hasWords).
func wantRefused(t testing.TB, what, out string, err error, words ...string) bool {
	t.Helper()
	if !refusedErr(out, err) || !hasWords(out, words...) {
		t.Errorf("%s: want a refusal (exit 1, error:) naming %q, got exit %d (%v):\n%s", what, words, exitCode(err), err, indent(out))
		return false
	}
	return true
}

// hasTag tells whether a line of out starts with tag: (error, warning,
// hint), as ui.Problem prints them.
func hasTag(out, tag string) bool {
	for l := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(strings.TrimLeft(l, " "), tag+":") {
			return true
		}
	}
	return false
}

// hasWords tells whether out has each of words, each a keyword (not a
// sentence): a name, a path, a rule. A word that starts or ends with a
// letter or digit must not be part of a longer word there.
func hasWords(out string, words ...string) bool {
	for _, w := range words {
		if !wordRe(w).MatchString(out) {
			return false
		}
	}
	return true
}

func wordRe(w string) *regexp.Regexp {
	re := regexp.QuoteMeta(w)
	if w != "" && isWordByte(w[0]) {
		re = `(^|[^A-Za-z0-9_])` + re
	}
	if w != "" && isWordByte(w[len(w)-1]) {
		re += `($|[^A-Za-z0-9_])`
	}
	return regexp.MustCompile(re)
}

func isWordByte(b byte) bool {
	return b == '_' || '0' <= b && b <= '9' || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z'
}

// wantWords fails t (not fatally) unless out has each of words.
func wantWords(t testing.TB, what, out string, words ...string) bool {
	t.Helper()
	if !hasWords(out, words...) {
		t.Errorf("%s: want %q in:\n%s", what, words, indent(out))
		return false
	}
	return true
}

// runSplit is run with stdout apart: stdout (for JSON), all of the
// output (both, for the log) and the error.
func (m *machine) runSplit(t testing.TB, timeout time.Duration, args ...string) (stdout, all string, err error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, live.bin, args...)
	cmd.Dir, cmd.Env, cmd.Stdin = m.dir, m.env, nil
	cmd.WaitDelay = 10 * time.Second
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	t0 := time.Now()
	err = cmd.Run()
	if ctx.Err() != nil {
		err = fmt.Errorf("timed out after %v: %w", timeout, err)
	}
	all = clean(o.String() + e.String())
	m.record(fmt.Sprintf("$ vmchamp %s (%v, err %v)\n%s", strings.Join(args, " "), time.Since(t0).Round(100*time.Millisecond), err, all))
	t.Logf("%s: vmchamp %s: %v%s", m.name, strings.Join(args, " "), time.Since(t0).Round(100*time.Millisecond), errText(err))
	return o.String(), all, err
}

// unattended runs vmchamp unattended args and decodes its JSON into v;
// the test fails (fatally) if it fails or is no JSON.
func (m *machine) unattended(t testing.TB, v any, args ...string) {
	t.Helper()
	out, all, err := m.runSplit(t, cmdTimeout, append([]string{"unattended"}, args...)...)
	if err != nil {
		t.Fatalf("%s: vmchamp unattended %s: %v\n%s", m.name, strings.Join(args, " "), err, indent(all))
	}
	if err := json.Unmarshal([]byte(out), v); err != nil {
		t.Fatalf("%s: vmchamp unattended %s is no JSON: %v\n%s", m.name, strings.Join(args, " "), err, indent(all))
	}
}

// statusJSON is vmchamp unattended status of m.
func (m *machine) statusJSON(t testing.TB) machineState {
	t.Helper()
	var st machineState
	m.unattended(t, &st, "status")
	return st
}

// filterState is what vmchamp unattended filter says (the fields the
// tests look at).
type filterState struct {
	Network string `json:"network"`
	File    string `json:"file"`
	Rules   []struct {
		Num     int    `json:"num"`
		Text    string `json:"text"`
		Words   string `json:"words"`
		Comment string `json:"comment"`
		Broken  string `json:"broken"`
	} `json:"rules"`
	Timed []struct {
		Ref   string `json:"ref"`
		Text  string `json:"text"`
		Until string `json:"until"`
		Error string `json:"error"`
	} `json:"timed"`
	GroupsUsed []string `json:"groups_used"`
	Errors     []struct {
		File  string `json:"file"`
		Line  int    `json:"line"`
		Error string `json:"error"`
	} `json:"errors"`
	Warnings    []string `json:"warnings"`
	SharedHosts []struct {
		Rule string `json:"rule"`
		Text string `json:"text"`
	} `json:"shared_hosts"`
}

// filterJSON is vmchamp unattended filter of m.
func (m *machine) filterJSON(t testing.TB) filterState {
	t.Helper()
	var f filterState
	m.unattended(t, &f, "filter")
	return f
}

// ruleTexts are the texts of f's rules, in order.
func (f filterState) ruleTexts() []string {
	var r []string
	for _, x := range f.Rules {
		r = append(r, x.Text)
	}
	return r
}

// warned tells whether one of f's warnings has each of words.
func (f filterState) warned(words ...string) bool {
	for _, w := range f.Warnings {
		if hasWords(w, words...) {
			return true
		}
	}
	return false
}

// blockEvent is one refusal of vmchamp unattended blocked --events
// (blocks.Event).
type blockEvent struct {
	Time     time.Time `json:"time"`
	Kind     string    `json:"kind"` // dns, tcp, udp, icmp
	Name     string    `json:"name"`
	Addr     string    `json:"addr"`
	Port     int       `json:"port"`
	Carries  string    `json:"carries"` // https (TLS server name), http (Host)
	Rule     int       `json:"rule"`    // the deny rule; 0: no rule allowed it
	RuleText string    `json:"rule_text"`
}

func (e blockEvent) String() string {
	return fmt.Sprintf("%s %s %s:%d carries %q rule %d %q", e.Time.Format("15:04:05"), e.Kind, cmpStr(e.Name, e.Addr), e.Port, e.Carries, e.Rule, e.RuleText)
}

func cmpStr(a, b string) string {
	if a != "" && b != "" {
		return a + "@" + b
	}
	return a + b
}

// blockedState is what vmchamp unattended blocked --events says.
type blockedState struct {
	Network string `json:"network"`
	Live    bool   `json:"live"`
	Targets []struct {
		Target  string   `json:"target"`
		Kinds   []string `json:"kinds"`
		Count   int      `json:"count"`
		Suggest string   `json:"suggest"`
		Rule    int      `json:"rule"`
	} `json:"targets"`
	Events []blockEvent `json:"events"`
}

// blockedJSON is vmchamp unattended blocked --events of m.
func (m *machine) blockedJSON(t testing.TB) blockedState {
	t.Helper()
	var b blockedState
	m.unattended(t, &b, "blocked", "--events")
	return b
}

// waitEvent waits until m's netd recorded a refusal since (by its time)
// that match tells, within timeout, and returns it. again (if not nil)
// is called every few seconds meanwhile: the refused try once more.
func (m *machine) waitEvent(t testing.TB, since time.Time, timeout time.Duration, what string, match func(blockEvent) bool, again func()) (blockEvent, bool) {
	t.Helper()
	end := time.Now().Add(timeout)
	last := time.Now()
	for {
		b := m.blockedJSON(t)
		var recent []string
		for _, e := range b.Events {
			if e.Time.Before(since) {
				continue
			}
			if match(e) {
				return e, true
			}
			recent = append(recent, e.String())
		}
		if time.Now().After(end) {
			t.Errorf("%s: no refusal recorded of %s in %v; since then:\n%s", m.name, what, timeout, indent(tail(strings.Join(recent, "\n"), 20)))
			return blockEvent{}, false
		}
		if again != nil && time.Since(last) > 5*time.Second {
			again()
			last = time.Now()
		}
		time.Sleep(time.Second)
	}
}

// guestInfo is vmchamp-info --json in the machine (guest.Info, the
// fields the tests look at).
type guestInfo struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`   // vm, container
	Engine  string `json:"engine"` // a container's: docker, podman
	Distro  string `json:"distro"`
	Network struct {
		Mode      string `json:"mode"`
		Internet  bool   `json:"internet"`
		LAN       bool   `json:"lan"`
		Host      bool   `json:"host"`
		HostAlias string `json:"host_alias"`
		Gateway   string `json:"gateway"`
		Rules     bool   `json:"rules"`
		Until     string `json:"until"`
		Then      string `json:"then"`
	} `json:"network"`
	Filter *struct {
		Rules []struct {
			Num  int    `json:"num"`
			Text string `json:"text"`
		} `json:"rules"`
		Timed []struct {
			Text  string `json:"text"`
			Timed string `json:"timed"`
		} `json:"timed"`
		Groups []struct {
			Name   string `json:"name"`
			Origin string `json:"origin"`
		} `json:"groups"`
		Warnings []string `json:"warnings"`
	} `json:"filter"`
	FilterError string `json:"filter_error"`
	Mounts      []struct {
		Guest string `json:"guest"`
	} `json:"mounts"`
	Sudo      bool     `json:"sudo"`
	Nested    bool     `json:"nested"`
	KVM       string   `json:"kvm"`
	UserNS    *bool    `json:"userns"`
	Features  []string `json:"features"`
	Available []string `json:"features_available"`
	Own       []string `json:"features_own"`
}

// infoJSON is vmchamp-info --json in m.
func (m *machine) infoJSON(t testing.TB) guestInfo {
	t.Helper()
	out, err := m.ssh(t, sshTimeout, "vmchamp-info --json")
	var in guestInfo
	if err != nil {
		t.Fatalf("%s: vmchamp-info --json: %v\n%s", m.name, err, indent(out))
	}
	if err := json.Unmarshal([]byte(out), &in); err != nil {
		t.Fatalf("%s: vmchamp-info --json is no JSON: %v\n%s", m.name, err, indent(out))
	}
	return in
}

// netTest is vmchamp-info filter test --json (guest.NetTest, the
// fields the tests look at).
type netTest struct {
	Target  string `json:"target"`
	Allowed bool   `json:"allowed"`
	Answers []struct {
		Allowed bool `json:"allowed"`
		Rule    *struct {
			Num   int    `json:"num"`
			Text  string `json:"text"`
			Timed string `json:"timed"`
		} `json:"rule"`
		Ask   string `json:"ask"`
		Entry string `json:"entry"`
	} `json:"answers"`
}

// guestFilterTest runs vmchamp-info filter test --json target in m: what
// it says and its exit code (0 allowed, 1 denied, 2 an error).
func (m *machine) guestFilterTest(t testing.TB, target string) (netTest, int) {
	t.Helper()
	out, err := m.ssh(t, sshTimeout, "vmchamp-info filter test --json "+target)
	code := exitCode(err)
	var nt netTest
	if code == 0 || code == 1 {
		if jerr := json.Unmarshal([]byte(out), &nt); jerr != nil {
			t.Fatalf("%s: vmchamp-info filter test --json %s is no JSON: %v\n%s", m.name, target, jerr, indent(out))
		}
	}
	return nt, code
}

// readyRe is what start shows in a terminal when the machine is ready,
// before it connects (tm.expect): the machine's name and the word
// ready, not the rest of the line. Without a terminal check the state
// instead (m.start, wantRunning).
func readyRe(name string) string {
	return regexp.QuoteMeta(name) + `\s+ready\b`
}

// wantFailed fails t (not fatally) unless err is an exit with code and
// out names each of words. For the guest's helpers (vmchamp-copy,
// vmchamp-forward, ...: exit 1, "name: what" without the error: tag),
// through ssh (whose own failure is 255).
func wantFailed(t testing.TB, what, out string, err error, code int, words ...string) bool {
	t.Helper()
	if exitCode(err) != code || !hasWords(out, words...) {
		t.Errorf("%s: want exit %d naming %q, got exit %d (%v):\n%s", what, code, words, exitCode(err), err, indent(out))
		return false
	}
	return true
}

// wantNetworkNow fails t (fatally) unless the running m is in network
// mode now, no timed switch: a switch applied at once records the
// machine's mode (unattended status network), one saved for the next
// start does not. what and out are the command before, for the log.
func (m *machine) wantNetworkNow(t testing.TB, mode, what, out string) {
	t.Helper()
	st := m.statusJSON(t)
	if st.State != "running" || st.Network != mode || st.NetworkTimed != nil {
		t.Fatalf("%s: after %s: state %q, network %q (timed %+v), want running in %s now:\n%s", m.name, what, st.State, st.Network, st.NetworkTimed, mode, indent(out))
	}
}

// selfReport is vmchamp unattended self status (the host's checks).
type selfReport struct {
	Errors   int `json:"errors"`
	Warnings int `json:"warnings"`
	Sections []struct {
		Title string      `json:"title"`
		Items []selfCheck `json:"items"`
	} `json:"sections"`
}

// selfCheck is one check of selfReport: status info, ok, warning or
// error, its label (a stable name: "virtiofsd sandbox", "container
// machines") and the words.
type selfCheck struct {
	Status string `json:"status"`
	Label  string `json:"label"`
	Detail string `json:"detail"`
	Hint   string `json:"hint"`
	Brief  string `json:"brief"`
}

// parseSelfReport parses vmchamp unattended self status's stdout.
func parseSelfReport(t testing.TB, out string) selfReport {
	t.Helper()
	var r selfReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("unattended self status is no JSON: %v\n%s", err, indent(out))
	}
	return r
}

// item is r's first item labelled label.
func (r selfReport) item(label string) (selfCheck, bool) {
	for _, s := range r.Sections {
		for _, it := range s.Items {
			if it.Label == label {
				return it, true
			}
		}
	}
	return selfCheck{}, false
}

// selfJSON is vmchamp unattended self status with m's environment.
func (m *machine) selfJSON(t testing.TB) selfReport {
	t.Helper()
	out, all, err := m.runSplit(t, cmdTimeout, "unattended", "self", "status")
	// It exits 1 when a check fails; its JSON says which.
	if code := exitCode(err); code != 0 && code != 1 {
		t.Fatalf("%s: unattended self status: %v\n%s", m.name, err, indent(all))
	}
	return parseSelfReport(t, out)
}

// machineNames are the machines vmchamp unattended ls lists (m's
// environment), sorted: "name state" each, to tell that a refused
// command made, removed, started or stopped none.
func machineNames(t testing.TB, m *machine) []string {
	t.Helper()
	var ls struct {
		Machines []struct {
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"machines"`
	}
	m.unattended(t, &ls, "ls")
	var names []string
	for _, x := range ls.Machines {
		names = append(names, x.Name+" "+x.State)
	}
	slices.Sort(names)
	return names
}
