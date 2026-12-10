package guest

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/netd"
)

// As vmchamp ls: used/total, one unit when both share it.
func TestUsedOf(t *testing.T) {
	for _, c := range []struct {
		free, total uint64
		want        string
	}{
		{1155, 1536, "381 MiB/1.5 GiB"},
		{1741, 1946, "205 MiB/1.9 GiB"},
		{8806, 10035, "1.2/9.8 GiB"},
		{300, 512, "212/512 MiB"},
		{600, 512, "0/512 MiB"},
	} {
		if got := usedOf(c.free, c.total); got != c.want {
			t.Errorf("%d free of %d: got %q, want %q", c.free, c.total, got, c.want)
		}
	}
}

func TestParseCmdline(t *testing.T) {
	got := parseCmdline(`root=/dev/vda rw quiet vmchamp.host=smol vmchamp.mounts=vmchamp:/.vmchamp,vol0:/work vmchamp.net=internet vmchamp.reclaim x="a b" ` + "\n")
	want := map[string]string{"root": "/dev/vda", "rw": "", "quiet": "", "vmchamp.host": "smol",
		"vmchamp.mounts": "vmchamp:/.vmchamp,vol0:/work", "vmchamp.net": "internet", "vmchamp.reclaim": "", "x": "a b"}
	if len(got) != len(want) {
		t.Errorf("got %q", got)
	}
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			t.Errorf("%s: got %q %v, want %q", k, g, ok, v)
		}
	}
	if len(parseCmdline("")) != 0 {
		t.Error("empty cmdline has parameters")
	}
}

func TestDefaultGateway(t *testing.T) {
	route := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"eth0\t0002000A\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n" +
		"eth0\t00000000\t0102000A\t0003\t0\t0\t0\t00000000\t0\t0\t0\n"
	if got := defaultGateway(route); got != "10.0.2.1" {
		t.Errorf("got %q", got)
	}
	if got := defaultGateway(strings.SplitN(route, "\n", 3)[0]); got != "" {
		t.Errorf("no default route: %q", got)
	}
}

func TestOSRelease(t *testing.T) {
	for in, want := range map[string][2]string{
		"NAME=\"Debian GNU/Linux\"\nPRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nID=debian\nVERSION_ID=\"13\"\n": {"Debian GNU/Linux 13 (trixie)", "debian 13"},
		"NAME='Arch Linux'\nID=arch\n": {"Arch Linux", "arch"},
		"":                             {"", ""},
	} {
		if p, s := osRelease(in); p != want[0] || s != want[1] {
			t.Errorf("%q: got %q %q, want %q", in, p, s, want)
		}
	}
}

func TestMountPoints(t *testing.T) {
	mi := "22 1 254:0 / / rw,relatime - ext4 /dev/vda rw\n" +
		"30 22 0:40 / /work rw,relatime - virtiofs vol0 rw\n" +
		"31 22 0:41 / /home/my\\040home rw - virtiofs vol1 rw\n"
	m := mountPoints(mi)
	for _, p := range []string{"/", "/work", "/home/my home"} {
		if !m[p] {
			t.Errorf("no %q in %v", p, m)
		}
	}
	if unescapeMount(`a\04`) != `a\04` || unescapeMount(`\134x`) != `\x` {
		t.Error("unescapeMount")
	}
}

