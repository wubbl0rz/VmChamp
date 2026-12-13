package engine

// Containers get no engine network (NetworkMode none) but NET_ADMIN and
// /dev/net/tun, so a stopped one can switch network mode in place (Resize).
// In internet, all or filtered, a host-side `vmchamp internal netd --container`
// (also for a remote engine) execs `vmchamp internal tap` in the container as
// uid 0 and pumps tap0's frames over the exec's stdio, applying the mode's
// egress policy and forwarding a loopback port to sshd. In closed no tap
// client runs, so a tap made by the container's root has no other end.
// The mode Resize sets lives in a host file (setNetwork): labels are fixed.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/netd"
)

const (
	// denyLogLabel: where netd logs refusals; rulesLabel: the rules file of network filtered.
	denyLogLabel = "vmchamp.deny-log"
	rulesLabel   = "vmchamp.rules"
)

// Files of a container's runtime dir.
const (
	ctrNetdPid  = "netd.pid"
	ctrNetdLog  = "netd.log"
	ctrNetdCtl  = "netd.sock" // the control socket: there once netd serves
	ctrSSHPort  = "ssh_port"
	tunDevice   = "/dev/net/tun"
	tapRestart  = 100 * time.Millisecond // the first backoff
	tapMaxDelay = 5 * time.Second        // the longest backoff
)

// netdNetwork tells whether network mode is netd's: all but closed.
func netdNetwork(mode string) bool {
	return mode == NetInternet || mode == NetAll || mode == NetFiltered
}

// OnNetd tells whether m, a machine whose netd runs apart from it
// (Caps.NetdApart: a container), is on netd's network now: in network
// internet, all or filtered.
func OnNetd(m *Machine) bool {
	return m.Caps().NetdApart && netdNetwork(m.Labels[SettingLabel("network")])
}

// Host-side files per container (containerFile), since labels are fixed at
// create: the mode Resize set and netd's subnet, kept across starts.
const (
	networkExt = ".network"
	subnetExt  = ".subnet"
)

// containerFile is the host file of ext for the container name on eng.
func containerFile(eng, name, ext string) (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(containerRunName(eng, name)))
	return filepath.Join(cache, "containers", hex.EncodeToString(sum[:])[:16]+ext), nil
}

