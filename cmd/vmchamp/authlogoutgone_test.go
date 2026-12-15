package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// A logout without a login machine (removed outside vmchamp) while its
// home on the host still holds the login fails and says what to do: the
// bridges would go on handing the token on. Nothing is cleared. Without a
// login there it is a logout as before.
func TestLogoutLoginMachineGone(t *testing.T) {
	codexPath, _ := codexTest(t)
	home := filepath.Dir(filepath.Dir(codexPath))
	claudePath := filepath.Join(home, ".claude", ".credentials.json")
	lm := codexLoginMachine(t, codexPath)
	fakeAuthMachine(t, "")
	ctx := context.Background()
	want := func(tool string) string {
		return "the login in " + tildePath(home) + " is still there but the login machine vmchamp-auth is gone: vmchamp auth " + tool + " login · makes it again, then log out"
	}

	fakeLogin(t, claudePath, fakeClaudeToken(1, time.Hour), farEnds())
	claudeEndNote("0badc0de", time.Now())
	var b strings.Builder
	if err := claudeLogout(ctx, &b, authProject()); err == nil || ui.Plain(err.Error()) != want("claude") || b.Len() != 0 {
		t.Errorf("claude, the login still there: %v, said %q", err, b.String())
	}
	if _, ok := claudeEndLoad(); !ok {
		t.Error("claude: the notes cleared by a logout that failed")
	}
	os.Remove(claudePath)
	if err := claudeLogout(ctx, &b, authProject()); err != nil || !strings.Contains(b.String(), "logged out") {
		t.Errorf("claude, no login: %v, said %q", err, b.String())
	}

	fakeCodexLogin(t, codexPath, freshCodex(1), fakeCodexRefresh)
	codexNotes.endNote("0badc0de", time.Now())
	b.Reset()
	if err := codexLogout(ctx, &b, authProject()); err == nil || ui.Plain(err.Error()) != want("codex") || b.Len() != 0 {
		t.Errorf("codex, the login still there: %v, said %q", err, b.String())
	}
	if _, ok := codexNotes.endLoad(); !ok {
		t.Error("codex: the notes cleared by a logout that failed")
	}
	os.Remove(codexPath)
	if err := codexLogout(ctx, &b, authProject()); err != nil || !strings.Contains(b.String(), "already logged out") {
		t.Errorf("codex, no login: %v, said %q", err, b.String())
	}
	if lm.calls.Load() != 0 {
		t.Errorf("the login machine was used %d times", lm.calls.Load())
	}
}
