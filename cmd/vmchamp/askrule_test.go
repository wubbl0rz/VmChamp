package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/wubbl0rz/VmChamp/internal/asks"
	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// askProject is a project in network mode network with rules (notices
// on, as by default).
func askProject(t *testing.T, rules, network string) *project.Project {
	t.Helper()
	p := netProject(t, rules)
	s := settings.Defaults(settings.DetectHost())
	s.Network = network
	path, _ := p.SettingsFile()
	if err := s.Save(path, p.Dir); err != nil {
		t.Fatal(err)
	}
	return p
}

func ask(t *testing.T, p *project.Project, rule, why string, at time.Time) *guest.NetAsk {
	t.Helper()
	v, err := netAskView(context.Background(), p, bridge.Request{Op: "net", Net: bridge.NetAsk, Rule: rule, Text: why}, at)
	if err != nil {
		t.Fatalf("%s: %v", rule, err)
	}
	return v
}

var askAt = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

// Wide rules are refused without asking: no ask recorded.
func TestAskRefusesWide(t *testing.T) {
	p := askProject(t, "", engine.NetFiltered)
	for _, rule := range []string{
		"allow ip/tcp @internet:@allports",
		"allow ip/tcp @lan:443",
		"allow ip/tcp @host:8080",
		"allow ip/tcp @private:443",
		"allow ip/tcp @metadata:80",
		"allow ip/tcp @cgnat:443",
		"allow ip/tcp 0.0.0.0/0:443",
		"allow ip/tcp 10.0.0.0/8:22",
		"allow name/https *:@https",
		"allow name/https *.com:@https",
		"deny name/https pypi.org:@https",
		"allow nonsense",
		"allow ip/tcp github.com:22",
		"allow ip/tcp *.nip.io:@allports",
		"allow name/https pypi.org:@allports",
		"allow name/https *.github.io:@https",
		"allow name/https 1-2-3-4.sslip.io:443",
	} {
		if v := ask(t, p, rule, "because", askAt); v.State != guest.AskRefused || v.Reason == "" {
			t.Errorf("%s: %+v, want refused", rule, v)
		}
	}
	if openAsks(p) != nil {
		t.Fatal("refused asks were recorded")
	}
}

// Asks only in network mode filtered: elsewhere the rules mean nothing,
// and closed must not get a way to open anything.
func TestAskOnlyFiltered(t *testing.T) {
	for _, mode := range []string{engine.NetClosed, engine.NetInternet} {
		p := askProject(t, "", mode)
		if v := ask(t, p, "allow name/https pypi.org:@https", "pip", askAt); v.State != guest.AskRefused {
			t.Errorf("%s: %+v, want refused", mode, v)
		}
		if openAsks(p) != nil {
			t.Errorf("%s: asked anyway", mode)
		}
	}
}

// A narrow ask is recorded once, with the normalised rule; the same ask
// again is not new; up to asks.MaxOpen rules are open at once, one more
// is refused, saying so.
func TestAskSeveralOpen(t *testing.T) {
	p := askProject(t, "", engine.NetFiltered)
	v := ask(t, p, "allow   name/https PyPI.org:@https", "pip install requests", askAt)
	if v.State != guest.AskOpen || !v.New || v.Rule != "allow name/https pypi.org:@https" {
		t.Fatalf("first ask: %+v", v)
	}
	if v := ask(t, p, "allow name/https pypi.org:@https", "again", askAt.Add(time.Second)); v.State != guest.AskOpen || v.New {
		t.Fatalf("same ask: %+v", v)
	}
	for i := 1; i < asks.MaxOpen; i++ {
		if v := ask(t, p, fmt.Sprintf("allow name/https a%d.example.com:@https", i), "build", askAt.Add(time.Duration(i)*time.Second)); v.State != guest.AskOpen || !v.New {
			t.Fatalf("ask %d: %+v", i+1, v)
		}
	}
	if n := len(openAsks(p)); n != asks.MaxOpen {
		t.Fatalf("%d open, want %d", n, asks.MaxOpen)
	}
	v = ask(t, p, "allow name/https npmjs.org:@https", "npm", askAt.Add(time.Minute))
	if v.State != guest.AskRefused || !strings.Contains(v.Reason, fmt.Sprint(asks.MaxOpen)+" asks are open") {
		t.Fatalf("ask %d: %+v", asks.MaxOpen+1, v)
	}
}

