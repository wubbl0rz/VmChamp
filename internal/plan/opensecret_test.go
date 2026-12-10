package plan

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/secret"
)

// secretEnv is an openEnv with a bridge that serves vmchamp-secret: a
// desktop that answers with the next of answers (none left: no desktop).
type secretEnv struct {
	*openEnv
	link    string
	mu      sync.Mutex
	answers []bridge.Choice
}

// content is binary: a NUL, no newline at the end, high bytes.
const secretContent = "tok\x00en\xff\n\nend"

func newSecretEnv(t *testing.T, shell []string, bridged bool) *secretEnv {
	t.Helper()
	e := &secretEnv{openEnv: newOpenEnv(t, shell)}
	e.link = filepath.Join(filepath.Dir(e.script), "vmchamp-secret")
	if err := os.Symlink(e.script, e.link); err != nil {
		t.Fatal(err)
	}
	if !bridged {
		return e
	}
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "tok"), []byte(secretContent), 0o600)
	os.WriteFile(filepath.Join(home, "get"), []byte("#!/bin/sh\nsleep 1\nprintf from-cmd\n"), 0o700)
	os.Chmod(home, 0o700)
	rules := secret.Rules{Home: home, UID: os.Getuid()}
	e.secret = &bridge.SecretConfig{
		List: func() ([]secret.Entry, error) {
			return []secret.Entry{{Name: "gh-token", Path: "~/tok", Comment: "GitHub token"}, {Name: "npm", Path: "~/tok"}, {Name: "viacmd", Cmd: []string{"~/get"}}}, nil
		},
		Check: rules.Check, Read: rules.Read,
		Ask: func(ctx context.Context, q bridge.Question) (<-chan bridge.SecretAnswer, string) {
			e.mu.Lock()
			defer e.mu.Unlock()
			if len(e.answers) == 0 {
				return nil, "no desktop"
			}
			ch := make(chan bridge.SecretAnswer, 1)
			ch <- bridge.SecretAnswer{Choice: e.answers[0], By: bridge.WayDesktop}
			e.answers = e.answers[1:]
			return ch, ""
		},
	}
	// Each look at the clock is 11 s later: past the rate limit, well
	// within a grant and the cooldown.
	var clockMu sync.Mutex
	clock := time.Now()
	e.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		clock = clock.Add(11 * time.Second)
		return clock
	}
	e.withBridge(func(string) (bridge.Editor, string, []string, error) {
		return bridge.Editor{}, "", nil, errors.New("none")
	})
	return e
}

// run runs vmchamp-secret with args: stdout, stderr, exit status.
func (e *secretEnv) secret1(args ...string) (string, string, int) {
	e.t.Helper()
	c := exec.Command(e.shell[0], slices.Concat(e.shell[1:], []string{e.link}, args)...)
	c.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+e.run)
	var out, errOut strings.Builder
	c.Stdout, c.Stderr = &out, &errOut
	start := time.Now()
	err := c.Run()
	if d := time.Since(start); d > 20*time.Second {
		e.t.Errorf("vmchamp-secret %q took %s", args, d)
	}
	code := 0
	if x := (*exec.ExitError)(nil); errors.As(err, &x) {
		code = x.ExitCode()
	} else if err != nil {
		e.t.Fatal(err)
	}
	return out.String(), errOut.String(), code
}

func (e *secretEnv) answer(c ...bridge.Choice) {
	e.mu.Lock()
	e.answers = append(e.answers, c...)
	e.mu.Unlock()
}

// vmchamp-secret's exit statuses, its stdout byte for byte, the list,
// and no file left behind.
func TestSecretScript(t *testing.T) {
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSecretEnv(t, shell, true)
			check := func(what string, wantCode int, wantErr string, args ...string) string {
				t.Helper()
				out, errOut, code := e.secret1(args...)
				if code != wantCode || !strings.Contains(errOut, wantErr) {
					t.Errorf("%s: exit %d, stderr %q; want %d, %q", what, code, errOut, wantCode, wantErr)
				}
				return out
			}
			check("usage", 2, "give one NAME")
			check("bad name", 2, "a name is 1 to 32", "Gh")
			check("bad option", 2, "unknown option -x", "-x")
			if out := check("help", 0, "", "--help"); !strings.Contains(out, "Exit status: 0") {
				t.Errorf("help: %q", out)
			}
			check("nobody", 3, "nobody to ask on the host", "gh-token")
			check("unknown", 2, "no secret nope", "nope")
			e.answer(bridge.ChoiceOnce)
			if out := check("once", 0, "asking the user on the host for gh-token (a desktop notice, vmchamp secret pending)", "gh-token"); out != secretContent {
				t.Errorf("content %q", out)
			}
			e.answer(bridge.ChoiceDeny)
			check("deny", 1, "the user said no", "-q", "npm")
			check("too soon", 1, "too soon", "npm")
			e.answer(bridge.ChoiceStop)
			out, errOut, code := e.secret1("-q", "gh-token")
			if code != 0 || out != secretContent || errOut != "" {
				t.Errorf("-q: %d %q %q", code, out, errOut)
			}
			// Under the grant: no question, the content at once.
			if out, errOut, code := e.secret1("gh-token"); code != 0 || out != secretContent || strings.Contains(errOut, "asking") {
				t.Errorf("grant: %d %q %q", code, out, errOut)
			}
			// A command: the host says "reading" after the yes, then gives
			// it; under a grant "reading" is the first line.
			e.answer(bridge.ChoiceStop)
			if out := check("command", 0, "asking the user on the host for viacmd", "viacmd"); out != "from-cmd" {
				t.Errorf("command: %q", out)
			}
			if out, errOut, code := e.secret1("viacmd"); code != 0 || out != "from-cmd" || strings.Contains(errOut, "asking") {
				t.Errorf("command under the grant: %d %q %q", code, out, errOut)
			}
			if out := check("list", 0, "", "--list"); out != "gh-token\tGitHub token\nnpm\t\nviacmd\t\n" {
				t.Errorf("list %q", out)
			}
			left, _ := filepath.Glob(filepath.Join(e.run, "vmchamp", "[rs].*"))
			if len(left) > 0 {
				t.Errorf("left behind: %q", left)
			}
		})
	}
}

// Without a bridge: exit 4 at once.
func TestSecretScriptNoBridge(t *testing.T) {
	t.Parallel()
	e := newSecretEnv(t, []string{"sh"}, false)
	_, errOut, code := e.secret1("gh-token")
	if code != 4 || !strings.Contains(errOut, "no bridge") {
		t.Errorf("%d %q", code, errOut)
	}
}

// --secret-put writes only for a vmchamp-secret that waits.
func TestSecretPutNobodyWaits(t *testing.T) {
	t.Parallel()
	e := newSecretEnv(t, []string{"sh"}, false)
	os.MkdirAll(filepath.Join(e.run, "vmchamp"), 0o700)
	c := e.cmd(e.work, "--secret-put", "123")
	c.Stdin = strings.NewReader("x")
	out, err := c.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "no vmchamp-secret 123 waits") {
		t.Errorf("%v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(e.run, "vmchamp", "s.123")); err == nil {
		t.Error("written")
	}
}
