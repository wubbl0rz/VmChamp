package main

// vmchamp internal guest claudeauth: the machine side of vmchamp auth
// claude (package claudeauth), run by the host as the user of the machine,
// never as root (a root write into the user's ~/.claude could follow their
// symlinks). It does what needs a program in a machine or a write into a
// home, which the host never does itself. refresh, check, setup, update
// and version run in the login machine: refresh has Claude Code renew its
// login, check asks it whether the login is active (its exit code says
// it), setup installs Claude Code with mise, update updates it (both
// only while the host opened the temporary rules). look, install (the
// token on stdin) and remove run in the machines with auth = claude: look
// says what the credentials file holds, without a secret. The login
// machine's own login the host reads from its home (claudeauth.HostLogin).

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// claudeAuthOwnLogin is the exit code the host tells from a failure without
// parsing text: install's and remove's for a file with a login of its own.
const claudeAuthOwnLogin = 3

// install's exit codes for a file it could not write: no right to
// (claudeAuthNoRight: ~/.claude or the file belongs to root, say), or
// something else is at its path (claudeAuthNotPlain: a symlink). The host
// shows no text of a call that had a token on stdin.
const claudeAuthNoRight, claudeAuthNotPlain = 8, 9

// check's exit codes: Claude Code calls its login expired or revoked
// (claudeAuthEnded), or says neither that nor an answer (claudeAuthUnknown;
// why, one word of claudeCheckWhy, on stdout).
const claudeAuthEnded, claudeAuthUnknown = 6, 7

// claudeRefreshArgs are what refresh runs: the refresh trigger of the
// login machine (experimental; cmd claudeRefresh). Tried live on
// 2026-12-13 with Claude Code 2.1.346: claude doctor refreshes the login
// when its access token has 5 minutes or less left (not at 10) and when
// it has expired; claude auth status never refreshes; an idle running
// interactive claude did not refresh. Replace this when that changes.
var claudeRefreshArgs = []string{"doctor"}

// claudeRefreshWait bounds one refresh run.
const claudeRefreshWait = time.Minute

// guestCredFile is the machine user's credentials file. The home is the
// passwd one: runuser keeps root's $HOME.
func guestCredFile() (string, error) { return guestHomeFile(claudeauth.CredFile) }

// guestHomeFile is rel in the machine user's home (the passwd one). Never
// for root.
func guestHomeFile(rel string) (string, error) {
	if os.Geteuid() == 0 {
		return "", errors.New("runs as the user of the machine, not as root")
	}
	if _, err := guest.GatherInfo(); err != nil {
		return "", err
	}
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	if u.HomeDir == "" || !filepath.IsAbs(u.HomeDir) {
		return "", fmt.Errorf("no home for %s", u.Username)
	}
	return filepath.Join(u.HomeDir, rel), nil
}

// claudeExit is an error with an exit code of its own (claudeAuthOwnLogin,
// claudeAuthNoLogin).
type claudeExit struct {
	code int
	err  error
}

func (e *claudeExit) Error() string { return e.err.Error() }

func runGuestClaudeAuth(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: vmchamp internal guest claudeauth look|install|remove|refresh|check|setup|update|version")
	}
	path, err := guestCredFile()
	if err != nil {
		return err
	}
	err = guestClaudeAuth(path, args[0], os.Stdin, os.Stdout)
	if e, ok := errors.AsType[*claudeExit](err); ok {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(e.code)
	}
	return err
}

// guestClaudeAuth does what of claudeauth on the credentials file at path.
func guestClaudeAuth(path, what string, in io.Reader, out io.Writer) error {
	switch what {
	case "look":
		h, err := claudeauth.Look(path)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, h.Format())
		return err
	case "install":
		data, err := io.ReadAll(io.LimitReader(in, claudeauth.MaxFile+1))
		if err != nil {
			return err
		}
		t, err := claudeauth.ParseForward(data)
		if err != nil {
			return err
		}
		changed, err := claudeauth.Install(path, t)
		switch {
		case errors.Is(err, claudeauth.ErrOwnLogin):
			return &claudeExit{claudeAuthOwnLogin, err}
		case errors.Is(err, fs.ErrPermission):
			return &claudeExit{claudeAuthNoRight, err}
		case errors.Is(err, claudeauth.ErrNotPlain):
			return &claudeExit{claudeAuthNotPlain, err}
		case err == nil:
			fmt.Fprintln(out, map[bool]string{true: "installed", false: "unchanged"}[changed])
		}
		return err
	case "remove":
		removed, err := claudeauth.Remove(path)
		if errors.Is(err, claudeauth.ErrOwnLogin) {
			return &claudeExit{claudeAuthOwnLogin, err}
		}
		if err == nil {
			fmt.Fprintln(out, map[bool]string{true: "removed", false: "none"}[removed])
		}
		return err
	case "refresh":
		return claudeRefreshRun(filepath.Dir(filepath.Dir(path)))
	case "check":
		err := claudeCheckRun(filepath.Dir(filepath.Dir(path)))
		if e, ok := errors.AsType[*claudeExit](err); ok && e.code == claudeAuthUnknown {
			fmt.Fprintln(out, e.err)
		}
		return err
	case "setup":
		return claudeSetup(filepath.Dir(filepath.Dir(path)), out)
	case "update":
		return claudeUpdateRun(filepath.Dir(filepath.Dir(path)), out, os.Stderr)
	case "version":
		v, err := claudeVersion(filepath.Dir(filepath.Dir(path)))
		if err == nil {
			fmt.Fprintln(out, v)
		}
		return err
	}
	return fmt.Errorf("claudeauth: unknown %q: look, install, remove, refresh, check, setup, update or version", what)
}

