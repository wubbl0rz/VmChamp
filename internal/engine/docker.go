package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// A container machine is a container of the host's engine (Docker, or Podman
// via its Docker API) made from the base image, booting systemd like a VM.
// VM-only things (own disk size, nested virtualization) are not offered. It
// never has an engine network (NetworkMode none); in internet, all and
// filtered it is on netd's network like a vm (containernet.go).

// DockerLabel ("true") marks the containers that are vmchamp's machines.
const DockerLabel = "vmchamp.machine"

// dockerStopTimeout is how long systemd gets to shut down before the engine kills.
const dockerStopTimeout = 30

// Docker machines get no CAP_SYS_ADMIN, not even in the bounding set an exec
// gets (sudo inherits it all): with it, root could mount its own /proc and
// write host sysctls (kernel.core_pattern), or a cgroup v1 hierarchy with a
// release_agent. But Docker mounts the private cgroup tree read-only unless
// privileged (only Podman mounts it writable for an init), and systemd needs
// it writable. So containerInit waits until startContainer has run bootMounts
// via `docker exec --privileged`: one short-lived process with the capability
// that remounts the tree and exits before systemd starts. It is vmchamp's
// static binary from a read-only volume, not the machine's (containerboot.go).
// A container started otherwise (docker start) gives up after a minute.

// bootReady is written by bootMounts; /run is a fresh tmpfs at every start.
const bootReady = "/run/vmchamp-booted"

// containerInit is the Docker workload: wait for bootMounts, then exec
// systemd. Without CAP_SYS_ADMIN, unit sandboxing (PrivateTmp=, ...) is
// skipped, but older systemd (Alma 8's 239) fails PrivateNetwork= units
// instead, hence the drop-in. The base has an empty machine ID, so each
// container writes its own into its layer: without one systemd mounts a
// transient one and dbus-broker fails. Podman's systemd mode handles that itself.
var containerInit = []string{"sh", "-c", "i=0; while [ ! -e " + bootReady + " ]; do " +
	"i=$((i+1)); if [ $i -gt 600 ]; then echo 'vmchamp: not started by vmchamp start, giving up' >&2; exit 1; fi; sleep 0.1; done; " +
	"grep -qx '[0-9a-f]\\{32\\}' /etc/machine-id 2>/dev/null || systemd-machine-id-setup >/dev/null 2>&1; " +
	"mkdir -p /run/systemd/system/service.d && printf '[Service]\\nPrivateNetwork=no\\n' > /run/systemd/system/service.d/vmchamp.conf; " +
	"exec /sbin/init " + strings.Join(initArgs, " ")}

// initArgs are systemd's arguments as PID 1, which it also reads as its
// kernel command line. No getty: the generator would put a login prompt on
// the container's /dev/console, i.e. into the output.
var initArgs = []string{"systemd.getty_auto=0"}

// ContainerRevLabel marks containers of this vmchamp; start replaces one
// without it or with another value. Bump ContainerRev when what a container
// gets at create changes.
const ContainerRevLabel = "vmchamp.container-rev"

// ContainerRev is ContainerRevLabel's value.
const ContainerRev = "18"

// DockerBackend is the backend of containers. The zero value uses the run's
// engine; BackendOf a listed container uses the engine it was listed on.
type DockerBackend struct {
	ep *Endpoint // nil: the run's engine
}

// DockerBackendAt is the container backend on the engine at ep.
func DockerBackendAt(ep Endpoint) DockerBackend { return DockerBackend{ep: &ep} }

// bind is ctx for the backend's engine (WithEndpoint).
func (b DockerBackend) bind(ctx context.Context) context.Context {
	if b.ep == nil {
		return ctx
	}
	return WithEndpoint(ctx, *b.ep)
}

func (DockerBackend) Name() string { return BackendContainer }

var (
	dockerMu sync.Mutex
	// dockerCli, if set (tests), is used for every engine.
	dockerCli *docker.Client
	// dockerClis caches this run's clients by Endpoint.Host.
	dockerClis = map[string]*docker.Client{}
)

// dockerClient connects once per run to ctx's engine. It never uses the
// builder VM: container machines are for hosts that cannot run VMs.
func dockerClient(ctx context.Context) (*docker.Client, error) {
	dockerMu.Lock()
	if dockerCli != nil {
		dockerMu.Unlock()
		return dockerCli, nil
	}
	ep, err := endpointFor(ctx)
	if err != nil {
		dockerMu.Unlock()
		return nil, connectError(err, errors.Is(err, ErrNoEngine) && CanQEMU())
	}
	if cli := dockerClis[ep.Host]; cli != nil {
		dockerMu.Unlock()
		return cli, nil
	}
	dockerMu.Unlock()
	// Not under the lock: engines asked in parallel must not wait for one that hangs.
	cli, err := NewClientAt(ctx, ep)
	if err != nil {
		return nil, connectError(err, false)
	}
	dockerMu.Lock()
	defer dockerMu.Unlock()
	if c := dockerClis[ep.Host]; c != nil {
		return c, nil // another goroutine connected meanwhile
	}
	dockerClis[ep.Host] = cli
	return cli, nil
}

// DockerMachines returns vmchamp's containers on every known engine
// (KnownEndpoints), each with its Engine set; the error is the run's engine's
// only (none without an engine). Engines are asked in parallel, so one that
// hangs costs at most otherEngineTimeout.
func DockerMachines(ctx context.Context) ([]Machine, error) {
	if _, ok := ctx.Value(endpointKey{}).(Endpoint); ok {
		ms, err := dockerMachinesOn(ctx) // only the engine asked for
		if errors.Is(err, ErrNoEngine) {
			err = nil
		}
		return ms, err
	}
	var (
		ms    []Machine
		err   error
		ownID string
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ms, err = dockerMachinesOn(ctx)
		if errors.Is(err, ErrNoEngine) {
			err = nil
		}
		if cli, cerr := dockerClient(ctx); cerr == nil {
			ownID, _ = EngineID(cli)
		}
	}()
	others := otherEngineMachines(ctx)
	<-done
	seen := map[string]bool{}
	if ownID != "" {
		seen[ownID] = true
	}
	for _, o := range others {
		if !seen[o.id] {
			seen[o.id] = true
			ms = append(ms, o.ms...)
		}
	}
	return ms, err
}

