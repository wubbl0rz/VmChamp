package engine

// Every container has no network of the engine's (NetworkMode none), but
// NET_ADMIN in its own network namespace and /dev/net/tun, in each mode:
// so that a stopped one changes between all four in place (Resize). In
// network mode internet, all or filtered a `vmchamp internal netd --container` on the host (the client's,
// for a remote engine too) runs its network as for a vm: it execs
// `vmchamp internal tap` (netd.RunTap, from the read-only boot volume) in the
// container through the engine's exec API, hijacked, as uid 0; that
// makes tap0 and pumps its frames over the exec's stdin and stdout to
// netd, which applies its mode's policy (egress.Internet, egress.All,
// egress.Filter with the network rules) and
// forwards a port on 127.0.0.1 to the machine's sshd. netd runs detached,
// its pidfile, log, control socket and that port in a runtime dir of the
// container (containerRunDir: per engine and name); it runs the tap
// client again when it ends (with a backoff), and ends when the container
// stops. Stop ends it first; a start finds it gone while the container
// runs (Machine.NetdDown) and starts it again (RestartContainerNetd), as
// the bridge does meanwhile. In closed nothing runs the tap client:
// there is no tap0, no route, and a tap the container's root makes
// itself has nobody at its other end. Without a usable tun device no
// container is made or started (checkTun, tunEngineError). The mode
// Resize sets is kept in a file of the host (setNetwork), a container's
// labels being fixed.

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
	// denyLogLabel is where its netd logs refusals (UpOptions.DenyLog),
	// rulesLabel the network rules it reads in network filtered
	// (UpOptions.RulesFile).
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

// What the host keeps of the container name on eng (containerFile), a
// container's labels being fixed when it is made: its network mode once
// Resize changed it (setNetwork), and the network its netd gives it
// (startContainerNetd), so that it stays across starts. Down removes
// them, Up too (a new container has its label, and chooses again).
const (
	networkExt = ".network"
	subnetExt  = ".subnet"
)

// containerFile is the file of ext (networkExt, subnetExt) of the
// container name on eng.
func containerFile(eng, name, ext string) (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(containerRunName(eng, name)))
	return filepath.Join(cache, "containers", hex.EncodeToString(sum[:])[:16]+ext), nil
}

// setContainerFile writes v to the file of ext of the container name on
// eng, atomically.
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

// readContainerFile is the file of ext of the container name on eng, ""
// if there is none.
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

// containerSubnet is the network the netd of the container name on eng
// gave it last, the zero Network if none.
func containerSubnet(eng, name string) netd.Network {
	w, _ := netd.ParseNetwork(readContainerFile(eng, name, subnetExt))
	return w
}

// hostNetworks are this host's networks, which a machine's netd network
// keeps out of; a var for tests.
var hostNetworks = netd.HostNetworks

// guestNetwork is the network for the netd of a machine that had prev
// (the zero Network: none yet): prev while it clashes with none of the
// host's networks, else the first of netd.Candidates that does not
// (netd.Choose; a host inside a vmchamp machine is on 10.0.2.0/24).
// netd runs here, for a remote engine too: this host's networks count.
func guestNetwork(prev netd.Network) netd.Network {
	w, _ := netd.Choose(prev, hostNetworks())
	return w
}

// containerNetwork gives the labels of the container name on eng (a
// copy, if it changes them) the network mode setNetwork recorded.
func containerNetwork(eng, name string, labels map[string]string) map[string]string {
	mode := readContainerFile(eng, name, networkExt)
	if !slices.Contains(dockerCaps.Networks(true), mode) || mode == labels[SettingLabel("network")] {
		return labels
	}
	l := maps.Clone(labels)
	l[SettingLabel("network")] = mode
	return l
}

// containerRunName is what names the runtime dir (vmRuntimeDir) of the
// container name on the engine eng (EngineID): a Docker and a Podman
// machine may have the same name.
func containerRunName(eng, name string) string { return "container\x00" + eng + "\x00" + name }

// tapCommand is the tap client in a container, on netd's network w.
func tapCommand(w netd.Network, mtu int) []string {
	return []string{bootVolumeDir + "/" + bootVolumeBin, "internal", "tap", "--network", w.String(), "--mtu", strconv.Itoa(mtu)}
}

// execTap runs the tap client in the container name, as uid 0 by number
// (the machine's /etc/passwd may say another root), and returns its
// stdin and stdout: the frames.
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

// tapConn is the tap client's stdin and stdout as the net.Conn netd's
// Serve takes.
type tapConn struct {
	in     *io.PipeWriter
	out    *io.PipeReader
	cw     docker.CloseWaiter
	stderr HeadBuffer
	once   sync.Once
}

func (c *tapConn) Read(p []byte) (int, error)  { return c.out.Read(p) }
func (c *tapConn) Write(p []byte) (int, error) { return c.in.Write(p) }

// Close ends the exec's stdin, and the attach with it. Once: netd's link,
// Serve and ServeContainer all close it, and the client's CloseWaiter
// may not be closed twice.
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

// containerRunning tells whether the container name runs; a missing one
// does not.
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

// ServeContainer runs n, on the network w, for the container name until
// it stops or ctx ends: its tap client, again whenever it ends while the
// container runs, at once, then with a backoff (tapRestart doubling up
// to tapMaxDelay) while it keeps ending within tapMaxDelay.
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

// containerRunPath is the runtime dir of the container name on eng and
// its parent, made or not: in userBase, not in $XDG_RUNTIME_DIR, so that
// every vmchamp of the user finds the container's netd (its pidfile,
// port, control socket), also one with another runtime dir than the one
// that started it (audit VF-2: status said its netd did not run, and a
// start would have started a second one).
func containerRunPath(eng, name string) (base, dir string) {
	base = userBase()
	return base, runDirIn(base, containerRunName(eng, name))
}

