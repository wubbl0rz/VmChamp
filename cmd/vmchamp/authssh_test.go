package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// fakeAuthMachines makes authMachines list ms per tool.
func fakeAuthMachines(t *testing.T, ms map[string][]authToolMachine) {
	old := authMachines
	authMachines = func(_ context.Context, tool string) ([]authToolMachine, error, error) { return ms[tool], nil, nil }
	t.Cleanup(func() { authMachines = old })
}

// The claude machines block is a table: name, state, login (up to date,
// update pending, at its next start, none yet, own login).
func TestClaudeMachinesStatus(t *testing.T) {
	authTest(t)
	cur, old := fakeClaudeToken(2, 8*time.Hour), fakeClaudeToken(1, -time.Hour)
	claudeMarkSave("vmchamp-api", cur.Stamp(), false)
	claudeMarkSave("vmchamp-web", old.Stamp(), false)
	claudeMarkSave("vmchamp-db", old.Stamp(), false)
	claudeMarkSave("vmchamp-own", cur.Stamp(), true)
	fakeAuthMachines(t, map[string][]authToolMachine{"claude": {{name: "api", state: "running"}, {name: "db", state: "running"}, {name: "empty", state: "running"}, {name: "own", state: "running"}, {name: "web", state: "stopped"}}})

	var b strings.Builder
	var r authReport
	table := func() {
		ams, _, _ := authMachines(context.Background(), "claude")
		claudeMachinesTable(&b, &r, ams, nil, cur.Stamp(), true)
	}
	table()
	out := b.String()
	noTokens(t, "the status", out)
	want := "\nmachines\n" +
		"  name   state    login\n" +
		"  api    running  up to date\n" +
		"  db     running  update pending\n" +
		"  empty  running  none yet\n" +
		"  own    running  own login\n" +
		"  web    stopped  at its next start\n"
	if out != want || len(r.problems) != 1 || !strings.HasPrefix(r.problems[0].what, "own has a claude login of its own") {
		t.Errorf("status:\n%s\nwant:\n%s\nproblems %v", out, want, r.problems)
	}

	// No login: none is up to date or pending.
	if s := claudeMarkText("vmchamp-db", true, claudeauth.Stamp{}); s != "old token" {
		t.Errorf("without a login: %q", s)
	}

	// None: no block, a hint with the command.
	fakeAuthMachines(t, nil)
	b.Reset()
	r = authReport{}
	table()
	r.write(&b)
	if s := b.String(); s != "\nhint: no machine has auth = claude yet\n  vmchamp auth add -m NAME claude\n" {
		t.Errorf("no machines:\n%s", s)
	}
}

// Times left read "until 21:46 (7h12m left)", days ahead with the date.
func TestUntilText(t *testing.T) {
	now := time.Date(2026, 12, 14, 14, 34, 0, 0, time.Local)
	for d, want := range map[time.Duration]string{
		7*time.Hour + 12*time.Minute: "until 21:46 (7h12m left)",
		2 * time.Hour:                "until 16:34 (2h left)",
		7 * time.Minute:              "until 14:41 (7 min left)",
		28 * 24 * time.Hour:          "until Mon 11.01. (28 days left)",
		10*24*time.Hour - time.Hour:  "until Thu 24.12. (10 days left)",
		9*24*time.Hour + time.Hour:   "until Wed 23.12. (9 days left)",
	} {
		if got := untilText(now.Add(d), now); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}

// The report's problems come last: errors, then warnings, then hints.
func TestAuthReportOrder(t *testing.T) {
	var r authReport
	r.add("hint", "h", "")
	r.add("warning", "w", "vmchamp x")
	r.add("error", "e", "")
	var b strings.Builder
	r.write(&b)
	if s := b.String(); s != "\nerror: e\nwarning: w\n  vmchamp x\nhint: h\n" {
		t.Errorf("order:\n%s", s)
	}
}

// auth add|rm ssh changes the setting auth; the next start writes the
// ssh entry (no restart); without keys it hints at auth ssh add.
func TestAuthChangeSSH(t *testing.T) {
	p := &project.Project{Name: "api", Dir: "/src/api"}
	s := &settings.Settings{Auth: []string{"claude"}}
	var b strings.Builder
	changed, err := changeAuth(&b, p, s, true, []string{"ssh"}, nil)
	if err != nil || !changed || !slices.Equal(s.Auth, []string{"claude", "ssh"}) {
		t.Fatalf("add: %v %v %q", changed, err, s.Auth)
	}
	if out := b.String(); !strings.Contains(out, "api  auth: ssh added · the next vmchamp start") || !strings.Contains(out, "writes it into its ssh entry, no restart") {
		t.Errorf("add said:\n%s", out)
	}
	b.Reset()
	var r authReport
	sshAddHints(&r, p, s)
	r.list(&b)
	if out := b.String(); out != "hint: it has no key of the vmchamp ssh agent yet: vmchamp auth ssh add -m api ~/.ssh/KEY\n" {
		t.Errorf("hint:\n%s", out)
	}
	b.Reset()
	if changed, err = changeAuth(&b, p, s, false, []string{"ssh"}, nil); err != nil || !changed || !slices.Equal(s.Auth, []string{"claude"}) {
		t.Errorf("rm: %v %v %q", changed, err, s.Auth)
	}
	if out := b.String(); !strings.Contains(out, "api  auth: ssh removed · it has no keys any more · the next vmchamp start") || !strings.Contains(out, "takes the agent out of its ssh entry") {
		t.Errorf("rm said:\n%s", out)
	}
}
