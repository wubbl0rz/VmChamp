package settings

import (
	"bufio"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

func TestRows(t *testing.T) {
	h := Host{CPUs: 16, MemMiB: 32768, GitName: "A", GitEmail: "a@b"}
	s := Proposal(Defaults(h), h)
	rows := map[string]func(int){}
	var linux ui.Row
	for _, r := range Rows(&s, h) {
		rows[r.Label] = r.Move
		if r.Label == "linux" {
			linux = r
		}
	}
	// linux picks the family at its first version, version within it.
	if err := linux.Set("ubuntu"); err != nil || s.Distro != "ubuntu" {
		t.Errorf("typed ubuntu: %s, %v", s.Distro, err)
	}
	if rows["version"](1); s.Distro != "ubuntu24" {
		t.Errorf("version → from ubuntu: %s", s.Distro)
	}
	rows["version"](-1)
	if rows["version"](-1); s.Distro != "ubuntu22" {
		t.Errorf("version ← around from ubuntu: %s", s.Distro)
	}
	if rows["linux"](-1); s.Distro != "debian" {
		t.Errorf("linux ← from ubuntu22: %s", s.Distro)
	}
	if err := linux.Set("alma8"); err != nil || s.Distro != "alma8" {
		t.Errorf("typed alma8: %s, %v", s.Distro, err)
	}
	if rows["version"](1); s.Distro != "alma10" {
		t.Errorf("version → around from alma8: %s", s.Distro)
	}
	// The family arch starts at Arch Linux, CachyOS next.
	if err := linux.Set("arch"); err != nil || s.Distro != "arch" {
		t.Errorf("typed arch: %s, %v", s.Distro, err)
	}
	if rows["version"](1); s.Distro != "cachyos" {
		t.Errorf("version → from arch: %s", s.Distro)
	}
	if err := linux.Set("alma10"); err != nil {
		t.Fatal(err)
	}
	if err := linux.Set("centos7"); err == nil || s.Distro != "alma10" {
		t.Errorf("typed centos7: %s, %v", s.Distro, err)
	}
	if err := linux.Set("windows"); err == nil || s.Distro != "alma10" {
		t.Errorf("typed windows: %s, %v", s.Distro, err)
	}
	ps := Presets(h)
	s.CPUs, s.MemMiB = 3, 5000 // custom: → goes to the first size
	rows["size"](1)
	if s.CPUs != ps[0].CPUs || s.MemMiB != ps[0].MemMiB {
		t.Errorf("size → from custom: %d CPUs, %d MiB", s.CPUs, s.MemMiB)
	}
	s.DiskGiB = 22
	if rows["disk"](1); s.DiskGiB != 25 {
		t.Errorf("disk → from 22: %d", s.DiskGiB)
	}
	rows["disk"](-1)
	if s.DiskGiB != 20 {
		t.Errorf("disk ← from 25: %d", s.DiskGiB)
	}
	rows["disk"](-1)
	rows["disk"](-1)
	if s.DiskGiB != minDiskGiB {
		t.Errorf("disk below the least: %d", s.DiskGiB)
	}
	s.MemMiB = 2048
	if rows["memory"](-1); s.MemMiB != 1792 {
		t.Errorf("memory ← from 2 GiB: %d", s.MemMiB)
	}
	// The host has 32 GiB: 30 GiB at most, 2 GiB stay free.
	s.MemMiB = 29 << 10
	rows["memory"](1)
	if rows["memory"](1); s.MemMiB != 30<<10 {
		t.Errorf("memory → to the cap: %d", s.MemMiB)
	}
	if r := rowNamed(Rows(&s, h), "memory"); !strings.HasPrefix(r.Note(), "max") {
		t.Errorf("memory at the cap: note %q", r.Note())
	}
	if err := rowNamed(Rows(&s, h), "memory").Set("31g"); err == nil || s.MemMiB != 30<<10 {
		t.Errorf("typed 31g on a 32 GiB host: %d, %v", s.MemMiB, err)
	}
	// cpus: up to the host's 16, by → and typed.
	s.CPUs = 15
	rows["cpus"](1)
	if rows["cpus"](1); s.CPUs != 16 {
		t.Errorf("cpus → past the host's: %d", s.CPUs)
	}
	if err := rowNamed(Rows(&s, h), "cpus").Set("64"); err == nil || s.CPUs != 16 || !strings.Contains(err.Error(), "at most 16") {
		t.Errorf("typed 64 cpus on a 16 CPU host: %d, %v", s.CPUs, err)
	}
	if err := rowNamed(Rows(&s, h), "cpus").Set("12"); err != nil || s.CPUs != 12 {
		t.Errorf("typed 12 cpus: %d, %v", s.CPUs, err)
	}
	// disk: up to MaxDiskGiB, by → and typed.
	s.DiskGiB = MaxDiskGiB - 1
	rows["disk"](1)
	if rows["disk"](1); s.DiskGiB != MaxDiskGiB {
		t.Errorf("disk → past the most: %d", s.DiskGiB)
	}
	if err := rowNamed(Rows(&s, h), "disk").Set("20000"); err == nil || s.DiskGiB != MaxDiskGiB || !strings.Contains(err.Error(), "at most 2048 GiB") {
		t.Errorf("typed 20000 GiB: %d, %v", s.DiskGiB, err)
	}
	// memory typed: the cap holds as for →.
	if err := rowNamed(Rows(&s, h), "memory").Set("100000"); err == nil || s.MemMiB != 30<<10 {
		t.Errorf("typed 100000 MiB on a 32 GiB host: %d, %v", s.MemMiB, err)
	}
	git := s.GitName != ""
	if rows["git"](1); (s.GitName != "") == git {
		t.Error("git does not toggle")
	}
}

func rowNamed(rows []ui.Row, label string) ui.Row {
	for _, r := range rows {
		if r.Label == label {
			return r
		}
	}
	return ui.Row{}
}

// Every Linux is in exactly one family, or the form cannot reach it.
func TestFamilies(t *testing.T) {
	seen := map[string]int{}
	for _, f := range families {
		for _, d := range f.ds {
			seen[d.Name]++
		}
	}
	all := append(append([]*plan.Distro{}, plan.Distros...), plan.MoreDistros...)
	for _, d := range all {
		if seen[d.Name] != 1 {
			t.Errorf("%s is in %d families", d.Name, seen[d.Name])
		}
	}
	if len(seen) != len(all) {
		t.Errorf("families hold %d Linuxes, there are %d", len(seen), len(all))
	}
	for _, f := range guest.Families {
		for _, n := range f.Distros {
			if plan.DistroByName(n) == nil {
				t.Errorf("guest.Families %s: no Linux %s", f.Name, n)
			}
		}
	}
	// A feature's requires takes the settings' backends.
	if !slices.Equal(guest.RequireBackends, engine.Backends) {
		t.Errorf("guest.RequireBackends %v, engine.Backends %v", guest.RequireBackends, engine.Backends)
	}
	var names []string
	for _, f := range families {
		names = append(names, f.name)
	}
	if want := []string{"debian", "ubuntu", "fedora", "rhel", "arch"}; !slices.Equal(names, want) {
		t.Errorf("families %v, want %v", names, want)
	}
	// Arch Linux first, CachyOS (saved as cachyos) in its family.
	if a := families[len(families)-1]; !slices.Equal(a.ds, []*plan.Distro{plan.Arch, plan.CachyOS}) || plan.CachyOS.Name != "cachyos" {
		t.Errorf("arch family: %v", a.ds)
	}
}

// Without a git repo clone is shown but locked, off.
func TestCloneRow(t *testing.T) {
	for _, git := range []bool{false, true} {
		h := Host{CPUs: 8, MemMiB: 16384, Git: git}
		cur := Defaults(h)
		cur.Clone = true
		s := Proposal(cur, h)
		if s.Clone != git {
			t.Errorf("git %v: Proposal's clone %v", git, s.Clone)
		}
		r := rowNamed(Rows(&s, h), "clone")
		if r.Hidden != nil && r.Hidden() {
			t.Errorf("git %v: clone hidden", git)
		}
		switch {
		case git && r.Locked != nil:
			t.Errorf("git repo: clone locked, %q", r.Locked())
		case !git && (r.Locked == nil || r.Locked() != noGitNote):
			t.Error("no git repo: clone not locked as such")
		}
	}
}

// network cycles through what the backend offers, on both; a change of
// the backend to docker turns internet into all; closed stays closed.
func TestNetworkRow(t *testing.T) {
	h := Host{CPUs: 8, MemMiB: 16384, VMs: true, Vsock: true, Engine: true}
	s := Proposal(Defaults(h), h)
	rows := Rows(&s, h)
	network, backend := rowNamed(rows, "network"), rowNamed(rows, "backend")
	if s.Backend != engine.BackendVM || s.Network != engine.NetInternet || network.Hidden != nil {
		t.Fatalf("vm: %s %q, hidden %v", s.Backend, s.Network, network.Hidden != nil)
	}
	for _, want := range []string{"all", "filtered", "closed", "internet"} {
		if network.Move(1); s.Network != want {
			t.Errorf("vm → %q, want %q", s.Network, want)
		}
	}
	if network.Move(-1); s.Network != engine.NetClosed {
		t.Errorf("vm ← around: %q", s.Network)
	}
	network.Move(1) // internet
	// A container has internet too: it stays.
	if backend.Move(1); s.Backend != engine.BackendDocker || s.Network != engine.NetInternet {
		t.Errorf("to docker: %s %q", s.Backend, s.Network)
	}
	for _, want := range []string{"filtered", "closed", "all", "internet", "filtered", "closed"} {
		if network.Move(1); s.Network != want {
			t.Errorf("docker → %q, want %q", s.Network, want)
		}
	}
	if network.Move(1); s.Network != engine.NetAll {
		t.Errorf("docker → around: %q", s.Network)
	}
	if network.Move(-1); s.Network != engine.NetClosed {
		t.Errorf("docker ← around: %q", s.Network)
	}
	if err := network.Set("internet"); err != nil || s.Network != engine.NetInternet {
		t.Errorf("docker internet: %q, %v", s.Network, err)
	}
	network.Set("closed")
	for _, old := range []string{"lan", "proxy"} {
		if err := network.Set(old); err == nil || s.Network != engine.NetClosed {
			t.Errorf("docker %s: %q, %v", old, s.Network, err)
		}
	}
	// closed stays across the backends.
	if err := backend.Set("vm"); err != nil || s.Network != engine.NetClosed {
		t.Errorf("closed to vm: %q, %v", s.Network, err)
	}
	if err := backend.Set("docker"); err != nil || s.Network != engine.NetClosed {
		t.Errorf("closed to docker: %q, %v", s.Network, err)
	}
	if err := network.Set(" Filtered "); err != nil || s.Network != engine.NetFiltered {
		t.Errorf("typed filtered: %q, %v", s.Network, err)
	}
	// Back to vm, the network stays; internet too, to docker.
	if err := backend.Set("vm"); err != nil || s.Network != engine.NetFiltered {
		t.Errorf("to vm: %q, %v", s.Network, err)
	}
	if err := network.Set("internet"); err != nil || s.Network != engine.NetInternet {
		t.Errorf("vm internet: %q, %v", s.Network, err)
	}
	if err := backend.Set("docker"); err != nil || s.Network != engine.NetInternet {
		t.Errorf("typed docker: %q, %v", s.Network, err)
	}
	// kvm is no backend any more.
	if err := backend.Set("kvm"); err == nil || s.Backend != engine.BackendDocker {
		t.Errorf("kvm: %s, %v", s.Backend, err)
	}
}

// vm is offered only where it runs; without vsock its network is
// internet, all or filtered, with a note: a change to vm drops closed.
func TestVMBackendRow(t *testing.T) {
	h := Host{CPUs: 8, MemMiB: 16384, Engine: true}
	s := Proposal(Defaults(h), h)
	if s.Backend != engine.BackendDocker {
		t.Errorf("without VMs: %s", s.Backend)
	}
	rows := Rows(&s, h)
	if r := rowNamed(rows, "backend"); r.Set != nil {
		if err := r.Set("vm"); err == nil || s.Backend != engine.BackendDocker {
			t.Errorf("vm without VMs: %s, %v", s.Backend, err)
		}
	}
	h.VMs = true
	s = Proposal(Defaults(h), h)
	rows = Rows(&s, h)
	network, backend := rowNamed(rows, "network"), rowNamed(rows, "backend")
	if s.Backend != engine.BackendVM || s.Network != engine.NetInternet || network.Note() != "closed needs vhost-device-vsock" {
		t.Errorf("vm without vsock: %s %q, note %q", s.Backend, s.Network, network.Note())
	}
	if err := backend.Set("docker"); err != nil {
		t.Fatal(err)
	}
	if err := network.Set("closed"); err != nil {
		t.Fatal(err)
	}
	if backend.Move(1); s.Backend != engine.BackendVM || s.Network != engine.NetInternet {
		t.Errorf("closed to vm without vsock: %s %q", s.Backend, s.Network)
	}
	if network.Move(1); s.Network != engine.NetAll {
		t.Errorf("vm → %q", s.Network)
	}
	if network.Move(1); s.Network != engine.NetFiltered {
		t.Errorf("vm → %q", s.Network)
	}
	if network.Move(1); s.Network != engine.NetInternet {
		t.Errorf("vm → around %q", s.Network)
	}
	if err := network.Set("closed"); err == nil || !strings.Contains(err.Error(), "vhost-device-vsock") {
		t.Errorf("vm closed without vsock: %v", err)
	}
	if err := network.Set("filtered"); err != nil {
		t.Errorf("vm filtered without vsock: %v", err)
	}
	h.Vsock = true
	s = Proposal(Defaults(h), h)
	rows = Rows(&s, h)
	network = rowNamed(rows, "network")
	if network.Note() != "" {
		t.Fatalf("vm with vsock: note %q", network.Note())
	}
	for _, want := range []string{"all", "filtered", "closed", "internet"} {
		if network.Move(1); s.Network != want {
			t.Errorf("vm with vsock → %q, want %q", s.Network, want)
		}
	}
}

func TestHostBackends(t *testing.T) {
	for _, tc := range []struct {
		h    Host
		want string
	}{
		{Host{}, "docker"},
		{Host{VMs: true}, "vm docker"},
		{Host{Engine: true}, "docker"},
	} {
		if got := strings.Join(tc.h.Backends(), " "); got != tc.want {
			t.Errorf("%+v: %s, want %s", tc.h, got, tc.want)
		}
	}
	if (Host{VMs: true}).NoMachines() || (Host{Engine: true}).NoMachines() || !(Host{}).NoMachines() {
		t.Error("NoMachines")
	}
}

// DefaultBackend: vm where it runs (whatever the engine), else docker.
func TestDefaultBackend(t *testing.T) {
	for _, tc := range []struct {
		h    Host
		want string
	}{
		{Host{VMs: true, Engine: true}, engine.BackendVM},
		{Host{VMs: true}, engine.BackendVM},
		{Host{VMs: true, Vsock: true}, engine.BackendVM},
		{Host{Engine: true, NoVMs: "no /dev/kvm"}, engine.BackendDocker},
		{Host{Engine: true, NoVMs: "no QEMU 7.2 or newer (this vmchamp has none built in for linux/arm64)"}, engine.BackendDocker},
		{Host{}, engine.BackendDocker},
	} {
		if got := DefaultBackend(tc.h); got != tc.want {
			t.Errorf("%+v: %s, want %s", tc.h, got, tc.want)
		}
		d := Defaults(tc.h)
		if d.Backend != tc.want || d.Network != engine.DefaultNetwork(tc.want) {
			t.Errorf("Defaults %+v: %s %s", tc.h, d.Backend, d.Network)
		}
	}
	// vm's default network is internet, also without vsock.
	if d := Defaults(Host{VMs: true}); d.Network != engine.NetInternet {
		t.Errorf("vm network %s", d.Network)
	}
}

// Without VMs the backend row names what the host lacks.
func TestBackendRowNoVMs(t *testing.T) {
	for _, tc := range []struct {
		h    Host
		want string
	}{
		{Host{CPUs: 4, Engine: true, NoVMs: "no /dev/kvm"}, "this host cannot run VMs (no /dev/kvm)"},
		{Host{CPUs: 4, Engine: true}, "this host cannot run VMs"},
		{Host{CPUs: 4, NoVMs: "no /dev/kvm"}, "this host can run no machines: no container engine, no VMs (no /dev/kvm)"},
	} {
		s := Proposal(Defaults(tc.h), tc.h)
		r := rowNamed(Rows(&s, tc.h), "backend")
		if r.Note == nil || r.Note() != tc.want {
			t.Errorf("%+v: note %q, want %q", tc.h, r.Note(), tc.want)
		}
	}
	h := Host{CPUs: 4, Engine: true, NoVMs: "no /dev/kvm"}
	s := Proposal(Defaults(h), h)
	if r := rowNamed(Rows(&s, h), "backend"); !strings.Contains(r.Help, "(no /dev/kvm)") {
		t.Errorf("help %q", r.Help)
	}
}

// The line mode's ? for network says that closed needs
// vsock on vm.
func TestAskNetworkHelp(t *testing.T) {
	var out strings.Builder
	n, err := askNetwork(context.Background(), bufio.NewReader(strings.NewReader("?\nall\n")), &out, engine.BackendVM, false, engine.NetInternet)
	if err != nil || n != engine.NetAll {
		t.Fatalf("%q, %v", n, err)
	}
	if !strings.Contains(out.String(), "on vm, closed needs vhost-device-vsock") {
		t.Errorf("help: %s", out.String())
	}
}

// The features are one row of the form: what is on, how many of how
// many, and a Sub of them all, by kind when there is more than one.
func TestFeatureRows(t *testing.T) {
	h := Host{Features: []FeatureChoice{{Name: "build", Summary: "b"}, {Name: "docker", Summary: "d"}, {Name: "mine", Summary: "m", User: true}}}
	s := Settings{Features: "build,gone"}
	rows := featureRows(&s, h)
	if len(rows) != 1 {
		t.Fatalf("%d rows", len(rows))
	}
	r := rows[0]
	if r.Label != "features" || r.Value() != "build gone" || r.Note() != "2 of 4" {
		t.Errorf("row %q %q %q", r.Label, r.Value(), r.Note())
	}
	var got []string
	for _, sr := range r.Sub {
		if sr.Heading != "" {
			got = append(got, "# "+sr.Heading)
		} else {
			got = append(got, sr.Label+" "+sr.Value())
		}
	}
	want := []string{"# shipped", "build yes", "docker no", "# yours", "mine no", "# not found", "gone yes"}
	if !slices.Equal(got, want) {
		t.Errorf("sub %q, want %q", got, want)
	}
	r.Sub[2].Move(1) // docker on
	if s.Features != "build,docker,gone" || r.Value() != "build docker gone" {
		t.Errorf("docker on: %s", s.Features)
	}
	if err := r.Set("none"); err != nil || r.Value() != "none" || r.Note() != "0 of 4" {
		t.Errorf("typed none: %v, %q", err, r.Value())
	}
	// Only shipped ones: no headings; none at all: no row.
	if rows := featureRows(&s, Host{Features: h.Features[:2]}); len(rows[0].Sub) != 2 {
		t.Errorf("headings with one kind: %d rows", len(rows[0].Sub))
	}
	if rows := featureRows(&s, Host{}); len(rows) != 0 {
		t.Errorf("no features: %d rows", len(rows))
	}
}
