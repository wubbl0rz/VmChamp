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

// A machine of the container backend is a container of the host's engine
// (NewClient: Docker, or Podman through its Docker API), made from the base
// image in that engine: no archive, no copy. It boots systemd like a VM.
// What only a VM can do (a disk of its own size, nested virtualization)
// it cannot: setup does not offer it. With NetAll and NetInternet it is
// on netd's network, as a vm (containernet.go), or, in NetAll without a
// tun device, on the engine's own, its sshd's port mapped to 127.0.0.1;
// with NetFiltered too (netd filters); with NetClosed it has no network
// at all (NetworkMode none) and no ports.

// DockerLabel ("true") marks the containers that are vmchamp's machines.
const DockerLabel = "vmchamp.machine"

// dockerStopTimeout is how long Stop gives systemd to shut down before
// the engine kills the container.
const dockerStopTimeout = 30

// A machine on Docker has no CAP_SYS_ADMIN, not even in the bounding set
// of what `docker exec` starts in it (an editor attaching as the user,
// say, and sudo in that): with it, root in the machine could mount a
// /proc of its own and write the host's sysctls (kernel.core_pattern), or
// a cgroup v1 hierarchy with a release_agent. A process gets the
// container's bounding set however it is started, and sudo gets all of
// it: dropping it in the entrypoint does not reach an exec. But Docker
// mounts the container's own cgroup tree (cgroupns private) read-only,
// where systemd cannot start; only Podman mounts it writable for an
// init (see dockerConfig), Docker only for a privileged container (Docker
// 26 knows no security option writable-cgroups). So the container waits
// in containerInit until vmchamp (startContainer) has run bootMounts in
// it with `docker exec --privileged`: one short process with the
// capability, which remounts the tree writable, and is gone before
// systemd starts. It is vmchamp's own static binary from a read-only
// volume, not the machine's (see containerboot.go). A container started
// otherwise (docker start) gives up after a minute.

// bootReady is the file bootMounts writes when it is done; /run is a new
// tmpfs at every start.
const bootReady = "/run/vmchamp-booted"

// containerInit is the workload on Docker: it waits for bootMounts, then
// starts systemd. Without CAP_SYS_ADMIN units' sandboxing (PrivateTmp=,
// ProtectSystem=, ...) is skipped and DynamicUser= units fail. An older
// systemd (Alma 8's 239) fails units with PrivateNetwork= instead of
// skipping it (systemd-hostnamed, -localed): a drop-in for all services
// turns it off. The base has an empty machine ID (plan.bootStep): a new
// container gets its own written into its layer, which it keeps over stop
// and start; systemd would mount a transient one over /etc/machine-id,
// and without one dbus-broker fails. Podman's systemd makes and keeps the
// machine ID itself. systemd starts with initArgs.
var containerInit = []string{"sh", "-c", "i=0; while [ ! -e " + bootReady + " ]; do " +
	"i=$((i+1)); if [ $i -gt 600 ]; then echo 'vmchamp: not started by vmchamp start, giving up' >&2; exit 1; fi; sleep 0.1; done; " +
	"grep -qx '[0-9a-f]\\{32\\}' /etc/machine-id 2>/dev/null || systemd-machine-id-setup >/dev/null 2>&1; " +
	"mkdir -p /run/systemd/system/service.d && printf '[Service]\\nPrivateNetwork=no\\n' > /run/systemd/system/service.d/vmchamp.conf; " +
	"exec /sbin/init " + strings.Join(initArgs, " ")}

// initArgs are systemd's arguments as PID 1: in a container its kernel
// command line too (systemd reads /proc/1/cmdline). No getty on the
// console: systemd-getty-generator starts one on a container's
// /dev/console, a login prompt in the output.
var initArgs = []string{"systemd.getty_auto=0"}

// ContainerRevLabel is on the containers of this vmchamp: one without it
// (or of another value) is of an older one, which start replaces. Bump
// ContainerRev when what a container gets from vmchamp at create changes.
const ContainerRevLabel = "vmchamp.container-rev"

// ContainerRev is ContainerRevLabel's value.
const ContainerRev = "2"

