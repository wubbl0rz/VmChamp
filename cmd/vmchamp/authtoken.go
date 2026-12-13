package main

// vmchamp internal guest claudeauth: the machine's side of vmchamp auth
// claude (package claudeauth), run by the host's bridge as the machine's
// user, never as root (a root write into the user's ~/.claude could follow
// their symlinks). read, ends, refresh, setup, update and version run in
// the login machine: read prints its token without the refresh token, ends
// only when its sign-in ends; setup installs Claude Code with mise, update
// updates it (both only while the host opened the temporary rules); install
// (the token on stdin) and remove run in the machines with auth = claude.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/claudeauth"
	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// Exit codes the host tells from a failure without parsing text:
// install's and remove's for a file with a login of its own, read's and
// ends' for no login (ends' also for a login without an end).
const claudeAuthOwnLogin, claudeAuthNoLogin = 3, 4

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
func guestCredFile() (string, error) {
	if os.Geteuid() == 0 {
		return "", errors.New("runs as the machine's user, not as root")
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
	return filepath.Join(u.HomeDir, claudeauth.CredFile), nil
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
		return errors.New("usage: vmchamp internal guest claudeauth read|ends|install|remove|refresh|setup|update|version")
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

// readLoginFile reads the login machine's credentials file at path;
// claudeExit claudeAuthNoLogin when there is none.
func readLoginFile(path string) ([]byte, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, &claudeExit{claudeAuthNoLogin, claudeauth.ErrNoLogin}
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > claudeauth.MaxFile {
		return nil, fmt.Errorf("%s is not a credentials file", path)
	}
	return os.ReadFile(path)
}

// guestClaudeAuth does what of claudeauth on the credentials file at path.
func guestClaudeAuth(path, what string, in io.Reader, out io.Writer) error {
	switch what {
	case "read":
		data, err := readLoginFile(path)
		if err != nil {
			return err
		}
		t, err := claudeauth.FromLogin(data)
		if errors.Is(err, claudeauth.ErrNoLogin) {
			return &claudeExit{claudeAuthNoLogin, err}
		}
		if err != nil {
			return err
		}
		_, err = out.Write(t.Marshal())
		return err
	case "ends":
		data, err := readLoginFile(path)
		if err != nil {
			return err
		}
		ends, err := claudeauth.SignInEnds(data)
		if errors.Is(err, claudeauth.ErrNoLogin) || errors.Is(err, claudeauth.ErrNoEnds) {
			return &claudeExit{claudeAuthNoLogin, err}
		}
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, claudeauth.FormatEnds(ends))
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
		if errors.Is(err, claudeauth.ErrOwnLogin) {
			return &claudeExit{claudeAuthOwnLogin, err}
		}
		if err == nil {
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
	return fmt.Errorf("claudeauth: unknown %q: read, ends, install, remove, refresh, setup, update or version", what)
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
	env, path := claudeEnv(home)
	for _, dir := range filepath.SplitList(path) {
		c := filepath.Join(dir, "claude")
		if fi, err := os.Stat(c); dir != "" && err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return c, env, nil
		}
	}
	return "", env, errors.New("no claude in the login machine")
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
	env, path := claudeEnv(home)
	mise := ""
	for _, dir := range filepath.SplitList(path) {
		if c := filepath.Join(dir, "mise"); dir != "" {
			if fi, err := os.Stat(c); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
				mise = c
				break
			}
		}
	}
	if mise == "" {
		return errors.New("no mise in the login machine (its feature mise)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), claudeMiseWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, mise, claudeMiseArgs...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = home, out, out
	cmd.Env = append(env, "MISE_MINIMUM_RELEASE_AGE="+claudeMinAge)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("mise %s: %w", strings.Join(claudeMiseArgs, " "), err)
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
