package main

// vmchamp internal guest codexauth: the machine side of vmchamp auth codex
// (package codexauth), run by the host as the user of the machine, never
// as root, as claudeauth's (authtoken.go). refresh, check, setup, update
// and version run in the login machine: refresh has Codex renew its login,
// check asks it whether the login is active (its exit code says it), both
// over `codex app-server` (codexServerAsk), with no model request; setup
// installs Codex with mise, update updates it (both only while the host
// opened the temporary rules). look, install (the token on stdin) and
// remove run in the machines with auth = codex: look says what the login
// file holds, without a secret. vmchamp itself calls no OpenAI endpoint.

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/codexauth"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// codexMinAge is the youngest Codex release mise installs: the
// supply-chain rule's age.
const codexMinAge = "7d"

// codexMiseArgs install, and update, Codex with mise: @latest installs
// the newest release (old enough: codexMinAge) and keeps the global config
// at latest. aqua:openai/codex, from GitHub's releases, checksums checked.
var codexMiseArgs = []string{"use", "-g", "codex@latest"}

// codexMiseWait bounds one mise run (setup, update): the release is a
// download of about 190 MB.
const codexMiseWait = 10 * time.Minute

// codexServerWait bounds one talk with codex app-server (refresh, check).
var codexServerWait = time.Minute

func runGuestCodexAuth(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: vmchamp internal guest codexauth look|install|remove|refresh|check|setup|update|version")
	}
	path, err := guestHomeFile(codexauth.AuthFile)
	if err != nil {
		return err
	}
	err = guestCodexAuth(path, args[0], os.Stdin, os.Stdout)
	if e, ok := errors.AsType[*claudeExit](err); ok {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(e.code)
	}
	return err
}

// guestCodexAuth does what of codexauth on the login file at path. Its
// exit codes are claudeauth's: claudeAuthOwnLogin from install and remove,
// claudeAuthEnded and claudeAuthUnknown (with one word on out) from
// refresh and check.
func guestCodexAuth(path, what string, in io.Reader, out io.Writer) error {
	home := filepath.Dir(filepath.Dir(path))
	switch what {
	case "look":
		h, err := codexauth.Look(path)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, h.Format())
		return err
	case "install":
		data, err := io.ReadAll(io.LimitReader(in, codexauth.MaxFile+1))
		if err != nil {
			return err
		}
		defer clear(data)
		t, err := codexauth.ParseForward(data)
		if err != nil {
			return err
		}
		changed, err := codexauth.Install(path, t)
		if errors.Is(err, codexauth.ErrOwnLogin) {
			return &claudeExit{claudeAuthOwnLogin, err}
		}
		if err == nil {
			fmt.Fprintln(out, map[bool]string{true: "installed", false: "unchanged"}[changed])
		}
		return err
	case "remove":
		removed, err := codexauth.Remove(path)
		if errors.Is(err, codexauth.ErrOwnLogin) {
			return &claudeExit{claudeAuthOwnLogin, err}
		}
		if err == nil {
			fmt.Fprintln(out, map[bool]string{true: "removed", false: "none"}[removed])
		}
		return err
	case "refresh", "check":
		err := codexAskRun(home, what == "refresh")
		if e, ok := errors.AsType[*claudeExit](err); ok && e.code == claudeAuthUnknown {
			fmt.Fprintln(out, e.err)
		}
		return err
	case "setup":
		return codexSetup(home, out)
	case "update":
		return codexUpdateRun(home, out, os.Stderr)
	case "version":
		v, err := codexVersion(home)
		if err == nil {
			fmt.Fprintln(out, v)
		}
		return err
	}
	return fmt.Errorf("codexauth: unknown %q: look, install, remove, refresh, check, setup, update or version", what)
}

// codexFind finds the login machine's codex: in mise's shims, ~/.local/bin
// or on PATH.
func codexFind(home string) (codex string, env []string, err error) {
	return loginToolFind(home, "codex")
}

// The two questions to codex app-server: codexRefreshAsk makes Codex renew
// its login now (new access token, the refresh token rotated), whatever
// the token's age; codexCheckAsk reads the plan's rate limits, a call to
// OpenAI that a login ended there fails. Neither is a model request.
var (
	codexRefreshAsk = codexQuestion{"account/read", map[string]any{"refreshToken": true}}
	codexCheckAsk   = codexQuestion{"account/rateLimits/read", nil}
)

