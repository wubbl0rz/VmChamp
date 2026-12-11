package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// blockedProject is an isolated project whose record holds events, with no
// netd running.
func blockedProject(t *testing.T, events []blocks.Event) *project.Project {
	t.Helper()
	p := isolatedProject(t)
	old := netdControl
	netdControl = func(context.Context, *project.Project) string { return "" }
	t.Cleanup(func() { netdControl = old })
	var s blocks.State
	for _, e := range events {
		s.Add(e)
	}
	path, err := p.BlockedFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := blocks.Save(path, &s); err != nil {
		t.Fatal(err)
	}
	return p
}

func sampleEvents(now time.Time) []blocks.Event {
	var es []blocks.Event
	for i := range 5 {
		es = append(es, blocks.Event{Time: now.Add(-2*time.Hour - time.Duration(i)*time.Second), Kind: "dns", Name: "pypi.org"})
	}
	es = append(es,
		blocks.Event{Time: now.Add(-3 * time.Hour), Kind: "dns", Name: "a.cdn.example.com"},
		blocks.Event{Time: now.Add(-3 * time.Hour), Kind: "dns", Name: "b.cdn.example.com"},
		blocks.Event{Time: now.Add(-10 * time.Minute), Kind: "tcp", Addr: "1.2.3.4", Port: 5432},
		blocks.Event{Time: now.Add(-time.Minute), Kind: "dns", Name: "ads.example.net", Rule: 2, RuleText: "deny name/https ads.example.net:@https"},
	)
	return es
}

func rowTargets(out string) []string {
	var ts []string
	in := false
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		switch {
		case len(f) > 0 && f[0] == "target":
			in = true
		case in && len(f) > 4 && strings.HasPrefix(l, "  "):
			ts = append(ts, f[0])
		default:
			in = false
		}
	}
	return ts
}

// filter blocked: a table by count with suggestions and the deny rule;
// --recent, --since, --kind and a text narrow and sort it.
func TestFilterBlocked(t *testing.T) {
	now := time.Now()
	p := blockedProject(t, sampleEvents(now))
	run := func(o blockedOpts) string {
		t.Helper()
		var out bytes.Buffer
		if err := filterBlocked(context.Background(), p, &out, o); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	out := run(blockedOpts{})
	// pypi.org is in @pypi: its row has the group's rule only.
	if strings.Contains(out, " or ") || strings.Contains(out, "pypi.org:@https") {
		t.Errorf("more than one rule in a row:\n%s", out)
	}
	for _, want := range []string{"target", "count", "allow with", "allow name/https @pypi:@https", "allow ip/tcp 1.2.3.4/32:5432",
		"allow name/https *.cdn.example.com:@https (2 names)", "allow name/https ads.example.net:@https (denied by rule 2: deny name/https ads.example.net:@https)", "2h ago", "10m ago",
		"\n\nhint: add one with vmchamp filter add RULE\n  vmchamp filter · easier: pick and allow there\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if got := rowTargets(out); len(got) != 6 || got[0] != "pypi.org" || got[1] != "*.cdn.example.com" {
		t.Errorf("by count: %q", got)
	}
	if got := rowTargets(run(blockedOpts{view: blocks.View{Recent: true}})); len(got) != 6 || got[0] != "ads.example.net" || got[1] != "1.2.3.4:5432" {
		t.Errorf("recent: %q", got)
	}
	if got := rowTargets(run(blockedOpts{view: blocks.View{Since: time.Hour}})); strings.Join(got, " ") != "ads.example.net 1.2.3.4:5432" {
		t.Errorf("since 1h: %q", got)
	}
	if got := rowTargets(run(blockedOpts{view: blocks.View{Kind: "tcp"}})); strings.Join(got, " ") != "1.2.3.4:5432" {
		t.Errorf("kind tcp: %q", got)
	}
	if got := rowTargets(run(blockedOpts{text: "cdn"})); len(got) != 3 || got[0] != "*.cdn.example.com" {
		t.Errorf("text cdn: %q", got)
	}
	if out := run(blockedOpts{text: "zzz"}); !strings.Contains(out, "\n\nhint: nothing blocked matches \"zzz\"\n") {
		t.Errorf("nothing fits:\n%s", out)
	}
}

// filter blocked tags a target with its group in a column of its own,
// the targets of a group together (by count: other.example.com would
// come between them).
func TestFilterBlockedGroupColumn(t *testing.T) {
	now := time.Now()
	var es []blocks.Event
	add := func(name string, n int) {
		for i := range n {
			es = append(es, blocks.Event{Time: now.Add(-time.Hour - time.Duration(i)*time.Second), Kind: "dns", Name: name})
		}
	}
	add("files.pythonhosted.org", 5)
	add("other.example.com", 3)
	add("pypi.org", 1)
	p := blockedProject(t, es)
	var out bytes.Buffer
	if err := filterBlocked(context.Background(), p, &out, blockedOpts{}); err != nil {
		t.Fatal(err)
	}
	var rows [][]string
	for _, l := range strings.Split(out.String(), "\n") {
		if f := strings.Fields(l); len(f) > 0 && (f[0] == "target" || strings.Contains(f[0], ".")) && strings.HasPrefix(l, "  ") {
			rows = append(rows, f)
		}
	}
	if len(rows) != 4 || strings.Join(rows[0][:3], " ") != "target group count" {
		t.Fatalf("rows %q:\n%s", rows, out.String())
	}
	for i, want := range [][]string{{"files.pythonhosted.org", "@pypi", "5"}, {"pypi.org", "@pypi", "1"}, {"other.example.com", "3"}} {
		if got := rows[i+1][:len(want)]; strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("row %d: %q, want %q", i+1, got, want)
		}
	}
	if strings.Contains(out.String(), "(in @") {
		t.Errorf("the old (in @group):\n%s", out.String())
	}
}