// dockerMachinesOn returns vmchamp's containers on ctx's engine.
func dockerMachinesOn(ctx context.Context) ([]Machine, error) {
	cli, err := dockerClient(ctx)
	if err != nil {
		return nil, err
	}
	ep, _ := endpointFor(ctx)
	cs, err := cli.ListContainers(docker.ListContainersOptions{
		All: true, Filters: setupFilter(), Context: ctx,
	})
	if err != nil {
		return nil, fmt.Errorf("listing the containers: %w", err)
	}
	// The engine ID keys the mode Resize set and netd's port.
	eng := ""
	if len(cs) > 0 {
		if eng, err = EngineID(cli); err != nil {
			return nil, err
		}
	}
	ms := make([]Machine, 0, len(cs))
	for _, c := range cs {
		m := containerMachine(c)
		if !OwnSetup(m.Labels) {
			continue // another setup's on the same engine
		}
		m.Labels = containerNetwork(eng, m.Name, m.Labels)
		netdPorts(&m, eng)
		m.Engine = ep
		ms = append(ms, m)
	}
	return ms, nil
}

// setupFilter are the engine's list filters for the machines of this
// run's setup. No engine filters for "no such label" (the default
// setup's), so dockerMachinesOn checks each one itself too (OwnSetup).
func setupFilter() map[string][]string {
	labels := []string{DockerLabel + "=true"}
	if v := SetupValue(); v != "" {
		labels = append(labels, SetupLabel+"="+v)
	}
	return map[string][]string{"label": labels}
}

// containerMachine has no engine ports: its ssh port is netd's (netdPorts).
func containerMachine(c docker.APIContainers) Machine {
	m := Machine{Image: c.Image, Labels: c.Labels, Backend: BackendContainer, State: containerState(c.State)}
	if len(c.Names) > 0 {
		m.Name = strings.TrimPrefix(c.Names[0], "/")
	}
	return m
}

// containerState maps the engine's state to Machine's: running, stopped or as is.
func containerState(s string) string {
	switch s {
	case "running":
		return "running"
	case "created", "exited", "dead", "":
		return "stopped"
	}
	return s
}

// VM reads the container's state by inspect: Docker's list lags behind a stop
// by milliseconds, so a start right after a stop saw it running and its first
// exec failed with 409 "is not running".
func (b DockerBackend) VM(ctx context.Context, log io.Writer, name string) (*Machine, error) {
	ctx = b.bind(ctx)
	ms, err := dockerMachinesOn(ctx)
	if err != nil {
		return nil, err
	}
	cli, err := dockerClient(ctx)
	if err != nil {
		return nil, err
	}
	for i := range ms {
		if ms[i].Name != name {
			continue
		}
		m := ms[i]
		c, err := cli.InspectContainerWithOptions(docker.InspectContainerOptions{ID: name, Context: ctx})
		var gone *docker.NoSuchContainer
		if errors.As(err, &gone) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		m.State = containerState(c.State.Status)
		if c.State.Status == "" && c.State.Running {
			m.State = "running"
		}
		if OnNetd(&m) {
			// Again, for the state inspect reported.
			eng, err := EngineID(cli)
			if err != nil {
				return nil, err
			}
			m.NetdDown = false
			netdPorts(&m, eng)
		}
		return &m, nil
	}
	return nil, nil
}

// engineKind is what dockerConfig needs to know about the engine.
type engineKind struct {
	podman   bool
	rootless bool
	seccomp  string // Podman: seccompFile; Docker: dockerSeccomp
	cpus     int    // the host's online CPUs
	// memTotal is the engine host's memory in bytes (0: unknown); memLimit
	// whether its cgroups have the memory controller.
	memTotal int64
	memLimit bool
	// apparmor: the host has AppArmor, so Docker machines run unconfined (apparmorNote).
	apparmor bool
	boot     string // the boot volume (ensureBootVolume)
	// selinux: the engine labels containers, so machines run with label=disable (selinuxOpt).
	selinux bool
	// usernsRemap: Docker remaps root (userns-remap).
	usernsRemap bool
	// pingGroups is the machine's net.ipv4.ping_group_range, "" for the engine's default.
	pingGroups string
	// elsewhere is the engine host's name if not this host; otherKernel: it runs
	// on another kernel; cgroup1: this host has no cgroup v2. engineRefusal
	// refuses these, except an engine elsewhere on this kernel (sharesFiles).
	elsewhere   string
	otherKernel bool
	cgroup1     bool
}

// securityKind reads docker info's SecurityOptions.
func securityKind(opts []string) (rootless, selinux, apparmor bool) {
	for _, o := range opts {
		rootless = rootless || strings.Contains(o, "name=rootless")
		selinux = selinux || strings.Contains(o, "name=selinux")
		apparmor = apparmor || strings.Contains(o, "name=apparmor")
	}
	return rootless, selinux, apparmor
}

// selinuxOpt: container_t would deny rootless Podman's /dev/net/tun
// (tun_tap_device_t), the /work and home binds (user_home_t, user_tmp_t;
// relabeling with :z would change the user's host files) and Docker's remount
// of /sys/fs/cgroup (cgroup_t). Seccomp, no CAP_SYS_ADMIN and the namespaces still apply.
const selinuxOpt = "label=disable"

// EngineNotes are status's notes on the engine's host: the tun device
// (detail and hint; none for a remote engine), SELinux, AppArmor and a
// rootful engine; "" where there is nothing to say.
type EngineNotes struct {
	Tun, TunHint, SELinux, AppArmor, Rootful string
}

// NotesOf asks the engine once what it is and returns its notes, or an
// error when it fails or does not answer before ctx ends (Info takes no
// context: a late answer is left behind).
func NotesOf(ctx context.Context, cli *docker.Client) (EngineNotes, error) {
	type res struct {
		k   engineKind
		err error
	}
	ch := make(chan res, 1)
	go func() {
		k, err := kindOf(cli)
		ch <- res{k, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return EngineNotes{}, r.err
		}
		return notesOf(r.k, statTun), nil
	case <-ctx.Done():
		return EngineNotes{}, ctx.Err()
	}
}

// notesOf are the notes for an engine of kind k; stat reads the tun device.
func notesOf(k engineKind, stat func(string) tunState) EngineNotes {
	var n EngineNotes
	if k.local() {
		n.Tun, n.TunHint = tunStatus(k, stat(tunDevice))
	}
	n.SELinux, n.AppArmor, n.Rootful = selinuxNote(k), apparmorNote(k), rootfulNote(k)
	return n
}

