package main

// vmchamp internal guest claudeauth: the machine's side of vmchamp auth
// claude (package claudeauth), run by the host's bridge as the machine's
// user, never as root (a root write into the user's ~/.claude could follow
// their symlinks). read, ends and refresh run in the login machine: read
// prints its token without the refresh token, ends only when its sign-in
// ends; install (the token on stdin) and remove run in the machines with
// auth = claude.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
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
		return errors.New("usage: vmchamp internal guest claudeauth read|ends|install|remove|refresh")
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
	}
	return fmt.Errorf("claudeauth: unknown %q: read, ends, install, remove or refresh", what)
}

// claudeFind finds the login machine's claude: in ~/.local/bin (where
// its installer puts it) or on PATH; path is that PATH.
func claudeFind(home string) (claude, path string, err error) {
	path = filepath.Join(home, ".local", "bin") + string(os.PathListSeparator) + os.Getenv("PATH")
	for _, dir := range filepath.SplitList(path) {
		c := filepath.Join(dir, "claude")
		if fi, err := os.Stat(c); dir != "" && err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return c, path, nil
		}
	}
	return "", path, errors.New("no claude in the login machine")
}

// claudeRefreshRun runs the login machine's claude with claudeRefreshArgs,
// in home, without input; its output is dropped (the bridge logs none of
// it).
func claudeRefreshRun(home string) error {
	claude, path, err := claudeFind(home)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), claudeRefreshWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, claude, claudeRefreshArgs...)
	cmd.Dir = home
	cmd.Env = append(os.Environ(), "HOME="+home, "PATH="+path)
	cmd.Stdout = io.Discard
	return cmd.Run()
}
