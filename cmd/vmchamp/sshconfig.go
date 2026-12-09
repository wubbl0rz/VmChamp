package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// sshConfig is status --ssh-config: it prints the ssh config entry of p's
// machine for use outside vmchamp.
func sshConfig(ctx context.Context, p *project.Project, home string) error {
	// Backend output goes to stderr: stdout is the entry.
	m, err := ownVM(ctx, p, os.Stderr)
	if err != nil {
		return err
	}
	if m == nil || !m.HasSSH() {
		return fmt.Errorf("%s is not there: run vmchamp start first", p.VM())
	}
	key, _, err := runcfg.EnsureKey(home)
	if err != nil {
		return err
	}
	agent := false
	if path, err := p.SettingsFile(); err == nil {
		if s, err := settings.Load(path); err == nil && s != nil {
			agent = s.SSHAgent
		}
	}
	// Point at the root key without creating it: status writes no key.
	h := sshHost(p, m, key, agent)
	if dir, err := project.KeysDir(); err == nil {
		h.RootIdentityFile = runcfg.RootKeyFile(dir)
	}
	// Write known_hosts too, so the printed entry works without a start
	// under this home.
	h.HostKeyAlias, h.KnownHostsFile = m.Name, knownHostsPath(home, p.Name)
	if err := h.Check(); err != nil {
		return err
	}
	if err := writeKnownHosts(home, m, h); err != nil {
		return err
	}
	fmt.Print(runcfg.SSHConfig(h))
	return nil
}

// sshHost is the ssh config entry of p's machine m. The ProxyCommand is
// always vmchamp internal ssh-stdio, whatever the route (engine.DialSSH), so
// ssh to a stopped machine says so the same way everywhere.
func sshHost(p *project.Project, m *engine.Machine, key string, agent bool) runcfg.SSHHost {
	h := runcfg.SSHHost{Name: p.Name, User: userOf(p, m), Port: m.SSHPort(), IdentityFile: key, ForwardAgent: agent}
	if m.HasSSH() {
		h.ProxyCommand = sshStdioCommand(m)
	}
	return h
}

func sshConfigPath(home, name string) string {
	return filepath.Join(runcfg.SSHDir(home), name+".conf")
}

// knownHostsPath holds the machine's host key, the only one ssh accepts
// (runcfg.SSHConfig). It sits beside the entry; the Include matches *.conf
// only.
func knownHostsPath(home, name string) string {
	return filepath.Join(runcfg.SSHDir(home), name+".known_hosts")
}

// writeSSHConfig writes ~/.ssh/vmchamp/<name>.conf. Of the user's own
// ~/.ssh/config, start touches only the Include line (ensureInclude).
func writeSSHConfig(p *project.Project, home string, m *engine.Machine, key string, agent bool) (string, error) {
	if err := os.MkdirAll(runcfg.SSHDir(home), 0o700); err != nil {
		return "", err
	}
	h, err := withRootKey(sshHost(p, m, key, agent))
	if err != nil {
		return "", err
	}
	// Written at each start: a recreated machine brings its new key without
	// a prompt.
	h.HostKeyAlias, h.KnownHostsFile = m.Name, knownHostsPath(home, p.Name)
	if err := h.Check(); err != nil {
		return "", err
	}
	if err := writeKnownHosts(home, m, h); err != nil {
		return "", err
	}
	path := sshConfigPath(home, p.Name)
	return path, writeChanged(path, []byte(runcfg.SSHConfig(h)))
}

// writeChanged writes b to path (0600) unless the file already holds exactly
// that, so status --ssh-config writes nothing then.
func writeChanged(path string, b []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		if fi, err := os.Stat(path); err == nil && fi.Mode().Perm() == 0o600 {
			return nil
		}
	}
	return fsutil.WriteFile(path, b, 0o600)
}

func writeKnownHosts(home string, m *engine.Machine, h runcfg.SSHHost) error {
	line, err := engine.KnownHosts(m, h.HostKeyAlias)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(runcfg.SSHDir(home), 0o700); err != nil {
		return err
	}
	return writeChanged(h.KnownHostsFile, []byte(line))
}

func rootKey() (string, string, error) {
	dir, err := project.KeysDir()
	if err != nil {
		return "", "", err
	}
	return runcfg.EnsureRootKey(dir)
}

// withRootKey adds the root key for the root.NAME.vmchamp alias.
func withRootKey(h runcfg.SSHHost) (runcfg.SSHHost, error) {
	priv, _, err := rootKey()
	h.RootIdentityFile = priv
	return h, err
}

// execSSH is the ssh session into the machine, in /work (a scratch machine
// stays in the home). -F uses only vmchamp's entry, so it works without the
// Include in ~/.ssh/config. Without after, ssh replaces vmchamp; with it,
// ssh runs as a child, after runs when it ends, and vmchamp exits with
// ssh's status (exitStatus).
func execSSH(conf, alias string, scratch bool, after func()) error {
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		return err
	}
	cd := "cd " + plan.WorkDir + " 2>/dev/null; "
	if scratch {
		cd = ""
	}
	argv, env := sshArgs(conf, alias, cd+`exec "$SHELL" -l`, ui.Theme(), os.Environ())
	if after == nil {
		return syscall.Exec(ssh, argv, env)
	}
	// Ctrl+C and Ctrl+\ are the session's (ssh with a terminal gets them
	// as keys anyway); main's context already catches SIGINT. Caught, not
	// ignored: an ignored signal would stay ignored in ssh.
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGQUIT)
	defer signal.Stop(quit)
	cmd := exec.Command(ssh, argv[1:]...)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	after()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code := ee.ExitCode()
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			code = 128 + int(ws.Signal())
		}
		return exitStatus(max(code, 1))
	}
	return err
}

// exitStatus is an error that only sets vmchamp's exit status (main):
// the ssh session's, which said what went wrong itself.
type exitStatus int

func (e exitStatus) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// sshArgs passes theme to the machine's shell via SendEnv for the prompt's
// colors, and remembers it in the machine in the same ssh (no extra round
// trip) for later plain ssh sessions and vmchamp-info.
func sshArgs(conf, alias, command, theme string, env []string) ([]string, []string) {
	argv := []string{"ssh", "-F", conf, "-t"}
	if theme != "" {
		env = append(slices.DeleteFunc(slices.Clone(env), func(e string) bool { return strings.HasPrefix(e, ui.ThemeEnv+"=") }),
			ui.ThemeEnv+"="+theme)
		argv = append(argv, "-o", "SendEnv="+ui.ThemeEnv)
		command = plan.RememberTheme(theme) + command
	}
	return append(argv, alias, command), env
}

// ensureInclude adds vmchamp's Include to ~/.ssh/config so `ssh
// <name>.vmchamp` works outside vmchamp; it only speaks up if it cannot.
func ensureInclude(t *ui.Task, p *project.Project, home string) {
	if _, err := runcfg.EnsureInclude(home); err != nil {
		t.Warn("%v: for ssh %s outside vmchamp, add as first line of ~/.ssh/config: %s", err, runcfg.Alias(p.Name), ui.Cyan(runcfg.IncludeLine))
	}
}