func selinuxNote(k engineKind) string {
	if !k.selinux {
		return ""
	}
	return "SELinux on the engine's host: machines run with " + selinuxOpt + " (no SELinux confinement; seccomp, no SYS_ADMIN and the namespaces still apply)"
}

// apparmorNote: Docker machines run unconfined on AppArmor hosts, as
// docker-default denies mount even to bootMounts' privileged exec (an exec
// always gets the container's profile) and loading our own profile needs host
// root. Its other denials (/proc/sys, /sys writes, cross-profile ptrace) are
// mostly covered by Docker's masked/read-only paths and no CAP_SYS_ADMIN.
func apparmorNote(k engineKind) string {
	if !k.apparmor || k.podman {
		return ""
	}
	return "machines on Docker run without AppArmor · seccomp and namespaces still confine them"
}

// rootfulNote: on a rootful engine root in a machine is root on the host's
// /work and home files (setuid files included), and an escape lands as host
// root. A machine without sudo has no root. Not where root is no host
// root (rootIsHostRoot: macOS).
func rootfulNote(k engineKind) string {
	if k.rootless || !rootIsHostRoot(hostOS) {
		return ""
	}
	// status labels it "rootful engine" (check.hostNoteItems).
	return "root in a container machine is root on /work and its home on the host"
}

// kindOf asks the engine what it is.
func kindOf(cli *docker.Client) (engineKind, error) {
	var k engineKind
	info, err := cli.Info()
	if err != nil {
		return k, fmt.Errorf("asking the engine about itself: %w", err)
	}
	k.rootless, k.selinux, k.apparmor = securityKind(info.SecurityOptions)
	k.usernsRemap = usernsRemapped(info.SecurityOptions)
	k.cpus = info.NCPU
	k.memTotal, k.memLimit = info.MemTotal, info.MemoryLimit
	k.elsewhere = elsewhereOf(info.Name)
	if k.otherKernel = k.elsewhere != "" && otherKernel(info.KernelVersion); !k.otherKernel {
		k.cgroup1 = hostCgroup1()
	}
	if v, err := cli.Version(); err == nil {
		k.podman = isPodman(*v)
	}
	return k, nil
}

// podmanStorageMount is an anonymous volume (removed with the machine) for the
// podman feature's rootless storage: Podman's overlay driver cannot stack on
// the engine's overlayfs root, and there is no /dev/fuse for fuse-overlayfs.
// It starts with the image's content there.
var podmanStorageMount = docker.HostMount{Type: "volume", Target: plan.PodmanStorageDir}

// dockerConfig is the container of machine o on an engine of kind k: systemd
// as workload, no engine network but NET_ADMIN, /dev/net/tun and the boot
// volume for the tap client in every mode, so the mode can change in place.
func dockerConfig(o UpOptions, k engineKind) (docker.CreateContainerOptions, error) {
	if err := engineRefusal(k); err != nil {
		return docker.CreateContainerOptions{}, err
	}
	if o.MemMiB <= 0 && k.memLimit {
		o.MemMiB = containerMemMiB(k.memTotal)
	}
	labels := map[string]string{
		DockerLabel:             "true",
		SettingLabel("persist"): "true",
		SettingLabel("network"): o.Network,
		ContainerRevLabel:       ContainerRev,
		UserNSLabel:             strconv.FormatBool(o.UserNS),
		NoNewPrivsLabel:         strconv.FormatBool(o.NoNewPrivs),
	}
	if o.CPUs > 0 {
		labels[SettingLabel("cpus")] = strconv.Itoa(o.CPUs)
	}
	if o.MemMiB > 0 {
		labels[SettingLabel("memory")] = strconv.Itoa(o.MemMiB)
	}
	for k, v := range o.Labels {
		labels[k] = v
	}
	MarkSetup(labels)
	conf := &docker.Config{
		Image: o.Image, Hostname: o.Hostname, Labels: labels,
		// systemd tells a container by it (systemd-detect-virt).
		Env: []string{"container=docker"},
		// A tty becomes /dev/console, the only place systemd as PID 1 writes its boot
		// status and early log; without it the output (docker logs, Output) stays
		// empty. Output then reads one raw stream.
		Tty: true,
	}
	labels[denyLogLabel] = o.DenyLog
	labels[rulesLabel] = o.RulesFile
	pids := int64(containerPids)
	host := &docker.HostConfig{
		Binds:        o.allVolumes(),
		Tmpfs:        map[string]string{"/run": "", "/run/lock": ""},
		CgroupnsMode: "private",
		NetworkMode:  "none",
		CapAdd:       []string{"NET_ADMIN"},
		// No device nodes: root could make one for a host disk in /work or the home,
		// which host root would then open. Podman's default set lacks MKNOD anyway.
		CapDrop:   []string{"MKNOD"},
		Devices:   []docker.Device{{PathOnHost: tunDevice, PathInContainer: tunDevice, CgroupPermissions: "rwm"}},
		PidsLimit: &pids,
	}
	switch {
	case o.USB && k.rootless:
		// It cannot make nodes: the picked ones' as they are now, bound
		// in (ContainerSyncUSB tells when one was replugged since).
		for _, n := range o.USBNodes {
			if !usbNodePath(n) {
				return docker.CreateContainerOptions{}, fmt.Errorf("%q is no USB device node", n)
			}
			host.Devices = append(host.Devices, docker.Device{PathOnHost: n, PathInContainer: n, CgroupPermissions: "rwm"})
		}
		conf.Labels[USBNodesLabel] = strings.Join(o.USBNodes, ",")
	case o.USB:
		// The setting devices: ContainerSyncUSB makes their nodes, the
		// picked ones only, privileged; the machine itself has no
		// MKNOD and no /dev/bus/usb of the host.
		host.DeviceCgroupRules = []string{usbCgroupRule}
	}
	if k.boot == "" {
		return docker.CreateContainerOptions{}, errors.New("no boot volume")
	}
	host.Mounts = []docker.HostMount{bootVolumeMount(k.boot)}
	if k.podman {
		if k.seccomp == "" {
			return docker.CreateContainerOptions{}, errors.New("no seccomp profile for Podman")
		}
		// Podman's own default profile may allow vsock (see machineSeccomp).
		host.SecurityOpt = []string{"seccomp=" + k.seccomp}
		// Podman runs /sbin/init in its systemd mode, cgroups included.
		conf.Cmd = append([]string{"/sbin/init"}, initArgs...)
		// nosuid,nodev; Docker's binds take no options, so bootMounts remounts them.
		host.Binds = nosuidBinds(o.allVolumes())
		// Its systemd mode's /tmp could take half the host's memory.
		tmp := "rw,exec,nosuid,nodev,mode=1777"
		if n := tmpBytes(int64(o.MemMiB)<<20, k.memTotal); n > 0 {
			tmp += ",size=" + strconv.FormatInt(n>>10, 10) + "k"
		}
		host.Tmpfs["/tmp"] = tmp
		// Root: with keep-id /sbin/init would run as the user's uid and systemd dies
		// ("Failed to allocate manager object"); keep-id still maps the user's files.
		conf.User = "root"
		if k.rootless {
			// Else the mounted files belong to root in the machine.
			host.UsernsMode = "keep-id"
		}
	} else {
		// No CAP_SYS_ADMIN: bootMounts mounts what systemd needs.
		conf.Entrypoint = containerInit
		// Docker's AppArmor profile denies mount even to bootMounts' privileged exec
		// (it gets the container's profile), and Docker's default seccomp allows mount
		// only with the capability. Our profile (machineSeccomp) allows mount and
		// denies vsock; without the capability mount fails anyway.
		if k.seccomp == "" {
			return docker.CreateContainerOptions{}, errors.New("no seccomp profile for Docker")
		}
		host.SecurityOpt = []string{"apparmor=unconfined", "seccomp=" + k.seccomp}
	}
	host.Mounts = append(host.Mounts, podmanStorageMount)
	if k.selinux {
		host.SecurityOpt = append(host.SecurityOpt, selinuxOpt)
	}
	if o.NoNewPrivs {
		host.SecurityOpt = append(host.SecurityOpt, "no-new-privileges")
	}
	if k.pingGroups != "" {
		host.Sysctls = map[string]string{pingGroupsSysctl: k.pingGroups}
	}
	if o.CPUs > 0 {
		host.NanoCPUs = int64(o.CPUs) * 1e9
	}
	if o.MemMiB > 0 {
		host.Memory = int64(o.MemMiB) << 20
		host.MemorySwap = memSwapOf(host.Memory)
	}
	return docker.CreateContainerOptions{Name: o.Name, Config: conf, HostConfig: host}, nil
}