// setContainerFile writes v to the container's file of ext atomically.
func setContainerFile(eng, name, ext, v string) error {
	path, err := containerFile(eng, name, ext)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(v+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// readContainerFile returns the container's file of ext, "" if none.
func readContainerFile(eng, name, ext string) string {
	path, err := containerFile(eng, name, ext)
	if err != nil {
		return ""
	}
	b, _ := os.ReadFile(path)
	return strings.TrimSpace(string(b))
}

// setNetwork records mode as the network of the container name on eng.
func setNetwork(eng, name, mode string) error { return setContainerFile(eng, name, networkExt, mode) }

// clearNetwork removes what setNetwork and startContainerNetd recorded.
func clearNetwork(eng, name string) {
	for _, ext := range []string{networkExt, subnetExt} {
		if path, err := containerFile(eng, name, ext); err == nil {
			os.Remove(path)
		}
	}
}

// containerSubnet is the network netd last gave the container, zero if none.
func containerSubnet(eng, name string) netd.Network {
	w, _ := netd.ParseNetwork(readContainerFile(eng, name, subnetExt))
	return w
}

// hostNetworks is a var for tests.
var hostNetworks = netd.HostNetworks

// guestNetwork keeps prev unless it clashes with a host network, else picks
// the first free netd candidate. netd runs on this host even for a remote
// engine, so this host's networks count.
func guestNetwork(prev netd.Network) netd.Network {
	w, _ := netd.Choose(prev, hostNetworks())
	return w
}

// containerNetwork returns labels (copied if changed) with the mode setNetwork recorded.
func containerNetwork(eng, name string, labels map[string]string) map[string]string {
	mode := readContainerFile(eng, name, networkExt)
	if !slices.Contains(dockerCaps.Networks(true), mode) || mode == labels[SettingLabel("network")] {
		return labels
	}
	l := maps.Clone(labels)
	l[SettingLabel("network")] = mode
	return l
}

// containerRunName names the runtime dir: Docker and Podman machines may share a name.
func containerRunName(eng, name string) string { return "container\x00" + eng + "\x00" + name }

// tapCommand is the tap client in a container, on netd's network w.
func tapCommand(w netd.Network, mtu int) []string {
	return []string{bootVolumeDir + "/" + bootVolumeBin, "internal", "tap", "--network", w.String(), "--mtu", strconv.Itoa(mtu)}
}

// execTap runs the tap client as uid 0 by number (the machine's passwd may
// name another root) and returns its stdio as the frame stream.
func execTap(ctx context.Context, cli *docker.Client, name string, w netd.Network, mtu int) (net.Conn, error) {
	x, err := cli.CreateExec(docker.CreateExecOptions{
		Container: name, Cmd: tapCommand(w, mtu), User: "0:0",
		AttachStdin: true, AttachStdout: true, AttachStderr: true, Context: ctx,
	})
	if err != nil {
		return nil, fmt.Errorf("tap in %s: %w", name, execError(err))
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &tapConn{in: inW, out: outR}
	cw, err := cli.StartExecNonBlocking(x.ID, docker.StartExecOptions{
		InputStream: inR, OutputStream: outW, ErrorStream: &c.stderr, Context: ctx,
	})
	if err != nil {
		return nil, fmt.Errorf("tap in %s: %w", name, execError(err))
	}
	c.cw = cw
	go func() {
		err := cw.Wait()
		if err == nil {
			err = io.EOF
			if why := c.stderr.firstLine(); why != "" {
				err = fmt.Errorf("tap: %s", why)
			}
		}
		outW.CloseWithError(err)
	}()
	return c, nil
}

// tapConn is the tap client's stdio as the net.Conn netd.Serve takes.
type tapConn struct {
	in     *io.PipeWriter
	out    *io.PipeReader
	cw     docker.CloseWaiter
	stderr HeadBuffer
	once   sync.Once
}

func (c *tapConn) Read(p []byte) (int, error)  { return c.out.Read(p) }
func (c *tapConn) Write(p []byte) (int, error) { return c.in.Write(p) }

// Close is once-only: netd's link, Serve and ServeContainer all close it,
// and the CloseWaiter must not be closed twice.
func (c *tapConn) Close() error {
	c.once.Do(func() {
		c.in.Close()
		c.cw.Close()
		c.out.Close()
	})
	return nil
}

func (c *tapConn) LocalAddr() net.Addr                { return tapAddr{} }
func (c *tapConn) RemoteAddr() net.Addr               { return tapAddr{} }
func (c *tapConn) SetDeadline(t time.Time) error      { return nil }
func (c *tapConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *tapConn) SetWriteDeadline(t time.Time) error { return nil }

type tapAddr struct{}

func (tapAddr) Network() string { return "exec" }
func (tapAddr) String() string  { return "tap" }

// containerRunning reports false for a missing container.
func containerRunning(ctx context.Context, cli *docker.Client, name string) (bool, error) {
	c, err := cli.InspectContainerWithOptions(docker.InspectContainerOptions{ID: name, Context: ctx})
	var gone *docker.NoSuchContainer
	if errors.As(err, &gone) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return c.State.Running, nil
}

// ServeContainer runs the tap client for n until the container stops or ctx
// ends, restarting it with a backoff while it keeps ending quickly.
func ServeContainer(ctx context.Context, n *netd.Net, name string, w netd.Network, mtu int, log func(string)) error {
	cli, err := dockerClient(ctx)
	if err != nil {
		return err
	}
	backoff := time.Duration(0)
	for ctx.Err() == nil {
		t0 := time.Now()
		c, err := execTap(ctx, cli, name, w, mtu)
		if err == nil {
			log("tap client started")
			err = n.Serve(ctx, c)
			c.Close()
			if err == nil {
				err = errors.New("the stream ended")
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		run, rerr := containerRunning(ctx, cli, name)
		if rerr == nil && !run {
			log("the container is not running: " + err.Error())
			return nil
		}
		log("tap client ended: " + err.Error())
		switch {
		case time.Since(t0) > tapMaxDelay:
			backoff = 0
		case backoff == 0:
			backoff = tapRestart
		default:
			backoff = min(2*backoff, tapMaxDelay)
		}
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
	}
	return nil
}

// containerRunPath is under userBase, not $XDG_RUNTIME_DIR, so every vmchamp
// of the user finds the netd, whatever its runtime dir (audit VF-2: else a
// second netd could be started).
func containerRunPath(eng, name string) (base, dir string) {
	base = userBase()
	return base, runDirIn(base, containerRunName(eng, name))
}

// containerRunDir is the runtime dir of the container name on eng, made.
func containerRunDir(eng, name string) (string, error) {
	osMakeUserRunDir(userRunDir())
	return runDirMake(containerRunPath(eng, name))
}

// containerRunDirRead is containerRunDir without creating anything.
func containerRunDirRead(eng, name string) (string, error) {
	return runDirRead(containerRunPath(eng, name))
}

// ctrNetd is a container netd's mode, deny log ("": its log) and rules file.
type ctrNetd struct{ mode, denyLog, rules string }

// ctrNetdOf is the ctrNetd of a container of network mode with labels.
func ctrNetdOf(mode string, labels map[string]string) ctrNetd {
	return ctrNetd{mode: mode, denyLog: labels[denyLogLabel], rules: labels[rulesLabel]}
}

// containerNetdArgs is the netd argv without the binary.
func containerNetdArgs(name, run string, c ctrNetd, ep Endpoint, w netd.Network, port int) []string {
	args := []string{"internal", "netd", "--container", name, "--engine", ep.Host,
		"--network", w.String(),
		"--mode", netdMode(c.mode),
		// The socket startContainerNetd bound, on port, fd 3 (audit VM-F3).
		"--forward-fd", "3@" + netd.Forward{Local: "127.0.0.1:" + strconv.Itoa(port), Guest: netip.AddrPortFrom(w.Guest(), 22)}.String(),
		"--control", filepath.Join(run, ctrNetdCtl),
		"--log", filepath.Join(run, ctrNetdLog)}
	if c.denyLog != "" {
		args = append(args, "--deny-log", c.denyLog)
	}
	if c.rules != "" {
		// Also in other modes, for a later switch to filtered.
		args = append(args, "--rules", c.rules)
	}
	return args
}

// startContainerNetd (re)starts the container's netd with its ssh forward on
// a fresh loopback socket handed over as fd 3, and waits until it serves.
// ssh reads the port file at each connect, so a new port is fine.
func startContainerNetd(ctx context.Context, eng, name string, c ctrNetd) error {
	run, err := containerRunDir(eng, name)
	if err != nil {
		return err
	}
	killHelpers(run, "netd")
	sock, port, err := netd.BindLoopback()
	if err != nil {
		return fmt.Errorf("the ssh port of %s: %w", name, err)
	}
	defer sock.Close()          // netd has its own once it runs
	ep, err := endpointFor(ctx) // the container's engine
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(run, ctrSSHPort), []byte(strconv.Itoa(port)+"\n"), 0o600); err != nil {
		return err
	}
	w := guestNetwork(containerSubnet(eng, name))
	if err := setContainerFile(eng, name, subnetExt, w.String()); err != nil {
		return err
	}
	if err := startNetdSock(ctx, run, containerNetdArgs(name, run, c, ep, w, port), filepath.Join(run, ctrNetdCtl), []*os.File{sock}); err != nil {
		return fmt.Errorf("the network of %s: netd: %w", name, err)
	}
	return nil
}

// netdControl of a container: its netd's, on netd's network only.
func (DockerBackend) netdControl(ctx context.Context, m *Machine) (string, error) {
	if !OnNetd(m) {
		return "", nil
	}
	cli, err := dockerClient(ctx)
	if err != nil {
		return "", err
	}
	eng, err := EngineID(cli)
	if err != nil {
		return "", err
	}
	run, err := containerRunDirRead(eng, m.Name)
	if err != nil {
		return "", err
	}
	return filepath.Join(run, ctrNetdCtl), nil
}

// recordNetwork of a container writes the host's file (setNetwork).
func (DockerBackend) recordNetwork(ctx context.Context, m *Machine, mode string) error {
	cli, err := dockerClient(ctx)
	if err != nil {
		return err
	}
	eng, err := EngineID(cli)
	if err != nil {
		return err
	}
	return setNetwork(eng, m.Name, mode)
}

// RestartContainerNetd starts the netd of the running container m again.
func RestartContainerNetd(ctx context.Context, m *Machine) error {
	cli, err := dockerClient(ctx)
	if err != nil {
		return err
	}
	eng, err := EngineID(cli)
	if err != nil {
		return err
	}
	return startContainerNetd(ctx, eng, m.Name, ctrNetdOf(m.Labels[SettingLabel("network")], m.Labels))
}

// readPort reads a port file, 0 if there is none.
func readPort(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	p, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || p < 1 || p > 65535 {
		return 0
	}
	return p
}

// containerNetdPort: ok is false if the netd does not run.
func containerNetdPort(eng, name string) (port int, ok bool) {
	run, err := containerRunDirRead(eng, name)
	if err != nil {
		return 0, false
	}
	if _, ok := helperPid(filepath.Join(run, ctrNetdPid)); !ok {
		return 0, false
	}
	return readPort(filepath.Join(run, ctrSSHPort)), true
}

// stopContainerNetd ends the container's netd if it runs.
func stopContainerNetd(eng, name string) {
	if run, err := containerRunDirRead(eng, name); err == nil {
		killHelpers(run, "netd")
	}
}

// removeContainerRun ends the container's netd and removes its runtime dir.
func removeContainerRun(eng, name string) {
	if run, err := containerRunDirRead(eng, name); err == nil {
		if _, err := os.Lstat(run); err == nil {
			vmCleanup(run)
		}
	}
}

// netdPorts sets m's ssh port from its netd, or NetdDown if it runs without one.
func netdPorts(m *Machine, eng string) {
	if !OnNetd(m) {
		return
	}
	m.PortMappings = nil
	m.Net = containerSubnet(eng, m.Name)
	if !m.Running() {
		return
	}
	if port, ok := containerNetdPort(eng, m.Name); ok && port != 0 {
		m.PortMappings = []PortMapping{{Guest: 22, Host: port, Protocol: "tcp"}}
		return
	}
	m.NetdDown = true
}

// tunState is what the host's tun device is to this user.
type tunState struct {
	exists bool // a character device
	rw     bool // this user may open it for reading and writing
}

// TunHint is how to make /dev/net/tun usable for rootless Podman.
const TunHint = "sudo chmod 0666 " + tunDevice + `; for good, a udev rule: KERNEL=="tun", MODE="0666"`

// tunProblem is why no container can start on a local engine of kind k:
// every container gets the tun device, and rootless Podman must be able to open it.
func tunProblem(k engineKind, st tunState) error {
	switch {
	case !st.exists:
		return fmt.Errorf("container machines need %s, and this host has none: sudo modprobe tun", tunDevice)
	case k.podman && k.rootless && !st.rw:
		return fmt.Errorf("container machines on rootless Podman need %s readable and writable for you: %s", tunDevice, TunHint)
	}
	return nil
}

// checkTun skips remote engines; tunEngineError covers those.
func checkTun(k engineKind) error {
	if !k.local() {
		return nil
	}
	return tunProblem(k, statTun(tunDevice))
}

// TunProblem is status's note on the tun device, "" if fine or the engine is remote.
func TunProblem(cli *docker.Client) (detail, hint string) {
	k, err := kindOf(cli)
	if err != nil || !k.local() {
		return "", ""
	}
	return tunStatus(k, statTun(tunDevice))
}

// tunStatus is TunProblem for an engine of kind k and the tun device st.
func tunStatus(k engineKind, st tunState) (detail, hint string) {
	switch {
	case !st.exists:
		return "missing: container machines cannot start", "sudo modprobe tun"
	case k.podman && k.rootless && !st.rw:
		return "not readable and writable for you: container machines on rootless Podman cannot start", TunHint
	}
	return "", ""
}

// tunEngineError adds the fix when the engine reports an unusable tun
// device (remote engines are not checked up front).
func tunEngineError(err error) error {
	if err == nil || !strings.Contains(err.Error(), tunDevice) {
		return err
	}
	return fmt.Errorf("%w\n%s", err, tunEngineFix)
}

// tunEngineFix is what tunEngineError adds.
const tunEngineFix = "container machines need " + tunDevice + " on the engine's host, and it has none usable: fix that on the engine's host: sudo modprobe tun; for rootless Podman also " + TunHint