// DockerBackend is the backend of containers on the host's engine.
// The zero DockerBackend is on the engine of the run (UseEndpoint, else
// ResolveEndpoint); BackendOf a listed container is on the engine it
// was listed on (Machine.Engine).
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
	// dockerCli, if set (tests), is the client of every engine.
	dockerCli *docker.Client
	// dockerClis are the clients of this run, by Endpoint.Host.
	dockerClis = map[string]*docker.Client{}
)

// dockerClient connects to the engine of ctx (WithEndpoint, else the
// run's: UseEndpoint, ResolveEndpoint) once per run. It never uses the
// builder VM: a container machine is for hosts that cannot run VMs.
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
	// Not under the lock: engines asked at once (DockerMachines) must
	// not wait for one that hangs.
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

// DockerMachines returns vmchamp's containers on every engine it knows
// (KnownEndpoints): the run's (the error is its, none without an engine:
// ErrNoEngine), and those of the host's other sockets and the projects'
// settings that answer. Each has its Engine.
//
// The engines are asked at once: one that hangs costs at most
// otherEngineTimeout in all (the run's own engine is bound by ctx).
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

// dockerMachinesOn returns vmchamp's containers on the engine of ctx
// (dockerClient).
func dockerMachinesOn(ctx context.Context) ([]Machine, error) {
	cli, err := dockerClient(ctx)
	if err != nil {
		return nil, err
	}
	ep, _ := endpointFor(ctx)
	cs, err := cli.ListContainers(docker.ListContainersOptions{
		All: true, Filters: map[string][]string{"label": {DockerLabel + "=true"}}, Context: ctx,
	})
	if err != nil {
		return nil, fmt.Errorf("listing the containers: %w", err)
	}
	// For the mode Resize set (containerNetwork) and netd's port.
	eng := ""
	if len(cs) > 0 {
		if eng, err = EngineID(cli); err != nil {
			return nil, err
		}
	}
	ms := make([]Machine, 0, len(cs))
	for _, c := range cs {
		m := containerMachine(c)
		m.Labels = containerNetwork(eng, m.Name, m.Labels)
		netdPorts(&m, eng)
		m.Engine = ep
		ms = append(ms, m)
	}
	return ms, nil
}

// containerMachine is the Machine of container c: no ports of the
// engine's, its ssh port is its netd's (netdPorts).
func containerMachine(c docker.APIContainers) Machine {
	m := Machine{Image: c.Image, Labels: c.Labels, Backend: BackendContainer, State: containerState(c.State)}
	if len(c.Names) > 0 {
		m.Name = strings.TrimPrefix(c.Names[0], "/")
	}
	return m
}

// containerState is the engine's state of a container in Machine's words:
// running, stopped or what else it is.
func containerState(s string) string {
	switch s {
	case "running":
		return "running"
	case "created", "exited", "dead", "":
		return "stopped"
	}
	return s
}

// VM is the container name, its state as the engine inspects it: Docker's
// list is a view it updates only after a stop has returned (seen: running
// for some milliseconds after the stop), so a start right after a stop
// took the container for running, and its first exec failed with 409 "is
// not running". Inspect reads the container itself.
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
			// Again for the state inspect says.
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
	// memTotal is the engine host's memory in bytes (0: unknown);
	// memLimit: the engine can limit a container's (its cgroups have the
	// memory controller).
	memTotal int64
	memLimit bool
	// apparmor: the engine's host has AppArmor (a machine on Docker runs
	// unconfined: apparmorNote).
	apparmor bool
	boot     string // the boot volume (ensureBootVolume)
	// selinux: the engine labels containers (SELinux on its host): a
	// machine runs with label=disable (selinuxOpt).
	selinux bool
	// usernsRemap: Docker remaps root (userns-remap).
	usernsRemap bool
	// pingGroups: the machine's net.ipv4.ping_group_range (pingGroups);
	// "": the engine's default.
	pingGroups string
	// elsewhere: the engine's host name if it is not this host
	// (elsewhereOf); otherKernel: it runs on another kernel too (another
	// host, a VM); cgroup1: this host, the engine's, has no cgroup v2.
	// engineRefusal refuses those but an engine elsewhere on this kernel
	// (docker-outside-of-docker: sharesFiles).
	elsewhere   string
	otherKernel bool
	cgroup1     bool
}