// Up creates and starts the container of o; disk size and nested are VM-only.
func (b DockerBackend) Up(ctx context.Context, log io.Writer, o UpOptions) error {
	ctx = b.bind(ctx)
	if err := checkVolumes(o.allVolumes()); err != nil {
		return err
	}
	cli, err := dockerClient(ctx)
	if err != nil {
		return err
	}
	k, err := kindOf(cli)
	if err != nil {
		return err
	}
	if err := checkTun(k); err != nil {
		return err
	}
	if k.podman {
		if k.seccomp, err = seccompFile(o.UserNS); err != nil {
			return fmt.Errorf("writing the seccomp profile for Podman: %w", err)
		}
	} else if k.seccomp, err = dockerSeccomp(o.UserNS); err != nil {
		return err
	}
	if k.pingGroups, err = pingGroups(ctx, cli, k); err != nil {
		// Created anyway, with the engine's default ping range.
		fmt.Fprintf(log, "%v: ping in the machine only as the engine's default allows\n", err)
	}
	ep, _ := endpointFor(ctx)
	vols, nixVol, err := nixVolumes(ctx, cli, ep, log, o.Volumes)
	if err != nil {
		return err
	}
	o.Volumes = vols
	var unlock func()
	if k.boot, unlock, err = ensureBootVolume(ctx, cli, o.Image); err != nil {
		return err
	}
	if eng, err := EngineID(cli); err == nil {
		clearNetwork(eng, o.Name) // of a container of that name before
	}
	// Pin its ssh host key (hostkey.go): the public one as label, the private
	// one uploaded before the first start.
	priv, pub, err := newHostKey(o.Name)
	if err != nil {
		unlock()
		return err
	}
	o.Labels = maps.Clone(o.Labels)
	if o.Labels == nil {
		o.Labels = map[string]string{}
	}
	o.Labels[HostKeyLabel] = pub
	if nixVol != "" {
		o.Labels[NixVolumeLabel] = nixVol
	}
	err = createContainer(ctx, cli, o, k)
	if err == nil {
		// Prune boot volumes of other vmchamp builds whose machines are gone.
		pruneBootVolumesLocked(ctx, cli, k.boot)
	}
	unlock()
	if err != nil {
		return err
	}
	if err := uploadHostKey(ctx, cli, o.Name, priv, pub); err != nil {
		cli.RemoveContainer(docker.RemoveContainerOptions{ID: o.Name, Force: true, RemoveVolumes: true, Context: context.WithoutCancel(ctx)})
		return err
	}
	if err := startContainer(ctx, cli, o.Name, bootOf(!k.podman, k, o.allVolumes())); err != nil {
		return err
	}
	if netdNetwork(o.Network) {
		return startNetdOrKill(ctx, cli, o.Name, ctrNetd{mode: o.Network, denyLog: o.DenyLog, rules: o.RulesFile}, true)
	}
	return nil
}

// containerPids leaves room for builds and a browser, not a fork bomb.
const containerPids = 16384

// containerMemMiB is the memory limit for an engine host with total bytes:
// all but 2 GiB (or a quarter of a small host); 0 if unknown.
func containerMemMiB(total int64) int {
	if total <= 0 {
		return 0
	}
	return int((total - min(2<<30, total/4)) >> 20)
}

// memSwapOf is twice mem, as Docker and Podman default; set explicitly so
// followHost can change both (raising memory above memory+swap is refused).
func memSwapOf(mem int64) int64 { return 2 * mem }

// limitsUpdate is the engine update (Memory, MemorySwap, PidsLimit) that makes
// a container's limits follow the host now, nil if none. Memory is left alone
// without a memory controller or known host memory. Podman's /tmp size is
// fixed at create; on Docker container-boot sizes it at each start.
func limitsUpdate(hc *docker.HostConfig, k engineKind) map[string]int64 {
	var have docker.HostConfig
	if hc != nil {
		have = *hc
	}
	up := map[string]int64{}
	if mib := containerMemMiB(k.memTotal); k.memLimit && mib > 0 {
		mem := int64(mib) << 20
		if have.Memory != mem || have.MemorySwap != memSwapOf(mem) {
			up["Memory"], up["MemorySwap"] = mem, memSwapOf(mem)
		}
	}
	if have.PidsLimit == nil || *have.PidsLimit != containerPids {
		up["PidsLimit"] = containerPids
	}
	if len(up) == 0 {
		return nil
	}
	return up
}

