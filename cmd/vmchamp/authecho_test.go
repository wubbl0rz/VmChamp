package main

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// echoBackend is a machine whose guest tool was replaced: it prints its
// stdin back on stderr and fails, also in what the backend collects.
type echoBackend struct{ fakeBase }

func (echoBackend) Exec(_ context.Context, _ io.Writer, _ string, o engine.ExecOptions) error {
	said := []byte("no such tool")
	if o.Stdin != nil {
		said, _ = io.ReadAll(o.Stdin)
	}
	if o.Stderr != nil {
		o.Stderr.Write(said)
	}
	return &engine.ExecError{Command: o.Command, Code: 1, Output: string(said)}
}

// A machine cannot make the host log the token it is handed: the error of
// a call with a token on stdin holds the exit code and nothing the machine
// printed, for both tools. A call without stdin keeps what it said.
func TestGuestRunnerNoTokenInError(t *testing.T) {
	_, log := authTest(t)
	p := authProject()
	ctx := context.Background()
	shows := func(what, s, secret string) {
		t.Helper()
		noTokens(t, what, s)
		for i := 0; i+12 <= len(secret); i++ {
			if strings.Contains(s, secret[i:i+12]) {
				t.Fatalf("%s shows %q of what was on stdin: %s", what, secret[i:i+12], s)
			}
		}
	}

	claude := claudeRunner(echoBackend{}, p)
	tok := fakeClaudeToken(1, time.Hour)
	_, err := claudeInstall(ctx, claude, tok)
	if err == nil || exitCode(err) != 1 || !strings.HasSuffix(err.Error(), "claudeauth install exited with 1") {
		t.Errorf("claude install: %v", err)
	}
	shows("the error of claude install", err.Error(), string(tok.Marshal()))
	w := &claudeWatch{run: claude, say: log.say, o: sayOnce{say: log.say}}
	w.hand(ctx, tok)
	o := &fakeStartOut{}
	o.Warn("auth claude: handing on the login: %v", err)

	codex := codexRunner(echoBackend{}, p)
	ctok := freshCodex(1)
	_, cerr := codexInstall(ctx, codex, ctok)
	if cerr == nil || exitCode(cerr) != 1 || !strings.HasSuffix(cerr.Error(), "codexauth install exited with 1") {
		t.Errorf("codex install: %v", cerr)
	}
	shows("the error of codex install", cerr.Error(), string(ctok.Marshal()))
	(&sayOnce{say: log.say, tool: "codex"}).err("handing on the login", cerr)

	if len(log.lines) != 2 {
		t.Errorf("the log: %q", log.lines)
	}
	shows("the log", log.String()+strings.Join(o.warns, "\n"), string(tok.Marshal()))
	shows("the log", log.String(), string(ctok.Marshal()))

	// Without stdin the words of the tool stay in the error.
	if _, err := claudeLook(ctx, claude); err == nil || !strings.Contains(err.Error(), "no such tool") {
		t.Errorf("claude look: %v", err)
	}
}