// securityKind reads the engine's SecurityOptions (docker info):
// rootless, and whether it applies SELinux labels or AppArmor profiles.
func securityKind(opts []string) (rootless, selinux, apparmor bool) {
	for _, o := range opts {
		rootless = rootless || strings.Contains(o, "name=rootless")
		selinux = selinux || strings.Contains(o, "name=selinux")
		apparmor = apparmor || strings.Contains(o, "name=apparmor")
	}
	return rootless, selinux, apparmor
}

// selinuxOpt is a machine's SecurityOpt on an SELinux host. container_t
// would deny it what it needs: rootless Podman's /dev/net/tun (a bind
// mount of the host's node, tun_tap_device_t), the /work and home bind
// mounts (user_home_t, user_tmp_t; relabeling them with :z would change
// the user's own files on the host), and Docker's remount of
// /sys/fs/cgroup (cgroup_t). So no SELinux confinement for machines;
// seccomp, no CAP_SYS_ADMIN and the namespaces still apply.
const selinuxOpt = "label=disable"

// SELinuxNote is what status says when the engine cli labels containers
// (SELinux on its host), "" if it does not.
func SELinuxNote(cli *docker.Client) string {
	k, err := kindOf(cli)
	if err != nil {
		return ""
	}
	return selinuxNote(k)
}

func selinuxNote(k engineKind) string {
	if !k.selinux {
		return ""
	}
	return "SELinux on the engine's host: machines run with " + selinuxOpt + " (no SELinux confinement; seccomp, no SYS_ADMIN and the namespaces still apply)"
}

// HostNotes are what status says about the engine cli beside SELinux
// (SELinuxNote): AppArmor off for machines on Docker (apparmorNote) and
// what root in a machine is on a rootful engine (rootfulNote); none if
// it does not answer.
func HostNotes(cli *docker.Client) (apparmor, rootful string) {
	k, err := kindOf(cli)
	if err != nil {
		return "", ""
	}
	return apparmorNote(k), rootfulNote(k)
}

// apparmorNote is "" unless the engine is Docker on an AppArmor host:
// then its machines run unconfined. Docker's own profile
// (docker-default) denies mount also to the privileged exec of the boot
// step (bootMounts), an exec always gets the container's profile, and a
// profile of vmchamp's would need root on the host to load. What
// docker-default adds beside (no writes to /proc/sys and /sys, no ptrace
// across profiles) Docker's masked and read-only paths and no
// CAP_SYS_ADMIN mostly cover.
func apparmorNote(k engineKind) string {
	if !k.apparmor || k.podman {
		return ""
	}
	return "machines on Docker run without AppArmor (its profile forbids the boot step's mounts); seccomp, no SYS_ADMIN, the masked paths and the namespaces still apply"
}

