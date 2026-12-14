package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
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

// fakeAgent sets SSH_AUTH_SOCK to a socket and has sshAgentKeys count n
// keys (err: it does not answer).
func fakeAgent(t *testing.T, n int, err error) {
	sock := filepath.Join(t.TempDir(), "agent")
	l, lerr := net.Listen("unix", sock)
	if lerr != nil {
		t.Fatal(lerr)
	}
	t.Cleanup(func() { l.Close() })
	t.Setenv("SSH_AUTH_SOCK", sock)
	old := sshAgentKeys
	sshAgentKeys = func(context.Context) (int, error) { return n, err }
	t.Cleanup(func() { sshAgentKeys = old })
}

// The claude machines block is a table: name, state, login (up to date,
// update pending, at its next start, none yet, own login).
func TestClaudeMachinesStatus(t *testing.T) {
	authTest(t)
	now := time.Now()
	cur, old := fakeClaudeToken(2, 8*time.Hour), fakeClaudeToken(1, -time.Hour)
	claudeMarkSave("vmchamp-api", cur, false)
	claudeMarkSave("vmchamp-web", old, false)
	claudeMarkSave("vmchamp-db", old, false)
	claudeMarkSave("vmchamp-own", cur, true)
	fakeAuthMachines(t, map[string][]authToolMachine{"claude": {{"api", "running"}, {"db", "running"}, {"empty", "running"}, {"own", "running"}, {"web", "stopped"}}})

	var b strings.Builder
	var r authReport
	if err := claudeMachinesStatus(context.Background(), &b, &r, cur, now); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	noTokens(t, "the status", out)
	want := "\nmachines\n" +
		"  name   state    login\n" +
		"  api    running  up to date\n" +
		"  db     running  update pending\n" +
		"  empty  running  none yet\n" +
		"  own    running  own login\n" +
		"  web    stopped  at its next start\n"
	if out != want || len(r.problems) != 0 {
		t.Errorf("status:\n%s\nwant:\n%s\nproblems %v", out, want, r.problems)
	}

	// No host token: none is up to date or pending.
	if s := claudeMarkText("vmchamp-db", true, claudeauth.Token{}); s != "old token" {
		t.Errorf("without a host token: %q", s)
	}

	// None: no block, a hint with the command.
	fakeAuthMachines(t, nil)
	b.Reset()
	r = authReport{}
	claudeMachinesStatus(context.Background(), &b, &r, cur, now)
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

// The ssh part: the host's agent and its key count (never the keys), the
// machines with auth = ssh and whether their ssh entry forwards it yet.
func TestSSHStatus(t *testing.T) {
	home := t.TempDir()
	t.Setenv("VMCHAMP_DIR", filepath.Join(home, "v"))
	fakeAgent(t, 2, nil)
	fakeAuthMachines(t, map[string][]authToolMachine{"ssh": {{"api", "running"}, {"db", "running"}, {"web", "stopped"}}})
	conf := sshConfigPath(home, "api")
	os.MkdirAll(filepath.Dir(conf), 0o700)
	os.WriteFile(conf, []byte("Host api.vmchamp\n  ForwardAgent yes\n"), 0o600)
	os.WriteFile(sshConfigPath(home, "db"), []byte("Host db.vmchamp\n  ForwardAgent no\n"), 0o600)

	var b strings.Builder
	var r authReport
	if err := sshStatus(context.Background(), &b, &r, home); err != nil {
		t.Fatal(err)
	}
	want := "ssh  agent ready · 2 keys\n" +
		"\nmachines\n" +
		"  name  state    agent\n" +
		"  api   running  forwarded\n" +
		"  db    running  at its next start\n" +
		"  web   stopped  at its next start\n"
	if s := b.String(); s != want || len(r.problems) != 0 {
		t.Errorf("status:\n%s\nwant:\n%s\nproblems %v", s, want, r.problems)
	}

	// An agent without keys: a hint to add them.
	fakeAgent(t, 0, nil)
	fakeAuthMachines(t, nil)
	b.Reset()
	r = authReport{}
	sshStatus(context.Background(), &b, &r, home)
	r.write(&b)
	if s := b.String(); s != "ssh  agent ready · no keys\n\nhint: the host's ssh agent has no keys\n  ssh-add\nhint: no machine has auth = ssh yet\n  vmchamp auth add -m NAME ssh\n" {
		t.Errorf("no keys:\n%s", s)
	}

	// An agent that does not answer: a warning.
	fakeAgent(t, 0, errors.New("exit status 2"))
	b.Reset()
	r = authReport{}
	sshStatus(context.Background(), &b, &r, home)
	if !strings.HasPrefix(b.String(), "ssh  agent does not answer\n") || len(r.problems) != 2 || r.problems[0].kind != "warning" {
		t.Errorf("no answer:\n%s %v", b.String(), r.problems)
	}

	// No agent: a warning with the way to start one; setup's logins row
	// warns too.
	for _, sock := range []string{"", conf} { // unset, not a socket
		t.Setenv("SSH_AUTH_SOCK", sock)
		b.Reset()
		r = authReport{}
		sshStatus(context.Background(), &b, &r, home)
		if !strings.HasPrefix(b.String(), "ssh  no agent\n") || r.problems[0].kind != "warning" || !strings.HasPrefix(r.problems[0].what, "no ssh agent on the host · SSH_AUTH_SOCK is no") || r.problems[0].fix != sshAgentFix {
			t.Errorf("SSH_AUTH_SOCK %q:\n%s %v", sock, b.String(), r.problems)
		}
		if w := authLogins()["ssh"]; w != "ssh: no ssh agent on the host (SSH_AUTH_SOCK)" {
			t.Errorf("setup's warning: %q", w)
		}
	}
	fakeAgent(t, 1, nil)
	if w, ok := authLogins()["ssh"]; ok {
		t.Errorf("with an agent: %q", w)
	}
}

// auth add|rm ssh changes the setting auth; the next start writes the
// ssh entry (no restart), and without an agent on the host it warns.
func TestAuthChangeSSH(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "")
	p := &project.Project{Name: "api", Dir: "/src/api"}
	s := &settings.Settings{Auth: []string{"claude"}}
	var b strings.Builder
	changed, err := changeAuth(&b, p, s, true, []string{"ssh"})
	if err != nil || !changed || !slices.Equal(s.Auth, []string{"claude", "ssh"}) {
		t.Fatalf("add: %v %v %q", changed, err, s.Auth)
	}
	if out := b.String(); !strings.Contains(out, "api  auth: ssh added · the next vmchamp start") || !strings.Contains(out, "writes it into its ssh entry, no restart") {
		t.Errorf("add said:\n%s", out)
	}
	b.Reset()
	sshAddHints(&b, s)
	if out := b.String(); out != "warning: ssh: no ssh agent on the host (SSH_AUTH_SOCK)\n" {
		t.Errorf("hint:\n%s", out)
	}
	b.Reset()
	if changed, err = changeAuth(&b, p, s, false, []string{"ssh"}); err != nil || !changed || !slices.Equal(s.Auth, []string{"claude"}) {
		t.Errorf("rm: %v %v %q", changed, err, s.Auth)
	}
	if out := b.String(); !strings.Contains(out, "api  auth: ssh removed · the next vmchamp start") || !strings.Contains(out, "takes it out of its ssh entry") {
		t.Errorf("rm said:\n%s", out)
	}
}
