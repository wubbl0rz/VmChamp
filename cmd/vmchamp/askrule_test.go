package main

import (
	"bytes"
	"context"
	"encoding/json"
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

// askProject is a project in network mode (filtered unless said) with
// rules, askNotices on unless off.
func askProject(t *testing.T, rules, network string, notifyOff bool) *project.Project {
	t.Helper()
	p := netProject(t, rules)
	s := settings.Defaults(settings.DetectHost())
	s.Network, s.NoNotify = network, notifyOff
	path, _ := p.SettingsFile()
	if err := s.Save(path, p.Dir); err != nil {
		t.Fatal(err)
	}
	return p
}

// askNotices records the askNotices of asks.
type askNotices struct{ titles, bodies []string }

func (n *askNotices) notice(title, body string) (string, string) {
	n.titles, n.bodies = append(n.titles, title), append(n.bodies, body)
	return bridge.NoticeDBus, ""
}

func ask(t *testing.T, p *project.Project, n *askNotices, rule, why string, at time.Time) *guest.NetAsk {
	t.Helper()
	v, err := netAskView(context.Background(), p, bridge.Request{Op: "net", Net: bridge.NetAsk, Rule: rule, Text: why}, n.notice, at)
	if err != nil {
		t.Fatalf("%s: %v", rule, err)
	}
	return v
}

var askAt = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

// Wide rules are refused without asking: no ask recorded, no notice.
func TestAskRefusesWide(t *testing.T) {
	p := askProject(t, "", engine.NetFiltered, false)
	var n askNotices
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
	} {
		if v := ask(t, p, &n, rule, "because", askAt); v.State != guest.AskRefused || v.Reason == "" {
			t.Errorf("%s: %+v, want refused", rule, v)
		}
	}
	if len(n.bodies) != 0 || openAsk(p) != nil {
		t.Fatalf("refused asks told the user (%q) or were recorded", n.bodies)
	}
}

// Asks only in network mode filtered: elsewhere the rules mean nothing,
// and closed must not get a way to open anything.
func TestAskOnlyFiltered(t *testing.T) {
	for _, mode := range []string{engine.NetClosed, engine.NetInternet} {
		p := askProject(t, "", mode, false)
		var n askNotices
		if v := ask(t, p, &n, "allow name/https pypi.org:@https", "pip", askAt); v.State != guest.AskRefused {
			t.Errorf("%s: %+v, want refused", mode, v)
		}
		if len(n.bodies) != 0 || openAsk(p) != nil {
			t.Errorf("%s: asked anyway", mode)
		}
	}
}

// A narrow ask is recorded and told once, with vmchamp's own title and
// the normalised rule; the same ask again is no second notice; another
// rule waits for the user's answer.
func TestAskOneAtATime(t *testing.T) {
	p := askProject(t, "", engine.NetFiltered, false)
	var n askNotices
	v := ask(t, p, &n, "allow   name/https PyPI.org:@https", "pip install requests", askAt)
	if v.State != guest.AskOpen || !v.New || v.Rule != "allow name/https pypi.org:@https" || v.Notice != bridge.NoticeDBus {
		t.Fatalf("first ask: %+v", v)
	}
	if len(n.bodies) != 1 || n.titles[0] != bridge.NoticeTitle(p.Name, "") ||
		n.bodies[0] != p.Name+" asks for a network rule: allow name/https pypi.org:@https · vmchamp filter" {
		t.Fatalf("notice %q %q", n.titles, n.bodies)
	}
	if v := ask(t, p, &n, "allow name/https pypi.org:@https", "again", askAt.Add(time.Second)); v.State != guest.AskOpen || v.New {
		t.Fatalf("same ask: %+v", v)
	}
	v = ask(t, p, &n, "allow name/https npmjs.org:@https", "npm", askAt.Add(2*time.Second))
	if v.State != guest.AskRefused || !strings.Contains(v.Reason, "pypi.org") {
		t.Fatalf("second rule: %+v", v)
	}
	if len(n.bodies) != 1 {
		t.Fatalf("%d askNotices, want 1", len(n.bodies))
	}
}

// A denied rule is not asked again for an hour.
func TestAskDeniedWaits(t *testing.T) {
	p := askProject(t, "", engine.NetFiltered, false)
	var n askNotices
	rule := "allow name/https pypi.org:@https"
	ask(t, p, &n, rule, "pip", askAt)
	if err := (&tuiEnv{p: p}).DecideAsk(rule, false, false); err != nil {
		t.Fatal(err)
	}
	v := ask(t, p, &n, rule, "please", time.Now().Add(time.Minute))
	if v.State != guest.AskRefused || v.Retry.IsZero() {
		t.Fatalf("asked again after a denial: %+v", v)
	}
	if len(n.bodies) != 1 {
		t.Fatalf("%d askNotices, want 1", len(n.bodies))
	}
}

