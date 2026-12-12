package main

// vmchamp internal guest agenttoken: the machine's side of agent-login
// (package agentlogin), run by the host's bridge as the machine's user,
// never as root (a root write into the user's ~/.claude could follow their
// symlinks). read runs in the login machine and prints its token without
// the refresh token; install (the token on stdin) and remove run in the
// machines with agent-login = yes.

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

	"github.com/wubbl0rz/VmChamp/internal/agentlogin"
	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// Exit codes the host tells from a failure without parsing text:
// install's and remove's for a file with a login of its own, read's for
// no login.
const agentTokenOwnLogin, agentTokenNoLogin = 3, 4

// agentRefreshArgs are what refresh runs: the refresh trigger of the login
// machine (experimental; cmd agentRefresh). claude auth status uses no
// quota; whether it refreshes a token near its end is not checked yet.
var agentRefreshArgs = []string{"auth", "status"}

// agentRefreshWait bounds one refresh run.
const agentRefreshWait = time.Minute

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
	return filepath.Join(u.HomeDir, agentlogin.CredFile), nil
}

// agentExit is an error with an exit code of its own (agentTokenOwnLogin,
// agentTokenNoLogin).
type agentExit struct {
	code int
	err  error
}

func (e *agentExit) Error() string { return e.err.Error() }

func runGuestAgentToken(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: vmchamp internal guest agenttoken read|install|remove|refresh")
	}
	path, err := guestCredFile()
	if err != nil {
		return err
	}
	err = guestAgentToken(path, args[0], os.Stdin, os.Stdout)
	if e, ok := errors.AsType[*agentExit](err); ok {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(e.code)
	}
	return err
}

// guestAgentToken does what of agenttoken on the credentials file at path.
func guestAgentToken(path, what string, in io.Reader, out io.Writer) error {
	switch what {
	case "read":
		fi, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return &agentExit{agentTokenNoLogin, agentlogin.ErrNoLogin}
		}
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() || fi.Size() > agentlogin.MaxFile {
			return fmt.Errorf("%s is not a credentials file", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		t, err := agentlogin.FromLogin(data)
		if errors.Is(err, agentlogin.ErrNoLogin) {
			return &agentExit{agentTokenNoLogin, err}
		}
		if err != nil {
			return err
		}
		_, err = out.Write(t.Marshal())
		return err
	case "install":
		data, err := io.ReadAll(io.LimitReader(in, agentlogin.MaxFile+1))
		if err != nil {
			return err
		}
		t, err := agentlogin.ParseForward(data)
		if err != nil {
			return err
		}
		changed, err := agentlogin.Install(path, t)
		if errors.Is(err, agentlogin.ErrOwnLogin) {
			return &agentExit{agentTokenOwnLogin, err}
		}
		if err == nil {
			fmt.Fprintln(out, map[bool]string{true: "installed", false: "unchanged"}[changed])
		}
		return err
	case "remove":
		removed, err := agentlogin.Remove(path)
		if errors.Is(err, agentlogin.ErrOwnLogin) {
			return &agentExit{agentTokenOwnLogin, err}
		}
		if err == nil {
			fmt.Fprintln(out, map[bool]string{true: "removed", false: "none"}[removed])
		}
		return err
	case "refresh":
		return agentRefreshRun(filepath.Dir(filepath.Dir(path)))
	}
	return fmt.Errorf("agenttoken: unknown %q: read, install, remove or refresh", what)
}

// agentRefreshRun runs the login machine's claude with agentRefreshArgs,
// in home, its output to stderr (the bridge logs none of it).
func agentRefreshRun(home string) error {
	path := filepath.Join(home, ".local", "bin") + string(os.PathListSeparator) + os.Getenv("PATH")
	claude := ""
	for _, dir := range filepath.SplitList(path) {
		c := filepath.Join(dir, "claude")
		if fi, err := os.Stat(c); dir != "" && err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			claude = c
			break
		}
	}
	if claude == "" {
		return errors.New("no claude in the login machine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), agentRefreshWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, claude, agentRefreshArgs...)
	cmd.Dir = home
	cmd.Env = append(os.Environ(), "HOME="+home, "PATH="+path)
	cmd.Stdout = io.Discard
	return cmd.Run()
}