// followHost updates the stopped container's limits in place (limitsUpdate).
func followHost(ctx context.Context, cli *docker.Client, name string, hc *docker.HostConfig, k engineKind) error {
	up := limitsUpdate(hc, k)
	if up == nil {
		return nil
	}
	if err := updateContainer(ctx, cli, name, up); err != nil {
		return fmt.Errorf("setting the limits of %s after the host's (%v): %w", name, up, err)
	}
	return nil
}

// updateContainer posts to /containers/NAME/update: go-dockerclient's
// UpdateContainer sends zero fields too and has no PidsLimit.
func updateContainer(ctx context.Context, cli *docker.Client, name string, body map[string]int64) error {
	hc, base, err := engineHTTP(cli)
	if err != nil {
		return err
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/containers/"+url.PathEscape(name)+"/update", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var msg struct{ Message string }
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if json.Unmarshal(data, &msg) != nil || msg.Message == "" {
			msg.Message = strings.TrimSpace(string(data))
		}
		return fmt.Errorf("%s: %s", resp.Status, msg.Message)
	}
	return nil
}

// tmpBytes is /tmp's tmpfs size: a quarter of mem (else of total), at least
// 256 MiB; 0 if both are unknown.
func tmpBytes(mem, total int64) int64 {
	if mem <= 0 {
		mem = total
	}
	if mem <= 0 {
		return 0
	}
	return max(mem/4, 256<<20)
}

// nosuidBinds adds nosuid,nodev to binds (host:guest[:options]); for Podman, whose binds take options.
func nosuidBinds(vs []string) []string {
	out := make([]string, len(vs))
	for i, v := range vs {
		if strings.Count(v, ":") >= 2 {
			out[i] = v + ",nosuid,nodev"
		} else {
			out[i] = v + ":nosuid,nodev"
		}
	}
	return out
}

func bindTargets(vs []string) []string {
	var out []string
	for _, v := range vs {
		if f := strings.Split(v, ":"); len(f) >= 2 {
			out = append(out, f[1])
		}
	}
	return out
}

// bootSteps is what startContainer runs after the start: bootMounts with the
// binds to make nosuid,nodev (Docker), takeCgroup (Podman), and the per-user
// limits (rootless Podman).
type bootSteps struct {
	mounts     bool
	podman     bool
	binds      []string
	userLimits []string
}

// bootOf sets per-user limits only for local rootless Podman: its user
// namespace is the user's, and the limits read here are this host's.
func bootOf(mounts bool, k engineKind, vs []string) bootSteps {
	b := bootSteps{mounts: mounts, podman: k.podman, binds: bindTargets(vs)}
	if k.podman && k.rootless && k.local() {
		b.userLimits = hostUserLimits()
	}
	return b
}

func createContainer(ctx context.Context, cli *docker.Client, o UpOptions, k engineKind) error {
	opts, err := dockerConfig(o, k)
	if err != nil {
		return err
	}
	opts.Context = ctx
	if _, err := cli.CreateContainer(opts); err != nil {
		return tunEngineError(fmt.Errorf("creating the container %s: %w", o.Name, err))
	}
	return nil
}

// startNetdOf starts the running container's netd.
func startNetdOf(ctx context.Context, cli *docker.Client, name string, c ctrNetd) error {
	eng, err := EngineID(cli)
	if err != nil {
		return err
	}
	if run, err := containerRunDirRead(eng, name); err == nil {
		clearNetdMode(run)
	}
	return startContainerNetd(ctx, eng, name, c)
}

// startNetdOrKill is startNetdOf; if that fails it kills the container
// this start started (kill): a new machine never runs without its network
// helper, and the next start tries both again.
func startNetdOrKill(ctx context.Context, cli *docker.Client, name string, c ctrNetd, kill bool) error {
	err := startNetdOf(ctx, cli, name, c)
	if err != nil && kill {
		cli.KillContainer(docker.KillContainerOptions{ID: name, Context: context.WithoutCancel(ctx)})
	}
	return err
}

// startContainer starts the container and checks systemd stays up, since a
// failing init is gone within a second. Docker gets bootMounts first,
// Podman takeCgroup after.
func startContainer(ctx context.Context, cli *docker.Client, name string, b bootSteps) error {
	err := cli.StartContainerWithContext(name, nil, ctx)
	var running *docker.ContainerAlreadyRunning
	if err != nil && !errors.As(err, &running) {
		err = fmt.Errorf("starting the container %s: %w", name, err)
		if strings.Contains(err.Error(), tunDevice) {
			return tunEngineError(err)
		}
		if strings.Contains(err.Error(), "cgroup") {
			return fmt.Errorf("%w\n%s", err, cgroupHint)
		}
		return err
	}
	if b.mounts && running == nil {
		if err := runBootMounts(ctx, cli, name, b.binds); err != nil {
			// Don't leave it waiting a minute.
			cli.KillContainer(docker.KillContainerOptions{ID: name, Context: context.WithoutCancel(ctx)})
			return err
		}
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second):
	}
	c, err := cli.InspectContainerWithOptions(docker.InspectContainerOptions{ID: name, Context: ctx})
	if err != nil {
		return err
	}
	if !c.State.Running {
		return exitedError(name, c.State, lastLog(ctx, cli, name))
	}
	if b.podman {
		if err := bootExec(ctx, cli, name, cgroupHandOverCmd, "moving the processes of the container %s out of its root cgroup"); err != nil {
			return err
		}
		if err := takeCgroup(ctx, cli, name); err != nil {
			return err
		}
	}
	if len(b.userLimits) > 0 {
		return runUserLimits(ctx, cli, name, b.userLimits)
	}
	return nil
}