// containerRunDir is the runtime dir of the container name on eng, made.
func containerRunDir(eng, name string) (string, error) {
	return runDirMake(containerRunPath(eng, name))
}

// containerRunDirRead is containerRunDir for a look only: it makes
// nothing (runDirRead).
func containerRunDirRead(eng, name string) (string, error) {
	return runDirRead(containerRunPath(eng, name))
}

// ctrNetd is what the netd of a container goes by: its network mode,
// where it logs refusals ("": its log), the network rules of network
// filtered.
type ctrNetd struct{ mode, denyLog, rules string }

// ctrNetdOf is the ctrNetd of a container of network mode with labels.
func ctrNetdOf(mode string, labels map[string]string) ctrNetd {
	return ctrNetd{mode: mode, denyLog: labels[denyLogLabel], rules: labels[rulesLabel]}
}

// containerNetdArgs is the `vmchamp internal netd` argv (without the binary) of the
// container name in its runtime dir run: the engine at ep, the network
// w, the ssh forward on port, c's mode, refusals and rules.
func containerNetdArgs(name, run string, c ctrNetd, ep Endpoint, w netd.Network, port int) []string {
	args := []string{"internal", "netd", "--container", name, "--engine", ep.Host,
		"--network", w.String(),
		"--mode", netdMode(c.mode),
		// The socket startContainerNetd bound on port, fd 3 (audit VM-F3).
		"--forward-fd", "3@" + netd.Forward{Local: "127.0.0.1:" + strconv.Itoa(port), Guest: netip.AddrPortFrom(w.Guest(), 22)}.String(),
		"--control", filepath.Join(run, ctrNetdCtl),
		"--log", filepath.Join(run, ctrNetdLog)}
	if c.denyLog != "" {
		args = append(args, "--deny-log", c.denyLog)
	}
	if c.rules != "" {
		// Also in another mode: for a switch to filtered (SwitchNetwork).
		args = append(args, "--rules", c.rules)
	}
	return args
}

// startContainerNetd starts the netd of the running container name on
// eng, ending one that runs, with its ssh forward on port (0, or taken
// meanwhile: a free one), bound here and handed to netd as a socket, on
// its network (guestNetwork of the one it had, recorded: setSubnet), and
// waits until it serves.
func startContainerNetd(ctx context.Context, eng, name string, c ctrNetd, port int) error {
	run, err := containerRunDir(eng, name)
	if err != nil {
		return err
	}
	killHelpers(run, "netd")
	sock, got, err := netd.BindLoopback(port)
	if err != nil && port != 0 { // taken: another one
		sock, got, err = netd.BindLoopback(0)
	}
	port = got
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

// recordNetwork of a container: the host's file of it (setNetwork).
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

// RestartContainerNetd starts the netd of the running container m again
// (Machine.NetdDown), on the port it had if that is free: the ssh config
// names it.
func RestartContainerNetd(ctx context.Context, m *Machine) error {
	cli, err := dockerClient(ctx)
	if err != nil {
		return err
	}
	eng, err := EngineID(cli)
	if err != nil {
		return err
	}
	port := 0
	if run, err := containerRunDirRead(eng, m.Name); err == nil {
		port = readPort(filepath.Join(run, ctrSSHPort))
	}
	return startContainerNetd(ctx, eng, m.Name, ctrNetdOf(m.Labels[SettingLabel("network")], m.Labels), port)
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

// containerNetdPort is the port of the ssh forward of the container
// name's netd on eng; ok false if that netd does not run.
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

// stopContainerNetd ends the netd of the container name on eng, if it
// runs.
func stopContainerNetd(eng, name string) {
	if run, err := containerRunDirRead(eng, name); err == nil {
		killHelpers(run, "netd")
	}
}

// removeContainerRun ends the netd of the container name on eng and
// removes its runtime dir.
func removeContainerRun(eng, name string) {
	if run, err := containerRunDirRead(eng, name); err == nil {
		if _, err := os.Lstat(run); err == nil {
			vmCleanup(run)
		}
	}
}

// netdPorts gives m, a container on eng, the port of its netd's ssh
// forward, or NetdDown while it runs without one.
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

// tunProblem is why no container can be made or started on a local
// engine of kind k with the host's tun device st, nil if it can: the
// engine passes it into every container, rootless Podman only one this
// user may open.
func tunProblem(k engineKind, st tunState) error {
	switch {
	case !st.exists:
		return fmt.Errorf("container machines need %s, and this host has none: sudo modprobe tun", tunDevice)
	case k.podman && k.rootless && !st.rw:
		return fmt.Errorf("container machines on rootless Podman need %s readable and writable for you: %s", tunDevice, TunHint)
	}
	return nil
}

// checkTun is tunProblem for the host's engine of kind k, if it is
// local: a remote engine's host is not looked at (tunEngineError).
func checkTun(k engineKind) error {
	if !k.local() {
		return nil
	}
	return tunProblem(k, statTun(tunDevice))
}

// TunProblem is what status says of the host's tun device for the
// engine cli, "" if nothing is amiss or the engine is not on this host.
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

// tunEngineError is err, of creating or starting a container, with how
// to fix it if the engine says its host has no usable tun device: a
// remote engine's host is not looked at before (checkTun).
func tunEngineError(err error) error {
	if err == nil || !strings.Contains(err.Error(), tunDevice) {
		return err
	}
	return fmt.Errorf("%w\n%s", err, tunEngineFix)
}

// tunEngineFix is what tunEngineError adds.
const tunEngineFix = "container machines need " + tunDevice + " on the engine's host, and it has none usable: fix that on the engine's host: sudo modprobe tun; for rootless Podman also " + TunHint