// What the rules now allow (as filter test decides) is marked and sorted
// last in filter blocked and left out of the filter view; a TLS flow on
// another port is suggested as name/https; the host's own names never are.
func TestFilterBlockedAllowedNow(t *testing.T) {
	now := time.Now()
	es := append(sampleEvents(now),
		blocks.Event{Time: now, Kind: "dns", Name: "api.anthropic.com"},
		blocks.Event{Time: now, Kind: "tcp", Name: "example.com", Carries: "https", Addr: "93.184.0.7", Port: 1012},
		blocks.Event{Time: now, Kind: "dns", Name: "host.docker.internal"})
	p := blockedProject(t, es)
	path, _ := p.RulesFile()
	writeGlobalGroups(t, "group @gl\n  include 1.2.3.0/24\n")
	os.WriteFile(path, []byte("allow ip/tcp @gl:@allports\nallow name/https @claude-code:@https\n"), 0o600)
	var out bytes.Buffer
	if err := filterBlocked(context.Background(), p, &out, blockedOpts{}); err != nil {
		t.Fatal(err)
	}
	o := out.String()
	for _, want := range []string{"already allowed (rule 1: allow ip/tcp @gl:@allports)", "already allowed (rule 2: allow name/https @claude-code:@https)",
		"allow name/https example.com:1012", "the host is @host"} {
		if !strings.Contains(o, want) {
			t.Errorf("no %q in:\n%s", want, o)
		}
	}
	if got := rowTargets(o); len(got) < 2 || got[len(got)-1] != "1.2.3.4:5432" && got[len(got)-2] != "1.2.3.4:5432" {
		t.Errorf("allowed ones not last: %q", got)
	}
	rs, _ := parseRules(p, mustRead(t, path))
	st, _ := blocks.Load(mustBlockedFile(t, p))
	for _, tg := range blockedList(rs, st, blocks.View{Offers: true}, now, func(t blocks.Target) bool { return t.Allow != "" && t.AllowedBy == 0 }) {
		if tg.Target == "1.2.3.4:5432" || tg.Target == "api.anthropic.com" || tg.Target == "host.docker.internal" {
			t.Errorf("the filter view offers %+v", tg)
		}
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustBlockedFile(t *testing.T, p *project.Project) string {
	t.Helper()
	path, err := p.BlockedFile()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// Nothing recorded: says so and how to follow it.
func TestFilterBlockedEmpty(t *testing.T) {
	p := blockedProject(t, nil)
	var out bytes.Buffer
	if err := filterBlocked(context.Background(), p, &out, blockedOpts{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\n\nhint: nothing blocked yet\n  vmchamp filter blocked --follow · follows it live\n") {
		t.Errorf("%s", out.String())
	}
}

// --clear clears without a question, also without a terminal.
func TestFilterBlockedClear(t *testing.T) {
	p := blockedProject(t, sampleEvents(time.Now()))
	fakeTerminal(t, false)
	path, _ := p.BlockedFile()
	var out bytes.Buffer
	if err := filterBlocked(context.Background(), p, &out, blockedOpts{clear: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "cleared 5 blocked targets") {
		t.Errorf("%s", out.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("record still there: %v", err)
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// --follow without netd: the record, then new events as the file is saved.
func TestFilterBlockedFollowFile(t *testing.T) {
	defer func(d time.Duration) { blockedPoll = d }(blockedPoll)
	blockedPoll = 10 * time.Millisecond
	now := time.Now()
	es := sampleEvents(now)
	p := blockedProject(t, es)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out lockedBuffer
	done := make(chan error, 1)
	go func() { done <- filterBlocked(ctx, p, &out, blockedOpts{follow: true, view: blocks.View{Kind: "tcp"}}) }()
	wait := func(s string) {
		t.Helper()
		for range 500 {
			if strings.Contains(out.String(), s) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("no %q in:\n%s", s, out.String())
	}
	// The earlier record as a count only (its rule numbers may be stale).
	wait("blocked earlier")
	if strings.Contains(out.String(), "1.2.3.4:5432") || strings.Contains(out.String(), "pypi.org") {
		t.Errorf("--follow shows the record before:\n%s", out.String())
	}
	var s blocks.State
	for _, e := range append(es, blocks.Event{Time: time.Now(), Kind: "tcp", Name: "git.example.com", Addr: "5.6.7.8", Port: 22}) {
		s.Add(e)
	}
	path, _ := p.BlockedFile()
	if err := blocks.Save(path, &s); err != nil {
		t.Fatal(err)
	}
	wait("allow ip/tcp git.example.com:@ssh")
	os.Remove(path)
	wait("the record was cleared")
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

// unattended blocked: the same as JSON, offers apart, events on request.
func TestBlockedJSON(t *testing.T) {
	p := blockedProject(t, sampleEvents(time.Now()))
	var out bytes.Buffer
	if err := blockedJSON(context.Background(), &out, p, blocks.View{}, false); err != nil {
		t.Fatal(err)
	}
	var got unattendedBlocks
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != p.Name || got.Live || got.File == "" || len(got.Targets) != 5 || len(got.Offers) != 1 || len(got.Events) != 0 {
		t.Fatalf("%+v", got)
	}
	if tg := got.Targets[0]; tg.Target != "pypi.org" || tg.Allow != "allow name/https pypi.org:@https" || tg.Count != 5 {
		t.Errorf("first %+v", tg)
	}
	if o := got.Offers[0]; o.Allow != "allow name/https *.cdn.example.com:@https" || o.Names != 2 {
		t.Errorf("offer %+v", o)
	}
	for _, key := range []string{`"suggest": "allow name/https pypi.org:@https"`, `"rule": 2`, `"rule_text": "deny name/https ads.example.net:@https"`, `"kinds": [`} {
		if !strings.Contains(out.String(), key) {
			t.Errorf("no %s in %s", key, out.String())
		}
	}
	out.Reset()
	if err := blockedJSON(context.Background(), &out, p, blocks.View{Kind: "tcp"}, true); err != nil {
		t.Fatal(err)
	}
	got = unattendedBlocks{}
	json.Unmarshal(out.Bytes(), &got)
	if len(got.Targets) != 1 || len(got.Events) != 1 || got.Events[0].Port != 5432 {
		t.Errorf("tcp with events: %+v", got)
	}
}
