package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The ProxyCommand carries VMCHAMP_DIR, else the XDG dirs not at their
// default, quoted for the shell ssh runs it with.
func TestSSHStdioDirs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VMCHAMP_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "/x/my config")
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache")) // the default
	t.Setenv("XDG_DATA_HOME", "rel/data")                     // relative: not used
	exe, _ := os.Executable()
	m := &engine.Machine{Name: "vmchamp-app", Backend: engine.BackendVM}
	want := runcfg.ProxyCommand("env", "XDG_CONFIG_HOME=/x/my config", exe, "internal", "ssh-stdio", "vmchamp-app")
	if got := sshStdioCommand(m); got != want {
		t.Errorf("XDG: %s\nwant %s", got, want)
	}
	if got := sshStdioCommand(m); !strings.HasPrefix(got, "env 'XDG_CONFIG_HOME=/x/my config' ") {
		t.Errorf("not quoted: %s", got)
	}
	t.Setenv("XDG_DATA_HOME", "/d$x")
	want = runcfg.ProxyCommand("env", "XDG_CONFIG_HOME=/x/my config", "XDG_DATA_HOME=/d$x", exe, "internal", "ssh-stdio", "vmchamp-app")
	if got := sshStdioCommand(m); got != want {
		t.Errorf("XDG data: %s\nwant %s", got, want)
	}
	// VMCHAMP_DIR wins: the XDG dirs do not matter then.
	t.Setenv("VMCHAMP_DIR", "/v d")
	want = runcfg.ProxyCommand("env", "VMCHAMP_DIR=/v d", exe, "internal", "ssh-stdio", "vmchamp-app")
	if got := sshStdioCommand(m); got != want {
		t.Errorf("VMCHAMP_DIR: %s\nwant %s", got, want)
	}
	// None set: none carried.
	for _, k := range []string{"VMCHAMP_DIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		t.Setenv(k, "")
	}
	if got, want := sshStdioCommand(m), runcfg.ProxyCommand(exe, "internal", "ssh-stdio", "vmchamp-app"); got != want {
		t.Errorf("none: %s\nwant %s", got, want)
	}
}

func TestSSHHost(t *testing.T) {
	// The XDG dirs at their defaults, of a home of its own: none carried.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VMCHAMP_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local/share"))
	t.Setenv("VMCHAMP_ENGINE", "")
	t.Setenv("DOCKER_HOST", "unix:///run/my engine.sock")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	p := &project.Project{Name: "app", User: "dev"}
	port := []engine.PortMapping{{Guest: 22, Host: 47022}}
	filtered := map[string]string{engine.SettingLabel("network"): engine.NetFiltered}
	closed := map[string]string{engine.SettingLabel("network"): engine.NetClosed}

	exe, _ := os.Executable()
	want := runcfg.ProxyCommand(exe, "internal", "ssh-stdio", "--engine", "unix:///run/my engine.sock", "vmchamp-app")
	// Every route goes through ssh-stdio, a port too: it says when the
	// machine is not running.
	h := sshHost(p, &engine.Machine{Name: "vmchamp-app", Backend: engine.BackendContainer, PortMappings: port}, "/k", true)
	if h.Port != 47022 || h.ProxyCommand != want || !h.ForwardAgent || h.IdentityFile != "/k" {
		t.Errorf("with a port: %+v", h)
	}
	h = sshHost(p, &engine.Machine{Name: "vmchamp-app", Backend: engine.BackendVM, PortMappings: port, Labels: filtered}, "/k", false)
	if h.Port != 47022 || h.ProxyCommand != runcfg.ProxyCommand(exe, "internal", "ssh-stdio", "vmchamp-app") {
		t.Errorf("port, filtered: %+v", h)
	}
	if c := runcfg.SSHConfig(h); strings.Contains(c, "HostName") || strings.Contains(c, "Port ") {
		t.Errorf("entry with a port:\n%s", c)
	}
	// No route at all: no ProxyCommand.
	if h := sshHost(p, &engine.Machine{Name: "vmchamp-app", Backend: engine.BackendContainer}, "/k", false); h.ProxyCommand != "" {
		t.Errorf("no route: %+v", h)
	}

	h = sshHost(p, &engine.Machine{Name: "vmchamp-app", Backend: engine.BackendContainer, Labels: closed}, "/k", false)
	if h.Port != 0 || h.ProxyCommand != want {
		t.Errorf("closed: %+v\nwant ProxyCommand %s", h, want)
	}
	if !strings.Contains(h.ProxyCommand, "'unix:///run/my engine.sock'") {
		t.Errorf("engine not quoted: %s", h.ProxyCommand)
	}
	c := runcfg.SSHConfig(h)
	if strings.Contains(c, "HostName") || strings.Contains(c, "Port ") || !strings.Contains(c, "ProxyCommand ") {
		t.Errorf("entry:\n%s", c)
	}
	// vm without a port (closed): over vsock, no engine.
	vm := &engine.Machine{Name: "vmchamp-app", Backend: engine.BackendVM, Vsock: true, Labels: closed}
	if h := sshHost(p, vm, "/k", false); h.Port != 0 || h.ProxyCommand != runcfg.ProxyCommand(exe, "internal", "ssh-stdio", "vmchamp-app") {
		t.Errorf("vm closed: %+v", h)
	}
	// vm in internet or all: netd's port.
	vm = &engine.Machine{Name: "vmchamp-app", Backend: engine.BackendVM, PortMappings: port}
	if h := sshHost(p, vm, "/k", false); h.Port != 47022 || h.ProxyCommand != runcfg.ProxyCommand(exe, "internal", "ssh-stdio", "vmchamp-app") {
		t.Errorf("vm internet: %+v", h)
	}
}