// The machine's own usage says how many asks may be open (the guest
// cannot import asks).
func TestAskUsageMaxOpen(t *testing.T) {
	if !strings.Contains(guest.FilterAskUsage, fmt.Sprintf("up to %d asks", asks.MaxOpen)) {
		t.Fatalf("vmchamp-info filter ask --help does not say %d:\n%s", asks.MaxOpen, guest.FilterAskUsage)
	}
}

// A denied rule is not asked again for asks.DeniedFor.
func TestAskDeniedWaits(t *testing.T) {
	p := askProject(t, "", engine.NetFiltered)
	rule := "allow name/https pypi.org:@https"
	a := ask(t, p, rule, "pip", askAt)
	if err := (&tuiEnv{p: p}).DecideAsk(rule, a.Asked, false, false); err != nil {
		t.Fatal(err)
	}
	v := ask(t, p, rule, "please", time.Now().Add(time.Minute))
	if v.State != guest.AskRefused || v.Retry.IsZero() {
		t.Fatalf("asked again after a denial: %+v", v)
	}
}

// The agent's why reaches the user without control, bidi or invisible
// characters, cut; an empty one is refused.
func TestAskWhyCleaned(t *testing.T) {
	p := askProject(t, "", engine.NetFiltered)
	why := "pip\x1b]0;evil\x07 ‮install⁦ " + strings.Repeat("x", 500)
	v := ask(t, p, "allow name/https pypi.org:@https", why, askAt)
	if v.State != guest.AskOpen {
		t.Fatalf("%+v", v)
	}
	a := openAsks(p)[0]
	if strings.ContainsAny(a.Why, "\x1b\x07‮⁦") || utf8.RuneCountInString(a.Why) > bridge.MaxAskWhy {
		t.Fatalf("why kept %q", a.Why)
	}
	p2 := askProject(t, "", engine.NetFiltered)
	if v := ask(t, p2, "allow name/https pypi.org:@https", "\x1b‮​", askAt); v.State != guest.AskRefused {
		t.Fatalf("empty why: %+v", v)
	}
}

// A new ask sends no notice (too many notices, user 2026-12-11; until
// notices get buttons of their own): the bridge's answer to the machine
// (netAnswer, its Net) says nothing of one, though notices are on.
func TestAskNoNotice(t *testing.T) {
	p := askProject(t, "", engine.NetFiltered)
	if on, err := projectNotify(p); err != nil || !on {
		t.Fatalf("notices off (%v): the test needs them on", err)
	}
	got, err := netAnswer(context.Background(), p, bridge.Request{Op: "net", Net: bridge.NetAsk, Rule: "allow name/https pypi.org:@https", Text: "pip"})
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(got), &v); err != nil || v["state"] != guest.AskOpen || v["new"] != true {
		t.Fatalf("%s: %v", got, err)
	}
	if strings.Contains(strings.ToLower(got), "notice") {
		t.Fatalf("a notice in the answer: %s", got)
	}
}

// A rule already in the file is no ask.
func TestAskAlreadyThere(t *testing.T) {
	p := askProject(t, "allow name/https pypi.org:@https\n", engine.NetFiltered)
	for _, rule := range []string{"allow name/https pypi.org:@https", "allow name/https pypi.org.:0443"} {
		v := ask(t, p, rule, "pip", askAt)
		if v.State != guest.AskAllowed || v.Reason != "rule 1" || openAsks(p) != nil {
			t.Fatalf("%s: %+v", rule, v)
		}
	}
}

