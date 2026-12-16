package engine

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/netd"
)

// The network of each mode, on Docker and on Podman: every mode has no
// network of the engine's, NET_ADMIN, the tun device and the boot volume
// for the tap client (the mode changes in place). Never CAP_SYS_ADMIN.
func TestDockerConfigNetworks(t *testing.T) {
	kinds := map[string]engineKind{
		"docker": {seccomp: "{}", boot: "vmchamp-boot-x"},
		"podman": {podman: true, rootless: true, seccomp: "/p.json", boot: "vmchamp-boot-x"},
	}
	for kn, k := range kinds {
		for _, network := range []string{NetAll, NetInternet, NetFiltered, NetClosed} {
			o := UpOptions{Name: "vmchamp-p", Image: "i", Network: network, DenyLog: "/c/p.bridge.log"}
			c, err := dockerConfig(o, k)
			what := fmt.Sprintf("%s %s", kn, network)
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			conf, host := c.Config, c.HostConfig
			if slices.Contains(host.CapAdd, "SYS_ADMIN") || slices.Contains(host.CapAdd, "CAP_SYS_ADMIN") || host.Privileged {
				t.Errorf("%s: SYS_ADMIN: %v", what, host.CapAdd)
			}
			_, exposed := conf.ExposedPorts["22/tcp"]
			tun := slices.ContainsFunc(host.Devices, func(d docker.Device) bool {
				return d.PathOnHost == "/dev/net/tun" && d.PathInContainer == "/dev/net/tun"
			})
			bootVol := slices.ContainsFunc(host.Mounts, func(m docker.HostMount) bool { return m.Source == "vmchamp-boot-x" && m.ReadOnly })
			if host.NetworkMode != "none" || exposed || host.PortBindings != nil || !slices.Equal(host.CapAdd, []string{"NET_ADMIN"}) || !tun {
				t.Errorf("%s: mode %q, exposed %v, caps %v, tun %v", what, host.NetworkMode, exposed, host.CapAdd, tun)
			}
			if conf.Labels[denyLogLabel] != "/c/p.bridge.log" {
				t.Errorf("%s: labels %v", what, conf.Labels)
			}
			if !bootVol {
				t.Errorf("%s: no boot volume for the tap client: %+v", what, host.Mounts)
			}
		}
	}
	// Podman needs its boot volume for the tap client.
	if _, err := dockerConfig(UpOptions{Name: "n", Image: "i", Network: NetClosed}, engineKind{podman: true, seccomp: "/p.json"}); err == nil {
		t.Error("podman without a boot volume")
	}
}

func TestContainerNetdArgs(t *testing.T) {
	ep := Endpoint{Host: "tcp://e:2376"}
	w, _ := netd.ParseNetwork("10.0.3.0/24")
	c := ctrNetd{NetInternet, "/c/p.bridge.log", "/c/p.rules"}
	got := strings.Join(containerNetdArgs("vmchamp-p", "/run/vmchamp/abc", c, ep, w, 40000), " ")
	want := "internal netd --container vmchamp-p --engine tcp://e:2376 --network 10.0.3.0/24 --mode internet --forward-fd 3@127.0.0.1:40000=10.0.3.15:22 " +
		"--control /run/vmchamp/abc/netd.sock --log /run/vmchamp/abc/netd.log --deny-log /c/p.bridge.log --rules /c/p.rules" // the rules for a switch to filtered
	if got != want {
		t.Errorf("args\n got %s\nwant %s", got, want)
	}
	// filtered: its rules, read again by netd as it changes.
	c.mode = NetFiltered
	if got := strings.Join(containerNetdArgs("vmchamp-p", "/run/vmchamp/abc", c, ep, w, 40000), " "); !strings.Contains(got, " --mode filtered ") || !strings.HasSuffix(got, " --deny-log /c/p.bridge.log --rules /c/p.rules") {
		t.Errorf("filtered args: %s", got)
	}
	if c := ctrNetdOf(NetFiltered, map[string]string{denyLogLabel: "/d", rulesLabel: "/a"}); c != (ctrNetd{NetFiltered, "/d", "/a"}) {
		t.Errorf("ctrNetdOf %+v", c)
	}
	got = strings.Join(containerNetdArgs("n", "/r", ctrNetd{mode: NetAll}, Endpoint{Host: "unix:///s"}, netd.Default, 1), " ")
	if strings.Contains(got, "--deny-log") || !strings.Contains(got, "--mode all ") {
		t.Errorf("args without deny log: %s", got)
	}
	if containerRunName("docker:a", "n") == containerRunName("podman:h:/g", "n") {
		t.Error("the same runtime dir on two engines")
	}
}

