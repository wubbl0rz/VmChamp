package engine

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

func TestDockerConfig(t *testing.T) {
	o := UpOptions{
		Name: "vmchamp-p", Hostname: "p", Image: "vmchamp-base:abc",
		Labels:  map[string]string{ProjectLabel: "/p"},
		Volumes: []string{"/p:/work", "/h:/home/max"},
		SSHPort: 2222, CPUs: 2, MemMiB: 4096, DiskGiB: 50, Nested: true, Network: NetAll,
	}
	profile, err := dockerSeccomp(false)
	if err != nil || strings.ContainsAny(profile, "\n\t") || !strings.HasPrefix(profile, `{"defaultAction":`) {
		t.Fatalf("docker's seccomp profile: %.40q %v", profile, err)
	}
	c, err := dockerConfig(o, engineKind{seccomp: profile, boot: "vmchamp-boot-x"})
	if err != nil {
		t.Fatal(err)
	}
	conf, host := c.Config, c.HostConfig
	if c.Name != "vmchamp-p" || conf.Image != "vmchamp-base:abc" || conf.Hostname != "p" {
		t.Errorf("name, image, hostname: %+v", c)
	}
	// Docker: no CAP_SYS_ADMIN, not even for the init; it waits for
	// bootMounts, then starts systemd.
	if !slices.Equal(conf.Entrypoint, containerInit) || conf.Cmd != nil || !slices.Equal(host.CapAdd, []string{"NET_ADMIN"}) || host.Privileged ||
		!slices.Equal(host.SecurityOpt, []string{"apparmor=unconfined", "seccomp=" + profile}) || host.CgroupnsMode != "private" {
		t.Errorf("init: %+v %+v", conf, host)
	}
	init := containerInit[len(containerInit)-1]
	if !strings.HasPrefix(init, "i=0; while [ ! -e /run/vmchamp-booted ]; do ") || !strings.HasSuffix(init, "; exec /sbin/init systemd.getty_auto=0") ||
		strings.Contains(init, "mount") {
		t.Errorf("init: %s", init)
	}
	// A tty: the engine's /dev/console, where systemd writes its boot
	// status, the container's output (Output); no getty on it.
	if !conf.Tty || !slices.Equal(initArgs, []string{"systemd.getty_auto=0"}) {
		t.Errorf("tty %v, init args %q", conf.Tty, initArgs)
	}
	// The boot step: vmchamp's own binary, from the boot volume,
	// read-only; nothing of the image's.
	if !slices.Equal(bootMounts, []string{"/.vmchamp/vmchamp", "internal", "container-boot"}) {
		t.Errorf("boot mounts: %q", bootMounts)
	}
	if len(host.Mounts) != 2 || host.Mounts[0].Type != "volume" || host.Mounts[0].Source != "vmchamp-boot-x" || host.Mounts[0].Target != "/.vmchamp" ||
		!host.Mounts[0].ReadOnly || host.Mounts[0].VolumeOptions == nil || !host.Mounts[0].VolumeOptions.NoCopy {
		t.Errorf("boot volume: %+v", host.Mounts)
	}
	// Rootless Podman's storage: an anonymous volume (gone with the
	// machine), writable, with what the image has there.
	if len(host.Mounts) == 2 && (host.Mounts[1] != podmanStorageMount || podmanStorageMount.Source != "" || podmanStorageMount.Type != "volume" ||
		podmanStorageMount.Target != plan.PodmanStorageDir || podmanStorageMount.ReadOnly || podmanStorageMount.VolumeOptions != nil) {
		t.Errorf("podman storage volume: %+v", host.Mounts[1])
	}
	if _, err := dockerConfig(o, engineKind{boot: "b"}); err == nil {
		t.Error("docker without a seccomp profile")
	}
	if _, err := dockerConfig(o, engineKind{seccomp: profile}); err == nil {
		t.Error("docker without a boot volume")
	}
	if !slices.Contains(conf.Env, "container=docker") || host.Tmpfs["/run"] != "" || len(host.Tmpfs) != 2 {
		t.Errorf("container env, tmpfs: %v %v", conf.Env, host.Tmpfs)
	}
	// No MKNOD (device nodes in /work), a pids limit; sudo: setuid works.
	if !slices.Equal(host.CapDrop, []string{"MKNOD"}) || host.PidsLimit == nil || *host.PidsLimit != containerPids ||
		slices.Contains(host.SecurityOpt, "no-new-privileges") {
		t.Errorf("caps, pids, no-new-privileges: %v %v %v", host.CapDrop, host.PidsLimit, host.SecurityOpt)
	}
	if conf.Labels[UserNSLabel] != "false" || conf.Labels[NoNewPrivsLabel] != "false" {
		t.Errorf("userns, no-new-privileges labels: %v", conf.Labels)
	}
	// No network of the engine's, no port: netd's forward (not o.SSHPort).
	if host.PortBindings != nil || conf.ExposedPorts != nil || host.NetworkMode != "none" {
		t.Errorf("all: ports %v, exposed %v, network mode %q", host.PortBindings, conf.ExposedPorts, host.NetworkMode)
	}
	if !slices.Equal(host.Binds, o.Volumes) || host.NanoCPUs != 2e9 || host.Memory != 4096<<20 {
		t.Errorf("mounts, resources: %+v", host)
	}
	// Labels: vmchamp's machine, the project, what applies to a container.
	for k, v := range map[string]string{DockerLabel: "true", ProjectLabel: "/p", SettingLabel("cpus"): "2", SettingLabel("memory"): "4096", SettingLabel("persist"): "true", SettingLabel("network"): "all", ContainerRevLabel: ContainerRev} {
		if conf.Labels[k] != v {
			t.Errorf("label %s = %q, want %q", k, conf.Labels[k], v)
		}
	}
	for _, k := range []string{"disk", "nested"} {
		if _, ok := conf.Labels[SettingLabel(k)]; ok {
			t.Errorf("label %s on a container", k)
		}
	}

	// Podman: its own systemd mode; rootless keeps the user's uid.
	po := o
	po.Network = NetClosed // the tun device: TestDockerConfigNetworks
	c, err = dockerConfig(po, engineKind{podman: true, rootless: true, seccomp: "/c/podman-seccomp.json", boot: "vmchamp-boot-x"})
	if err != nil || !slices.Equal(c.Config.Cmd, []string{"/sbin/init", "systemd.getty_auto=0"}) || !c.Config.Tty || c.Config.Entrypoint != nil || c.HostConfig.UsernsMode != "keep-id" || c.Config.User != "root" {
		t.Errorf("podman: %+v %+v, %v", c.Config, c.HostConfig, err)
	}
	// Podman: the profile that denies vsock, as a path.
	if !slices.Equal(c.HostConfig.SecurityOpt, []string{"seccomp=/c/podman-seccomp.json"}) || c.Config.Labels[ContainerRevLabel] != ContainerRev ||
		len(c.HostConfig.Mounts) != 2 || c.HostConfig.Mounts[0].Source != "vmchamp-boot-x" || c.HostConfig.Mounts[1] != podmanStorageMount {
		t.Errorf("podman security opts, mounts: %v %+v", c.HostConfig.SecurityOpt, c.HostConfig.Mounts)
	}
	if _, err := dockerConfig(o, engineKind{podman: true, boot: "b"}); err == nil {
		t.Error("podman without a seccomp profile")
	}
	// Docker's init runs as root anyway: no user set.
	if c, _ := dockerConfig(o, engineKind{seccomp: profile, boot: "b"}); c.Config.User != "" {
		t.Errorf("docker: user %q", c.Config.User)
	}
	if _, err := dockerConfig(o, engineKind{rootless: true}); err == nil || !strings.Contains(err.Error(), "rootless") {
		t.Errorf("rootless Docker: %v", err)
	}
	// userns-remap: /work would be nobody's. Podman reports no such
	// thing, but its keep-id is no remap anyway.
	if _, err := dockerConfig(o, engineKind{usernsRemap: true, seccomp: profile, boot: "b"}); err == nil || !strings.Contains(err.Error(), "userns-remap") {
		t.Errorf("Docker with userns-remap: %v", err)
	}
	if _, err := dockerConfig(o, engineKind{usernsRemap: true, podman: true, rootless: true, seccomp: "/p", boot: "b"}); err != nil {
		t.Errorf("Podman: %v", err)
	}
}

