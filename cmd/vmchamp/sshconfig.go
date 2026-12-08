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
// machine, for ssh or an editor outside vmchamp.
func sshConfig(ctx context.Context, p *project.Project, home string) error {
	// What the backend says goes to stderr: stdout is the entry.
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
	// Where the root key is, made or not: status writes no file. A
	// machine started by this vmchamp has it.
	h := sshHost(p, m, key, agent)
	if dir, err := project.KeysDir(); err == nil {
		h.RootIdentityFile = runcfg.RootKeyFile(dir)
	}
	// The known_hosts start writes (writeSSHConfig), written here too:
	// the entry printed works without a start under this home (the
	// machine's public key only).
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

// sshHost is the ssh config entry of p's machine m: vmchamp internal ssh-stdio
// as the ProxyCommand, for every route (engine.DialSSH: the port on
// 127.0.0.1, vsock, sshd in an isolated container), so that ssh to a
// machine that is not running says so, with what to run, the same
// everywhere. Port is the port, if any, for what shows it.
func sshHost(p *project.Project, m *engine.Machine, key string, agent bool) runcfg.SSHHost {
	h := runcfg.SSHHost{Name: p.Name, User: userOf(p, m), Port: m.SSHPort(), IdentityFile: key, ForwardAgent: agent}
	if m.HasSSH() {
		h.ProxyCommand = sshStdioCommand(m)
	}
	return h
}

// sshConfigPath is the ssh config entry of project name.
func sshConfigPath(home, name string) string {
	return filepath.Join(runcfg.SSHDir(home), name+".conf")
}

// knownHostsPath is the known_hosts of project name's machine, beside its
// entry (which names it): the host key vmchamp made for the machine, the
// only one ssh takes (runcfg.SSHConfig). The include matches *.conf only.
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
	// The machine's pinned host key, written at each start: a machine
	// made anew brings its new key, no prompt.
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

// writeChanged writes b to path (0600) unless the file already holds
// exactly b with that mode: status --ssh-config writes nothing then.
func writeChanged(path string, b []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		if fi, err := os.Stat(path); err == nil && fi.Mode().Perm() == 0o600 {
			return nil
		}
	}
	return fsutil.WriteFile(path, b, 0o600)
}

// writeKnownHosts writes h's known_hosts (0600): the machine m's pinned
// host key under h's alias.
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

// rootKey is the root key pair (runcfg.EnsureRootKey), made on first use.
func rootKey() (string, string, error) {
	dir, err := project.KeysDir()
	if err != nil {
		return "", "", err
	}
	return runcfg.EnsureRootKey(dir)
}

// withRootKey is h with the root key, for its root.NAME.vmchamp alias.
func withRootKey(h runcfg.SSHHost) (runcfg.SSHHost, error) {
	priv, _, err := rootKey()
	h.RootIdentityFile = priv
	return h, err
}

// execSSH replaces vmchamp with ssh into the VM, in /work; a scratch
// machine has none (its image's /work is empty, not kept): in the home,
// as its script runs. -F uses only vmchamp's entry, so it works without
// the Include in ~/.ssh/config.
func execSSH(conf, alias string, scratch bool) error {
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		return err
	}
	cd := "cd " + plan.WorkDir + " 2>/dev/null; "
	if scratch {
		cd = ""
	}
	argv, env := sshArgs(conf, alias, cd+`exec "$SHELL" -l`, ui.Theme(), os.Environ())
	return syscall.Exec(ssh, argv, env)
}

// sshArgs are execSSH's ssh command line and environment (env, the
// host's): with theme (ui.Theme; "": not known) the machine's shell
// gets it as ui.ThemeEnv (SendEnv; the machine's sshd accepts it), for
// the prompt's colors, and the session first remembers it in the
// machine (plan.RememberTheme, in the same ssh: no round trip of its
// own) for a later plain ssh NAME.vmchamp and vmchamp-info.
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

// ensureInclude puts vmchamp's Include into ~/.ssh/config, quietly, so
// that `ssh <name>.vmchamp` (and editors) work outside vmchamp; only if it
// cannot, it says how to.
func ensureInclude(t *ui.Task, p *project.Project, home string) {
	if _, err := runcfg.EnsureInclude(home); err != nil {
		t.Warn("%v: for ssh %s outside vmchamp, add as first line of ~/.ssh/config: %s", err, runcfg.Alias(p.Name), ui.Cyan(runcfg.IncludeLine))
	}
}