// codexQuestion is one request to codex app-server.
type codexQuestion struct {
	method string
	params any
}

// codexAnswer is what codex app-server said to a codexQuestion: a result
// (ok), or an error and its message. The message stays in the machine: it
// is only looked at (codexEndedSaid, codexStatusSaid).
type codexAnswer struct {
	ok      bool
	message string
}

// codexServerAsk is the whole of vmchamp's use of Codex's app-server
// protocol (experimental there; tried with Codex 0.174.0): it runs
// `codex app-server` in dir (JSON-RPC on stdio, a JSON object per line),
// sends initialize, initialized and q with the id 2, and reads lines until
// the one with that id. Then it closes Codex's stdin and ends it. What
// Codex prints on stderr is dropped (an ERROR about bubblewrap, always);
// the result itself is dropped too (account/read's holds the account's
// email): only that there was one comes back. One small part on purpose:
// replace it when Codex changes.
func codexServerAsk(ctx context.Context, codex string, env []string, dir string, q codexQuestion) (codexAnswer, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type request struct {
		ID     int    `json:"id,omitempty"`
		Method string `json:"method"`
		Params any    `json:"params,omitempty"`
	}
	client := map[string]string{"name": "vmchamp", "title": "vmchamp", "version": version.String()}
	var lines []byte
	for _, r := range []request{{1, "initialize", map[string]any{"clientInfo": client}}, {0, "initialized", nil}, {2, q.method, q.params}} {
		b, err := json.Marshal(r)
		if err != nil {
			return codexAnswer{}, err
		}
		lines = append(append(lines, b...), '\n')
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return codexAnswer{}, err
	}
	defer pr.Close()
	cmd := exec.CommandContext(ctx, codex, "app-server")
	cmd.Dir, cmd.Env, cmd.Stdout = dir, env, pw
	cmd.WaitDelay = 2 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		pw.Close()
		return codexAnswer{}, err
	}
	err = cmd.Start()
	pw.Close()
	if err != nil {
		return codexAnswer{}, err
	}
	answer := make(chan codexAnswer, 1)
	go func() {
		defer close(answer)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		for sc.Scan() {
			var m struct {
				ID     json.RawMessage `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(sc.Bytes(), &m) != nil || string(m.ID) != "2" {
				continue // a notification, the answer to initialize, no JSON
			}
			switch {
			case m.Error != nil:
				answer <- codexAnswer{message: m.Error.Message}
			case len(m.Result) > 0:
				answer <- codexAnswer{ok: true}
			default:
				answer <- codexAnswer{}
			}
			return
		}
	}()
	// Codex may be gone before it read them: the answer's lack says so.
	go func() { stdin.Write(lines) }()
	var a codexAnswer
	var got bool
	select {
	case a, got = <-answer:
	case <-ctx.Done():
	}
	stdin.Close()
	// Codex ends when its stdin does; else it is killed.
	stop := time.AfterFunc(3*time.Second, cancel)
	werr := cmd.Wait()
	stop.Stop()
	switch {
	case got:
		return a, nil
	case ctx.Err() != nil:
		return codexAnswer{}, context.DeadlineExceeded
	}
	return codexAnswer{}, fmt.Errorf("codex app-server ended without an answer: %w", cmp.Or(werr, errors.New("no line with the id")))
}

// codexEndedWords are Codex 0.174.0's words for a login that was ended at
// OpenAI: a 401 from the backend (seen after a logout: "failed to fetch
// codex rate limits: GET ... failed: 401 Unauthorized"), and its refresh
// failures that only a new login mends (its source: the refresh token
// expired, was already used or was revoked; "... sign in again.").
//
// The 401 counts only where it is said as an HTTP status (codexEnded401):
// "401 Unauthorized", "status 401", "HTTP 401", "(401)" as in "workspace
// routing discovery unauthorized (401)". A 401 that stands alone, or in
// another number, an id, a duration or a port says nothing. "sign in again"
// counts only in a message about the refresh. All else is no answer
// (unclear): a login that is wrongly called ended is taken out of every
// machine.
var codexEndedWords = []string{"refresh token has expired", "refresh token was already used", "refresh token was revoked", codexSignInAgain}

const codexSignInAgain = "sign in again"

// codexEndedSaid tells whether an error message of Codex says the login
// was ended.
func codexEndedSaid(message string) bool {
	if codexEnded401.MatchString(message) {
		return true
	}
	return slices.ContainsFunc(codexEndedWords, func(s string) bool {
		return strings.Contains(message, s) && (s != codexSignInAgain || strings.Contains(message, "refresh"))
	})
}

var codexEnded401 = regexp.MustCompile(`(?i)(^|[^0-9a-z_.-])401 unauthorized\b` +
	`|(^|[^0-9a-z_-])(status( code)?|http(/[0-9.]+)?)[ :=]{1,3}401([^0-9a-z_.-]|[.]?$|[.] )` +
	`|\(401\)`)

var codexStatusRE = regexp.MustCompile(`\b[45][0-9][0-9]\b`)

// codexCheckWhy are refresh's and check's words for no answer
// (claudeAuthUnknown) and what the host says for each; "http NNN" is
// there too: Codex named that HTTP status.
var codexCheckWhy = map[string]string{
	"timeout": "no answer in time",
	"unclear": "an error vmchamp does not know",
	"none":    "codex app-server ended without an answer",
}

// codexAskRun has the login machine's Codex renew its login (refresh) or
// asks it whether the login is active, in an empty dir of its own below
// home. A result: nil. Else a claudeExit: claudeAuthEnded when Codex's
// error says the login was ended (codexEndedSaid), claudeAuthUnknown with
// a word of codexCheckWhy, or "http NNN", for all else. Nothing else of
// what Codex says leaves this func.
func codexAskRun(home string, refresh bool) error {
	codex, env, err := codexFind(home)
	if err != nil {
		return err
	}
	dir := filepath.Join(home, claudeCheckDir)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), codexServerWait)
	defer cancel()
	q := codexCheckAsk
	if refresh {
		q = codexRefreshAsk
	}
	a, err := codexServerAsk(ctx, codex, env, dir, q)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return &claudeExit{claudeAuthUnknown, errors.New("timeout")}
	case err != nil:
		return &claudeExit{claudeAuthUnknown, errors.New("none")}
	case a.ok:
		return nil
	case codexEndedSaid(a.message):
		return &claudeExit{claudeAuthEnded, errors.New("Codex says its login was ended")}
	}
	if status := codexStatusRE.FindString(a.message); status != "" {
		return &claudeExit{claudeAuthUnknown, errors.New("http " + status)}
	}
	return &claudeExit{claudeAuthUnknown, errors.New("unclear")}
}

// codexVersion is the version of the login machine's codex ("0.174.0"; it
// prints "codex-cli 0.174.0").
func codexVersion(home string) (string, error) {
	codex, env, err := codexFind(home)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, codex, "--version")
	cmd.Dir, cmd.Env = home, env
	b, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("codex --version: %w", err)
	}
	f := strings.Fields(string(b))
	if len(f) == 0 || !versionWord(f[len(f)-1]) {
		return "", fmt.Errorf("codex --version said %.40q", b)
	}
	return f[len(f)-1], nil
}

// codexSetup installs Codex with mise unless a codex is there.
func codexSetup(home string, out io.Writer) error {
	if v, err := codexVersion(home); err == nil {
		fmt.Fprintf(out, "Codex %s is there\n", v)
		return nil
	}
	fmt.Fprintf(out, "installing Codex: MISE_MINIMUM_RELEASE_AGE=%s mise %s\n", codexMinAge, strings.Join(codexMiseArgs, " "))
	if err := loginMise(home, out, codexMiseArgs, codexMinAge, codexMiseWait); err != nil {
		return err
	}
	v, err := codexVersion(home)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Codex %s installed\n", v)
	return nil
}

// codexUpdateRun updates Codex with mise and prints one line: the version
// before → after, or "VERSION up to date". mise's output goes to log (the
// host keeps it for an error only).
func codexUpdateRun(home string, out, log io.Writer) error {
	before, _ := codexVersion(home)
	if err := loginMise(home, log, codexMiseArgs, codexMinAge, codexMiseWait); err != nil {
		return err
	}
	after, err := codexVersion(home)
	if err != nil {
		return err
	}
	if before == after {
		fmt.Fprintf(out, "%s up to date\n", after)
	} else {
		fmt.Fprintf(out, "%s → %s\n", cmp.Or(before, "none"), after)
	}
	return nil
}
