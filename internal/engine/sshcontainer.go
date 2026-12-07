package engine

// How ssh-stdio finds a container machine's sshd fast. The engine's view
// of a machine (DockerBackend.VM: list, inspect, EngineID's info and
// version) costs ~70 ms a connection; the ssh forward of the machine's
// netd is on the host, in its runtime dir. So ContainerSSH first dials
// that (no engine call), and asks the engine only if it cannot, with one
// inspect.
//
// Its runtime dir is named by the EngineID (containerRunName), which
// takes two engine calls: the host keeps it, by endpoint, in the
// runtime base dir (engineIDFile), written by start (RememberEngine) and
// by ssh-stdio's engine path.
//
// A port file alone could be stale (an old netd's port, now another's):
// the connection counts only if, once made, the netd of the runtime dir
// is alive and serves the container of that name on this endpoint with
// its ssh forward on that port. netd holds its forward's port for as
// long as it lives, and ends when its container stops or goes; so
// the port is this machine's. One that stopped a moment ago may still
// have its netd: its connection closes before sshd's banner, and the
// engine's look says why.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	docker "github.com/fsouza/go-dockerclient"
)

// ContainerSSH is how ssh-stdio reaches the container name on the host's
// engine: c, a connection to its sshd that has sent its first byte, over
// its netd's forward; else m, the machine as the engine has it (nil:
// there is none), for DialSSH or to tell why not.
func ContainerSSH(ctx context.Context, name string) (c io.ReadWriteCloser, m *Machine, err error) {
	ep, err := endpointFor(ctx)
	if err != nil {
		return nil, nil, err
	}
	if eng := cachedEngineID(ep); eng != "" {
		if c := dialNetdForward(ctx, ep, eng, name); c != nil {
			return c, nil, nil
		}
	}
	cli, err := dockerClient(ctx)
	if errors.Is(err, ErrNoEngine) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	m, err = sshMachine(ctx, cli, ep, name)
	return nil, m, err
}

// sshMachine is the container name as one inspect has it, nil if there
// is none (or not vmchamp's); one on netd with its forward's port
// (netdPorts), by the EngineID the host keeps for ep, or asks for if
// there is none or the kept one finds no route to a running machine.
func sshMachine(ctx context.Context, cli *docker.Client, ep Endpoint, name string) (*Machine, error) {
	c, err := cli.InspectContainerWithOptions(docker.InspectContainerOptions{ID: name, Context: ctx})
	var gone *docker.NoSuchContainer
	if errors.As(err, &gone) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	m, ok := inspectedMachine(c, name)
	if !ok {
		return nil, nil
	}
	eng := cachedEngineID(ep)
	if eng != "" {
		if km := onEngine(m, eng); !km.Running() || routeOf(&km) != sshNone {
			return &km, nil
		}
	}
	fresh, err := EngineID(cli)
	if err != nil {
		return nil, err
	}
	if fresh != eng {
		rememberEngineID(ep, fresh)
	}
	m = onEngine(m, fresh)
	return &m, nil
}

// onEngine is m, a container on netd's network, on the engine eng: its
// network mode as Resize set it, and its netd's port.
func onEngine(m Machine, eng string) Machine {
	m.Labels = containerNetwork(eng, m.Name, m.Labels)
	m.NetdDown = false
	netdPorts(&m, eng)
	return m
}

// inspectedMachine is the Machine of the inspected container c, ok if it
// is vmchamp's machine name (inspect also takes an ID's prefix).
func inspectedMachine(c *docker.Container, name string) (m Machine, ok bool) {
	if c == nil || c.Config == nil || c.Config.Labels[DockerLabel] != "true" || strings.TrimPrefix(c.Name, "/") != name {
		return m, false
	}
	m = Machine{Name: name, Image: c.Config.Image, Labels: c.Config.Labels, Backend: BackendContainer, State: containerState(c.State.Status)}
	if c.State.Status == "" && c.State.Running {
		m.State = "running"
	}
	return m, true
}

