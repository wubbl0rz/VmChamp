package main

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
)

// A machine's bridge notes what it handed on (the token's fingerprint,
// never the token), that the machine has a login of its own, and takes
// the note back with the login.
func TestClaudePushMarks(t *testing.T) {
	tokenFile, log := authTest(t)
	machine, machinePath := fakeClaudeMachine(t)
	tok := fakeClaudeToken(1, 8*time.Hour)
	claudeauth.Save(tokenFile, tok)
	var on atomic.Bool
	on.Store(true)
	const vm = "vmchamp-api"
	runWatcher(t, func(ctx context.Context) {
		watchClaudePush(ctx, machine, vm, func() (bool, error) { return on.Load(), nil }, log.say)
	})
	eventually(t, "noted", func() bool { m, ok := claudeMarkLoad(vm); return ok && m.ID == tok.ID() && m.Expires == tok.ExpiresAt })
	path, _ := claudeMarkFile(vm)
	b, _ := os.ReadFile(path)
	noTokens(t, "the note", string(b))
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the note: %v %v", fi.Mode(), err)
	}
	if text := claudeMarkText(vm, true, tok, time.Now()); !strings.Contains(text, "current token") {
		t.Errorf("status of the machine: %q", text)
	}
	on.Store(false)
	eventually(t, "note gone", func() bool { _, ok := claudeMarkLoad(vm); return !ok && machineToken(machinePath).AccessToken == "" })

	// A login of its own: noted as such.
	fakeLogin(t, machinePath, fakeClaudeToken(9, 8*time.Hour), time.Now().Add(30*24*time.Hour))
	on.Store(true)
	eventually(t, "own noted", func() bool { m, ok := claudeMarkLoad(vm); return ok && m.Own && m.ID == "" })
	noTokens(t, "the log", log.String())
}

// A note's name is a machine's name, never a path.
func TestClaudeMarkFile(t *testing.T) {
	authTest(t)
	for _, vm := range []string{"", "..", "../x", "a/b", ".hidden"} {
		if _, err := claudeMarkFile(vm); err == nil {
			t.Errorf("%q taken", vm)
		}
	}
}

// The status lists each machine with auth = claude: running or not,
// whether it has the host's token, an older one, its own login or none.
func TestClaudeMachinesStatus(t *testing.T) {
	authTest(t)
	now := time.Now()
	cur, old := fakeClaudeToken(2, 8*time.Hour), fakeClaudeToken(1, -time.Hour)
	old2 := fakeClaudeToken(3, time.Hour)
	old2.ExpiresAt = cur.ExpiresAt - 1 // another token, still valid
	claudeMarkSave("vmchamp-api", cur, false)
	claudeMarkSave("vmchamp-web", old, false)
	claudeMarkSave("vmchamp-db", old2, false)
	claudeMarkSave("vmchamp-own", cur, true)
	ams := []authClaudeMachine{{"api", "running"}, {"db", "running"}, {"empty", "running"}, {"gone", "stopped"}, {"own", "running"}, {"web", "stopped"}}
	old3 := claudeAuthMachines
	claudeAuthMachines = func(context.Context) ([]authClaudeMachine, error, error) { return ams, nil, nil }
	t.Cleanup(func() { claudeAuthMachines = old3 })

	var b strings.Builder
	if err := claudeMachinesStatus(context.Background(), &b, cur, now); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	noTokens(t, "the status", out)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 7 || !strings.Contains(lines[0], "machines       6 with auth = claude") {
		t.Fatalf("status:\n%s", out)
	}
	for i, want := range []string{
		"api    running  current token · got " + now.Format("15:04"),
		"db     running  an older token, until " + old2.Expires().Format("15:04"),
		"empty  running  no token",
		"gone   stopped  no token · gets it at its start",
		"own    running  a login of its own: left alone",
		"web    stopped  an older token, expired " + old.Expires().Format("15:04"),
	} {
		if !strings.Contains(lines[i+1], want) {
			t.Errorf("line %d: %q, want %q", i+1, lines[i+1], want)
		}
	}
	if !strings.Contains(lines[6], "its start hands on the current one") {
		t.Errorf("stopped with an old token: %q", lines[6])
	}

	// No host token: none is current.
	b.Reset()
	claudeMachinesStatus(context.Background(), &b, claudeauth.Token{}, now)
	if s := b.String(); strings.Contains(s, "current") || strings.Contains(s, "older") || !strings.Contains(s, "a token, expired") {
		t.Errorf("without a host token:\n%s", s)
	}

	// None: says how to give one the login.
	ams = nil
	b.Reset()
	claudeMachinesStatus(context.Background(), &b, cur, now)
	if !strings.Contains(b.String(), "none with auth = claude") || !strings.Contains(b.String(), "vmchamp auth add claude -m NAME") {
		t.Errorf("no machines:\n%s", b.String())
	}
}

// Without a shared login on the host (none yet, or its sign-in ended) the
// warning names the login command; an expired token is no reason: the
// login machine renews it.
func TestClaudeLoginWarning(t *testing.T) {
	tokenFile, _ := authTest(t)
	endsFile, _ := claudeEndsFile()
	now := time.Now()
	if w := claudeLoginWarning(now); w != "claude: no shared login yet: vmchamp auth claude login" {
		t.Errorf("none: %q", w)
	}
	if ws := authLogins(); ws["claude"] == "" {
		t.Errorf("setup's warnings: %q", ws)
	}
	claudeauth.Save(tokenFile, fakeClaudeToken(1, -time.Hour))
	if w := claudeLoginWarning(now); w != "" {
		t.Errorf("expired token: %q", w)
	}
	claudeauth.SaveEnds(endsFile, now.Add(-time.Hour))
	if w := claudeLoginWarning(now); !strings.Contains(w, "the sign-in ended") || !strings.HasSuffix(w, ": vmchamp auth claude login") {
		t.Errorf("sign-in ended: %q", w)
	}
}