// netdPorts: a running container gets its netd's forward port; without a netd it is
// NetdDown with none, as is a stopped one.
func TestNetdPorts(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	netd := map[string]string{SettingLabel("network"): NetInternet}
	m := Machine{Name: "vmchamp-p", State: "running", Labels: netd, Backend: BackendContainer}
	netdPorts(&m, "docker:x")
	if !m.NetdDown || m.HasSSH() || m.SSHPort() != 0 {
		t.Errorf("running, no netd: %+v", m)
	}
	m = Machine{Name: "vmchamp-p", State: "stopped", Labels: netd, Backend: BackendContainer}
	netdPorts(&m, "docker:x")
	if m.NetdDown {
		t.Errorf("stopped: %+v", m)
	}
	// In closed: no netd to miss, ssh by exec.
	closed := Machine{Name: "vmchamp-c", State: "running", Backend: BackendContainer,
		Labels: map[string]string{SettingLabel("network"): NetClosed}}
	netdPorts(&closed, "docker:x")
	if closed.NetdDown || !closed.HasSSH() || closed.SSHPort() != 0 {
		t.Errorf("closed: %+v", closed)
	}
	// A pidfile of no netd: down.
	run, err := containerRunDir("docker:x", "vmchamp-p")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(run, ctrNetdPid), "1\n")
	writeTestFile(t, filepath.Join(run, ctrSSHPort), "40000\n")
	m = Machine{Name: "vmchamp-p", State: "running", Labels: netd, Backend: BackendContainer}
	netdPorts(&m, "docker:x")
	if !m.NetdDown {
		t.Errorf("pid 1 taken for netd: %+v", m)
	}
}

// Every container needs the tun device: the daemon opens it, rootless
// Podman as this user.
func TestTunProblem(t *testing.T) {
	docker := engineKind{}
	podman := engineKind{podman: true, rootless: true}
	rootful := engineKind{podman: true}
	ok, none, ro := tunState{exists: true, rw: true}, tunState{}, tunState{exists: true}
	for _, tc := range []struct {
		k    engineKind
		st   tunState
		want string // in the error; "" none
	}{
		{docker, ok, ""},
		{docker, ro, ""},
		{docker, none, "container machines need /dev/net/tun, and this host has none: sudo modprobe tun"},
		{rootful, ro, ""},
		{rootful, none, "modprobe"},
		{podman, ro, "container machines on rootless Podman need /dev/net/tun readable and writable for you: sudo chmod 0666 /dev/net/tun"},
		{podman, none, "modprobe"},
		{podman, ok, ""},
	} {
		err := tunProblem(tc.k, tc.st)
		if (tc.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v %+v: %v, want %q", tc.k, tc.st, err, tc.want)
		}
		if d, h := tunStatus(tc.k, tc.st); (d == "") != (tc.want == "") || d != "" && h == "" {
			t.Errorf("%+v %+v: status %q %q", tc.k, tc.st, d, h)
		}
	}
	if d, h := tunStatus(podman, ro); !strings.Contains(d, "cannot start") || h != TunHint {
		t.Errorf("podman, tun not rw: %q %q", d, h)
	}
}