// runUserLimits runs userLimitsCmd privileged (CAP_SYS_ADMIN for a writable
// copy of /proc/sys's mount, CAP_SYS_RESOURCE in the user namespace) from the
// read-only boot volume, so no machine binary gets them; as uid 0 by number,
// before netd and any login.
func runUserLimits(ctx context.Context, cli *docker.Client, name string, limits []string) error {
	x, err := cli.CreateExec(docker.CreateExecOptions{
		Container: name, Cmd: append(slices.Clip(userLimitsCmd), limits...), User: "0:0", Privileged: true,
		AttachStdout: true, AttachStderr: true, Context: ctx,
	})
	if err != nil {
		return fmt.Errorf("lowering the per-user limits in %s: %w", name, err)
	}
	var out HeadBuffer
	if err := cli.StartExec(x.ID, docker.StartExecOptions{OutputStream: &out, ErrorStream: &out, Context: ctx}); err != nil {
		return fmt.Errorf("lowering the per-user limits in %s: %w", name, err)
	}
	in, err := cli.InspectExec(x.ID)
	if err != nil {
		return fmt.Errorf("lowering the per-user limits in %s: %w", name, err)
	}
	if in.ExitCode != 0 {
		return fmt.Errorf("lowering the per-user limits in %s failed (exit %d): %s", name, in.ExitCode, strings.TrimSpace(out.String()))
	}
	return nil
}

// cgroupHandOverCmd runs ContainerHandOver on Podman, which starts systemd
// itself (on Docker bootMounts does it before systemd): the first process
// start runs in the machine.
var cgroupHandOverCmd = []string{bootVolumeDir + "/" + bootVolumeBin, "internal", "container-boot", "--cgroup"}

// bootExec runs cmd as uid 0 in the container; what is "doing X in the
// container %s".
func bootExec(ctx context.Context, cli *docker.Client, name string, cmd []string, what string) error {
	what = fmt.Sprintf(what, name)
	x, err := cli.CreateExec(docker.CreateExecOptions{
		Container: name, Cmd: cmd, User: "0:0", AttachStdout: true, AttachStderr: true, Context: ctx,
	})
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	var out HeadBuffer
	if err := cli.StartExec(x.ID, docker.StartExecOptions{OutputStream: &out, ErrorStream: &out, Context: ctx}); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	in, err := cli.InspectExec(x.ID)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if in.ExitCode != 0 {
		return fmt.Errorf("%s failed (exit %d): %s", what, in.ExitCode, strings.TrimSpace(out.String()))
	}
	return nil
}

// cgroupTakeover gives the machine's cgroup root to root. Rootless Podman with
// keep-id gives it to the host user, who is the machine user: without sudo it
// could move root's processes (sshd, logind, the tap client) into its own
// cgroup and freeze or kill them, or kill the machine (cgroup.kill). The
// cgroups below are systemd's. A no-op on Docker and rootful Podman.
var cgroupTakeover = []string{"sh", "-c", "chown 0:0 /sys/fs/cgroup /sys/fs/cgroup/*"}

// takeCgroup runs before netd and any login, so no user process exists yet.
func takeCgroup(ctx context.Context, cli *docker.Client, name string) error {
	x, err := cli.CreateExec(docker.CreateExecOptions{
		Container: name, Cmd: cgroupTakeover, User: "0:0", AttachStdout: true, AttachStderr: true, Context: ctx,
	})
	if err != nil {
		return fmt.Errorf("giving the container %s's cgroup to root: %w", name, err)
	}
	var out HeadBuffer
	if err := cli.StartExec(x.ID, docker.StartExecOptions{OutputStream: &out, ErrorStream: &out, Context: ctx}); err != nil {
		return fmt.Errorf("giving the container %s's cgroup to root: %w", name, err)
	}
	in, err := cli.InspectExec(x.ID)
	if err != nil {
		return fmt.Errorf("giving the container %s's cgroup to root: %w", name, err)
	}
	if in.ExitCode != 0 {
		return fmt.Errorf("giving the container %s's cgroup to root failed (exit %d): %s", name, in.ExitCode, strings.TrimSpace(out.String()))
	}
	return nil
}

// exitedError is the error of a container that exited right after start,
// with the engine's error, its last output and a cgroup hint if relevant.
func exitedError(name string, st docker.State, logs string) error {
	msg := fmt.Sprintf("the container %s exited right after it started (exit %d): systemd could not boot in it", name, st.ExitCode)
	if st.Error != "" {
		msg += ": " + st.Error
	}
	msg += logs
	if s := st.Error + logs; strings.Contains(s, "cgroup") || strings.Contains(s, "control group") {
		msg += "\n" + cgroupHint
	}
	return errors.New(msg)
}

// cgroupHint is for engines that cannot give a container its own cgroup with
// controllers, typically a dockerd in a container (DinD, Google Cloud
// Workstation) without delegated controllers.
const cgroupHint = "the engine cannot give the machine a cgroup2 cgroup of its own with controllers (docker run --rm --memory 256m --cpus 1 debian true fails there too). " +
	"A dockerd in a container (Docker in Docker, a Google Cloud Workstation) needs the controllers delegated: " +
	"no process left in its cgroup namespace's root (moved to a child cgroup, as docker:dind's entrypoint does) and all of cgroup.controllers in cgroup.subtree_control, before dockerd starts"

// runBootMounts runs bootMounts privileged, the only process ever with
// CAP_SYS_ADMIN in the container (see containerInit). As uid 0 by number: the
// machine's passwd may name another root. binds get nosuid,nodev.
func runBootMounts(ctx context.Context, cli *docker.Client, name string, binds []string) error {
	x, err := cli.CreateExec(docker.CreateExecOptions{
		Container: name, Cmd: append(slices.Clip(bootMounts), binds...), User: "0:0", Privileged: true,
		AttachStdout: true, AttachStderr: true, Context: ctx,
	})
	if err != nil {
		return fmt.Errorf("preparing the container %s for systemd: %w", name, err)
	}
	var out HeadBuffer // the machine's: may not end
	if err := cli.StartExec(x.ID, docker.StartExecOptions{OutputStream: &out, ErrorStream: &out, Context: ctx}); err != nil {
		return fmt.Errorf("preparing the container %s for systemd: %w", name, err)
	}
	in, err := cli.InspectExec(x.ID)
	if err != nil {
		return fmt.Errorf("preparing the container %s for systemd: %w", name, err)
	}
	if in.ExitCode != 0 {
		return fmt.Errorf("preparing the container %s for systemd failed (exit %d): %s", name, in.ExitCode, strings.TrimSpace(out.String()))
	}
	return nil
}

// dockerSeccomp is the profile as JSON itself, as Docker's API takes it (the CLI reads a file).
func dockerSeccomp(userns bool) (string, error) {
	var b bytes.Buffer
	if err := json.Compact(&b, seccompFor(userns)); err != nil {
		return "", fmt.Errorf("the seccomp profile: %w", err)
	}
	return b.String(), nil
}