// dialNetdForward connects to the ssh forward of the netd of the
// container name on eng, reached at ep, nil if it cannot: no netd, no
// port, refused, or closed before sshd's first byte (as when the machine
// stopped and its netd did not end yet; a paused one answers once it
// goes on).
func dialNetdForward(ctx context.Context, ep Endpoint, eng, name string) io.ReadWriteCloser {
	run, err := containerRunDirRead(eng, name)
	if err != nil {
		return nil
	}
	port := readPort(filepath.Join(run, ctrSSHPort))
	if port == 0 {
		return nil
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil
	}
	// Checked once connected: then a live netd still holds the port.
	pid, ok := helperPid(filepath.Join(run, ctrNetdPid))
	if !ok || !netdForwards(pid, ep, name, port) {
		conn.Close()
		return nil
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	br := bufio.NewReader(conn)
	_, err = br.Peek(1)
	stop()
	if err != nil {
		conn.Close()
		return nil
	}
	return &peekedConn{Conn: conn, r: br}
}

// netdForwards tells whether the netd pid serves the container name on
// the engine at ep with its ssh forward on port (containerNetdArgs).
func netdForwards(pid int, ep Endpoint, name string, port int) bool {
	b, err := procCmdline(pid)
	if err != nil {
		return false
	}
	return netdArgsForward(strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"), ep, name, port)
}

// netdArgsForward is netdForwards on the argv of a netd.
func netdArgsForward(argv []string, ep Endpoint, name string, port int) bool {
	sub, args := internalSub(argv)
	if sub != "netd" {
		return false
	}
	flag := func(f string) (vals []string) {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == f {
				vals = append(vals, args[i+1])
				i++
			}
		}
		return vals
	}
	local := "127.0.0.1:" + strconv.Itoa(port) + "="
	return slices.Equal(flag("--container"), []string{name}) &&
		slices.Equal(flag("--engine"), []string{ep.Host}) &&
		slices.ContainsFunc(flag("--forward-fd"), func(f string) bool {
			_, l, ok := strings.Cut(f, "@")
			return ok && strings.HasPrefix(l, local)
		})
}

// peekedConn is a connection whose first bytes were read into r.
type peekedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *peekedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// engineIDFile is where the host keeps the EngineID of the engine at ep:
// in the runtime base dir (vmRuntimePath), by its host.
func engineIDFile(ep Endpoint) string {
	base, _ := vmRuntimePath("")
	sum := sha256.Sum256([]byte(ep.Host))
	return filepath.Join(base, "engine-"+hex.EncodeToString(sum[:])[:16])
}

// cachedEngineID is the EngineID kept for ep, "" if none.
func cachedEngineID(ep Endpoint) string {
	f := engineIDFile(ep)
	if privateDir(filepath.Dir(f)) != nil {
		return ""
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(b))
	if !engineKey(id) {
		return ""
	}
	return id
}

// rememberEngineID keeps id as the EngineID of ep, if it can.
func rememberEngineID(ep Endpoint, id string) {
	f := engineIDFile(ep)
	if ownDir(filepath.Dir(f)) != nil {
		return
	}
	tmp := f + ".tmp" + strconv.Itoa(os.Getpid())
	if os.WriteFile(tmp, []byte(id+"\n"), 0o600) != nil {
		os.Remove(tmp)
		return
	}
	if os.Rename(tmp, f) != nil {
		os.Remove(tmp)
	}
}

// RememberEngine keeps the EngineID of the engine this run uses (for
// ContainerSSH), if it is connected already and m is a container: start
// asked for it, so it costs nothing.
func RememberEngine(m *Machine) {
	if m.Backend != BackendContainer {
		return
	}
	ep, err := hostEndpoint()
	if m.Engine.Host != "" {
		ep, err = m.Engine, nil // the engine it was listed on
	}
	if err != nil {
		return
	}
	dockerMu.Lock()
	cli := dockerCli
	if cli == nil {
		cli = dockerClis[ep.Host]
	}
	dockerMu.Unlock()
	if cli == nil {
		return
	}
	if id, ok := engineIDs.Load(cli); ok && cachedEngineID(ep) != id.(string) {
		rememberEngineID(ep, id.(string))
	}
}
