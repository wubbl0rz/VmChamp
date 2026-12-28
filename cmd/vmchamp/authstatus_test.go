package main

import (
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A machine's bridge notes what the machine holds (the token's
// fingerprint, never the token), that the machine has a login of its own,
// and takes the note back with the login.
func TestClaudePushMarks(t *testing.T) {
	loginPath, log := authTest(t)
	tok := fakeClaudeToken(1, 8*time.Hour)
	fakeLogin(t, loginPath, tok, farEnds())
	var on atomic.Bool
	on.Store(true)
	const vm = "vmchamp-api"
	machinePath := watchMachine(t, vm, func() (bool, error) { return on.Load(), nil }, log)
	eventually(t, "noted", func() bool { m, ok := claudeMarkLoad(vm); return ok && m.ID == tok.ID() && m.Expires == tok.ExpiresAt })
	path, _ := claudeMarkFile(vm)
	b, _ := os.ReadFile(path)
	noTokens(t, "the note", string(b))
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the note: %v %v", fi.Mode(), err)
	}
	// In the dir that outlives a reboot: not the runtime dir.
	if notes, _ := claudeDir(); !strings.HasPrefix(path, notes+"/") {
		t.Errorf("the note is at %s, not in %s", path, notes)
	}
	if text := claudeMarkText(vm, true, tok.Stamp()); !strings.Contains(text, "up to date") {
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

// Without a login in the login machine (none yet, or its sign-in ended)
// the warning names the login command; an expired token is no reason: the
// login machine renews it. It is told from the login machine's home, so a
// reboot of the host changes nothing.
func TestClaudeLoginWarning(t *testing.T) {
	loginPath, _ := authTest(t)
	now := time.Now()
	if w := claudeLoginWarning(now); w != "claude: no login yet: vmchamp auth claude login" {
		t.Errorf("none: %q", w)
	}
	if ws := authLogins(); ws["claude"] == "" {
		t.Errorf("setup's warnings: %q", ws)
	}
	fakeLogin(t, loginPath, fakeClaudeToken(1, -time.Hour), farEnds())
	if w := claudeLoginWarning(now); w != "" {
		t.Errorf("expired token: %q", w)
	}
	if ws := authLogins(); ws["claude"] != "" {
		t.Errorf("setup's warnings with a login: %q", ws)
	}
	// The host's runtime dir gone (a reboot): still logged in.
	dir, _ := authDir()
	os.RemoveAll(dir)
	if w := claudeLoginWarning(now); w != "" {
		t.Errorf("after a reboot: %q", w)
	}
	fakeLogin(t, loginPath, fakeClaudeToken(1, -time.Hour), now.Add(-time.Hour))
	if w := claudeLoginWarning(now); !strings.Contains(w, "the sign-in ended") || !strings.HasSuffix(w, ": vmchamp auth claude login") {
		t.Errorf("sign-in ended: %q", w)
	}
}

// The pace of a failing renewal reads as words, not as Go's "1m0s".
func TestEveryText(t *testing.T) {
	for d, want := range map[time.Duration]string{
		claudeRenewGap:     "every minute",
		claudeRenewSlowGap: "every 5 minutes",
		claudeRenewFastGap: "every 20 seconds",
	} {
		if got := everyText(d); got != want {
			t.Errorf("everyText(%v) = %q, want %q", d, got, want)
		}
	}
}