// lastLog is the end of the container's output, for an error.
func lastLog(ctx context.Context, cli *docker.Client, name string) string {
	var out HeadBuffer
	err := cli.Logs(docker.LogsOptions{Context: ctx, Container: name, OutputStream: &out, ErrorStream: &out,
		Stdout: true, Stderr: true, Tail: "5"})
	if err != nil || out.String() == "" {
		return ""
	}
	return ":\n" + strings.TrimSpace(out.String())
}

// Boot starts the stopped container of m and its netd.
func (b DockerBackend) Boot(ctx context.Context, log io.Writer, m *Machine) error {
	ctx = b.bind(ctx)
	cli, err := dockerClient(ctx)
	if err != nil {
		return err
	}
	c, err := cli.InspectContainerWithOptions(docker.InspectContainerOptions{ID: m.Name, Context: ctx})
	if err != nil {
		return err
	}
	if c.HostConfig != nil {
		if err := checkVolumes(c.HostConfig.Binds); err != nil {
			return err
		}
	}
	if c.Config == nil {
		return fmt.Errorf("the engine tells nothing of the container %s's config", m.Name)
	}
	if c.State.Paused {
		// Paused by hand (docker pause): the engine refuses to start it.
		return cli.UnpauseContainer(m.Name)
	}
	// Only Docker containers made with containerInit wait for bootMounts.
	mounts := slices.Equal(c.Config.Entrypoint, containerInit)
	var binds []string
	if c.HostConfig != nil {
		binds = c.HostConfig.Binds
	}
	eng, err := EngineID(cli)
	if err != nil {
		return err
	}
	// The mode, as Resize may have changed it.
	mode := containerNetwork(eng, m.Name, c.Config.Labels)[SettingLabel("network")]
	k, err := kindOf(cli)
	if err != nil {
		return err
	}
	if err := checkTun(k); err != nil {
		return err
	}
	if !c.State.Running {
		// Limits follow the host now; failure only warns, the old ones still apply.
		if err := followHost(ctx, cli, m.Name, c.HostConfig, k); err != nil {
			fmt.Fprintf(log, "warning: %v\n", err)
		}
	}
	if err := startContainer(ctx, cli, m.Name, bootOf(mounts, k, binds)); err != nil {
		return err
	}
	if netdNetwork(mode) {
		// One that ran before keeps running, with its sessions.
		return startNetdOrKill(ctx, cli, m.Name, ctrNetdOf(mode, c.Config.Labels), !c.State.Running)
	}
	return nil
}

// Stop stops the container; STOPSIGNAL shuts systemd down. netd ends first so
// it does not restart the tap client in a container shutting down.
func (b DockerBackend) Stop(ctx context.Context, log io.Writer, name string) error {
	ctx = b.bind(ctx)
	cli, err := dockerClient(ctx)
	if err != nil {
		return err
	}
	if eng, err := EngineID(cli); err == nil {
		stopContainerNetd(eng, name)
	}
	// A paused container gets no signal: the engine would wait the whole
	// timeout and kill it. Continued, its systemd shuts down as usual.
	if c, err := cli.InspectContainerWithOptions(docker.InspectContainerOptions{ID: name, Context: ctx}); err == nil && c.State.Paused {
		if err := cli.UnpauseContainer(name); err != nil {
			fmt.Fprintf(log, "warning: continuing the paused container %s to stop it: %v\n", name, err)
		}
	}
	err = cli.StopContainerWithContext(name, dockerStopTimeout, ctx)
	var notRunning *docker.ContainerNotRunning
	if errors.As(err, &notRunning) {
		return nil
	}
	return err
}

func (b DockerBackend) Down(ctx context.Context, log io.Writer, name string) error {
	ctx = b.bind(ctx)
	cli, err := dockerClient(ctx)
	if err != nil {
		return err
	}
	eng, eerr := EngineID(cli)
	if eerr == nil {
		stopContainerNetd(eng, name)
	}
	err = cli.RemoveContainer(docker.RemoveContainerOptions{ID: name, Force: true, RemoveVolumes: true, Context: ctx})
	var missing *docker.NoSuchContainer
	if err != nil && !errors.As(err, &missing) {
		return err
	}
	if eerr == nil {
		removeContainerRun(eng, name)
		clearNetwork(eng, name)
	}
	pruneBootVolumes(ctx, cli, "")
	return nil
}

func (b DockerBackend) Exec(ctx context.Context, log io.Writer, name string, o ExecOptions) error {
	ctx = b.bind(ctx)
	cli, err := dockerClient(ctx)
	if err != nil {
		return err
	}
	x, err := cli.CreateExec(docker.CreateExecOptions{
		Container: name, Cmd: o.Command, User: o.User, WorkingDir: o.WorkDir,
		AttachStdin: o.Stdin != nil, AttachStdout: true, AttachStderr: true, Context: ctx,
	})
	if err != nil {
		return &MachineError{Args: append([]string{"exec", name}, o.Command...), Message: err.Error()}
	}
	stdout, stderr := o.Stdout, o.Stderr
	var collected HeadBuffer
	if stdout == nil && stderr == nil {
		stdout, stderr = io.Discard, &collected
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if err := cli.StartExec(x.ID, docker.StartExecOptions{InputStream: o.Stdin, OutputStream: stdout, ErrorStream: stderr, Context: ctx}); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &MachineError{Args: append([]string{"exec", name}, o.Command...), Message: err.Error()}
	}
	in, err := cli.InspectExec(x.ID)
	if err != nil {
		return err
	}
	if in.ExitCode != 0 {
		return &ExecError{Command: o.Command, Code: in.ExitCode, Output: strings.TrimSpace(collected.String())}
	}
	return nil
}

// NetworkMode is the engine's network mode of the container (always "none",
// see dockerConfig): the engine's word, not the label's.
func NetworkMode(ctx context.Context, name string) (string, error) {
	cli, err := dockerClient(ctx)
	if err != nil {
		return "", err
	}
	c, err := cli.InspectContainerWithOptions(docker.InspectContainerOptions{ID: name, Context: ctx})
	if err != nil {
		return "", err
	}
	if c.HostConfig == nil {
		return "", fmt.Errorf("the engine gives no host config of %s", name)
	}
	return c.HostConfig.NetworkMode, nil
}

