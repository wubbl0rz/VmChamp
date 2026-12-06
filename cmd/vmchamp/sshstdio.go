package main

// vmchamp internal ssh-stdio: the ssh ProxyCommand of every machine (sshHost),
// over its route: the port, vsock or sshd in the container. Hidden:
// not in docs, written into the ssh config entry by start.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// sshStdio is `vmchamp internal ssh-stdio [--engine host] <vm>`:
// it connects stdin and stdout to the sshd of the machine called vm
// (engine.DialSSH) until either side ends. --engine is the engine start
// used, so an editor with another DOCKER_HOST still reaches it.
func sshStdio(ctx context.Context, args []string) error {
	fl := newFlags("internal ssh-stdio")
	host := fl.String("engine", "", "the engine's endpoint (unix://…, tcp://…)")
	parseFlags(fl, args)
	if fl.NArg() != 1 {
		commandError(fl.Name(), "want one machine name")
	}
	if *host != "" {
		engine.UseEndpoint(engine.Endpoint{Host: *host, Source: "--engine"})
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	vm := fl.Arg(0)
	m, err := engine.VMBackend{}.VM(ctx, io.Discard, vm)
	if err == nil && m == nil {
		// A container: its netd's forward, else the engine's look.
		var c io.ReadWriteCloser
		c, m, err = engine.ContainerSSH(ctx, vm)
		if c != nil {
			return pipeSSH(ctx, c, os.Stdin, os.Stdout)
		}
	}
	if err != nil {
		return err
	}
	if m == nil || !dialable(m) {
		return unreachable(vm, m, nil)
	}
	c, err := engine.DialSSH(ctx, m)
	if err != nil {
		return unreachable(vm, m, err)
	}
	return pipeSSH(ctx, c, os.Stdin, os.Stdout)
}

// dialable: ssh-stdio dials m. A running machine; a paused one too on
// its port (netd's forward takes the connection, the machine answers
// once it goes on, as ssh to the port did before the ProxyCommand).
func dialable(m *engine.Machine) bool {
	return m.Running() || (m.State == "paused" && m.SSHPort() != 0)
}

// unreachable is why ssh-stdio cannot reach the machine vm: m is it (nil:
// there is none), err what DialSSH said (nil: it did not dial). A machine
// that is gone or stopped, also in between, says so with what to run, in
// the project's name, on one line (" · ", not ": ", which ui.Error would
// split git-style): editors show it in their popups. Else it is err.
func unreachable(vm string, m *engine.Machine, err error) error {
	name := project.NameOf(vm)
	switch {
	case m == nil || errors.Is(err, engine.ErrNoContainer):
		return fmt.Errorf("%s has no machine · vmchamp start %s", name, name)
	case !dialable(m) || errors.Is(err, engine.ErrNotRunning):
		return fmt.Errorf("%s is not running · vmchamp start %s", name, name)
	}
	return err
}

// pipeSSH copies in to c and c to out until c ends (sshd exited, the
// session is over) or in does (ssh is gone). It closes c.
func pipeSSH(ctx context.Context, c io.ReadWriteCloser, in io.Reader, out io.Writer) error {
	defer c.Close()
	done := make(chan error, 2)
	go func() {
		_, err := io.Copy(out, c)
		done <- err
	}()
	go func() {
		_, err := io.Copy(c, in)
		done <- err
	}()
	select {
	case err := <-done:
		if errors.Is(err, io.ErrClosedPipe) {
			err = nil
		}
		return err
	case <-ctx.Done():
		return nil
	}
}

// dirsEnv is what ssh-stdio needs of this run's environment to find
// its machines where ssh runs it (the editor's or a shell's environment,
// which need not have it), as VAR=value: VMCHAMP_DIR if set, else each
// of XDG_CONFIG_HOME, XDG_CACHE_HOME and XDG_DATA_HOME set to other
// than its default.
func dirsEnv() []string {
	if root, err := project.Root(); err == nil && root != "" {
		return []string{project.DirEnv + "=" + root}
	}
	home, _ := os.UserHomeDir()
	var env []string
	for _, d := range [][2]string{{"XDG_CONFIG_HOME", ".config"}, {"XDG_CACHE_HOME", ".cache"}, {"XDG_DATA_HOME", ".local/share"}} {
		v := os.Getenv(d[0])
		if !filepath.IsAbs(v) || home != "" && filepath.Clean(v) == filepath.Join(home, d[1]) {
			continue // unset, relative (not used) or the default
		}
		env = append(env, d[0]+"="+v)
	}
	return env
}

// sshStdioCommand is the ProxyCommand of m: this vmchamp's ssh-stdio,
// for a container with the engine this run uses (kept for ssh-stdio:
// engine.RememberEngine); a vm machine needs none (its port or vsock).
func sshStdioCommand(m *engine.Machine) string {
	exe, err := os.Executable()
	if err != nil {
		exe = "vmchamp"
	}
	argv := []string{exe, "internal", "ssh-stdio"}
	if env := dirsEnv(); len(env) > 0 {
		argv = append(append([]string{"env"}, env...), argv...)
	}
	if m.Backend != engine.BackendDocker {
		return runcfg.ProxyCommand(append(argv, m.Name)...)
	}
	engine.RememberEngine(m) // for ssh-stdio's fast path
	ep, err := engine.HostEndpoint()
	if m.Engine.Host != "" {
		ep, err = m.Engine, nil // the engine it was found on
	}
	if err == nil {
		argv = append(argv, "--engine", ep.Host)
	}
	return runcfg.ProxyCommand(append(argv, m.Name)...)
}