// A container machine always has a pids limit and, where the engine
// limits memory, the host's memory but what the host keeps; /tmp a
// quarter of that (Podman's tmpfs, Docker's in bootMounts). Without
// sudo and setuid helpers: no-new-privileges. Podman's binds are
// nosuid,nodev (Docker's: bootMounts).
func TestDockerConfigLimits(t *testing.T) {
	const gib = int64(1) << 30
	o := UpOptions{Name: "n", Image: "i", Network: NetAll, Volumes: []string{"/p:/work", "/h:/home/max:ro"}}
	for _, k := range []engineKind{
		{seccomp: "{}", boot: "b", memTotal: 16 * gib, memLimit: true},
		{podman: true, rootless: true, seccomp: "/p.json", boot: "b", memTotal: 16 * gib, memLimit: true},
	} {
		c, err := dockerConfig(o, k)
		if err != nil {
			t.Fatal(err)
		}
		h := c.HostConfig
		if h.Memory != 14*gib || h.MemorySwap != 28*gib || c.Config.Labels[SettingLabel("memory")] != "14336" || h.PidsLimit == nil || *h.PidsLimit != 16384 {
			t.Errorf("podman %v: memory %d, labels %v, pids %v", k.podman, h.Memory, c.Config.Labels, h.PidsLimit)
		}
		if k.podman {
			if !slices.Equal(h.Binds, []string{"/p:/work:nosuid,nodev", "/h:/home/max:ro,nosuid,nodev"}) {
				t.Errorf("podman binds %q", h.Binds)
			}
			if h.Tmpfs["/tmp"] != "rw,exec,nosuid,nodev,mode=1777,size=3670016k" {
				t.Errorf("podman /tmp %q", h.Tmpfs["/tmp"])
			}
		} else if !slices.Equal(h.Binds, o.Volumes) || h.Tmpfs["/tmp"] != "" {
			t.Errorf("docker binds %q, tmpfs %v", h.Binds, h.Tmpfs)
		}
		// A size from the settings stays.
		so := o
		so.MemMiB = 4096
		if c, _ := dockerConfig(so, k); c.HostConfig.Memory != 4*gib {
			t.Errorf("memory %d, want the 4 GiB asked", c.HostConfig.Memory)
		}
		// No memory controller: no limit, nothing to say.
		k.memLimit = false
		if c, _ := dockerConfig(o, k); c.HostConfig.Memory != 0 || c.Config.Labels[SettingLabel("memory")] != "" {
			t.Errorf("without the controller: memory %d", c.HostConfig.Memory)
		}
		k.memLimit = true
		nn := o
		nn.NoNewPrivs, nn.UserNS = true, true
		if c, _ := dockerConfig(nn, k); !slices.Contains(c.HostConfig.SecurityOpt, "no-new-privileges") ||
			c.Config.Labels[NoNewPrivsLabel] != "true" || c.Config.Labels[UserNSLabel] != "true" {
			t.Errorf("no-new-privileges: %v %v", c.HostConfig.SecurityOpt, c.Config.Labels)
		}
	}
	for _, c := range []struct {
		total int64
		want  int
	}{{16 * gib, 14 << 10}, {4 * gib, 3 << 10}, {64 * gib, 62 << 10}, {0, 0}} {
		if got := containerMemMiB(c.total); got != c.want {
			t.Errorf("containerMemMiB(%d) = %d, want %d", c.total, got, c.want)
		}
	}
	for _, c := range []struct{ mem, total, want int64 }{
		{8 * gib, 16 * gib, 2 * gib}, {0, 16 * gib, 4 * gib}, {512 << 20, 0, 256 << 20}, {0, 0, 0},
	} {
		if got := tmpBytes(c.mem, c.total); got != c.want {
			t.Errorf("tmpBytes(%d, %d) = %d, want %d", c.mem, c.total, got, c.want)
		}
	}
	if got := bindTargets([]string{"/p:/work", "/h:/home/max:ro", "bad"}); !slices.Equal(got, []string{"/work", "/home/max"}) {
		t.Errorf("bind targets %q", got)
	}
}

