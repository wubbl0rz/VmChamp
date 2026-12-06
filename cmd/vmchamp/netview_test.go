package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// A rules file full of comments: a comment line, comments after rules,
// in a group block (an error: groups go in the global groups file), and
// one on a line with an error.
const commentedRules = `# SECRET-HEAD the project's rules
allow name/https example.com:@https  # SECRET-1 for the docs
# SECRET-2 between
group @mine  # SECRET-3
  include api.mine.example  # SECRET-4
allow name/https @mine:@https
allow name/https bad host!  # SECRET-5 broken line
allow ip/tcp github.com:@ssh # SECRET-6
`

func netProject(t *testing.T, rules string) *project.Project {
	t.Helper()
	p := blockedProject(t, sampleEvents(time.Now()))
	path, _ := p.RulesFile()
	if err := os.WriteFile(path, []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	old := netdFiles
	netdFiles = func(context.Context, *project.Project) map[string]time.Time {
		return map[string]time.Time{"rules": time.Date(2026, 12, 4, 15, 4, 0, 0, time.Local)}
	}
	t.Cleanup(func() { netdFiles = old })
	return p
}

// No answer to the machine holds a word of a comment of the rules file.
func TestNetAnswerNoComments(t *testing.T) {
	p := netProject(t, commentedRules)
	for _, req := range []bridge.Request{
		{Op: "net", Net: bridge.NetRules},
		{Op: "net", Net: bridge.NetBlocked},
		{Op: "net", Net: bridge.NetTest, Proto: "tcp", Target: "pypi.org"},
		{Op: "net", Net: bridge.NetTest, Proto: "tcp", Target: "example.com"},
		{Op: "net", Net: bridge.NetTest, Proto: "tcp", Target: "api.mine.example:8443"},
	} {
		got, err := netAnswer(context.Background(), p, req)
		if err != nil {
			t.Fatalf("%+v: %v", req, err)
		}
		if strings.Contains(got, "SECRET") || strings.Contains(got, "#") {
			t.Errorf("%s answer has a comment: %s", req.Net, got)
		}
		if len(got) > bridge.MaxNetAnswer {
			t.Errorf("%s: %d bytes", req.Net, len(got))
		}
	}
}

func TestNetRulesView(t *testing.T) {
	p := netProject(t, commentedRules)
	writeGlobalGroups(t, "group @mine\n  include api.mine.example\n")
	v, err := netRulesView(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, r := range v.Rules {
		texts = append(texts, r.Text)
	}
	if strings.Join(texts, "|") != "allow name/https example.com:@https|allow name/https @mine:@https|allow ip/tcp github.com:@ssh" {
		t.Errorf("rules %q", texts)
	}
	if v.Rules[0].Words != "HTTPS to example.com (name checked)" {
		t.Errorf("words %q", v.Rules[0].Words)
	}
	var mine *guest.NetGroup
	for i, g := range v.Groups {
		if g.Name == "@mine" {
			mine = &v.Groups[i]
		}
	}
	if mine == nil || mine.Content != "api.mine.example" || mine.Origin != "global" {
		t.Errorf("groups %+v", v.Groups)
	}
	w := strings.Join(v.Warnings, "\n")
	if !strings.Contains(w, "line 4: groups go in the global groups file") || !strings.Contains(w, "line 7: ") || !strings.Contains(w, "netd keeps the last good version (from 15:04)") {
		t.Errorf("warnings:\n%s", w)
	}
}

func TestNetTestView(t *testing.T) {
	p := netProject(t, commentedRules)
	ctx := context.Background()
	v, err := netTestView(ctx, p, "https://example.com/x", false)
	if err != nil || !v.Allowed || len(v.Answers) != 1 || v.Answers[0].Rule == nil || v.Answers[0].Rule.Num != 1 {
		t.Fatalf("example.com: %v %+v", err, v)
	}
	v, err = netTestView(ctx, p, "pypi.org", false)
	if err != nil || v.Allowed || len(v.Answers) != 1 {
		t.Fatalf("pypi.org: %v %+v", err, v)
	}
	a := v.Answers[0]
	if a.Rule != nil || a.Ask != "allow name/https pypi.org:@https" || a.Group != "@pypi" || a.AskGroup != "allow name/https @pypi:@https" || !a.NoDNS {
		t.Errorf("pypi.org answer %+v", a)
	}
	if !strings.Contains(strings.Join(v.Warnings, "\n"), "without its lines with errors") {
		t.Errorf("warnings %q", v.Warnings)
	}
	// name:port on another port: an answer each.
	v, err = netTestView(ctx, p, "api.mine.example:8443", false)
	if err != nil || v.Allowed || len(v.Answers) != 1 {
		t.Errorf("api.mine.example:8443: %v %+v", err, v)
	}
	if _, err := netTestView(ctx, p, "nodots", false); err == nil {
		t.Errorf("a bad target took")
	}
	// A deny above: the rule to ask for goes above it.
	p = netProject(t, "deny name/https *.evil.example:@https\nallow name/https *:@https\n")
	v, _ = netTestView(ctx, p, "x.evil.example", false)
	if v.Allowed || v.Answers[0].Rule == nil || v.Answers[0].Above != 1 {
		t.Errorf("deny: %+v", v.Answers)
	}
	// udp
	v, err = netTestView(ctx, p, "10.0.0.1:53", true)
	if err != nil || v.Allowed || v.Answers[0].Ask == "" {
		t.Errorf("udp: %v %+v", err, v)
	}
}

func TestNetBlockedView(t *testing.T) {
	now := time.Now()
	p := netProject(t, "allow ip/tcp 1.2.3.4/32:5432 # SECRET\n")
	v, err := netBlockedView(context.Background(), p, now)
	if err != nil || v.Live {
		t.Fatal(err, v.Live)
	}
	byTarget := map[string]guest.NetBlock{}
	for _, b := range v.Targets {
		byTarget[b.Target] = b
	}
	if b := byTarget["pypi.org"]; b.Count != 5 || b.Ask == "" || b.AllowedBy != nil {
		t.Errorf("pypi.org %+v", b)
	}
	if b := byTarget["1.2.3.4:5432"]; b.AllowedBy == nil || b.AllowedBy.Num != 1 || b.AllowedBy.Text != "allow ip/tcp 1.2.3.4/32:5432" {
		t.Errorf("allowed by now: %+v", b)
	}
	if b := byTarget["ads.example.net"]; b.DeniedBy == nil || b.DeniedBy.Num != 2 {
		t.Errorf("denied by a rule: %+v", b)
	}

	// At most maxNetBlocked, the rest counted.
	var es []blocks.Event
	for i := range maxNetBlocked + 5 {
		es = append(es, blocks.Event{Time: now, Kind: "dns", Name: "n" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".example.org"})
	}
	p = blockedProject(t, es)
	v, _ = netBlockedView(context.Background(), p, now)
	if len(v.Targets) != maxNetBlocked || v.More == 0 {
		t.Errorf("%d targets, %d more", len(v.Targets), v.More)
	}
	b, _ := json.Marshal(v)
	if len(b) > bridge.MaxNetAnswer {
		t.Errorf("%d bytes", len(b))
	}
}

// B8: the views' warnings and broken rules reach the machine without
// the host's paths.
func TestNetViewForMachine(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "/" {
		t.Skip("no home")
	}
	p := home + "/.config/vmchamp/features/x"
	rules := &guest.NetRules{Warnings: []string{"your features (" + p + ") has errors"}}
	test := &guest.NetTest{Warnings: []string{p + ":3: bad"}, Answers: []guest.NetAnswer{{Broken: "its group cannot be read: open " + p + ": denied"}}}
	blocked := &guest.NetBlocked{Warnings: []string{"in " + p}}
	for _, v := range []any{rules, test, blocked} {
		forMachine(v)
		b, _ := json.Marshal(v)
		if strings.Contains(string(b), home) || !strings.Contains(string(b), "host path") {
			t.Errorf("%s", b)
		}
	}
}