// claudeShims is where mise puts its shims (claude among them), relative
// to the home.
const claudeShims = ".local/share/mise/shims"

// claudeMinAge is the youngest Claude Code release mise installs: the
// supply-chain rule's age, which the user accepted at 24 h for Claude
// Code (it changes often; a day still lets a bad release be pulled).
const claudeMinAge = "24h"

// claudeMiseArgs install, and update, Claude Code with mise: @latest
// installs the newest release (old enough: claudeMinAge) and keeps the
// global config at latest. aqua:anthropics/claude-code, from GitHub's
// releases, checksums checked.
var claudeMiseArgs = []string{"use", "-g", "claude-code@latest"}

// claudeMiseWait bounds one mise run (setup, update).
const claudeMiseWait = 4 * time.Minute

// claudeEnv is the environment of what runs claude or mise in the login
// machine as its user: the passwd home, mise's shims and ~/.local/bin
// first on PATH, and Claude Code's own auto-updater off (mise updates it,
// claudeauth update). path is that PATH.
func claudeEnv(home string) (env []string, path string) {
	path = strings.Join([]string{filepath.Join(home, claudeShims), filepath.Join(home, ".local", "bin"), os.Getenv("PATH")}, string(os.PathListSeparator))
	return append(os.Environ(), "HOME="+home, "PATH="+path, "DISABLE_AUTOUPDATER=1"), path
}

// claudeFind finds the login machine's claude: in mise's shims,
// ~/.local/bin or on PATH (claudeEnv).
func claudeFind(home string) (claude string, env []string, err error) {
	return loginToolFind(home, "claude")
}

// loginToolFind finds the program name of the login machine: in mise's
// shims, ~/.local/bin or on PATH (claudeEnv).
func loginToolFind(home, name string) (prog string, env []string, err error) {
	env, path := claudeEnv(home)
	for _, dir := range filepath.SplitList(path) {
		c := filepath.Join(dir, name)
		if fi, err := os.Stat(c); dir != "" && err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return c, env, nil
		}
	}
	return "", env, fmt.Errorf("no %s in the login machine", name)
}

// claudeRefreshRun runs the login machine's claude with claudeRefreshArgs,
// in home, without input; its output is dropped (the bridge logs none of
// it).
func claudeRefreshRun(home string) error {
	claude, env, err := claudeFind(home)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), claudeRefreshWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, claude, claudeRefreshArgs...)
	cmd.Dir, cmd.Env, cmd.Stdout = home, env, io.Discard
	return cmd.Run()
}

// claudeCheckDir is where check runs claude, relative to the home: an
// empty dir of its own, so Claude Code reads no project there.
const claudeCheckDir = ".cache/vmchamp/check"

// claudeAskArgs are the smallest real request, to the smallest model
// (about 600 tokens in, 4 out; tried with Claude Code 2.1.346): it fails
// at once when the sign-in was ended at Anthropic. Nothing cheaper says
// it: claude auth status, claude doctor and claude -p /usage all went on
// as before, a minute after the end.
var claudeAskArgs = []string{"-p", "Reply with exactly: OK", "--model", "haiku", "--system-prompt", "Answer briefly.",
	"--tools", "", "--no-session-persistence", "--output-format", "json"}

// claudeAskWait bounds check's request.
var claudeAskWait = time.Minute

// claudeCheckWhy are check's words for no answer (claudeAuthUnknown) and
// what the host says for each.
var claudeCheckWhy = map[string]string{
	"timeout": "no answer in time",
	"unclear": "an answer vmchamp does not know",
}