// The agent's why reaches the user without control, bidi or invisible
// characters, cut; an empty one is refused.
func TestAskWhyCleaned(t *testing.T) {
	p := askProject(t, "", engine.NetFiltered, false)
	var n askNotices
	why := "pip\x1b]0;evil\x07 ‮install⁦ " + strings.Repeat("x", 500)
	v := ask(t, p, &n, "allow name/https pypi.org:@https", why, askAt)
	if v.State != guest.AskOpen {
		t.Fatalf("%+v", v)
	}
	a := openAsk(p)
	if strings.ContainsAny(a.Why, "\x1b\x07‮⁦") || utf8.RuneCountInString(a.Why) > bridge.MaxAskWhy {
		t.Fatalf("why kept %q", a.Why)
	}
	p2 := askProject(t, "", engine.NetFiltered, false)
	if v := ask(t, p2, &n, "allow name/https pypi.org:@https", "\x1b‮​", askAt); v.State != guest.AskRefused {
		t.Fatalf("empty why: %+v", v)
	}
}

// Notices off (setting notify): the ask is recorded, nobody is told.
func TestAskNotifyOff(t *testing.T) {
	p := askProject(t, "", engine.NetFiltered, true)
	var n askNotices
	v := ask(t, p, &n, "allow name/https pypi.org:@https", "pip", askAt)
	if v.State != guest.AskOpen || v.Notice != bridge.NoticeOff || len(n.bodies) != 0 {
		t.Fatalf("%+v, %d askNotices", v, len(n.bodies))
	}
}

// A rule already in the file is no ask.
func TestAskAlreadyThere(t *testing.T) {
	p := askProject(t, "allow name/https pypi.org:@https\n", engine.NetFiltered, false)
	var n askNotices
	v := ask(t, p, &n, "allow name/https pypi.org:@https", "pip", askAt)
	if v.State != guest.AskAllowed || v.Reason != "rule 1" || openAsk(p) != nil || len(n.bodies) != 0 {
		t.Fatalf("%+v", v)
	}
}

// The asked answer lists the asks as JSON; nothing of a rules file
// comment.
func TestNetAsked(t *testing.T) {
	p := askProject(t, commentedRules, engine.NetFiltered, false)
	var n askNotices
	ask(t, p, &n, "allow name/https pypi.org:@https", "pip", askAt)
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

// A stop takes out what was allowed until it, and drops an open ask.
func TestEndAsks(t *testing.T) {
	rules := "allow name/https github.com:@https  # CI\n" +
		"allow name/https pypi.org:@https  # " + asks.Note("app", true) + "\n" +
		"allow name/https crates.io:@https  # " + asks.Note("app", false) + "\n"
	p := askProject(t, rules, engine.NetFiltered, false)
	var n askNotices
	ask(t, p, &n, "allow name/https npmjs.org:@https", "npm", askAt)
	var out bytes.Buffer
	sayEndAsks(&out, p)
	path, _ := p.RulesFile()
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "pypi.org") || !strings.Contains(string(b), "crates.io") || !strings.Contains(string(b), "github.com") {
		t.Fatalf("rules after the stop:\n%s", b)
	}
	if !strings.Contains(out.String(), "pypi.org") || openAsk(p) != nil {
		t.Fatalf("said %q, open ask %v", out.String(), openAsk(p))
	}
}

// status and ls name an open ask and where to decide it.
func TestAskInStatusAndLs(t *testing.T) {
	p := askProject(t, "", engine.NetFiltered, false)
	var n askNotices
	ask(t, p, &n, "allow name/https pypi.org:@https", "pip", askAt)
	it := askItem(openAsk(p), " -m "+p.Name)
	if !strings.Contains(it.Detail, "pypi.org") || !strings.HasPrefix(it.Hint, "vmchamp filter -m ") {
		t.Fatalf("%+v", it)
	}
	var out bytes.Buffer
	lsAsks(&out, []engine.Machine{{Name: p.VM(), Labels: map[string]string{engine.ProjectLabel: p.Dir}}})
	if !strings.Contains(out.String(), "asks for a network rule: allow name/https pypi.org:@https") {
		t.Fatalf("ls: %q", out.String())
	}
}