func TestGuestVersion(t *testing.T) {
	for _, c := range []struct {
		bi   *debug.BuildInfo
		want string
	}{
		{nil, "dev"},
		{&debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, "dev"},
		{&debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "42e8f90c1a2b3c4d5e6f"}, {Key: "vcs.modified", Value: "true"}}}, "dev-42e8f90c1a2b-modified"},
		{&debug.BuildInfo{Main: debug.Module{Version: "v0.0.0-20261128-42e8f90c1a2b"}, Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "42e8f90c1a2b3c4d5e6f"}}}, "dev-42e8f90c1a2b"},
	} {
		if got := guestVersion(c.bi); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

// The network modes are engine's, the host alias netd's.
func TestInfoNetworkModes(t *testing.T) {
	for _, mode := range []string{engine.NetAll, engine.NetInternet, engine.NetFiltered, engine.NetClosed} {
		var in Info
		setNetwork(&in, mode, netd.Default.HostAlias().String(), "10.0.2.1")
		if in.Network.Mode != mode {
			t.Errorf("%s: unknown to vmchamp-info", mode)
		}
	}
}

// fakeMachine is a machine's files under a fake Root, and its CPUs,
// disk, build and environment.
func fakeMachine(t *testing.T, files map[string]string) {
	t.Helper()
	base := map[string]string{
		"/etc/os-release":           "PRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nID=debian\nVERSION_ID=\"13\"\n",
		"/etc/passwd":               "root:x:0:0:root:/root:/bin/bash\nmax:x:1000:1000::/home/max:/bin/bash\n",
		"/proc/meminfo":             "MemTotal:        4028500 kB\nMemFree:  100 kB\nMemAvailable:    3145728 kB\n",
		"/proc/sys/kernel/hostname": "the-host\n",
		"/proc/net/route":           "Iface\tDestination\tGateway\n eth0\t00000000\t0102000A\t0003\n",
		"/proc/self/mountinfo": "22 1 254:0 / / rw - ext4 /dev/vda rw\n" +
			"30 22 0:40 / /work rw - virtiofs vol0 rw\n31 22 0:41 / /home/max rw - virtiofs vol1 rw\n" +
			"32 22 0:42 / /.vmchamp ro - virtiofs vmchamp ro\n",
		"/.vmchamp/vmchamp":              "",
		"/usr/local/bin/vmchamp-open":    "",
		"/usr/local/bin/vmchamp-copy":    "",
		"/usr/local/bin/vmchamp-forward": "",
	}
	for k, v := range files {
		if v == "-" {
			delete(base, k)
			continue
		}
		base[k] = v
	}
	fakeRoot(t, base)
	for _, h := range []string{"open", "copy", "forward"} {
		os.Chmod(path("/usr/local/bin/vmchamp-"+h), 0o755)
	}
	oldCPU, oldFS, oldBI := numCPU, statFS, buildInfo
	t.Cleanup(func() { numCPU, statFS, buildInfo = oldCPU, oldFS, oldBI })
	numCPU = func() int { return 4 }
	statFS = func(string) (uint64, uint64, error) { return 40 << 30, 31 << 30, nil }
	buildInfo = func() *debug.BuildInfo {
		return &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "0123456789abcdef"}}}
	}
}

const vmCmdline = "root=/dev/vda rw vmchamp.host=smol vmchamp.mounts=vmchamp:/.vmchamp,vol0:/work,vol1:/home/max vmchamp.net=internet vmchamp.reclaim\n"

func TestGatherInfoVM(t *testing.T) {
	fakeMachine(t, map[string]string{
		"/proc/cmdline":             vmCmdline,
		InfoFile:                    "name=smol_x\nuser=max\nkind=vm\nkernel=own\nnetwork=internet\nmount=/work\nmount=/home/max\nbogus=1\n",
		"/proc/77/cmdline":          "/.vmchamp/vmchamp\x00internal\x00reclaimd\x00",
		"/proc/self/cmdline":        "x",
		"/sys/fs/cgroup/memory.max": "max\n",
		// Features: build installed; the others and the user's own
		// available (apt-get: they resolve here).
		"/usr/bin/apt-get":               "",
		AppliedFile:                      `{"features": {"build": {}}}`,
		UserFeaturesDir + "/search.toml": userFeature,
		CustomFile:                       "run_layer() {\n\t:\n}\n",
		CustomStateFile:                  "abc done\n",
	})
	in, err := GatherInfo()
	if err != nil {
		t.Fatal(err)
	}
	if in.Name != "smol_x" || in.Kind != "vm" || in.Engine != "" || in.Distro != "Debian GNU/Linux 13 (trixie)" || in.Version != "dev-0123456789ab" ||
		in.Network.Mode != "internet" || !in.Network.Internet || in.Network.LAN || in.Network.Host || in.Network.Gateway != "10.0.2.1" {
		t.Errorf("got %+v", in)
	}
	r := in.Resources
	if r.CPUs != 4 || r.MemTotalMiB != 3934 || r.MemAvailableMiB != 3072 || r.MemLimitMiB != 0 ||
		r.DiskTotalMiB != 40<<10 || r.DiskFreeMiB != 31<<10 || !r.Balloon || !r.Reclaimd {
		t.Errorf("resources %+v", r)
	}
	if len(in.Mounts) != 2 || in.Mounts[0] != (InfoMount{"/work"}) || in.Mounts[1] != (InfoMount{"/home/max"}) {
		t.Errorf("mounts %q", in.Mounts)
	}
	if len(in.Helpers) != 3 || in.Helpers[0].Command != "vmchamp-open" {
		t.Errorf("helpers %+v", in.Helpers)
	}
	var b bytes.Buffer
	if err := WriteInfo(&b, in, false, false, false); err != nil {
		t.Fatal(err)
	}
	want := `smol_x  vm · debian 13 · vmchamp dev-0123456789ab

    network     internet only
    gateway     10.0.2.1
    mounts      /work
                /home/max
    sudo        yes
    cpus        4
    memory      862 MiB/3.8 GiB · balloon, reclaimd
    disk        9.0/40.0 GiB
    features    build
    custom      /etc/vmchamp/custom.sh · run_user done
    available   chrome docker mise podman search (yours) vmchamp · more via vmchamp setup on the host
    helpers     vmchamp-open, vmchamp-copy, vmchamp-forward · each has --help
`
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
}