// A remote engine's error of a missing tun device says what to do there;
// others stay as they are.
func TestTunEngineError(t *testing.T) {
	err := tunEngineError(errors.New(`creating the container vmchamp-p: API error (500): error gathering device information while adding custom device "/dev/net/tun": no such file or directory`))
	if !strings.Contains(err.Error(), "\ncontainer machines need /dev/net/tun on the engine's host") || !strings.Contains(err.Error(), "sudo modprobe tun") {
		t.Errorf("tun: %v", err)
	}
	other := errors.New("creating the container vmchamp-p: no space left on device")
	if got := tunEngineError(other); got != other {
		t.Errorf("other: %v", got)
	}
	if tunEngineError(nil) != nil {
		t.Error("nil")
	}
}

func writeTestFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The mode Resize set overrides the container's label until Down.
func TestContainerNetwork(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	labels := map[string]string{SettingLabel("network"): NetInternet}
	if got := containerNetwork("docker:x", "vmchamp-p", labels); got[SettingLabel("network")] != NetInternet {
		t.Errorf("no record: %v", got)
	}
	if err := setNetwork("docker:x", "vmchamp-p", NetAll); err != nil {
		t.Fatal(err)
	}
	if got := containerNetwork("docker:x", "vmchamp-p", labels); got[SettingLabel("network")] != NetAll || labels[SettingLabel("network")] != NetInternet {
		t.Errorf("recorded all: %v (labels %v)", got, labels)
	}
	if got := containerNetwork("podman:h:/g", "vmchamp-p", labels); got[SettingLabel("network")] != NetInternet {
		t.Errorf("another engine: %v", got)
	}
	if err := setNetwork("docker:x", "vmchamp-p", NetClosed); err != nil {
		t.Fatal(err)
	}
	if got := containerNetwork("docker:x", "vmchamp-p", labels); got[SettingLabel("network")] != NetClosed {
		t.Errorf("recorded closed: %v", got)
	}
	clearNetwork("docker:x", "vmchamp-p")
	if got := containerNetwork("docker:x", "vmchamp-p", labels); got[SettingLabel("network")] != NetInternet {
		t.Errorf("cleared: %v", got)
	}
}

// On an SELinux host (the engine's SecurityOptions say name=selinux)
// every machine runs with label=disable, on Docker and on Podman;
// elsewhere none has it.
func TestDockerConfigSELinux(t *testing.T) {
	for _, tc := range []struct {
		opts                        []string
		rootless, selinux, apparmor bool
	}{
		{[]string{"name=seccomp,profile=builtin", "name=selinux"}, false, true, false},
		{[]string{"name=seccomp,profile=default", "name=rootless", "name=selinux"}, true, true, false},
		{[]string{"name=apparmor", "name=seccomp,profile=builtin", "name=cgroupns"}, false, false, true},
		{nil, false, false, false},
	} {
		if r, s, a := securityKind(tc.opts); r != tc.rootless || s != tc.selinux || a != tc.apparmor {
			t.Errorf("%q: rootless %v selinux %v apparmor %v", tc.opts, r, s, a)
		}
	}
	for _, k := range []engineKind{
		{seccomp: "{}", boot: "vmchamp-boot-x"},
		{podman: true, rootless: true, seccomp: "/p.json", boot: "vmchamp-boot-x"},
	} {
		for _, selinux := range []bool{false, true} {
			k.selinux = selinux
			for _, network := range []string{NetAll, NetClosed} {
				c, err := dockerConfig(UpOptions{Name: "n", Image: "i", Network: network, Volumes: []string{"/p:/work"}}, k)
				if err != nil {
					t.Fatal(err)
				}
				if got := slices.Contains(c.HostConfig.SecurityOpt, "label=disable"); got != selinux {
					t.Errorf("podman %v selinux %v %s: %v", k.podman, selinux, network, c.HostConfig.SecurityOpt)
				}
				// Never a relabel of the user's files.
				for _, b := range c.HostConfig.Binds {
					if strings.HasSuffix(b, ":z") || strings.HasSuffix(b, ":Z") || strings.Contains(b, ",z") || strings.Contains(b, ",Z") {
						t.Errorf("a relabeling bind: %s", b)
					}
				}
			}
		}
	}
	if d := selinuxNote(engineKind{selinux: true}); !strings.Contains(d, "label=disable") || !strings.Contains(d, "no SELinux confinement") {
		t.Errorf("note: %q", d)
	}
	if d := selinuxNote(engineKind{}); d != "" {
		t.Errorf("note without SELinux: %q", d)
	}
}

