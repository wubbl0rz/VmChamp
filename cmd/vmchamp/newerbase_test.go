package main

import (
	"bufio"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// newerBaseAction: nothing without a newer base or while snoozed (w,
// within 7 days); a running machine only a hint; --yes takes it, --no
// keeps it (a hint); no terminal is an error (naming --yes); else the
// question.
func TestNewerBaseAction(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	stopped := &engine.Machine{State: "exited"}
	running := &engine.Machine{State: "running"}
	if !running.Running() || stopped.Running() {
		t.Fatalf("machine states: running %v, stopped %v", running.Running(), stopped.Running())
	}
	day := 24 * time.Hour
	for _, c := range []struct {
		name        string
		m           *engine.Machine
		b           engine.Base
		ok          bool
		ans         answer
		interactive bool
		want        newerAction
	}{
		{"none", stopped, engine.Base{}, false, answerAsk, true, newerNothing},
		{"stopped, no terminal, --no", stopped, engine.Base{ID: "new"}, true, answerNo, false, newerKeep},
		{"stopped, terminal, --no", stopped, engine.Base{ID: "new"}, true, answerNo, true, newerKeep},
		{"running, --no", running, engine.Base{ID: "new"}, true, answerNo, false, newerHint},
		{"snoozed, --no", stopped, engine.Base{ID: "new", Snoozed: "2026-12-04T12:00:00Z"}, true, answerNo, false, newerNothing},
		{"stopped, terminal", stopped, engine.Base{ID: "new"}, true, answerAsk, true, newerAsk},
		{"stopped, no terminal", stopped, engine.Base{ID: "new"}, true, answerAsk, false, newerNoTerminal},
		{"stopped, no terminal, --yes", stopped, engine.Base{ID: "new"}, true, answerYes, false, newerTake},
		{"stopped, terminal, --yes", stopped, engine.Base{ID: "new"}, true, answerYes, true, newerTake},
		{"running", running, engine.Base{ID: "new"}, true, answerAsk, true, newerHint},
		{"running, no terminal", running, engine.Base{ID: "new"}, true, answerAsk, false, newerHint},
		{"running, --yes", running, engine.Base{ID: "new"}, true, answerYes, false, newerHint},
		{"snoozed", stopped, engine.Base{ID: "new", Snoozed: ago(2 * day)}, true, answerAsk, true, newerNothing},
		{"snoozed, no terminal", stopped, engine.Base{ID: "new", Snoozed: ago(2 * day)}, true, answerAsk, false, newerNothing},
		{"snoozed, running", running, engine.Base{ID: "new", Snoozed: ago(2 * day)}, true, answerAsk, true, newerNothing},
		{"snooze over", stopped, engine.Base{ID: "new", Snoozed: ago(8 * day)}, true, answerAsk, true, newerAsk},
		{"snooze unreadable", stopped, engine.Base{ID: "new", Snoozed: "soon"}, true, answerAsk, true, newerAsk},
	} {
		if got := newerBaseAction(c.m, c.b, c.ok, c.ans, c.interactive, now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// offerNewerBase: y agrees to replace the machine with the newer base as
// its fresh image, n changes nothing, w records the snooze on the base
// (the 7-day question's record), after which start neither asks nor
// hints, and status says so dim.
func TestOfferNewerBase(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const eng, ref = "docker:7e1c", "vmchamp-base:abc"
	built := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	if err := engine.SetBase(eng, ref, engine.Base{ID: "img2", Built: built, Owner: "u/debian"}, false); err != nil {
		t.Fatal(err)
	}
	old := canAsk
	t.Cleanup(func() { canAsk = old; stdin = bufio.NewReader(strings.NewReader("")) })
	canAsk = func() bool { return true }
	p := project.Scratch("nb")
	m := &engine.Machine{Name: p.VM(), State: "exited", Backend: engine.BackendContainer,
		Labels: map[string]string{engineLabel: eng, refLabel: ref, imageLabel: "img1"}}
	task := ui.NewTask("t", time.Now())
	defer task.Stop()
	ask := func(answer string) (string, bool) {
		t.Helper()
		stdin = bufio.NewReader(strings.NewReader(answer + "\n"))
		fresh, agreed, err := offerNewerBase(context.Background(), task, p, m, answerAsk)
		if err != nil {
			t.Fatal(err)
		}
		return fresh, agreed
	}
	if got := ui.Plain(newerBaseText(m, time.Now())); got != " · a newer base is ready" {
		t.Errorf("status before: %q", got)
	}
	var fresh string
	var agreed bool
	q := ui.Plain(stdoutOf(t, func() error { fresh, agreed = ask("y"); return nil }))
	if fresh != "img2" || !agreed {
		t.Errorf("y: %q %v", fresh, agreed)
	}
	if !strings.HasPrefix(q, "A newer base is ready (built ") || !strings.Contains(q, " ago). Rebuild nb on it now? Everything in it is lost") || !strings.Contains(q, "(w: don't ask for 7 days)") {
		t.Errorf("the question: %q", q)
	}
	if fresh, agreed := ask("n"); fresh != "" || agreed {
		t.Errorf("n: %q %v", fresh, agreed)
	}
	if fresh, agreed := ask(""); fresh != "" || agreed {
		t.Errorf("empty answer: %q %v", fresh, agreed)
	}
	if b, _ := engine.LookupBase(eng, ref); b.Snoozed != "" {
		t.Errorf("snoozed after n: %q", b.Snoozed)
	}
	// No terminal: an error naming --yes, not a silent no; --yes: taken.
	canAsk = func() bool { return false }
	if fresh, agreed, err := offerNewerBase(context.Background(), task, p, m, answerAsk); fresh != "" || agreed || err == nil ||
		!strings.Contains(err.Error(), "start would ask: A newer base is ready") || !strings.Contains(err.Error(), "pass --yes") {
		t.Errorf("no terminal: %q %v %v", fresh, agreed, err)
	}
	if fresh, agreed, err := offerNewerBase(context.Background(), task, p, m, answerYes); fresh != "img2" || !agreed || err != nil {
		t.Errorf("--yes: %q %v %v", fresh, agreed, err)
	}
	// --no: kept, the hint names what rebuilds it; nothing recorded.
	var said strings.Builder
	hints := ui.NewLineTask("nb", time.Now(), &said, &said)
	fresh, agreed, err := offerNewerBase(context.Background(), hints, p, m, answerNo)
	hints.Stop()
	if fresh != "" || agreed || err != nil || !strings.Contains(ui.Plain(said.String()), "a newer base is ready · vmchamp scratch --recreate nb rebuilds nb on it") {
		t.Errorf("--no: %q %v %v, said %q", fresh, agreed, err, said.String())
	}
	if b, _ := engine.LookupBase(eng, ref); b.Snoozed != "" {
		t.Errorf("snoozed after --no: %q", b.Snoozed)
	}
	canAsk = func() bool { return true }
	if fresh, agreed := ask("w"); fresh != "" || agreed {
		t.Errorf("w: %q %v", fresh, agreed)
	}
	b, _ := engine.LookupBase(eng, ref)
	if b.Snoozed == "" || b.ID != "img2" || b.Built != built || b.Owner != "u/debian" {
		t.Errorf("record after w: %+v", b)
	}
	// Snoozed: no question (an answer left unread), status dim.
	stdin = bufio.NewReader(strings.NewReader("y\n"))
	if fresh, agreed, err := offerNewerBase(context.Background(), task, p, m, answerAsk); fresh != "" || agreed || err != nil {
		t.Errorf("snoozed: %q %v %v", fresh, agreed, err)
	}
	if rest, _ := stdin.ReadString('\n'); rest != "y\n" {
		t.Errorf("snoozed, but it asked: left %q", rest)
	}
	if got := ui.Plain(newerBaseText(m, time.Now())); !strings.HasPrefix(got, " · a newer base is ready (snoozed") {
		t.Errorf("status snoozed: %q", got)
	}
	// The machine of the newer base: none.
	m.Labels[imageLabel] = "img2"
	if got := newerBaseText(m, time.Now()); got != "" {
		t.Errorf("status of a current machine: %q", got)
	}
}

// imageAge with a newer base: that in place of the 7-day threshold.
func TestImageAgeNewerBase(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	built := now.Add(-9 * 24 * time.Hour).Format(time.RFC3339)
	age, line, note := imageAge(built, "", engine.Base{}, now, " · a newer base is ready")
	if got := ui.Plain(line); got != "built 9d ago · a newer base is ready" || age != "9d ago" || note == "" {
		t.Errorf("%q, %q, %q", age, got, note)
	}
}