// filtered: netd's network, closed: none at all; no ports to bind
// either (TestDockerConfigNetworks: every mode).
func TestDockerConfigIsolated(t *testing.T) {
	for _, network := range []string{NetFiltered, NetClosed} {
		c, err := dockerConfig(UpOptions{Name: "vmchamp-p", Image: "i", SSHPort: 2222, Network: network}, engineKind{seccomp: "{}", boot: "b"})
		if err != nil {
			t.Fatal(err)
		}
		if c.HostConfig.NetworkMode != "none" || c.Config.ExposedPorts != nil || c.HostConfig.PortBindings != nil {
			t.Errorf("%s: network mode %q, exposed %v, bindings %v", network, c.HostConfig.NetworkMode, c.Config.ExposedPorts, c.HostConfig.PortBindings)
		}
		if c.Config.Labels[SettingLabel("network")] != network {
			t.Errorf("%s: labels %v", network, c.Config.Labels)
		}
		m := Machine{Labels: c.Config.Labels}
		if m.Isolated() != (network == NetClosed) || m.Filtered() != (network == NetFiltered) {
			t.Errorf("%s: Isolated %v, Filtered %v", network, m.Isolated(), m.Filtered())
		}
		// Its listing has no port: SSHPort 0, no panic.
		if m := containerMachine(docker.APIContainers{Names: []string{"/vmchamp-p"}, State: "running", Labels: c.Config.Labels}); m.SSHPort() != 0 || m.Isolated() != (network == NetClosed) {
			t.Errorf("%s listing: %+v", network, m)
		}
	}
}

