package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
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
	var agent agentFwd
	if path, err := p.SettingsFile(); err == nil {
		if s, err := settings.Load(path); err == nil && s != nil {
			agent = agentFor(p, s)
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
	h.Setup = sshSetup(home).ID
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
func sshHost(p *project.Project, m *engine.Machine, key string, agent agentFwd) runcfg.SSHHost {
	h := runcfg.SSHHost{Name: p.Name, User: userOf(p, m), Port: m.SSHPort(), IdentityFile: key, AgentSocket: agent.sock}
	if m.HasSSH() {
		h.ProxyCommand = sshStdioCommand(m)
	}
	return h
}

// sshSetup is where this setup (its config dir: VMCHAMP_DIR,
// XDG_CONFIG_HOME) keeps its ssh entries, and their Include line: other
// setups' are not its own.
func sshSetup(home string) runcfg.Setup {
	dir, _ := project.ConfigDir() // an error: the default, as elsewhere then
	return runcfg.SetupOf(home, dir)
}

// thisSetup is sshSetup for the user's home: its Alias, OpenAlias and
// RootAlias are this setup's ssh aliases of a machine (NAME.vmchamp in
// the default setup, NAME.ID.vmchamp in another).
func thisSetup() runcfg.Setup {
	home, _ := os.UserHomeDir() // an error: "", as load has it then
	return sshSetup(home)
}

// mkSSHSetup makes this setup's entries dir.
func mkSSHSetup(home string) error {
	dir, _ := project.ConfigDir()
	return runcfg.SetupOf(home, dir).MkDir(dir)
}

func sshConfigPath(home, name string) string {
	if name == project.LoginName {
		return loginSSHFile("ssh.conf")
	}
	return filepath.Join(sshSetup(home).Dir, name+".conf")
}

// loginSSHFile is the login machine's ssh entry or known hosts: in its own
// dir, which no Include reads, so the user has no ssh entry for it; only
// vmchamp's own ssh (-F) reaches it.
func loginSSHFile(name string) string {
	path, err := project.LoginFile(name)
	if err != nil {
		return filepath.Join(os.DevNull, name) // no data dir: start fails before
	}
	return path
}

// knownHostsPath holds the machine's host key, the only one ssh accepts
// (runcfg.SSHConfig). It sits beside the entry; the Include matches *.conf
// only.
func knownHostsPath(home, name string) string {
	if name == project.LoginName {
		return loginSSHFile("known_hosts")
	}
	return filepath.Join(sshSetup(home).Dir, name+".known_hosts")
}

// writeSSHConfig writes this setup's <name>.conf (sshSetup). Of the
// user's own ~/.ssh/config, start touches only the Include line
// (ensureInclude).
func writeSSHConfig(p *project.Project, home string, m *engine.Machine, key string, agent agentFwd) (string, error) {
	if err := mkSSHSetup(home); err != nil {
		return "", err
	}
	h, err := withRootKey(sshHost(p, m, key, agent))
	if err != nil {
		return "", err
	}
	// Written at each start: a recreated machine brings its new key without
	// a prompt.
	h.HostKeyAlias, h.KnownHostsFile = m.Name, knownHostsPath(home, p.Name)
	h.Setup = sshSetup(home).ID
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
	if err := mkSSHSetup(home); err != nil {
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

// execSSH replaces vmchamp with ssh into the machine, in /work (a scratch
// machine stays in the home): a shell, or the command run (start --
// COMMAND). -F uses only vmchamp's entry, so it works without the Include
// in ~/.ssh/config.
func execSSH(conf, alias string, scratch bool, run []string) error {
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		return err
	}
	argv, env := sshArgs(conf, alias, sshTTY(run, runTTY), sessionCommand(scratch, run), ui.Theme(), os.Environ())
	return syscall.Exec(ssh, argv, env)
}

// sshArgs passes theme to the machine's shell via SendEnv for the prompt's
// colors, and remembers it in the machine in the same ssh (no extra round
// trip) for later plain ssh sessions and vmchamp-info.
// tty is ssh's terminal option (sshTTY).
func sshArgs(conf, alias, tty, command, theme string, env []string) ([]string, []string) {
	argv := []string{"ssh", "-F", conf, tty}
	if theme != "" {
		env = append(slices.DeleteFunc(slices.Clone(env), func(e string) bool { return strings.HasPrefix(e, ui.ThemeEnv+"=") }),
			ui.ThemeEnv+"="+theme)
		argv = append(argv, "-o", "SendEnv="+ui.ThemeEnv)
		command = plan.RememberTheme(theme) + command
	}
	return append(argv, alias, command), env
}

// ensureInclude adds vmchamp's Include to ~/.ssh/config so `ssh
// <name>.vmchamp` (another setup's: <name>.<id>.vmchamp) works outside
// vmchamp; it only speaks up if it cannot.
func ensureInclude(t *ui.Task, p *project.Project, home string) {
	s := sshSetup(home)
	if _, err := runcfg.EnsureInclude(home, s.Include); err != nil {
		t.Warn("ssh %s works only through vmchamp: ~/.ssh/config has no vmchamp line (%v); add %s as its first line", s.Alias(p.Name), err, ui.Cyan(s.Include))
	}
}

// openReach tells why an editor vmchamp-open starts must not go to
// s.OpenAlias(name) (through ~/.ssh/config, editors take no -F): setup
// s's Include is not where ssh reads it for every host, or the alias
// reaches another setup's machine of the same name (two setups with the
// same ID, runcfg.ReachedBy: the editor would open a session there, not
// in the machine that asked).
func openReach(home string, s runcfg.Setup, name string) error {
	state, err := runcfg.CheckInclude(home, s.Include)
	if err != nil {
		return fmt.Errorf("~/.ssh/config: %v", err)
	}
	if state == runcfg.IncludeMissing || state == runcfg.IncludeLate {
		return fmt.Errorf("~/.ssh/config does not include the entry of this machine (%s): vmchamp self repair on the host puts it right", state)
	}
	if r := runcfg.ReachedBy(home, s, name); r.Other {
		return fmt.Errorf("%s reaches the machine %[3]s of another setup (%[2]s), not this one: editors cannot open files here (rename one of the two machines)", s.OpenAlias(name), tildeHome(r.ConfigDir, home), name)
	}
	return nil
}
