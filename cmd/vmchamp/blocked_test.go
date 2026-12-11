package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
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

// The view's list: the targets of a group together, tagged with it, by
// the group's rule (by count other.example.com would come between them).
func TestBlockedListGroups(t *testing.T) {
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
	st, _ := blocks.Load(mustBlockedFile(t, p))
	rs, _ := parseRules(p, nil)
	var got []string
	for _, tg := range blockedList(rs, st, blocks.View{Offers: true}, now, nil) {
		got = append(got, strings.TrimSpace(tg.Target+" "+tg.Group+" "+tg.GroupAllow))
	}
	want := []string{"files.pythonhosted.org @pypi allow name/https @pypi:@https", "pypi.org @pypi allow name/https @pypi:@https", "other.example.com"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// What the rules now allow (as filter test decides) is marked and sorted
// last and left out of the filter view; a TLS flow on another port is
// suggested as name/https; the host's own names never are.
func TestBlockedListAllowedNow(t *testing.T) {
	now := time.Now()
	es := append(sampleEvents(now),
		blocks.Event{Time: now, Kind: "dns", Name: "api.anthropic.com"},
		blocks.Event{Time: now, Kind: "tcp", Name: "example.com", Carries: "https", Addr: "93.184.0.7", Port: 1012},
		blocks.Event{Time: now, Kind: "dns", Name: "host.docker.internal"})
	p := blockedProject(t, es)
	path, _ := p.RulesFile()
	writeGlobalGroups(t, "group @gl\n  include 1.2.3.0/24\n")
	os.WriteFile(path, []byte("allow ip/tcp @gl:@allports\nallow name/https @claude-code:@https\n"), 0o600)
	rs, _ := parseRules(p, mustRead(t, path))
	st, _ := blocks.Load(mustBlockedFile(t, p))
	all := blockedList(rs, st, blocks.View{Offers: true}, now, nil)
	by := map[string]blocks.Target{}
	for _, tg := range all {
		by[tg.Target] = tg
	}
	if tg := by["1.2.3.4:5432"]; tg.AllowedBy != 1 || tg.AllowedText != "allow ip/tcp @gl:@allports" {
		t.Errorf("1.2.3.4:5432: %+v", tg)
	}
	if tg := by["api.anthropic.com"]; tg.AllowedBy != 2 {
		t.Errorf("api.anthropic.com: %+v", tg)
	}
	if tg := by["example.com:1012"]; !strings.HasPrefix(tg.Allow, "allow name/https example.com:1012") {
		t.Errorf("example.com:1012: %+v", tg)
	}
	if tg := by["host.docker.internal"]; tg.Allow != "" {
		t.Errorf("host.docker.internal: %+v", tg)
	}
	if n := len(all); n < 2 || !all[n-1].AllowedNow() || !all[n-2].AllowedNow() {
		t.Errorf("allowed ones not last: %+v", all)
	}
	env := &tuiEnv{p: p, st: st}
	for _, tg := range env.Blocks() {
		if tg.Target == "1.2.3.4:5432" || tg.Target == "api.anthropic.com" || tg.Target == "host.docker.internal" {
			t.Errorf("the filter view offers %+v", tg)
		}
	}
}

// x in the filter view: clears the record without netd (the file goes),
// counted before by Recorded.
func TestTUIClearBlocks(t *testing.T) {
	p := blockedProject(t, sampleEvents(time.Now()))
	ctx := context.Background()
	src, err := blockedSourceOf(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	st, _, _ := src.state(ctx)
	env := &tuiEnv{p: p, ctx: ctx, src: src, st: st}
	if n := env.Recorded(); n != 5 {
		t.Errorf("recorded %d, want 5", n)
	}
	if err := env.ClearBlocks(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src.file); !os.IsNotExist(err) {
		t.Errorf("record still there: %v", err)
	}
	if n := env.Recorded(); n != 0 || len(env.Blocks()) != 0 {
		t.Errorf("after clear: recorded %d, blocks %d", n, len(env.Blocks()))
	}
}

// The view follows the record without netd by polling the file: the
// record, then new events as the file is saved, a clear when it goes.
func TestFollowBlockedFile(t *testing.T) {
	defer func(d time.Duration) { blockedPoll = d }(blockedPoll)
	blockedPoll = 10 * time.Millisecond
	now := time.Now()
	es := sampleEvents(now)
	p := blockedProject(t, es)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src, _ := blockedSourceOf(ctx, p)
	st, ch, err := src.follow(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Targets) != 5 {
		t.Errorf("record: %d targets", len(st.Targets))
	}
	next := func() blocks.Msg {
		t.Helper()
		select {
		case m := <-ch:
			return m
		case <-time.After(5 * time.Second):
			t.Fatal("no message")
		}
		return blocks.Msg{}
	}
	var s blocks.State
	for _, e := range append(es, blocks.Event{Time: time.Now(), Kind: "tcp", Name: "repo.example.com", Addr: "5.6.7.8", Port: 22}) {
		s.Add(e)
	}
	path, _ := p.BlockedFile()
	if err := blocks.Save(path, &s); err != nil {
		t.Fatal(err)
	}
	if m := next(); m.Event == nil || m.Event.Name != "repo.example.com" {
		t.Errorf("new event: %+v", m)
	}
	os.Remove(path)
	if m := next(); !m.Clear {
		t.Errorf("clear: %+v", m)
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