// A vm's mode is the one Setup recorded, which changes in place on a
// running machine (between internet, all and filtered), not its boot's.
func TestGatherInfoVMSwitched(t *testing.T) {
	fakeMachine(t, map[string]string{
		"/proc/cmdline": vmCmdline, // vmchamp.net=internet
		InfoFile:        "name=smol\nuser=max\nkind=vm\nkernel=own\nnetwork=filtered\nhost_alias=10.0.2.254\n",
	})
	in, err := GatherInfo()
	if err != nil {
		t.Fatal(err)
	}
	if in.Network.Mode != "filtered" || !in.Network.Rules || in.Network.HostAlias != "10.0.2.254" {
		t.Errorf("network %+v", in.Network)
	}
	// Without a record yet: the boot's.
	fakeMachine(t, map[string]string{"/proc/cmdline": vmCmdline, "/etc/vmchamp/hostname": "smol\n"})
	if in, err = GatherInfo(); err != nil || in.Network.Mode != "internet" {
		t.Errorf("without a record: %+v, %v", in, err)
	}
}

// A container: its engine's marker file tells Docker from Podman; the
// host's vm cmdline it sees (in a machine that is a vm) does not count.
func TestGatherInfoContainer(t *testing.T) {
	fakeMachine(t, map[string]string{
		"/proc/cmdline":                 vmCmdline,
		"/run/.containerenv":            "",
		InfoFile:                        "name=c\nuser=max\nkind=container\nkernel=host\nlinux=debian\nnetwork=all\nhost_alias=10.0.2.254\n",
		"/sys/fs/cgroup/memory.max":     "1073741824\n",
		"/sys/fs/cgroup/memory.current": "429496730\n",
		"/proc/self/mountinfo":          "1 0 0:1 / / rw - overlay overlay rw\n2 1 0:2 / /work rw - ext4 /dev/sda rw\n",
	})
	in, err := GatherInfo()
	if err != nil {
		t.Fatal(err)
	}
	if in.Kind != "container" || in.Engine != "podman" || in.Network.Mode != "all" || in.Network.HostAlias != "10.0.2.254" || !in.Network.Host ||
		in.Resources.Balloon || in.Resources.MemLimitMiB != 1024 || len(in.Mounts) != 1 || in.Mounts[0] != (InfoMount{Guest: "/work"}) || len(in.Helpers) != 3 {
		t.Errorf("got %+v", in)
	}
	var b bytes.Buffer
	if err := WriteInfo(&b, in, true, false, false); err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(b.Bytes(), &back); err != nil {
		t.Fatalf("%v: %s", err, b.String())
	}
	n := back["network"].(map[string]any)
	if back["kind"] != "container" || back["engine"] != "podman" || n["host_alias"] != "10.0.2.254" || n["host"] != true || back["vmchamp_version"] != "dev-0123456789ab" {
		t.Errorf("json: %s", b.String())
	}
	b.Reset()
	WriteInfo(&b, in, false, false, false)
	want := `c  podman container · debian 13 · vmchamp dev-0123456789ab

    network     all · host at 10.0.2.254
    gateway     10.0.2.1
    mounts      /work
    sudo        yes
    cpus        4 (shared)
    memory      409 MiB/1.0 GiB
    disk        9.0/40.0 GiB (shared)
    features    none
    helpers     vmchamp-open, vmchamp-copy, vmchamp-forward · each has --help
`
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
}

