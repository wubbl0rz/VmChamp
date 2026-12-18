package engine

// Fast path for ssh-stdio: asking the engine costs ~70 ms per connection, so
// ContainerSSH first dials the netd ssh forward found in the machine's
// runtime dir, and falls back to one inspect. The runtime dir is keyed by
// EngineID, cached per endpoint (engineIDFile) to save two engine calls.
//
// A port file may be stale, so the connection counts only if the runtime
// dir's live netd serves this container on this endpoint and port; netd
// holds the port for its lifetime. A just-stopped machine's netd closes
// before sshd's banner, and the engine then says why.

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

	"github.com/wubbl0rz/VmChamp/internal/hostproc"
)

// ContainerSSH returns c, a netd-forwarded connection whose sshd already
// sent a byte, or else m as the engine has it (nil if none) for DialSSH.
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

// sshMachine inspects name (nil if absent or not vmchamp's) and fills its
// netd port via the cached EngineID, refreshing it if that finds no route.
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

// onEngine fills m's network mode and netd port for engine eng.
func onEngine(m Machine, eng string) Machine {
	m.Labels = containerNetwork(eng, m.Name, m.Labels)
	m.NetdDown = false
	netdPorts(&m, eng)
	return m
}

// inspectedMachine is c as a Machine, ok only if it is vmchamp's machine
// named exactly name (inspect also matches ID prefixes) and of this
// run's setup.
func inspectedMachine(c *docker.Container, name string) (m Machine, ok bool) {
	if c == nil || c.Config == nil || c.Config.Labels[DockerLabel] != "true" || strings.TrimPrefix(c.Name, "/") != name || !OwnSetup(c.Config.Labels) {
		return m, false
	}
	m = Machine{Name: name, Image: c.Config.Image, Labels: c.Config.Labels, Backend: BackendContainer, State: containerState(c.State.Status)}
	if c.State.Status == "" && c.State.Running {
		m.State = "running"
	}
	return m, true
}

// dialNetdForward connects to the container's netd ssh forward, nil on any
// failure, including a close before sshd's first byte (a just-stopped machine).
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
	// Checked after connecting, so the port cannot change hands in between.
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

// netdForwards tells whether netd pid serves name on ep with its ssh forward on port.
func netdForwards(pid int, ep Endpoint, name string, port int) bool {
	b, err := hostproc.Cmdline(pid)
	if err != nil {
		return false
	}
	return netdArgsForward(hostproc.Args(b), ep, name, port)
}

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

type peekedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *peekedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// engineIDFile caches ep's EngineID in the runtime base dir.
func engineIDFile(ep Endpoint) string {
	base, _ := vmRuntimePath("")
	sum := sha256.Sum256([]byte(ep.Host))
	return filepath.Join(base, "engine-"+hex.EncodeToString(sum[:])[:16])
}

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

// RememberEngine caches the EngineID start already fetched, for ContainerSSH.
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