func TestContainerMachine(t *testing.T) {
	m := containerMachine(docker.APIContainers{
		Names: []string{"/vmchamp-p"}, Image: "vmchamp-base:abc", State: "running",
		Labels: map[string]string{ProjectLabel: "/p"},
	})
	// Its ssh port is its netd's (netdPorts), none of the engine's.
	if m.Name != "vmchamp-p" || m.Backend != BackendContainer || !m.Running() || m.SSHPort() != 0 {
		t.Errorf("running: %+v", m)
	}
	m = containerMachine(docker.APIContainers{Names: []string{"/vmchamp-p"}, State: "exited"})
	if m.State != "stopped" || m.Running() || m.SSHPort() != 0 {
		t.Errorf("exited: %+v", m)
	}
	for in, want := range map[string]string{"created": "stopped", "dead": "stopped", "paused": "paused", "restarting": "restarting"} {
		if got := containerState(in); got != want {
			t.Errorf("containerState(%q) = %q, want %q", in, got, want)
		}
	}
}

// A Podman machine's usage, from its own cgroup tree (cgroupSample).
func TestCgroupUsage(t *testing.T) {
	// 78 MiB in use, 24 MiB of it inactive cache; 0.25 s of CPU in 0.5 s.
	out := "81788928\ninactive_file 25165824\n1000000000000\nusage_usec 1000000\n1000500000000\nusage_usec 1250000\n"
	u, ok := cgroupUsage(out, 0, 2)
	if !ok || u.UsedBytes != 56623104 || u.CPUPercent != 25 {
		t.Errorf("all CPUs: %+v %v", u, ok)
	}
	// Limited to one CPU: half of it.
	if u, _ := cgroupUsage(out, 1, 2); u.CPUPercent != 50 {
		t.Errorf("1 cpu: %+v", u)
	}
	for _, bad := range []string{"", "x", "1\ninactive_file 2\n3\nusage_usec 4\n5\n", "1\ninactive_file x\n3\nusage_usec 4\n5\nusage_usec 6\n"} {
		if _, ok := cgroupUsage(bad, 0, 2); ok {
			t.Errorf("%q read", bad)
		}
	}
}

func TestContainerUsage(t *testing.T) {
	var s docker.Stats
	s.PreCPUStats.CPUUsage.TotalUsage, s.CPUStats.CPUUsage.TotalUsage = 1e9, 2e9 // 1 s of CPU
	s.PreCPUStats.SystemCPUUsage, s.CPUStats.SystemCPUUsage = 0, 8e9             // 1 s on 8 CPUs
	s.CPUStats.OnlineCPUs = 8
	s.MemoryStats.Usage = 3 << 30
	s.MemoryStats.Stats.InactiveFile = 1 << 30
	// One CPU busy of the machine's 2: 50 %.
	if u := containerUsage(&s, 2); u.CPUPercent != 50 || u.UsedBytes != 2048<<20 {
		t.Errorf("2 cpus: %+v", u)
	}
	// No limit: of the host's 8.
	if u := containerUsage(&s, 0); u.CPUPercent != 12.5 {
		t.Errorf("no limit: %+v", u)
	}
	// Under 1 MiB (Podman's figure of init.scope): bytes, not 0.
	var small docker.Stats
	small.MemoryStats.Usage = 552960
	if u := containerUsage(&small, 2); u.UsedBytes != 552960 {
		t.Errorf("small: %+v", u)
	}
	// The first sample has no previous one: no CPU, no division by zero.
	var first docker.Stats
	if u := containerUsage(&first, 2); u.CPUPercent != 0 || u.UsedBytes != 0 {
		t.Errorf("first sample: %+v", u)
	}
}