// The text of each network mode, with -v and without: one in full, of
// the others the lines that differ.
func TestWriteInfoText(t *testing.T) {
	// on: vm, or the engine of a container.
	base := func(on, mode string) *Info {
		in := &Info{Name: "a-rather-long-name", Kind: KindContainer, Engine: on, Distro: "Arch Linux", distroShort: "arch", Version: "v1.2.3", Sudo: true}
		in.Kernel = InfoKernelHost
		if on == KindVM {
			in.Kind, in.Engine, in.Kernel = KindVM, "", InfoKernelOwn
		}
		in.Resources.CPUs, in.Resources.MemTotalMiB, in.Resources.MemAvailableMiB = 2, 512, 300
		in.Resources.MemUsedMiB = 400
		setNetwork(in, mode, "10.0.3.254", "10.0.3.1")
		return in
	}
	text := func(on, mode string, verbose bool) string {
		t.Helper()
		var b bytes.Buffer
		if err := WriteInfo(&b, base(on, mode), false, verbose, false); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	want := `a-rather-long-name  vm · arch · vmchamp v1.2.3
a vmchamp machine; vmchamp-info --json says all of this for programs

    network     all · host at 10.0.3.254
                reaches the internet, the LAN and the host's 127.0.0.1 at 10.0.3.254
    gateway     10.0.3.1
                netd: the default route and DNS
    mounts      none
                kept when the machine is replaced; the rest of the disk is not
    sudo        yes
                sudo without a password (vmchamp setup: sudo)
    cpus        2
    memory      212/512 MiB
    features    none
                from the setting features= (vmchamp setup on the host), in a cached layer
`
	if got := text("vm", "all", true); got != want {
		t.Errorf("vm all -v: got:\n%s\nwant:\n%s", got, want)
	}
	for _, c := range []struct {
		on, mode string
		verbose  bool
		has      []string // whole lines, the next one too
	}{
		{"vm", "internet", false, []string{"\n    network     internet only\n    gateway     10.0.3.1\n    mounts      none\n    sudo", "\n    cpus        2\n    memory      212/512 MiB\n"}},
		{"docker", "filtered", false, []string{"a-rather-long-name  docker container · arch",
			"\n    network     filtered · rules (change them on the host: vmchamp filter)\n    host        10.0.3.254\n    gateway     10.0.3.1\n",
			"\n    cpus        2 (shared)\n    memory      400/512 MiB (shared)\n"}},
		{"", "closed", true, []string{"a-rather-long-name  container · arch", "\n    network     closed · no network\n                no network card\n    mounts      none\n", "vmchamp-info --json says"}},
		{"vm", "", false, []string{"\n    network     unknown (run vmchamp start on the host)\n    mounts      none\n"}},
	} {
		got := text(c.on, c.mode, c.verbose)
		for _, s := range c.has {
			if !strings.Contains(got, s) {
				t.Errorf("%s %s -v %v: no %q in:\n%s", c.on, c.mode, c.verbose, s, got)
			}
		}
	}
	// The JSON: kind, and engine only for a container's known one, by
	// the host's names.
	if EngineDocker != engine.KindDocker || EnginePodman != engine.KindPodman {
		t.Errorf("engines %q %q, the host's %q %q", EngineDocker, EnginePodman, engine.KindDocker, engine.KindPodman)
	}
	for on, want := range map[string]string{
		KindVM:       `"kind": "vm",`,
		EngineDocker: `"kind": "container",` + "\n" + `  "engine": "docker",`,
		"":           `"kind": "container",` + "\n" + `  "kernel"`,
	} {
		var b bytes.Buffer
		WriteInfo(&b, base(on, "internet"), true, false, false)
		if got := b.String(); !strings.Contains(got, want) || (on != EngineDocker && strings.Contains(got, `"engine"`)) || strings.Contains(got, `"backend"`) {
			t.Errorf("%q --json:\n%s", on, got)
		}
	}

	// -v explains the helpers, one line each.
	in := base("vm", "internet")
	in.Helpers = []InfoHelper{{Command: "vmchamp-copy", Usage: "... | vmchamp-copy", What: "puts its stdin into the host's clipboard"}}
	var b bytes.Buffer
	WriteInfo(&b, in, false, true, false)
	if !strings.HasSuffix(b.String(), "    helpers     vmchamp-copy · each has --help\n                ... | vmchamp-copy: puts its stdin into the host's clipboard\n") {
		t.Errorf("helpers -v:\n%s", b.String())
	}
}

func TestGatherInfoFilteredDocker(t *testing.T) {
	fakeMachine(t, map[string]string{
		"/.dockerenv": "",
		InfoFile:      "name=f\nuser=max\nkind=container\nkernel=host\nnetwork=filtered\nhost_alias=\n",
	})
	in, err := GatherInfo()
	if err != nil {
		t.Fatal(err)
	}
	if in.Kind != "container" || in.Engine != "docker" || in.Network.Internet || !in.Network.Rules ||
		strings.Contains(in.Network.Summary, "proxy at") || !strings.Contains(in.Network.Summary, "vmchamp filter") || in.Network.HostAlias != "" {
		t.Errorf("got %+v", in.Network)
	}
}

// A machine Setup has not recorded yet (one before vmchamp-info): a vm by
// its cmdline.
func TestGatherInfoUnrecorded(t *testing.T) {
	fakeMachine(t, map[string]string{"/proc/cmdline": vmCmdline, "/etc/vmchamp/hostname": "smol\n"})
	in, err := GatherInfo()
	if err != nil || in.Kind != "vm" || in.Engine != "" || in.Name != "smol" || in.Network.Mode != "internet" {
		t.Errorf("got %+v %v", in, err)
	}
}

func TestGatherInfoNotMachine(t *testing.T) {
	fakeMachine(t, map[string]string{"/.vmchamp/vmchamp": "-", "/proc/cmdline": "root=/dev/sda1 quiet\n"})
	if _, err := GatherInfo(); !errors.Is(err, ErrNotMachine) {
		t.Errorf("got %v", err)
	}
	// A Docker container that is no machine of vmchamp's.
	write(t, "/.dockerenv", "")
	if _, err := GatherInfo(); !errors.Is(err, ErrNotMachine) {
		t.Errorf("container: got %v", err)
	}
}

// A vm with nested says whether /dev/kvm is usable: by access, else
// the user in group kvm (the next login), else not; without the device
// that the host's nested is off. Without nested, or in a container,
// nothing of it.
func TestGatherInfoNested(t *testing.T) {
	old := kvmAccess
	t.Cleanup(func() { kvmAccess = old })
	for _, c := range []struct {
		info, group string
		dev, access bool
		kvm, line   string
	}{
		{"kind=vm\nkernel=own\nnested=yes\n", "kvm:x:993:max\n", true, true, KVMUsable, "nested      yes · /dev/kvm usable\n"},
		{"kind=vm\nkernel=own\nnested=yes\n", "kvm:x:993:other,max\n", true, false, KVMNextLogin, "nested      yes · /dev/kvm from the next login (group kvm)\n"},
		{"kind=vm\nkernel=own\nnested=yes\n", "kvm:x:993:maxi\n", true, false, KVMDenied, "nested      yes · /dev/kvm not usable (not in group kvm)\n"},
		{"kind=vm\nkernel=own\nnested=yes\n", "kvm:x:993:max\n", false, false, KVMMissing, "nested      yes · no /dev/kvm (the host's nested virtualization is off)\n"},
		{"kind=vm\nkernel=own\nnested=no\n", "kvm:x:993:max\n", true, true, "", ""},
	} {
		files := map[string]string{"/proc/cmdline": vmCmdline, InfoFile: "name=smol\nuser=max\n" + c.info, "/etc/group": c.group}
		if c.dev {
			files["/dev/kvm"] = ""
		}
		fakeMachine(t, files)
		kvmAccess = func(string) bool { return c.access }
		in, err := GatherInfo()
		if err != nil {
			t.Fatal(err)
		}
		if in.Nested != (c.kvm != "") || in.KVM != c.kvm {
			t.Errorf("%q: nested %v kvm %q, want %q", c.info, in.Nested, in.KVM, c.kvm)
		}
		var b bytes.Buffer
		if err := WriteInfo(&b, in, false, false, false); err != nil {
			t.Fatal(err)
		}
		if got := b.String(); (c.line == "" && strings.Contains(got, "nested")) || !strings.Contains(got, c.line) {
			t.Errorf("%q: got:\n%s", c.info, got)
		}
	}
}

// A container says whether it allows new user namespaces, as Setup
// recorded it; a vm, and a container without the record, say nothing.
func TestGatherInfoUserNS(t *testing.T) {
	for _, c := range []struct{ info, line string }{
		{"kind=container\nkernel=host\nuserns=no\n", "userns      no · unshare -U and rootless containers are refused\n"},
		{"kind=container\nkernel=host\nuserns=yes\n", "userns      yes · for a feature (podman, chrome)"},
		{"kind=container\nkernel=host\n", ""},
	} {
		fakeMachine(t, map[string]string{"/proc/cmdline": vmCmdline, "/run/.containerenv": "", InfoFile: "name=c\nuser=max\n" + c.info})
		in, err := GatherInfo()
		if err != nil {
			t.Fatal(err)
		}
		if (in.UserNS != nil) != (c.line != "") {
			t.Errorf("%q: userns %v", c.info, in.UserNS)
		}
		var b bytes.Buffer
		if err := WriteInfo(&b, in, false, false, false); err != nil {
			t.Fatal(err)
		}
		if got := b.String(); (c.line == "" && strings.Contains(got, "userns")) || !strings.Contains(got, c.line) {
			t.Errorf("%q: got:\n%s", c.info, got)
		}
	}
}