// claudeEndedSaid are Claude Code 2.1.346's words for a sign-in ended at
// Anthropic: "Failed to authenticate: OAuth session expired and could not
// be refreshed" in the login machine, "OAuth token revoked" for a token
// alone.
var claudeEndedSaid = []string{"OAuth token revoked", "OAuth session expired", "could not be refreshed"}

// claudeAnswered tells whether out, of claudeAskArgs, is a result that is
// no error: Claude Code's result object, or a list that ends with it.
func claudeAnswered(out string) bool {
	type result struct {
		Type    string `json:"type"`
		IsError *bool  `json:"is_error"`
	}
	var r result
	var rs []result
	b := bytes.TrimSpace([]byte(out))
	if json.Unmarshal(b, &r) != nil {
		if r = (result{}); json.Unmarshal(b, &rs) == nil && len(rs) > 0 {
			r = rs[len(rs)-1]
		}
	}
	return r.Type == "result" && r.IsError != nil && !*r.IsError
}

// claudeCheckRun asks the login machine's Claude Code whether its login is
// active: claudeAskArgs in claudeCheckDir of home. An answer says it is.
// Else a claudeExit: claudeAuthEnded when Claude Code calls the login
// expired or revoked (claudeEndedSaid), claudeAuthUnknown with a word of
// claudeCheckWhy for all else (no network, a limit reached, a new
// wording): that is no answer. Nothing else of what Claude Code prints
// leaves this func.
func claudeCheckRun(home string) error {
	claude, env, err := claudeFind(home)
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
	ctx, cancel := context.WithTimeout(context.Background(), claudeAskWait)
	defer cancel()
	out, errOut := engine.HeadBuffer{Max: 1 << 20}, engine.HeadBuffer{Max: 64 << 10}
	cmd := exec.CommandContext(ctx, claude, claudeAskArgs...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, &out, &errOut
	cmd.WaitDelay = 2 * time.Second // a child of it may keep the pipes
	cmd.Run()
	all := out.String() + "\n" + errOut.String()
	switch {
	case claudeAnswered(out.String()):
		return nil
	case slices.ContainsFunc(claudeEndedSaid, func(s string) bool { return strings.Contains(all, s) }):
		return &claudeExit{claudeAuthEnded, errors.New("Claude Code says its login is expired or revoked")}
	case ctx.Err() != nil:
		return &claudeExit{claudeAuthUnknown, errors.New("timeout")}
	}
	return &claudeExit{claudeAuthUnknown, errors.New("unclear")}
}

// claudeVersion is the version of the login machine's claude ("2.1.346").
func claudeVersion(home string) (string, error) {
	claude, env, err := claudeFind(home)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, claude, "--version")
	cmd.Dir, cmd.Env = home, env
	b, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("claude --version: %w", err)
	}
	v, _, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
	if v == "" || !versionWord(v) {
		return "", fmt.Errorf("claude --version said %.40q", b)
	}
	return v, nil
}

// versionWord: a short version word, printable ASCII without spaces.
func versionWord(s string) bool {
	return len(s) <= 40 && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' })
}

// claudeMise runs mise with claudeMiseArgs in home, its output to out.
func claudeMise(home string, out io.Writer) error {
	return loginMise(home, out, claudeMiseArgs, claudeMinAge, claudeMiseWait)
}

// loginMise runs mise with args in home (the login machine's), its output
// to out, in wait: no release younger than minAge is installed.
func loginMise(home string, out io.Writer, args []string, minAge string, wait time.Duration) error {
	mise, env, err := loginToolFind(home, "mise")
	if err != nil {
		return errors.New("no mise in the login machine (its feature mise)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	cmd := exec.CommandContext(ctx, mise, args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = home, out, out
	cmd.Env = append(env, "MISE_MINIMUM_RELEASE_AGE="+minAge)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("mise %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// claudeSetup installs Claude Code with mise unless a claude is there.
func claudeSetup(home string, out io.Writer) error {
	if v, err := claudeVersion(home); err == nil {
		fmt.Fprintf(out, "Claude Code %s is there\n", v)
		return nil
	}
	fmt.Fprintf(out, "installing Claude Code: MISE_MINIMUM_RELEASE_AGE=%s mise %s\n", claudeMinAge, strings.Join(claudeMiseArgs, " "))
	if err := claudeMise(home, out); err != nil {
		return err
	}
	v, err := claudeVersion(home)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Claude Code %s installed\n", v)
	return nil
}

// claudeUpdateRun updates Claude Code with mise and prints one line: the
// version before → after, or "VERSION up to date". mise's output goes to
// log (the host keeps it for an error only).
func claudeUpdateRun(home string, out, log io.Writer) error {
	before, _ := claudeVersion(home)
	if err := claudeMise(home, log); err != nil {
		return err
	}
	after, err := claudeVersion(home)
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
