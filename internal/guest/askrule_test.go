package guest

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
)

func runAsk(args ...string) (string, string, int) {
	var out, errb bytes.Buffer
	code := InfoFilter(&out, &errb, args)
	return out.String(), errb.String(), code
}

// An ask goes to the host with the rule and why; the answer says what
// happens next; misuse asks nothing.
func TestFilterAsk(t *testing.T) {
	asked := fakeNet(t, map[string]any{bridge.NetAsk: &NetAsk{Rule: "allow name/https pypi.org:@https", State: AskOpen, New: true}}, nil)
	out, _, code := runAsk("ask", "allow name/https pypi.org:@https", "--why", "pip install requests")
	if code != 0 || !strings.Contains(out, "asked the user for: allow name/https pypi.org:@https") ||
		!strings.Contains(out, "no notice went to the user: tell them yourself") || !strings.Contains(out, "vmchamp filter on the host") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if len(*asked) != 1 || (*asked)[0] != "ask allow name/https pypi.org:@https pip install requests" {
		t.Fatalf("asked %q", *asked)
	}
	for _, args := range [][]string{
		{"ask", "allow name/https pypi.org:@https"},              // no --why
		{"ask", "--why", "x"},                                    // no rule
		{"ask", "allow name/https pypi.org:@https", "--why", ""}, // empty why
		{"ask", "--status", "allow x"},
		{"ask", "allow name/https p\x1bypi.org:443", "--why", "x"},
		{"ask", "allow name/https pypi.org:@https", "--why", strings.Repeat("x", bridge.MaxAskWhyIn+1)},
	} {
		*asked = nil
		if _, _, code := runAsk(args...); code != 2 || len(*asked) != 0 {
			t.Errorf("%q: exit %d, asked %q", args, code, *asked)
		}
	}
}

// Refused and denied exit 1, with the reason.
func TestFilterAskRefused(t *testing.T) {
	fakeNet(t, map[string]any{bridge.NetAsk: &NetAsk{Rule: "allow ip/tcp @internet:@allports", State: AskRefused, Reason: "@internet is too wide to ask for"}}, nil)
	out, _, code := runAsk("ask", "allow ip/tcp @internet:@allports", "--why", "all of it")
	if code != 1 || !strings.Contains(out, "not asked: @internet is too wide") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// --wait looks until the user decided: allowed exits 0, no answer in
// time 3; --json gives one object.
func TestFilterAskWait(t *testing.T) {
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	clock := at
	oldNow, oldSleep := now, sleep
	t.Cleanup(func() { now, sleep = oldNow, oldSleep })
	now = func() time.Time { return clock }
	sleep = func(d time.Duration) { clock = clock.Add(d) }
	open := &NetAsk{Rule: "allow name/https pypi.org:@https", State: AskOpen, Asked: at, New: true}
	allowed := *open
	allowed.State, allowed.UntilStop, allowed.New = AskAllowed, true, false
	fakeNet(t, map[string]any{bridge.NetAsk: open, bridge.NetAsked: &NetAsks{Asks: []NetAsk{allowed}}}, nil)
	out, _, code := runAsk("ask", "allow name/https pypi.org:@https", "--why", "pip", "--wait", "1m")
	if code != 0 || !strings.Contains(out, "allowed until the machine stops") {
		t.Fatalf("exit %d:\n%s", code, out)
	}

	fakeNet(t, map[string]any{bridge.NetAsk: open, bridge.NetAsked: &NetAsks{Asks: []NetAsk{*open}}}, nil)
	out, _, code = runAsk("ask", "--json", "allow name/https pypi.org:@https", "--why", "pip", "--wait", "10s")
	var v NetAsk
	if code != 3 || json.Unmarshal([]byte(out), &v) != nil || v.State != "waiting" {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// With several asks open, --wait goes by its own: others decided do not
// end it, its own decided does while others stay open.
func TestFilterAskWaitSeveral(t *testing.T) {
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	clock := at
	oldNow, oldSleep := now, sleep
	t.Cleanup(func() { now, sleep = oldNow, oldSleep })
	now = func() time.Time { return clock }
	sleep = func(d time.Duration) { clock = clock.Add(d) }
	rule := "allow name/https pypi.org:@https"
	open := &NetAsk{Rule: rule, State: AskOpen, Asked: at, New: true}
	others := []NetAsk{
		{Rule: "allow name/https crates.io:@https", State: AskAllowed, Asked: at},
		{Rule: "allow name/https npmjs.org:@https", State: AskDenied, Asked: at},
		{Rule: rule, State: AskDenied, Asked: at.Add(-2 * time.Hour)}, // an older ask of the same rule
	}
	fakeNet(t, map[string]any{bridge.NetAsk: open, bridge.NetAsked: &NetAsks{Asks: append(others, *open)}}, nil)
	if out, _, code := runAsk("ask", rule, "--why", "pip", "--wait", "10s"); code != 3 {
		t.Fatalf("others decided, own open: exit %d:\n%s", code, out)
	}
	allowed := *open
	allowed.State = AskAllowed
	still := NetAsk{Rule: "allow name/https deb.debian.org:@https", State: AskOpen, Asked: at}
	fakeNet(t, map[string]any{bridge.NetAsk: open, bridge.NetAsked: &NetAsks{Asks: append(others, allowed, still)}}, nil)
	if out, _, code := runAsk("ask", rule, "--why", "pip", "--wait", "10s"); code != 0 || !strings.Contains(out, "allowed: "+rule) {
		t.Fatalf("own allowed, another open: exit %d:\n%s", code, out)
	}
}

func TestFilterAskStatus(t *testing.T) {
	at := time.Now().Add(-time.Minute)
	fakeNet(t, map[string]any{bridge.NetAsked: &NetAsks{Network: "filtered", Asks: []NetAsk{
		{Rule: "allow name/https evil.example:443", State: AskDenied, Asked: at, Decided: at, Retry: at.Add(time.Hour)},
		{Rule: "allow name/https pypi.org:@https", State: AskOpen, Asked: at},
	}}}, nil)
	out, _, code := runAsk("ask", "--status")
	if code != 0 || !strings.Contains(out, "denied, not again before") || !strings.Contains(out, "pypi.org:@https   open") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}