// status says when machines run without AppArmor (Docker on an AppArmor
// host), and that root in a machine is root on /work and the home on a
// rootful engine.
func TestHostNotes(t *testing.T) {
	defer func(os string) { hostOS = os }(hostOS)
	hostOS = "linux"
	if n := apparmorNote(engineKind{apparmor: true}); !strings.Contains(n, "without AppArmor") {
		t.Errorf("apparmor note: %q", n)
	}
	for _, k := range []engineKind{{}, {apparmor: true, podman: true}} {
		if n := apparmorNote(k); n != "" {
			t.Errorf("%+v: apparmor note %q", k, n)
		}
	}
	for _, k := range []engineKind{{}, {podman: true}} {
		if n := rootfulNote(k); !strings.Contains(n, "root on /work and its home") {
			t.Errorf("%+v: rootful note %q", k, n)
		} else if strings.Contains(n, "rootful engine") {
			// status's label says it already (VF-4: said twice).
			t.Errorf("%+v: rootful note names its label: %q", k, n)
		}
	}
	if n := rootfulNote(engineKind{podman: true, rootless: true}); n != "" {
		t.Errorf("rootless: %q", n)
	}
}

// guestNetwork keeps a machine's network while the host's networks
// leave it free; a container's is recorded until Down (clearNetwork).
func TestGuestNetwork(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	defer func(f func() []netip.Prefix) { hostNetworks = f }(hostNetworks)
	var host []netip.Prefix
	hostNetworks = func() []netip.Prefix { return host }
	p := netip.MustParsePrefix
	n := func(s string) netd.Network { w, _ := netd.ParseNetwork(s); return w }

	host = []netip.Prefix{p("192.168.1.0/24")}
	if w := guestNetwork(netd.Network{}); w != netd.Default {
		t.Errorf("a free host: %v", w)
	}
	host = []netip.Prefix{p("10.0.2.0/24"), p("172.17.0.0/16")} // inside a vmchamp machine
	w := guestNetwork(netd.Network{})
	if w != n("10.0.3.0/24") {
		t.Fatalf("a host on 10.0.2.0/24: %v", w)
	}
	host = nil // it moved: the machine keeps its network
	if got := guestNetwork(w); got != w {
		t.Errorf("kept: %v", got)
	}
	host = []netip.Prefix{p("10.0.3.0/24")}
	if got := guestNetwork(w); got != netd.Default {
		t.Errorf("taken now: %v", got)
	}

	if got := containerSubnet("docker:x", "vmchamp-p"); got.Valid() {
		t.Errorf("none recorded: %v", got)
	}
	if err := setContainerFile("docker:x", "vmchamp-p", subnetExt, w.String()); err != nil {
		t.Fatal(err)
	}
	if got := containerSubnet("docker:x", "vmchamp-p"); got != w {
		t.Errorf("recorded: %v", got)
	}
	if got := containerSubnet("podman:x", "vmchamp-p"); got.Valid() {
		t.Errorf("another engine's: %v", got)
	}
	clearNetwork("docker:x", "vmchamp-p")
	if got := containerSubnet("docker:x", "vmchamp-p"); got.Valid() {
		t.Errorf("after clearNetwork: %v", got)
	}
}