// rootfulNote is "" unless the engine is rootful: then root in a machine
// is root on the host's files of /work and the home (a setuid file it
// leaves there is host root's), and a way out of the container lands as
// host root. A machine without sudo has no root in it.
func rootfulNote(k engineKind) string {
	if k.rootless {
		return ""
	}
	// status shows it under the label "rootful engine" (check.hostNoteItems).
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

// podmanStorageMount is an anonymous volume, removed with the machine,
// at plan.PodmanStorageDir: where the feature podman keeps the user's
// rootless storage. The machine's own root is the engine's overlayfs,
// on which Podman's overlay driver cannot put its layers (and
// fuse-overlayfs has no /dev/fuse); the volume is on the engine's disk.
// It starts with what the image has there (the feature's layer makes
// the user's dir).
var podmanStorageMount = docker.HostMount{Type: "volume", Target: plan.PodmanStorageDir}

// dockerConfig is the container of machine o on an engine of kind k: as
// a VM, systemd as its workload, the mounts, CPUs and memory, and its
// network: none of the engine's, but NET_ADMIN in its own network
// namespace, /dev/net/tun and the boot volume for the tap client in
// every mode (netd's in all but NetClosed, which has none; the mode
// changes in place).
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
	conf := &docker.Config{
		Image: o.Image, Hostname: o.Hostname, Labels: labels,
		// systemd tells a container by it (systemd-detect-virt).
		Env: []string{"container=docker"},
		// A tty, which the engine makes the container's /dev/console:
		// what is written to it is the container's output (`docker
		// logs`, Output). systemd as PID 1 puts its stdout and stderr on
		// /dev/null and writes its boot status ("[  OK  ] Started …",
		// failed units) and its early log only to /dev/console: without
		// a tty there is none and the output stays empty (its options
		// --show-status, --log-target=console change nothing of that).
		// The output is then one raw stream (Output reads it so).
		Tty: true,
	}
	labels[denyLogLabel] = o.DenyLog
	labels[rulesLabel] = o.RulesFile
	pids := int64(containerPids)
	host := &docker.HostConfig{
		Binds:        o.Volumes,
		Tmpfs:        map[string]string{"/run": "", "/run/lock": ""},
		CgroupnsMode: "private",
		NetworkMode:  "none",
		CapAdd:       []string{"NET_ADMIN"},
		// Device nodes are no machine's business; root could make one
		// for a host disk in /work or the home (the host's root opens
		// it). Podman's default set has no MKNOD anyway.
		CapDrop:   []string{"MKNOD"},
		Devices:   []docker.Device{{PathOnHost: tunDevice, PathInContainer: tunDevice, CgroupPermissions: "rwm"}},
		PidsLimit: &pids,
	}
	if k.boot == "" {
		return docker.CreateContainerOptions{}, errors.New("no boot volume")
	}
	host.Mounts = []docker.HostMount{bootVolumeMount(k.boot)}
	if k.podman {
		if k.seccomp == "" {
			return docker.CreateContainerOptions{}, errors.New("no seccomp profile for Podman")
		}
		// Its own default may allow vsock (see machineSeccomp).
		host.SecurityOpt = []string{"seccomp=" + k.seccomp}
		// Podman runs /sbin/init in its systemd mode, cgroups and all.
		conf.Cmd = append([]string{"/sbin/init"}, initArgs...)
		// nosuid,nodev in the machine (Docker's binds take no such
		// options: bootMounts remounts them there).
		host.Binds = nosuidBinds(o.Volumes)
		// Its systemd mode's /tmp would take up to half the host's memory.
		tmp := "rw,exec,nosuid,nodev,mode=1777"
		if n := tmpBytes(int64(o.MemMiB)<<20, k.memTotal); n > 0 {
			tmp += ",size=" + strconv.FormatInt(n>>10, 10) + "k"
		}
		host.Tmpfs["/tmp"] = tmp
		// As root: else with keep-id /sbin/init runs as the user's uid and
		// systemd dies ("Failed to allocate manager object"). keep-id still
		// maps the user's files to the user.
		conf.User = "root"
		if k.rootless {
			// Else the files of the mounts belong to root in the machine.
			host.UsernsMode = "keep-id"
		}
	} else {
		// No CAP_SYS_ADMIN: bootMounts mounts what systemd needs.
		conf.Entrypoint = containerInit
		// Docker's AppArmor profile forbids mount, also to bootMounts with
		// the capability: a privileged exec gets the container's profile.
		// So does Docker's default seccomp profile, which allows mount only
		// to a container with the capability: Podman's (machineSeccomp)
		// allows it, and denies vsock too. Without the capability, mount
		// fails all the same.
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

// Up creates and starts the container of o. o.Image is an image in the
// host's engine; the disk size and nested are a VM's.
func (b DockerBackend) Up(ctx context.Context, log io.Writer, o UpOptions) error {
	ctx = b.bind(ctx)
	if err := checkVolumes(o.Volumes); err != nil {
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
		// Made all the same: ping as the engine's default allows.
		fmt.Fprintf(log, "%v: ping in the machine only as the engine's default allows\n", err)
	}
	var unlock func()
	if k.boot, unlock, err = ensureBootVolume(ctx, cli, o.Image); err != nil {
		return err
	}
	if eng, err := EngineID(cli); err == nil {
		clearNetwork(eng, o.Name) // of a container of that name before
	}
	// Its ssh host key, pinned (hostkey.go): the public one a label,
	// the private one into the container before it first starts.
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
	err = createContainer(ctx, cli, o, k)
	if err == nil {
		// Those of older vmchamps, whose machines are gone.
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
	if err := startContainer(ctx, cli, o.Name, bootOf(!k.podman, k, o.Volumes)); err != nil {
		return err
	}
	if netdNetwork(o.Network) {
		return startNetdOf(ctx, cli, o.Name, ctrNetd{mode: o.Network, denyLog: o.DenyLog, rules: o.RulesFile})
	}
	return nil
}

// containerPids is a container machine's pids.max: room for builds and
// a browser, not for a fork bomb that takes the host's.
const containerPids = 16384

// containerMemMiB is a container machine's memory limit on an engine
// host with total bytes: all but what the host keeps for itself, 2 GiB
// or a quarter of a small host's; 0 if total is unknown.
func containerMemMiB(total int64) int {
	if total <= 0 {
		return 0
	}
	return int((total - min(2<<30, total/4)) >> 20)
}

// memSwapOf is the memory+swap limit of a container machine with the
// memory limit mem: twice it, what Docker and Podman make of a memory
// limit alone; set so that followHost can change both together (an
// update of the memory alone above the old memory+swap is refused).
func memSwapOf(mem int64) int64 { return 2 * mem }

// limitsUpdate is what of the limits of a container machine with the
// host config hc must change on an engine of kind k, as the engine's
// update API takes it (Memory, MemorySwap, PidsLimit); nil if nothing.
// They follow the host: the memory limit is containerMemMiB of the
// host's memory now (more RAM, a smaller host), pids containerPids. The
// memory is left as it is where the engine cannot limit it now (no
// memory controller) or does not say how much the host has. /tmp's size
// (Podman's tmpfs) is fixed when the container is made: it follows at
// the next new machine; on Docker container-boot sizes it at each start.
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

// followHost updates the limits of the stopped container name with the
// host config hc to what they are on this engine (of kind k) now
// (limitsUpdate), in place: the engine's update API, Docker's and
// Podman's compatible one alike.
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

// updateContainer posts body to the engine's update of the container
// name (POST /containers/NAME/update): go-dockerclient's UpdateContainer
// sends every field, zeros too, and has no PidsLimit.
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

// tmpBytes is the size of a container machine's /tmp (a tmpfs, so
// memory) with the memory limit mem bytes on a host with total: a quarter
// of mem, or of total without a limit, at least 256 MiB; 0 if both are
// unknown.
func tmpBytes(mem, total int64) int64 {
	if mem <= 0 {
		mem = total
	}
	if mem <= 0 {
		return 0
	}
	return max(mem/4, 256<<20)
}

// nosuidBinds are the binds vs (host:guest[:options]) with nosuid and
// nodev, for Podman, whose binds take them.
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

// bindTargets are the guest dirs of the binds vs (host:guest[:options]).
func bindTargets(vs []string) []string {
	var out []string
	for _, v := range vs {
		if f := strings.Split(v, ":"); len(f) >= 2 {
			out = append(out, f[1])
		}
	}
	return out
}

// bootSteps is what startContainer does in a container that just
// started: on Docker run bootMounts (mounts), with the bind mounts'
// guest dirs to make nosuid,nodev (binds); on Podman take the cgroup
// root (takeCgroup); on rootless Podman lower the per-user limits of the
// machine's user namespace to userLimits (userLimitsCmd).
type bootSteps struct {
	mounts     bool
	podman     bool
	binds      []string
	userLimits []string
}

// bootOf is the bootSteps of a container with the binds vs on an engine
// of kind k, bootMounts if mounts. The per-user limits only for the
// local rootless Podman: its user namespace is the user's, and the
// limits read here are the engine host's.
func bootOf(mounts bool, k engineKind, vs []string) bootSteps {
	b := bootSteps{mounts: mounts, podman: k.podman, binds: bindTargets(vs)}
	if k.podman && k.rootless && k.local() {
		b.userLimits = hostUserLimits()
	}
	return b
}

// createContainer creates the container of o on an engine of kind k.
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

// startNetdOf starts the netd of the running container name on cli's
// engine, its ssh forward on a free port.
func startNetdOf(ctx context.Context, cli *docker.Client, name string, c ctrNetd) error {
	eng, err := EngineID(cli)
	if err != nil {
		return err
	}
	return startContainerNetd(ctx, eng, name, c)
}

// startContainer starts the container name and makes sure systemd stays
// up: a container whose init fails is gone within a second. On Docker
// (b.mounts) it first runs bootMounts in it, which its init waits for;
// on Podman it takes the cgroup root (takeCgroup).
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
			// Not left waiting for a minute.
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
		if err := takeCgroup(ctx, cli, name); err != nil {
			return err
		}
	}
	if len(b.userLimits) > 0 {
		return runUserLimits(ctx, cli, name, b.userLimits)
	}
	return nil
}

// runUserLimits runs userLimitsCmd with limits in the container name,
// privileged (it needs CAP_SYS_ADMIN for a writable copy of /proc/sys's
// mount and CAP_SYS_RESOURCE of the machine's user namespace) from the
// read-only boot volume, so nothing of the machine's runs with them; as
// uid 0 by number. Before netd starts and before anyone logs in.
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

// cgroupTakeover makes root own the machine's cgroup root (its cgroup
// namespace's) and its files. Rootless Podman with keep-id gives them
// to the host user, who is the machine user: without sudo it could
// move root's processes (sshd, logind, the tap client) into a cgroup of
// its own and freeze or kill them, or kill the whole machine
// (cgroup.kill). The cgroups below are systemd's: root's, and the
// user's own delegated one (user@.service). It runs as root in the
// machine, which may chown them: the host user is mapped. A no-op where
// they are root's already (Docker, rootful Podman).
var cgroupTakeover = []string{"sh", "-c", "chown 0:0 /sys/fs/cgroup /sys/fs/cgroup/*"}

// takeCgroup runs cgroupTakeover in the container name, before netd
// starts and before anyone logs in: no process of the user's runs yet.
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

// exitedError is the error of a container name that stopped right after
// it started, in state st, with logs the end of its output (lastLog): the
// engine's own error first, then a hint for cgroups.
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

// cgroupHint is for an engine that cannot give a container its own
// cgroup with limits: typically a dockerd in a container (Docker in
// Docker, a Google Cloud Workstation) whose cgroup2 controllers are not
// delegated to it.
const cgroupHint = "the engine cannot give the machine a cgroup2 cgroup of its own with controllers (docker run --rm --memory 256m --cpus 1 debian true fails there too). " +
	"A dockerd in a container (Docker in Docker, a Google Cloud Workstation) needs the controllers delegated: " +
	"no process left in its cgroup namespace's root (moved to a child cgroup, as docker:dind's entrypoint does) and all of cgroup.controllers in cgroup.subtree_control, before dockerd starts"

// runBootMounts runs bootMounts in the container name, privileged: the
// only process in it ever with CAP_SYS_ADMIN (see containerInit). As uid
// 0 by number: the machine's /etc/passwd may say another root. binds are
// the guest dirs of its bind mounts, which it makes nosuid,nodev.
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

// dockerSeccomp is the profile of a machine with user namespaces
// (userns) or without (seccompFor) as Docker takes it: the JSON itself,
// not a path (the docker CLI reads the file).
func dockerSeccomp(userns bool) (string, error) {
	var b bytes.Buffer
	if err := json.Compact(&b, seccompFor(userns)); err != nil {
		return "", fmt.Errorf("the seccomp profile: %w", err)
	}
	return b.String(), nil
}

// lastLog is the end of what the container name printed, for an error.
func lastLog(ctx context.Context, cli *docker.Client, name string) string {
	var out HeadBuffer
	err := cli.Logs(docker.LogsOptions{Context: ctx, Container: name, OutputStream: &out, ErrorStream: &out,
		Stdout: true, Stderr: true, Tail: "5"})
	if err != nil || out.String() == "" {
		return ""
	}
	return ":\n" + strings.TrimSpace(out.String())
}

// Boot starts the stopped container of m: the engine picks a free port.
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
	// On Podman and of an older vmchamp: its init does without.
	mounts := slices.Equal(c.Config.Entrypoint, containerInit)
	var binds []string
	if c.HostConfig != nil {
		binds = c.HostConfig.Binds
	}
	eng, err := EngineID(cli)
	if err != nil {
		return err
	}
	// As Resize changed it, maybe.
	mode := containerNetwork(eng, m.Name, c.Config.Labels)[SettingLabel("network")]
	k, err := kindOf(cli)
	if err != nil {
		return err
	}
	if err := checkTun(k); err != nil {
		return err
	}
	if !c.State.Running {
		// The limits after the host's as it is now (more RAM, another
		// host): a warning only, the old ones still bound it.
		if err := followHost(ctx, cli, m.Name, c.HostConfig, k); err != nil {
			fmt.Fprintf(log, "warning: %v\n", err)
		}
	}
	if err := startContainer(ctx, cli, m.Name, bootOf(mounts, k, binds)); err != nil {
		return err
	}
	if netdNetwork(mode) {
		return startNetdOf(ctx, cli, m.Name, ctrNetdOf(mode, c.Config.Labels))
	}
	return nil
}

