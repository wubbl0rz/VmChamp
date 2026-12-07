package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// fakeTimedClock makes the timed rules go by *now.
func fakeTimedClock(t *testing.T, now *time.Time) {
	t.Helper()
	old := timedNow
	timedNow = func() time.Time { return *now }
	t.Cleanup(func() { timedNow = old })
}

// timedProject is netProject with the rules file rules and a fake
// clock for the timed rules.
func timedProject(t *testing.T, rules string, now *time.Time) *project.Project {
	t.Helper()
	p := netProject(t, rules)
	fakeTimedClock(t, now)
	return p
}

// add --for writes the timed file (not the rules file), add again sets
// the end anew, rm t1 and rm by text end one early, only allows, no
// rule of the file.
func TestTimedAddExtendRm(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.Local)
	const rules = "deny name/https *.example.com:@https\nallow name/https ok.example:@https\n"
	p := timedProject(t, rules, &now)
	rulesPath, _ := p.RulesFile()
	timedPath, _ := p.TimedRulesFile()
	var out strings.Builder
	if err := timedAdd(p, &out, "allow name/https a.example.com:@https # why", 10*time.Minute, false); err == nil || !strings.Contains(err.Error(), "a note goes in --note") {
		t.Errorf("with a #: %v", err)
	}
	if err := timedAdd(p, &out, "allow name/https a.example.com:@https", 10*time.Minute, false); err != nil {
		t.Fatal(err)
	}
	if b := mustRead(t, rulesPath); string(b) != rules {
		t.Errorf("the rules file changed:\n%s", b)
	}
	ts := egress.ParseTimed(mustRead(t, timedPath))
	if len(ts) != 1 || ts[0].Text != "allow name/https a.example.com:@https" || !ts[0].Until.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("timed file: %+v", ts)
	}
	o := out.String()
	for _, want := range []string{"allowed for 10m: allow name/https a.example.com:@https", "timed rule t1, until 10:10 (10 min left)", "vmchamp filter rm t1"} {
		if !strings.Contains(o, want) {
			t.Errorf("no %q in:\n%s", want, o)
		}
	}
	if err := timedAdd(p, &out, "deny name/https b.example:@https", time.Hour, false); err == nil || !strings.Contains(err.Error(), "only an allow") {
		t.Errorf("a timed deny: %v", err)
	}
	if err := timedAdd(p, &out, "allow name/https ok.example:@https", time.Hour, false); err == nil || !strings.Contains(err.Error(), "rule 2 of the rules file already") {
		t.Errorf("a rule of the file: %v", err)
	}
	now = now.Add(5 * time.Minute)
	if err := timedAdd(p, &out, "allow name/https b.example:@https", time.Hour, false); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := timedAdd(p, &out, "allow name/https a.example.com:@https", 30*time.Minute, false); err != nil {
		t.Fatal(err)
	}
	if o := out.String(); !strings.Contains(o, "allowed for 30m again (was until 10:10)") || !strings.Contains(o, "timed rule t1, until 10:35") {
		t.Errorf("extend:\n%s", o)
	}
	ts = egress.ParseTimed(mustRead(t, timedPath))
	if len(ts) != 2 || ts[0].Text != "allow name/https a.example.com:@https" || !ts[0].Until.Equal(now.Add(30*time.Minute)) {
		t.Fatalf("after extend: %+v", ts)
	}

	// The list: its own section after the file's rules.
	out.Reset()
	if err := rulesList(context.Background(), p, &out, false); err != nil {
		t.Fatal(err)
	}
	o = out.String()
	for _, want := range []string{"timed rules, before the rules above", "t1  allow name/https a.example.com:@https", "timed · until 10:35 (30 min left)", "t2  allow name/https b.example:@https", "until 11:05 (1h 00 min left)"} {
		if !strings.Contains(o, want) {
			t.Errorf("list lacks %q:\n%s", want, o)
		}
	}

	out.Reset()
	if err := rulesRm(p, &out, "t3"); err == nil || !strings.Contains(err.Error(), "no timed rule t3: there are 2") {
		t.Errorf("rm t3: %v", err)
	}
	if err := rulesRm(p, &out, "T1"); err != nil || !strings.Contains(out.String(), "removed timed rule t1: allow name/https a.example.com:@https") {
		t.Errorf("rm t1: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := rulesRm(p, &out, "allow name/https B.example:@https"); err != nil || !strings.Contains(out.String(), "removed timed rule t1: allow name/https b.example:@https") {
		t.Errorf("rm by text: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(timedPath); !os.IsNotExist(err) {
		t.Errorf("the timed file stays without rules: %v", err)
	}
	if b := mustRead(t, rulesPath); string(b) != rules {
		t.Errorf("the rules file changed:\n%s", b)
	}
}

// A timed allow wins over the file's deny: filter test names it with
// its end and what decides after it; at its end the deny decides again.
func TestTimedFilterTest(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.Local)
	p := timedProject(t, "deny name/https *.example.com:@https\n", &now)
	var out strings.Builder
	if err := timedAdd(p, &out, "allow name/https a.example.com:@https", 10*time.Minute, false); err != nil {
		t.Fatal(err)
	}
	q, _ := testQuery("https://a.example.com", false)
	out.Reset()
	allowed, err := filterTest(context.Background(), p, &out, "https://a.example.com", q)
	if err != nil || !allowed {
		t.Fatalf("allowed %v %v\n%s", allowed, err, out.String())
	}
	for _, want := range []string{"allowed by timed rule t1: allow name/https a.example.com:@https", "until 10:10 (10 min left)", "after it: denied by rule 1 (deny name/https *.example.com:@https)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, out.String())
		}
	}
	now = now.Add(10 * time.Minute)
	out.Reset()
	if allowed, _ := filterTest(context.Background(), p, &out, "https://a.example.com", q); allowed || !strings.Contains(out.String(), "denied by rule 1") {
		t.Errorf("after the end: %v\n%s", allowed, out.String())
	}
}