// ASK-2: a denied rule asked again written another way is still denied.
func TestAskDeniedOtherSpelling(t *testing.T) {
	p := askProject(t, "", engine.NetFiltered)
	rule := "allow name/https evil.com:443"
	a0 := ask(t, p, rule, "x", askAt)
	if err := (&tuiEnv{p: p}).DecideAsk(rule, a0.Asked, false, false); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"allow name/https evil.com.:443", "allow name/https evil.com:0443", "allow name/https evil.com:443-443", "allow name/https evil.com:@https"} {
		if a := ask(t, p, v, "please", time.Now().Add(time.Minute)); a.State != guest.AskRefused || a.Retry.IsZero() {
			t.Errorf("%s after a denial of %s: %+v", v, rule, a)
		}
	}
}

// The asked answer lists the asks as JSON; nothing of a rules file
// comment.
func TestNetAsked(t *testing.T) {
	p := askProject(t, commentedRules, engine.NetFiltered)
	ask(t, p, "allow name/https pypi.org:@https", "pip", askAt)
	got, err := netAnswer(context.Background(), p, bridge.Request{Op: "net", Net: bridge.NetAsked})
	if err != nil {
		t.Fatal(err)
	}
	var as guest.NetAsks
	if err := json.Unmarshal([]byte(got), &as); err != nil || len(as.Asks) != 1 || as.Asks[0].State != guest.AskOpen {
		t.Fatalf("%s: %v", got, err)
	}
	if strings.Contains(got, "SECRET") {
		t.Fatalf("a comment: %s", got)
	}
}

// A stop takes out what was allowed until it, and drops the open asks.
func TestEndAsks(t *testing.T) {
	rules := "allow name/https github.com:@https  # CI\n" +
		"allow name/https pypi.org:@https  # " + asks.Note("app", true) + "\n" +
		"allow name/https crates.io:@https  # " + asks.Note("app", false) + "\n"
	p := askProject(t, rules, engine.NetFiltered)
	ask(t, p, "allow name/https npmjs.org:@https", "npm", askAt)
	ask(t, p, "allow name/https crates.io:@https", "cargo", askAt)
	var out bytes.Buffer
	sayEndAsks(&out, p)
	path, _ := p.RulesFile()
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "pypi.org") || !strings.Contains(string(b), "crates.io") || !strings.Contains(string(b), "github.com") {
		t.Fatalf("rules after the stop:\n%s", b)
	}
	if !strings.Contains(out.String(), "pypi.org") || openAsks(p) != nil {
		t.Fatalf("said %q, open asks %v", out.String(), openAsks(p))
	}
}

// status and ls name an open ask and where to decide it; several, their
// count (status their rules too).
func TestAskInStatusAndLs(t *testing.T) {
	p := askProject(t, "", engine.NetFiltered)
	ask(t, p, "allow name/https pypi.org:@https", "pip", askAt)
	it := askItem(openAsks(p), " -m "+p.Name)
	if !strings.Contains(it.Detail, "pypi.org") || !strings.HasPrefix(it.Hint, "vmchamp filter -m ") {
		t.Fatalf("%+v", it)
	}
	ms := []engine.Machine{{Name: p.VM(), Labels: map[string]string{engine.ProjectLabel: p.Dir}}}
	var out bytes.Buffer
	lsAsks(&out, ms)
	if !strings.Contains(out.String(), "asks for a network rule: allow name/https pypi.org:@https") {
		t.Fatalf("ls: %q", out.String())
	}
	ask(t, p, "allow name/https crates.io:@https", "cargo", askAt)
	ask(t, p, "allow name/https npmjs.org:@https", "npm", askAt)
	it = askItem(openAsks(p), "")
	if !strings.HasPrefix(it.Detail, "3 asks open: ") || !strings.Contains(it.Detail, "crates.io") || !strings.Contains(it.Detail, "npmjs.org") {
		t.Fatalf("%+v", it)
	}
	out.Reset()
	lsAsks(&out, ms)
	if !strings.Contains(out.String(), "3 asks open") {
		t.Fatalf("ls: %q", out.String())
	}
}