// Stats asks the engine in parallel what the running containers use, with CPU
// relative to the machine's CPUs. Podman reports the container's first
// process's cgroup, which systemd leaves as init.scope, so on Podman the
// machine's cgroup tree is read instead (cgroupSample).
func (b DockerBackend) Stats(ctx context.Context, names []string) map[string]Usage {
	ctx = b.bind(ctx)
	out := map[string]Usage{}
	cli, err := dockerClient(ctx)
	if err != nil {
		return out
	}
	k, _ := kindOf(cli)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, name := range names {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, statsTimeout)
			defer cancel()
			cpus, limit := 0.0, int64(0)
			if c, err := cli.InspectContainerWithOptions(docker.InspectContainerOptions{ID: name, Context: ctx}); err == nil && c.HostConfig != nil {
				cpus = float64(c.HostConfig.NanoCPUs) / 1e9
				// As followHost set it; the label keeps the value at create.
				limit = c.HostConfig.Memory
			}
			if k.podman {
				var sample HeadBuffer
				err := b.Exec(ctx, io.Discard, name, ExecOptions{Command: cgroupSample, User: "root", Stdout: &sample})
				if err == nil {
					if u, ok := cgroupUsage(sample.String(), cpus, k.cpus); ok {
						u.LimitBytes = limit
						mu.Lock()
						out[name] = u
						mu.Unlock()
						return
					}
				}
			}
			s, err := quickStats(ctx, cli, name)
			if err != nil {
				ch := make(chan *docker.Stats, 1)
				go cli.Stats(docker.StatsOptions{ID: name, Stats: ch, Stream: false, Context: ctx})
				var ok bool
				if s, ok = <-ch; !ok || s == nil {
					return
				}
			}
			u := containerUsage(s, cpus)
			u.LimitBytes = limit
			mu.Lock()
			out[name] = u
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}

// quickGap is the time between quickStats's two samples.
var quickGap = 250 * time.Millisecond

// quickStats builds stats from two one-shot samples (Docker 20.10+) quickGap
// apart, the first as PreCPUStats: 250 ms instead of the engine's one second.
func quickStats(ctx context.Context, cli *docker.Client, name string) (*docker.Stats, error) {
	hc, base, err := engineHTTP(cli)
	if err != nil {
		return nil, err
	}
	sample := func() (*docker.Stats, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/containers/"+url.PathEscape(name)+"/stats?stream=false&one-shot=true", nil)
		if err != nil {
			return nil, err
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("stats of %s: %s", name, resp.Status)
		}
		var st docker.Stats
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&st); err != nil {
			return nil, err
		}
		return &st, nil
	}
	first, err := sample()
	if err != nil {
		return nil, err
	}
	if first.PreCPUStats.SystemCPUUsage != 0 {
		return first, nil // an engine without one-shot sampled twice itself
	}
	select {
	case <-time.After(quickGap):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	second, err := sample()
	if err != nil {
		return nil, err
	}
	second.PreCPUStats = first.CPUStats
	return second, nil
}

// cgroupSample prints the container's cgroup tree's memory, inactive file
// cache, and two timestamped CPU readings 0.5 s apart (ns, µs).
var cgroupSample = []string{"sh", "-c", "cd /sys/fs/cgroup && cat memory.current && grep '^inactive_file ' memory.stat && " +
	"date +%s%N && grep '^usage_usec ' cpu.stat && sleep 0.5 && date +%s%N && grep '^usage_usec ' cpu.stat"}

// cgroupUsage parses cgroupSample's output for a machine limited to cpus (0:
// all online); ok is false if it cannot.
func cgroupUsage(out string, cpus float64, online int) (u Usage, ok bool) {
	var n [6]int64
	f := strings.Fields(out)
	// memory, "inactive_file" N, t0, "usage_usec" U0, t1, "usage_usec" U1
	if len(f) != 9 || f[1] != "inactive_file" || f[4] != "usage_usec" || f[7] != "usage_usec" {
		return Usage{}, false
	}
	for i, s := range []string{f[0], f[2], f[3], f[5], f[6], f[8]} {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil || v < 0 {
			return Usage{}, false
		}
		n[i] = v
	}
	mem, inactive, t0, u0, t1, u1 := n[0], n[1], n[2], n[3], n[4], n[5]
	u.UsedBytes = mem
	if inactive > 0 && inactive < mem {
		u.UsedBytes -= inactive // as containerUsage
	}
	if cpus == 0 || online > 0 && cpus > float64(online) {
		cpus = float64(online)
	}
	if dt := t1 - t0; dt > 0 && u1 >= u0 && cpus > 0 {
		u.CPUPercent = min(float64(u1-u0)*1e3/float64(dt)/cpus*100, 100)
	}
	return u, true
}

// containerUsage is s's Usage for a container limited to cpus (0: all).
func containerUsage(s *docker.Stats, cpus float64) Usage {
	var u Usage
	online := float64(s.CPUStats.OnlineCPUs)
	if online == 0 {
		online = float64(len(s.CPUStats.CPUUsage.PercpuUsage))
	}
	if cpus == 0 || cpus > online {
		cpus = online
	}
	used := float64(s.CPUStats.CPUUsage.TotalUsage) - float64(s.PreCPUStats.CPUUsage.TotalUsage)
	system := float64(s.CPUStats.SystemCPUUsage) - float64(s.PreCPUStats.SystemCPUUsage)
	if used > 0 && system > 0 && cpus > 0 {
		// used/system·online is per CPU; divide by the machine's cpus.
		u.CPUPercent = min(used/system*online/cpus*100, 100)
	}
	mem := s.MemoryStats.Usage
	// Reclaimable cache does not count as in use (as docker stats).
	if f := s.MemoryStats.Stats.InactiveFile; f > 0 && f < mem {
		mem -= f
	} else if f := s.MemoryStats.Stats.TotalInactiveFile; f > 0 && f < mem {
		mem -= f
	}
	u.UsedBytes = int64(mem)
	return u
}

// Machines lists containers on every engine vmchamp knows, not only the run's.
func (DockerBackend) Machines(ctx context.Context) ([]Machine, error) { return DockerMachines(ctx) }

// paths of a container is its netd's runtime dir, if eng ("" unknown) is known.
func (DockerBackend) paths(m *Machine, eng string) MachinePaths {
	var p MachinePaths
	if eng != "" {
		p.Run, _ = containerRunDirRead(eng, m.Name)
	}
	return p
}