// A container that stopped at once: the engine's error and, for cgroups
// (a dockerd in a container without delegated controllers), the hint.
func TestExitedError(t *testing.T) {
	err := exitedError("m", docker.State{ExitCode: 255}, "")
	if s := err.Error(); !strings.Contains(s, "exit 255") || strings.Contains(s, "cgroup") {
		t.Errorf("plain: %v", err)
	}
	err = exitedError("m", docker.State{ExitCode: 128, Error: `runc create failed: cannot enter cgroupv2 "/sys/fs/cgroup/docker" with domain controllers`}, "")
	if s := err.Error(); !strings.Contains(s, "runc create failed") || !strings.Contains(s, "delegated") {
		t.Errorf("engine error: %v", err)
	}
	err = exitedError("m", docker.State{ExitCode: 1}, ":\nFailed to create /init.scope control group: Read-only file system")
	if s := err.Error(); !strings.Contains(s, "control group") || !strings.Contains(s, "delegated") {
		t.Errorf("systemd's log: %v", err)
	}
}

func TestBackendNamed(t *testing.T) {
	for name, want := range map[string]string{"vm": BackendVM, "container": BackendContainer} {
		if b, err := BackendNamed(name); err != nil || b.Name() != want {
			t.Errorf("BackendNamed(%q) = %v, %v", name, b, err)
		}
	}
	for _, name := range []string{"docker", "lxc", "kvm", "smolvm", ""} {
		if _, err := BackendNamed(name); err == nil {
			t.Errorf("unknown backend %q must fail", name)
		}
	}
	if b := BackendOf(&Machine{Backend: BackendContainer}); b.Name() != BackendContainer {
		t.Errorf("BackendOf a container: %s", b.Name())
	}
	if b := BackendOf(&Machine{}); b.Name() != BackendVM {
		t.Errorf("BackendOf a machine without: %s", b.Name())
	}
}

// The seccomp profile Docker gets is the embedded one, compacted, with its
// rule against vsock.
func TestDockerSeccomp(t *testing.T) {
	for _, userns := range []bool{false, true} {
		profile, err := dockerSeccomp(userns)
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		if json.Unmarshal([]byte(profile), &a) != nil || json.Unmarshal(seccompFor(userns), &b) != nil || !reflect.DeepEqual(a, b) {
			t.Error("docker's profile is not the embedded one")
		}
		if !strings.Contains(profile, `"valueTwo":40`) {
			t.Error("no vsock rule")
		}
		if got := strings.Contains(profile, `"valueTwo":268435456`); got == userns {
			t.Errorf("userns %v: a rule against CLONE_NEWUSER %v", userns, got)
		}
	}
}

func TestPingGroups(t *testing.T) {
	for _, c := range []struct {
		gids []idMap
		want string
	}{
		// The usual: the user's gid 1000 (host 1000, the lowest), 65536
		// subgids: group 0 is host 100000, 65536 host 165535.
		{[]idMap{{0, 1000, 1}, {1, 100000, 65536}}, "1000 65536"},
		// The user's gid above the subgids' groups and host gids.
		{[]idMap{{0, 200000, 1}, {1, 100000, 65536}}, "0 200000"},
		// The user's gid above the subgids' groups, its host gid below
		// theirs: only its group.
		{[]idMap{{0, 1000, 1}, {1, 100000, 500}}, "1000 1000"},
		// Subgids in two ranges, the higher first.
		{[]idMap{{0, 1000, 1}, {1, 100000, 10}, {11, 50000, 65526}}, "1000 65536"},
		{nil, ""},
	} {
		if got := keepIDGroups(c.gids); got != c.want {
			t.Errorf("keepIDGroups(%v) = %q, want %q", c.gids, got, c.want)
		}
	}
	if !usernsRemapped([]string{"name=seccomp,profile=builtin", "name=userns"}) || usernsRemapped([]string{"name=rootless"}) {
		t.Error("usernsRemapped")
	}
	ctx := context.Background()
	for _, c := range []struct {
		k    engineKind
		want string
	}{{engineKind{}, allGroups}, {engineKind{podman: true}, allGroups}, {engineKind{usernsRemap: true}, ""}} {
		if g, err := pingGroups(ctx, nil, c.k); g != c.want || err != nil {
			t.Errorf("pingGroups(%+v) = %q, %v; want %q", c.k, g, err, c.want)
		}
	}
	o := UpOptions{Name: "n", Image: "i", Network: NetFiltered}
	c, err := dockerConfig(o, engineKind{seccomp: "{}", boot: "b", pingGroups: allGroups})
	if err != nil || !maps.Equal(c.HostConfig.Sysctls, map[string]string{"net.ipv4.ping_group_range": "0 2147483647"}) {
		t.Errorf("sysctls: %v %v", c.HostConfig.Sysctls, err)
	}
	if c, _ := dockerConfig(o, engineKind{seccomp: "{}", boot: "b"}); c.HostConfig.Sysctls != nil {
		t.Errorf("sysctls without pingGroups: %v", c.HostConfig.Sysctls)
	}
}