// Stop stops the container name: the image's STOPSIGNAL shuts systemd
// down. Its netd ends first, not to start the tap client again in a
// container that shuts down.
func (b DockerBackend) Stop(ctx context.Context, log io.Writer, name string) error {
	ctx = b.bind(ctx)
	cli, err := dockerClient(ctx)
	if err != nil {
		return err
	}
	if eng, err := EngineID(cli); err == nil {
		stopContainerNetd(eng, name)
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
		AttachStdout: true, AttachStderr: true, Context: ctx,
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
	if err := cli.StartExec(x.ID, docker.StartExecOptions{OutputStream: stdout, ErrorStream: stderr, Context: ctx}); err != nil {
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

// NetworkMode is the network mode the engine gives the container name:
// "none" for every one with the tun device and one of NetClosed (dockerConfig), the engine's word on what it
// does, not the label's.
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

// Stats asks the engine, in parallel, what the running containers names
// use, like a VM's: CPU of all the machine's CPUs together. Podman's
// numbers are those of the cgroup of the container's first process, which
// systemd leaves for init.scope (a few hundred KiB, under 1% CPU): on
// Podman the machine's own cgroup tree is read instead (cgroupSample).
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
				// As followHost set it (the label is the one it was made with).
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

// quickStats is the stats of container name from two one-shot samples
// (one-shot=true: Docker 20.10 and newer) quickGap apart, the first as
// the PreCPUStats: a quarter of a second, where the engine's own
// stream=false waits a second for its two.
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

// cgroupSample prints what a container's own cgroup tree (cgroupns
// private: its root) used: memory in use, the inactive file cache, and
// the CPU time at two moments half a second apart (ns, µs).
var cgroupSample = []string{"sh", "-c", "cd /sys/fs/cgroup && cat memory.current && grep '^inactive_file ' memory.stat && " +
	"date +%s%N && grep '^usage_usec ' cpu.stat && sleep 0.5 && date +%s%N && grep '^usage_usec ' cpu.stat"}

// cgroupUsage reads cgroupSample's out, of a machine limited to cpus (0:
// all of the host's online ones); ok is false for what it cannot read.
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

// containerUsage is the Usage of the sample s of a container limited to
// cpus (0: all of the host's).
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
		// Of one CPU: used/system·online; of the machine's: by cpus.
		u.CPUPercent = min(used/system*online/cpus*100, 100)
	}
	mem := s.MemoryStats.Usage
	// What the kernel can take back at once is not in use (as docker stats).
	if f := s.MemoryStats.Stats.InactiveFile; f > 0 && f < mem {
		mem -= f
	} else if f := s.MemoryStats.Stats.TotalInactiveFile; f > 0 && f < mem {
		mem -= f
	}
	u.UsedBytes = int64(mem)
	return u
}

// Machines of the container backend: DockerMachines, on every engine
// vmchamp knows (not only its own).
func (DockerBackend) Machines(ctx context.Context) ([]Machine, error) { return DockerMachines(ctx) }

// paths of a container on eng (BaseEngine, "" not known): its netd's
// runtime dir, if eng is known.
func (DockerBackend) paths(m *Machine, eng string) MachinePaths {
	var p MachinePaths
	if eng != "" {
		p.Run, _ = containerRunDirRead(eng, m.Name)
	}
	return p
}