// A timed allow of what no rule of the file mentions: after it, denied
// for want of a rule.
func TestTimedFilterTestNoFileRule(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.Local)
	p := timedProject(t, "allow name/https other.example:@https\n", &now)
	var out strings.Builder
	if err := timedAdd(p, &out, "allow name/https a.example.com:@https", 10*time.Minute, false); err != nil {
		t.Fatal(err)
	}
	q, _ := testQuery("https://a.example.com", false)
	out.Reset()
	if allowed, err := filterTest(context.Background(), p, &out, "https://a.example.com", q); err != nil || !allowed ||
		!strings.Contains(ui.Plain(out.String()), "after it: denied, no rule of the file allows it") {
		t.Errorf("allowed %v %v\n%s", allowed, err, out.String())
	}
}

// filter blocked marks what a timed rule allows by now; the filter view
// leaves it out; status and the machine's views show the timed rules.
func TestTimedBlockedStatusViews(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	p := timedProject(t, "allow name/https example.com:@https\n", &now)
	var out strings.Builder
	if err := timedAdd(p, &out, "allow ip/tcp 1.2.3.4/32:5432", 8*time.Minute, false); err != nil {
		t.Fatal(err)
	}
	var bo bytes.Buffer
	if err := filterBlocked(context.Background(), p, &bo, blockedOpts{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(bo.String(), "allowed by now (timed rule t1: allow ip/tcp 1.2.3.4/32:5432, until "+now.Add(8*time.Minute).Format("15:04")+" (8 min left))") {
		t.Errorf("blocked:\n%s", bo.String())
	}
	path, _ := p.RulesFile()
	rs, _ := parseRules(p, mustRead(t, path))
	st, _ := blocks.Load(mustBlockedFile(t, p))
	for _, tg := range blockedList(rs, st, blocks.View{Offers: true}, now, func(t blocks.Target) bool { return t.Allow != "" && !t.AllowedNow() }) {
		if tg.Target == "1.2.3.4:5432" {
			t.Errorf("the filter view offers %+v", tg)
		}
	}

	r := readRules(p)
	line, _ := rulesStatus(r, "")
	if want := "1 rule + 1 timed (allow ip/tcp 1.2.3.4/32:5432 until " + now.Add(8*time.Minute).Format("15:04") + " (8 min left))"; line != want {
		t.Errorf("status %q, want %q", line, want)
	}

	v, err := netRulesView(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Timed) != 1 || v.Timed[0].Timed != "t1" || v.Timed[0].Text != "allow ip/tcp 1.2.3.4/32:5432" || !v.Timed[0].Until.Equal(now.Add(8*time.Minute)) {
		t.Fatalf("view timed %+v", v.Timed)
	}
	if v.RulesCount() != "1 rule + 1 timed" {
		t.Errorf("count %q", v.RulesCount())
	}
	var w strings.Builder
	if err := guest.WriteNetRules(&w, v); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.String(), "network rules · 1 rule + 1 timed") || !strings.Contains(w.String(), "t1  allow ip/tcp 1.2.3.4/32:5432") || !strings.Contains(w.String(), "timed · until") {
		t.Errorf("vmchamp-info filter:\n%s", w.String())
	}
	tv, err := netTestView(context.Background(), p, "1.2.3.4:5432", false)
	if err != nil || !tv.Allowed || tv.Answers[0].Rule == nil || tv.Answers[0].Rule.Timed != "t1" {
		t.Fatalf("test view %+v %v", tv, err)
	}
	w.Reset()
	guest.WriteNetTest(&w, tv)
	if !strings.Contains(w.String(), "allowed by timed rule t1: allow ip/tcp 1.2.3.4/32:5432") {
		t.Errorf("vmchamp-info filter test:\n%s", w.String())
	}
}

// A timed rule for a shared host gets the same info as one in the file.
func TestTimedSharedHost(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.Local)
	p := timedProject(t, "", &now)
	var out strings.Builder
	if err := timedAdd(p, &out, "allow name/https storage.googleapis.com:@https", time.Hour, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "timed rule t1 (allow name/https storage.googleapis.com:@https) takes storage.googleapis.com, a shared host") {
		t.Errorf("no shared-host info:\n%s", out.String())
	}
	out.Reset()
	if err := rulesList(context.Background(), p, &out, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "timed rule t1 (allow name/https storage.googleapis.com:@https) takes") {
		t.Errorf("list without the shared-host info:\n%s", out.String())
	}
}
