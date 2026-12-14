package main

// vmchamp auth's ssh part: auth = ssh forwards the host's ssh agent into
// the machine (ForwardAgent in the ssh entry start writes). No login
// machine, no login of vmchamp's: the host's agent is the login. The
// status counts the agent's keys (ssh-add -l), never shows them.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// sshNoLogin is what vmchamp auth ssh … says: ssh has no login of its own.
const sshNoLogin = "ssh has no login machine and no login: auth = ssh forwards your ssh agent; vmchamp auth add ssh"

// sshAgentFix starts an agent on the host and gives it the user's keys.
const sshAgentFix = `eval "$(ssh-agent)" && ssh-add`

// sshAgentSock is the host's ssh agent socket (SSH_AUTH_SOCK), or why
// there is none.
func sshAgentSock() (sock, why string) {
	sock = os.Getenv("SSH_AUTH_SOCK")
	if sock == "" {
		return "", "SSH_AUTH_SOCK is not set"
	}
	fi, err := os.Stat(sock)
	if err != nil || fi.Mode().Type() != os.ModeSocket {
		return "", "SSH_AUTH_SOCK is no socket"
	}
	return sock, ""
}

// sshAgentWarning is the warning for a machine with auth = ssh while the
// host has no ssh agent: setup's logins row, auth add ssh.
func sshAgentWarning() string {
	if _, why := sshAgentSock(); why != "" {
		return "ssh: no ssh agent on the host (SSH_AUTH_SOCK)"
	}
	return ""
}

// sshAgentKeys counts the keys of the host's agent (ssh-add -l). Only the
// count leaves here: the listing holds the keys' fingerprints.
var sshAgentKeys = func(ctx context.Context) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out := engine.HeadBuffer{Max: 64 << 10}
	c := exec.CommandContext(ctx, "ssh-add", "-l")
	c.Stdout, c.Stderr = &out, io.Discard
	err := c.Run()
	if xe, ok := errors.AsType[*exec.ExitError](err); ok && xe.ExitCode() == 1 {
		return 0, nil // the agent has no keys
	}
	if err != nil {
		return 0, err
	}
	return strings.Count(strings.TrimSpace(out.String()), "\n") + 1, nil
}

// sshStatus is vmchamp auth's ssh part: a header with the host's agent,
// then the machines with auth = ssh and whether their ssh entry forwards
// it yet; its problems go to r.
func sshStatus(ctx context.Context, w io.Writer, r *authReport, home string) error {
	state := ui.Green("agent ready")
	if _, why := sshAgentSock(); why != "" {
		state = ui.Yellow("no agent")
		r.add(ui.KindWarning, "no ssh agent on the host · "+why, sshAgentFix)
	} else if n, err := sshAgentKeys(ctx); err != nil {
		state = ui.Yellow("agent does not answer")
		r.add(ui.KindWarning, "the host's ssh agent does not answer · ssh-add -l: "+err.Error(), "")
	} else if n == 0 {
		state += ui.Aside("no keys")
		r.add(ui.KindHint, "the host's ssh agent has no keys", "ssh-add")
	} else {
		state += ui.Aside(fmt.Sprintf("%d %s", n, plural(n, "key")))
	}
	fmt.Fprintf(w, "%s  %s\n", ui.Bold("ssh"), state)
	ams, err, cerr := authMachines(ctx, "ssh")
	if err != nil {
		return err
	}
	if cerr != nil {
		r.add(ui.KindWarning, "containers not listed: "+cerr.Error(), "")
	}
	if len(ams) == 0 {
		r.add(ui.KindHint, "no machine has auth = ssh yet", "vmchamp auth add -m NAME ssh")
		return nil
	}
	ui.Section(w, "machines")
	var rows [][]string
	for _, a := range ams {
		rows = append(rows, []string{a.name, stateCell(a.state), sshEntryText(home, a.name, a.state == "running")})
	}
	ui.Table(w, []string{"name", "state", "agent"}, rows)
	return nil
}

// sshEntryText says whether machine name's ssh entry forwards the agent
// already, or only from its next start (running: to look at).
func sshEntryText(home, name string, running bool) string {
	b, err := os.ReadFile(sshConfigPath(home, name))
	switch {
	case err == nil && bytes.Contains(b, []byte("\n  ForwardAgent yes\n")):
		return ui.Green("forwarded")
	case running:
		return ui.Yellow("at its next start")
	}
	return ui.Dim("at its next start")
}

// sshAddHints are the hints after auth add ssh: the warning without an
// agent on the host.
func sshAddHints(w io.Writer, s *settings.Settings) {
	if s.AuthSSH() {
		if warn := sshAgentWarning(); warn != "" {
			ui.Warn(w, "%s", warn)
		}
	}
}