// rwc is an sshd: what it reads goes to in, it says out and then ends.
type rwc struct {
	io.Reader
	in     bytes.Buffer
	closed bool
}

func (c *rwc) Write(p []byte) (int, error) { return c.in.Write(p) }
func (c *rwc) Close() error                { c.closed = true; return nil }

func TestPipeSSH(t *testing.T) {
	c := &rwc{Reader: strings.NewReader("SSH-2.0-x\r\nbye")}
	var out bytes.Buffer
	// stdin stays open (ssh still there): sshd ending ends it.
	in, inW := io.Pipe()
	defer inW.Close()
	if err := pipeSSH(context.Background(), c, in, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "SSH-2.0-x\r\nbye" || !c.closed {
		t.Errorf("out %q, closed %v", out.String(), c.closed)
	}
}

func TestUnreachable(t *testing.T) {
	up := &engine.Machine{Name: "vmchamp-edock", State: "running", Backend: engine.BackendContainer}
	down := &engine.Machine{Name: "vmchamp-edock", State: "stopped", Backend: engine.BackendContainer}
	// Paused: dialed on a port (it answers once it goes on), else not.
	pausedClosed := &engine.Machine{Name: "vmchamp-edock", State: "paused", Backend: engine.BackendVM, Vsock: true}
	pausedPort := &engine.Machine{Name: "vmchamp-edock", State: "paused", Backend: engine.BackendVM, PortMappings: []engine.PortMapping{{Guest: 22, Host: 47022}}}
	if !dialable(up) || dialable(down) || dialable(pausedClosed) || !dialable(pausedPort) {
		t.Error("dialable wrong")
	}
	exec409 := fmt.Errorf("sshd in vmchamp-edock: %w", engine.ErrNotRunning)
	exec404 := fmt.Errorf("sshd in vmchamp-edock: %w", engine.ErrNoContainer)
	other := errors.New("sshd in vmchamp-edock: exit 255")
	for _, c := range []struct {
		m    *engine.Machine
		err  error
		want string
	}{
		{nil, nil, "edock has no machine · vmchamp start edock"},
		{down, nil, "edock is not running · vmchamp start edock"},
		{pausedClosed, nil, "edock is not running · vmchamp start edock"},
		// Stopped or removed between the lookup and the exec.
		{up, exec409, "edock is not running · vmchamp start edock"},
		{up, exec404, "edock has no machine · vmchamp start edock"},
		{up, other, other.Error()},
	} {
		if got := unreachable("vmchamp-edock", c.m, c.err); got == nil || got.Error() != c.want {
			t.Errorf("%v, %v: got %v, want %s", c.m, c.err, got, c.want)
		}
	}
}

// The entry start writes has root.NAME.vmchamp with the root key from
// project.KeysDir and the same route as NAME.vmchamp: ssh-stdio gets the
// machine's name itself (not the alias), so root.NAME.vmchamp reaches the
// same machine, closed or not.
func TestWriteSSHConfigRoot(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("no ssh-keygen")
	}
	t.Setenv("VMCHAMP_ENGINE", "")
	t.Setenv("DOCKER_HOST", "unix:///run/docker.sock")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	home := t.TempDir()
	p := &project.Project{Name: "app", User: "dev"}
	const hostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	closed := map[string]string{engine.SettingLabel("network"): engine.NetClosed, engine.HostKeyLabel: hostKey}
	for _, m := range []*engine.Machine{
		{Name: "vmchamp-app", Backend: engine.BackendContainer, Labels: closed},
		{Name: "vmchamp-app", Backend: engine.BackendVM, Vsock: true, Labels: closed},
		{Name: "vmchamp-app", Backend: engine.BackendVM, PortMappings: []engine.PortMapping{{Guest: 22, Host: 47022}}, Labels: map[string]string{engine.HostKeyLabel: hostKey}},
	} {
		path, err := writeSSHConfig(p, home, m, "/k", true)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(path)
		c := string(b)
		// The pinned host key (VM-F3), in every block.
		known := knownHostsPath(home, "app")
		if kb, err := os.ReadFile(known); err != nil || string(kb) != "vmchamp-app "+hostKey+"\n" {
			t.Errorf("known_hosts %q, %v", kb, err)
		}
		if fi, err := os.Stat(known); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("known_hosts mode %v", fi)
		}
		if n := strings.Count(c, "  HostKeyAlias vmchamp-app\n  StrictHostKeyChecking yes\n  UserKnownHostsFile \""+known+"\"\n"); n != 3 {
			t.Errorf("%d blocks pin the host key:\n%s", n, c)
		}
		blocks := strings.Split(c, "\nHost ")
		if len(blocks) != 4 || !strings.HasPrefix(blocks[3], "root.app.vmchamp\n") {
			t.Fatalf("want app.vmchamp, open.app.vmchamp, root.app.vmchamp:\n%s", c)
		}
		key := filepath.Join(data, "vmchamp", "keys", "root_ed25519")
		if !strings.Contains(blocks[3], "  IdentityFile \""+key+"\"\n") || !strings.Contains(blocks[3], "  User root\n") || !strings.Contains(blocks[3], "  ForwardAgent no\n") {
			t.Errorf("root.app.vmchamp:\n%s", c)
		}
		if _, err := os.Stat(key); err != nil {
			t.Errorf("no root key: %v", err)
		}
		route := func(b string) string {
			var r []string
			for _, l := range strings.Split(b, "\n") {
				if strings.HasPrefix(l, "  ProxyCommand ") || strings.HasPrefix(l, "  Port ") || strings.HasPrefix(l, "  HostName ") {
					r = append(r, l)
				}
			}
			return strings.Join(r, "\n")
		}
		if route(blocks[3]) != route(blocks[1]) || route(blocks[1]) == "" {
			t.Errorf("root.app.vmchamp's route differs:\n%s", c)
		}
		if m.SSHPort() == 0 && !strings.HasSuffix(route(blocks[3]), " vmchamp-app") {
			t.Errorf("ssh-stdio must get the machine's name:\n%s", c)
		}
	}
	// A machine without a pinned key (an older vmchamp's): no entry.
	if _, err := writeSSHConfig(p, home, &engine.Machine{Name: "vmchamp-app", Backend: engine.BackendContainer}, "/k", true); err == nil || !strings.Contains(err.Error(), "no pinned ssh host key") {
		t.Errorf("no host key: %v", err)
	}
}

// ssh-stdio's errors stay one line when printed (editors show them in a
// popup): ui.Error does not split them into the error and its fix.
func TestUnreachableOneLine(t *testing.T) {
	var b strings.Builder
	ui.Error(&b, unreachable("vmchamp-edock", nil, nil))
	if got := strings.TrimSpace(b.String()); strings.Contains(got, "\n") || !strings.HasSuffix(got, "edock has no machine · vmchamp start edock") {
		t.Errorf("printed: %q", b.String())
	}
}
