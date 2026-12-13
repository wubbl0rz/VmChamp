package main

// vmchamp internal ssh-stdio: every machine's ssh ProxyCommand (sshHost).
// Hidden; start writes it into the ssh config entry.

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

// sshStdio connects stdin/stdout to the machine's sshd (engine.DialSSH).
// --engine is the engine start used, so an editor with another DOCKER_HOST
// still reaches it.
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
		// A container: its netd's forward, else the engine.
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

// dialable: a paused machine counts too, since netd's forward accepts and
// the machine answers once resumed.
func dialable(m *engine.Machine) bool {
	return m.Running() || (m.State == "paused" && m.SSHPort() != 0)
}

// unreachable explains why vm cannot be reached (m nil: no machine; err nil:
// not dialed). Gone or stopped machines get one line with what to run,
// joined by " · " not ": " (ui.Error would split it), as editors show it in
// popups. Else it returns err.
func unreachable(vm string, m *engine.Machine, err error) error {
	name := project.NameOf(vm)
	switch {
	case m == nil || errors.Is(err, engine.ErrNoContainer):
		return fmt.Errorf("%s has no machine · vmchamp start -m %s", name, name)
	case !dialable(m) || errors.Is(err, engine.ErrNotRunning):
		return fmt.Errorf("%s is not running · vmchamp start -m %s", name, name)
	}
	return err
}

// pipeSSH copies both ways until c ends (session over) or in does (ssh gone),
// then closes c.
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

// dirsEnv is the VAR=value environment ssh-stdio needs to find the machines
// from an editor's or shell's environment: VMCHAMP_DIR if set, else the
// XDG_*_HOME dirs that differ from their default; and XDG_RUNTIME_DIR when
// it is not logind's dir of the user (VMCHAMP_DIR does not move it): a vm
// machine's pidfiles and sockets are in it, and without it ssh from
// another environment says the running machine is not running.
func dirsEnv() []string {
	var run []string
	if x := engine.RuntimeDirEnv(); x != "" {
		run = []string{"XDG_RUNTIME_DIR=" + x}
	}
	if root, err := project.Root(); err == nil && root != "" {
		return append([]string{project.DirEnv + "=" + root}, run...)
	}
	home, _ := os.UserHomeDir()
	var env []string
	cache, _ := filepath.Rel(home, filepath.Dir(project.DefaultCacheDir(home))) // ~/Library/Caches on macOS
	for _, d := range [][2]string{{"XDG_CONFIG_HOME", ".config"}, {"XDG_CACHE_HOME", cache}, {"XDG_DATA_HOME", ".local/share"}} {
		v := os.Getenv(d[0])
		if !filepath.IsAbs(v) || home != "" && filepath.Clean(v) == filepath.Join(home, d[1]) {
			continue // unset, relative (not used) or the default
		}
		env = append(env, d[0]+"="+v)
	}
	return append(env, run...)
}

// sshStdioCommand is m's ProxyCommand; containers pin this run's engine
// (engine.RememberEngine). vm machines need none.
func sshStdioCommand(m *engine.Machine) string {
	exe, err := os.Executable()
	if err != nil {
		exe = "vmchamp"
	}
	argv := []string{exe, "internal", "ssh-stdio"}
	if env := dirsEnv(); len(env) > 0 {
		argv = append(append([]string{"env"}, env...), argv...)
	}
	if !m.Caps().HostEngine {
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
