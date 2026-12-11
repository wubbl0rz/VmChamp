package settings

import (
	"bufio"
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Each row's ←→ (space as →), with values set as KEY=VALUE between them
// (the rows take no typing), applied in sequence: linux picks a family at
// its first version; a custom size moves to the next preset that covers
// it; the host (16 CPUs, 32 GiB) caps cpus and memory. Stops: TestRowStops.
func TestRows(t *testing.T) {
	h := Host{CPUs: 16, MemMiB: 32768, GitName: "A", GitEmail: "a@b"}
	s := Proposal(Defaults(h), h)
	s.Backend = engine.BackendVM // KEY=VALUE refuses sizes a container has none of
	move := func(d int) func(ui.Row) error { return func(r ui.Row) error { r.Move(d); return nil } }
	key := func(k, v string) func(ui.Row) error { return func(ui.Row) error { return s.Set(h, k, v) } }
	distro := func() any { return s.Distro }
	size := func() any { return [2]int{s.CPUs, s.MemMiB} }
	cpus := func() any { return s.CPUs }
	mem := func() any { return s.MemMiB }
	disk := func() any { return s.DiskGiB }
	at := func(d string) func() { return func() { s.Distro = d } }
	custom := func(c, m int) func() { return func() { s.CPUs, s.MemMiB = c, m } }
	for i, tc := range []struct {
		label string
		from  func()
		do    func(ui.Row) error
		err   string // in the error; "" none
		got   func() any
		want  any
	}{
		{"linux", nil, key("distro", "ubuntu"), "", distro, "ubuntu"},
		{"version", nil, move(1), "", distro, "ubuntu24"},
		{"linux", at("ubuntu22"), move(-1), "", distro, "debian"},
		{"linux", nil, key("distro", "alma8"), "", distro, "alma8"},
		{"linux", nil, move(1), "", distro, "arch"}, // from rhel
		{"linux", nil, key("distro", "arch"), "", distro, "arch"},
		{"version", nil, move(1), "", distro, "cachyos"}, // Arch Linux, CachyOS next
		{"linux", at("alma10"), key("distro", "centos7"), "centos7", distro, "alma10"},
		{"linux", nil, key("distro", "windows"), "windows", distro, "alma10"},
		{"size", custom(3, 5000), move(1), "", size, [2]int{4, 8192}},   // medium
		{"size", custom(3, 5000), move(-1), "", size, [2]int{2, 4096}},  // small
		{"size", custom(6, 8192), move(1), "", size, [2]int{8, 16384}},  // large
		{"size", custom(6, 8192), move(-1), "", size, [2]int{4, 8192}},  // medium
		{"size", custom(8, 4096), move(1), "", size, [2]int{8, 16384}},  // large: as many cpus, more memory
		{"size", custom(8, 4096), move(-1), "", size, [2]int{2, 4096}},  // small: medium has more memory
		{"size", custom(1, 4096), move(-1), "", size, [2]int{1, 4096}},  // none smaller
		{"size", custom(16, 4096), move(1), "", size, [2]int{16, 4096}}, // none bigger: max has 15 CPUs
		{"size", custom(3, 5000), move(0), "", size, [2]int{4, 8192}},   // space as →
		{"disk", func() { s.DiskGiB = 22 }, move(1), "", disk, 25},
		{"disk", nil, move(-1), "", disk, 20},
		{"memory", func() { s.MemMiB = 2048 }, move(-1), "", mem, 1792},
		{"memory", func() { s.MemMiB = 29 << 10 }, move(1), "", mem, 30 << 10},
		{"memory", nil, key("memory", "31g"), "at most", mem, 30 << 10},
		{"memory", nil, key("memory", "100000"), "at most", mem, 30 << 10},
		{"cpus", func() { s.CPUs = 16 }, key("cpus", "64"), "at most 16", cpus, 16},
		{"cpus", nil, key("cpus", "12"), "", cpus, 12},
		{"disk", func() { s.DiskGiB = MaxDiskGiB }, key("disk", "20000"), "at most 2048 GiB", disk, MaxDiskGiB},
	} {
		if tc.from != nil {
			tc.from()
		}
		err := tc.do(rowNamed(Rows(&s, h), tc.label))
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%d %s: error %v, want %q", i, tc.label, err, tc.err)
		}
		if got := tc.got(); got != tc.want {
			t.Errorf("%d %s: %v, want %v", i, tc.label, got, tc.want)
		}
	}
	// At the cap, memory says so.
	if r := rowNamed(Rows(&s, h), "memory"); s.MemMiB != 30<<10 || !strings.HasPrefix(r.Note(), "max") {
		t.Errorf("memory at the cap: note %q", r.Note())
	}
}

// The size row's note says the CPUs and memory of each size on the
// host as ←→ step through them: the fixed ones that fit, then max.
func TestSizeNotes(t *testing.T) {
	for _, tc := range []struct {
		h    Host
		want []string
	}{
		{Host{CPUs: 16, MemMiB: 32768}, []string{"small 2 CPUs, 4 GiB", "medium 4 CPUs, 8 GiB", "large 8 CPUs, 16 GiB", "max 15 CPUs, 21 GiB"}},
		{Host{CPUs: 6, MemMiB: 16384}, []string{"small 2 CPUs, 4 GiB", "medium 4 CPUs, 8 GiB", "max 5 CPUs, 10.5 GiB"}},
		{Host{CPUs: 2, MemMiB: 4096}, []string{"max 1 CPU, 2 GiB"}},
	} {
		s := Proposal(Defaults(tc.h), tc.h)
		s.Backend = engine.BackendVM
		r := rowNamed(Rows(&s, tc.h), "size")
		for range 4 {
			r.Move(-1)
		}
		var got []string
		for range tc.want {
			got = append(got, r.Value()+" "+r.Note())
			r.Move(1)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%d CPUs, %d MiB: %q, want %q", tc.h.CPUs, tc.h.MemMiB, got, tc.want)
		}
	}
}

// Each row's Ends agrees with its Move: at the first value ← changes
// nothing, at the last → nothing; elsewhere each changes the value.
func TestRowEnds(t *testing.T) {
	h := Host{CPUs: 16, MemMiB: 32768, VMs: true, Engine: true, Vsock: true, Git: true, GitName: "Me", GitEmail: "me@example.org",
		Features: []FeatureChoice{{Name: "docker"}, {Name: "mise"}}}
	s := Proposal(Defaults(h), h)
	s.Backend = engine.BackendVM
	var all []ui.Row
	for _, r := range Rows(&s, h) {
		all = append(append(all, r), r.Sub...)
	}
	n := 0
	for _, r := range all {
		if r.Move == nil || r.Sub != nil || r.Heading != "" || r.Hidden != nil && r.Hidden() {
			continue
		}
		if r.Ends == nil {
			t.Errorf("%s: no Ends", r.Label)
			continue
		}
		n++
		for _, d := range []int{1, -1} {
			for range 500 {
				first, last := r.Ends()
				end := last
				if d < 0 {
					end = first
				}
				v := r.Value()
				r.Move(d)
				if moved := r.Value() != v; moved == end {
					t.Errorf("%s at %q (first %v, last %v): %+d moved %v", r.Label, v, first, last, d, moved)
				}
				if end {
					break
				}
			}
		}
	}
	if n < 12 {
		t.Errorf("only %d rows checked", n)
	}
}

// Each row's note says in a few words what its value means and follows
// it; every help is short, one line on a terminal of 100 columns.
func TestRowNotes(t *testing.T) {
	h := Host{CPUs: 16, MemMiB: 32768, VMs: true, Engine: true, Vsock: true, Git: true, GitName: "Me", GitEmail: "me@example.org"}
	s := Proposal(Defaults(h), h)
	s.Backend, s.Network, s.NoSudo = engine.BackendVM, engine.NetAll, false
	rows := Rows(&s, h)
	for _, st := range []struct {
		label string
		d     int
		want  string
	}{
		{"backend", 1, "shares the host's kernel"},
		{"backend", -1, "own VM, own kernel"},
		{"network", -1, "everything allowed"},
		{"network", 1, "internet only, no LAN or host"},
		{"network", 1, "only what you allow"},
		{"network", 1, "no network at all"},
		{"sudo", 1, "sudo without password"},
		{"sudo", -1, "no root at all"},
		{"disk", 1, "can only grow"},
		{"nested", 1, "VMs inside, group kvm"},
		{"nested", -1, "no VMs inside"},
		{"clone", 1, "own repo, vmchamp pull"},
		{"clone", -1, "/work is this directory"},
		{"ssh_agent", 1, "your keys, via your ssh agent"},
		{"clipboard", 1, "vmchamp-copy, with a notice"},
		{"clipboard", -1, "vmchamp-copy, no notice"},
		{"clipboard", -1, "vmchamp-copy refused"},
		{"notify", 1, "notices on this host"},
		{"notify", -1, "no notices here"},
		{"git", -1, "none in the machine"},
		{"git", 1, "Me <me@example.org>"},
	} {
		r := rowNamed(rows, st.label)
		r.Move(st.d)
		if got := r.Note(); got != st.want || len([]rune(got)) > 30 {
			t.Errorf("%s %+d: note %q, want %q (at most 30)", st.label, st.d, got, st.want)
		}
	}
}

// The settings' rows take no typing, nor say what they would take: only
// setup's name row does (cmd/vmchamp); the rest is ←→ and space.
func TestRowsTakeNoTyping(t *testing.T) {
	feats := []FeatureChoice{{Name: "build", Summary: "b"}, {Name: "docker", Summary: "d"}, {Name: "mine", Summary: "m", User: true}}
	for _, h := range []Host{
		{CPUs: 16, MemMiB: 32768, VMs: true, Vsock: true, Engine: true, Git: true, GitName: "Me", GitEmail: "me@example.org", Features: feats},
		{CPUs: 4, MemMiB: 8192, Engine: true, Engines: []engine.Candidate{testDocker, testRootful, testPodman}, Features: feats},
		{CPUs: 4, MemMiB: 8192, VMs: true},
	} {
		for _, b := range h.Backends() {
			s := Proposal(Defaults(h), h)
			s.Backend = b
			var check func(rows []ui.Row)
			check = func(rows []ui.Row) {
				for _, r := range rows {
					if r.Set != nil || r.TypeHelp != "" {
						t.Errorf("%s on %s: Set %v, TypeHelp %q", r.Label, b, r.Set != nil, r.TypeHelp)
					}
					check(r.Sub)
				}
			}
			check(Rows(&s, h))
		}
	}
}

// Every row's ←→ stops at its first and last value (yes/no: ← no, → yes,
// space toggles); a step past either end changes nothing.
func TestRowStops(t *testing.T) {
	h := Host{CPUs: 16, MemMiB: 32768, GitName: "A", GitEmail: "a@b", VMs: true, Engine: true, Git: true,
		Features: []FeatureChoice{{Name: "build", Summary: "b"}}}
	s := Proposal(Defaults(h), h)
	ps := Presets(h)
	if names := []string{ps[0].Name, ps[len(ps)-1].Name}; names[0] != "small" || names[1] != "max" {
		t.Fatalf("presets %v", ps)
	}
	small, top := ps[0], ps[len(ps)-1]
	for _, tc := range []struct {
		label string
		from  func()
		d     int
	}{
		{"linux", func() { s.Distro = "debian" }, -1},
		{"linux", func() { s.Distro = "arch" }, 1},
		{"version", func() { s.Distro = "ubuntu" }, -1},
		{"version", func() { s.Distro = "ubuntu22" }, 1},
		{"version", func() { s.Distro = "alma8" }, 1},
		{"size", func() { s.CPUs, s.MemMiB = small.CPUs, small.MemMiB }, -1},
		{"size", func() { s.CPUs, s.MemMiB = top.CPUs, top.MemMiB }, 1},
		{"cpus", func() { s.CPUs = 1 }, -1},
		{"cpus", func() { s.CPUs = 16 }, 1},
		{"memory", func() { s.MemMiB = minMemMiB }, -1},
		{"memory", func() { s.MemMiB = 30 << 10 }, 1},
		{"disk", func() { s.DiskGiB = minDiskGiB }, -1},
		{"disk", func() { s.DiskGiB = MaxDiskGiB }, 1},
	} {
		tc.from()
		before := s
		if rowNamed(Rows(&s, h), tc.label).Move(tc.d); !reflect.DeepEqual(s, before) {
			t.Errorf("%s %+d from the end: %+v, was %+v", tc.label, tc.d, s, before)
		}
	}
	s = Proposal(Defaults(h), h)
	rows := Rows(&s, h)
	for _, label := range []string{"sudo", "git", "ssh_agent", "nested", "clone", "build"} {
		r := rowNamed(rows, label)
		if r.Move == nil {
			t.Fatalf("%s: no row", label)
		}
		for _, step := range []struct {
			d    int
			want string
		}{{-1, "no"}, {-1, "no"}, {1, "yes"}, {1, "yes"}, {0, "no"}, {0, "yes"}} {
			if r.Move(step.d); r.Value() != step.want {
				t.Errorf("%s: Move(%d) %s, want %s", label, step.d, r.Value(), step.want)
			}
		}
	}
	clip := rowNamed(rows, "clipboard")
	for _, step := range []struct {
		d    int
		want string
	}{{1, "yes"}, {-1, "quiet"}, {-1, "no"}, {-1, "no"}, {1, "quiet"}, {0, "yes"}, {0, "yes"}} {
		if clip.Move(step.d); clip.Value() != step.want {
			t.Errorf("clipboard: Move(%d) %s, want %s", step.d, clip.Value(), step.want)
		}
	}
	if err := s.Set(h, "clipboard", " Quiet "); err != nil || s.Clipboard != ClipboardQuiet {
		t.Errorf("quiet: %v %v", s.Clipboard, err)
	}
	if err := s.Set(h, "clipboard", "maybe"); err == nil || s.Clipboard != ClipboardQuiet {
		t.Errorf("maybe: %v %v", s.Clipboard, err)
	}
	backend := rowNamed(rows, "backend")
	for _, step := range []struct {
		d    int
		want string
	}{{-1, "vm"}, {1, "container"}, {1, "container"}, {0, "container"}, {-1, "vm"}} {
		if backend.Move(step.d); s.Backend != step.want {
			t.Errorf("backend: Move(%d) %s, want %s", step.d, s.Backend, step.want)
		}
	}
}

// rowNamed is the row of rows labelled label, also in a row's Sub.
func rowNamed(rows []ui.Row, label string) ui.Row {
	for _, r := range rows {
		if r.Label == label {
			return r
		}
		if sr := rowNamed(r.Sub, label); sr.Label != "" {
			return sr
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
	// A feature's requires takes the kinds of the settings' backends.
	var kinds []string
	for _, b := range engine.Backends {
		if k := engine.CapsOf(b).Kind.String(); !slices.Contains(kinds, k) {
			kinds = append(kinds, k)
		}
	}
	if !slices.Equal(guest.RequireKinds, kinds) {
		t.Errorf("guest.RequireKinds %v, the backends' kinds %v", guest.RequireKinds, kinds)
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

// network goes through what the backend offers, on both, and stops at
// the first and the last; internet and closed stay across backends.
func TestNetworkRow(t *testing.T) {
	h := Host{CPUs: 8, MemMiB: 16384, VMs: true, Vsock: true, Engine: true}
	s := Proposal(Defaults(h), h)
	rows := Rows(&s, h)
	network, backend := rowNamed(rows, "network"), rowNamed(rows, "backend")
	if s.Backend != engine.BackendVM || s.Network != engine.NetInternet || network.Hidden != nil {
		t.Fatalf("vm: %s %q, hidden %v", s.Backend, s.Network, network.Hidden != nil)
	}
	for _, want := range []string{"filtered", "closed", "closed"} {
		if network.Move(1); s.Network != want {
			t.Errorf("vm → %q, want %q", s.Network, want)
		}
	}
	for _, want := range []string{"filtered", "internet", "all", "all"} {
		if network.Move(-1); s.Network != want {
			t.Errorf("vm ← %q, want %q", s.Network, want)
		}
	}
	network.Move(1) // back to internet
	// A container has internet too: it stays.
	if backend.Move(1); s.Backend != engine.BackendContainer || s.Network != engine.NetInternet {
		t.Errorf("to container: %s %q", s.Backend, s.Network)
	}
	for _, want := range []string{"filtered", "closed", "closed"} {
		if network.Move(1); s.Network != want {
			t.Errorf("container → %q, want %q", s.Network, want)
		}
	}
	for _, want := range []string{"filtered", "internet", "all", "all"} {
		if network.Move(-1); s.Network != want {
			t.Errorf("container ← %q, want %q", s.Network, want)
		}
	}
	if err := s.Set(h, "network", "internet"); err != nil || s.Network != engine.NetInternet {
		t.Errorf("container internet: %q, %v", s.Network, err)
	}
	s.Set(h, "network", "closed")
	if err := s.Set(h, "network", "nope"); err == nil || s.Network != engine.NetClosed {
		t.Errorf("container nope: %q, %v", s.Network, err)
	}
	// closed stays across the backends.
	if err := s.Set(h, "backend", "vm"); err != nil || s.Network != engine.NetClosed {
		t.Errorf("closed to vm: %q, %v", s.Network, err)
	}
	if err := s.Set(h, "backend", "container"); err != nil || s.Network != engine.NetClosed {
		t.Errorf("closed to container: %q, %v", s.Network, err)
	}
	if err := s.Set(h, "network", " Filtered "); err != nil || s.Network != engine.NetFiltered {
		t.Errorf("filtered: %q, %v", s.Network, err)
	}
	// Back to vm, the network stays; internet too, to container.
	if err := s.Set(h, "backend", "vm"); err != nil || s.Network != engine.NetFiltered {
		t.Errorf("to vm: %q, %v", s.Network, err)
	}
	if err := s.Set(h, "network", "internet"); err != nil || s.Network != engine.NetInternet {
		t.Errorf("vm internet: %q, %v", s.Network, err)
	}
	if err := s.Set(h, "backend", "container"); err != nil || s.Network != engine.NetInternet {
		t.Errorf("to container: %q, %v", s.Network, err)
	}
	// kvm is no backend any more.
	if err := s.Set(h, "backend", "kvm"); err == nil || s.Backend != engine.BackendContainer {
		t.Errorf("kvm: %s, %v", s.Backend, err)
	}
}

// vm is offered only where it runs; without vsock its network is
// internet, all or filtered, with a note: a change to vm drops closed.
func TestVMBackendRow(t *testing.T) {
	h := Host{CPUs: 8, MemMiB: 16384, Engine: true}
	s := Proposal(Defaults(h), h)
	if s.Backend != engine.BackendContainer {
		t.Errorf("without VMs: %s", s.Backend)
	}
	rows := Rows(&s, h)
	if r := rowNamed(rows, "backend"); r.Move != nil {
		t.Errorf("a backend to choose without VMs")
	}
	if err := s.Set(h, "backend", "vm"); err == nil || s.Backend != engine.BackendContainer {
		t.Errorf("vm without VMs: %s, %v", s.Backend, err)
	}
	h.VMs = true
	s = Proposal(Defaults(h), h)
	rows = Rows(&s, h)
	network, backend := rowNamed(rows, "network"), rowNamed(rows, "backend")
	if s.Backend != engine.BackendVM || s.Network != engine.NetInternet || network.Note() != "closed needs vhost-device-vsock" {
		t.Errorf("vm without vsock: %s %q, note %q", s.Backend, s.Network, network.Note())
	}
	if backend.Move(1); s.Backend != engine.BackendContainer {
		t.Fatalf("to container: %s", s.Backend)
	}
	if err := s.Set(h, "network", "closed"); err != nil {
		t.Fatal(err)
	}
	if backend.Move(-1); s.Backend != engine.BackendVM || s.Network != engine.NetInternet {
		t.Errorf("closed to vm without vsock: %s %q", s.Backend, s.Network)
	}
	if network.Move(1); s.Network != engine.NetFiltered {
		t.Errorf("vm → %q", s.Network)
	}
	if network.Move(1); s.Network != engine.NetFiltered {
		t.Errorf("vm → past the last %q", s.Network)
	}
	if err := s.Set(h, "network", "closed"); err == nil || !strings.Contains(err.Error(), "vhost-device-vsock") {
		t.Errorf("vm closed without vsock: %v", err)
	}
	if err := s.Set(h, "network", "filtered"); err != nil {
		t.Errorf("vm filtered without vsock: %v", err)
	}
	h.Vsock = true
	s = Proposal(Defaults(h), h)
	rows = Rows(&s, h)
	network = rowNamed(rows, "network")
	if network.Note() != networkNotes[s.Network] {
		t.Fatalf("vm with vsock: note %q", network.Note())
	}
	for _, want := range []string{"filtered", "closed", "closed"} {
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
		{Host{}, "container"},
		{Host{VMs: true}, "vm container"},
		{Host{Engine: true}, "container"},
	} {
		if got := strings.Join(tc.h.Backends(), " "); got != tc.want {
			t.Errorf("%+v: %s, want %s", tc.h, got, tc.want)
		}
	}
	if (Host{VMs: true}).NoMachines() || (Host{Engine: true}).NoMachines() || !(Host{}).NoMachines() {
		t.Error("NoMachines")
	}
}

// DefaultBackend: vm where it runs (whatever the engine), else container.
func TestDefaultBackend(t *testing.T) {
	for _, tc := range []struct {
		h    Host
		want string
	}{
		{Host{VMs: true, Engine: true}, engine.BackendVM},
		{Host{VMs: true}, engine.BackendVM},
		{Host{VMs: true, Vsock: true}, engine.BackendVM},
		{Host{Engine: true, NoVMs: "no /dev/kvm"}, engine.BackendContainer},
		{Host{Engine: true, NoVMs: "no QEMU 7.2 or newer (this vmchamp has none built in for linux/arm64)"}, engine.BackendContainer},
		{Host{}, engine.BackendContainer},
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
	if r := rowNamed(Rows(&s, h), "backend"); !strings.Contains(r.Note(), "(no /dev/kvm)") {
		t.Errorf("note %q", r.Note())
	}
}

// The line mode's ? for network says that closed needs
// vsock on vm.
func TestAskNetworkHelp(t *testing.T) {
	var out strings.Builder
	n, until, err := askNetwork(context.Background(), bufio.NewReader(strings.NewReader("?\nall\n")), &out, engine.BackendVM, false, false, engine.NetInternet)
	if err != nil || n != engine.NetAll || until != "" {
		t.Fatalf("%q %q, %v", n, until, err)
	}
	if !strings.Contains(out.String(), "on vm, closed needs vhost-device-vsock") {
		t.Errorf("help: %s", out.String())
	}
	if strings.Contains(out.String(), "until-stop") {
		t.Errorf("until stop offered while the machine does not run: %s", out.String())
	}
}

// While the machine runs the network row offers each MODE (until stop)
// that is not the saved mode, on both backends; none from closed, which
// cannot switch (engine.LiveNetwork), nor while it is stopped.
func TestNetworkRowUntilStop(t *testing.T) {
	offered := func(backend, saved string, running bool) []string {
		h := Host{CPUs: 8, MemMiB: 16384, VMs: true, Vsock: true, Engine: true, Running: running}
		s := Proposal(Defaults(h), h)
		s.Backend, s.Network = backend, saved
		r := networkRow(&s, h)
		var vs []string
		for range 10 {
			r.Move(1)
			if v := r.Value(); s.NetworkUntilStop != "" && !slices.Contains(vs, v) {
				vs = append(vs, v)
			}
		}
		if s.NetworkUntilStop != "" && s.Network != saved {
			t.Errorf("%s %s: saved mode now %q", backend, saved, s.Network)
		}
		return vs
	}
	for _, b := range []string{engine.BackendVM, engine.BackendContainer} {
		for saved, want := range map[string][]string{
			engine.NetAll:      {"internet (until stop)"},
			engine.NetInternet: {"all (until stop)"},
			engine.NetFiltered: {"internet (until stop)", "all (until stop)"},
			engine.NetClosed:   nil,
		} {
			if got := offered(b, saved, true); !slices.Equal(got, want) {
				t.Errorf("%s, saved %s: %q, want %q", b, saved, got, want)
			}
			if got := offered(b, saved, false); got != nil {
				t.Errorf("%s, saved %s, stopped: %q", b, saved, got)
			}
		}
	}
}

// The line mode takes MODE-until-stop like the form, only while the
// machine runs: the saved mode stays, MODE until it stops.
func TestAskNetworkUntilStop(t *testing.T) {
	ask := func(in string, running bool, def string) (string, string, string) {
		var out strings.Builder
		n, until, err := askNetwork(context.Background(), bufio.NewReader(strings.NewReader(in)), &out, engine.BackendContainer, true, running, def)
		if err != nil {
			t.Fatalf("%q: %v (%s)", in, err, out.String())
		}
		return n, until, out.String()
	}
	for _, tc := range []struct{ in, def, n, until string }{
		{"internet-until-stop\n", engine.NetFiltered, engine.NetFiltered, engine.NetInternet},
		{" All-Until-Stop \n", engine.NetInternet, engine.NetInternet, engine.NetAll},
		{"internet-until-stop\n", engine.NetInternet, engine.NetInternet, ""},
		{"closed\n", engine.NetInternet, engine.NetClosed, ""},
	} {
		if n, until, _ := ask(tc.in, true, tc.def); n != tc.n || until != tc.until {
			t.Errorf("%q from %s: %q %q, want %q %q", tc.in, tc.def, n, until, tc.n, tc.until)
		}
	}
	if _, _, out := ask("?\nall\n", true, engine.NetInternet); !strings.Contains(out, "internet-until-stop, all-until-stop") {
		t.Errorf("help names no until stop: %s", out)
	}
	// Not running: refused with a reason, then asked again.
	n, until, out := ask("internet-until-stop\nall\n", false, engine.NetFiltered)
	if n != engine.NetAll || until != "" || !strings.Contains(out, "only while the machine runs") {
		t.Errorf("not running: %q %q: %s", n, until, out)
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
	if err := s.Set(h, "features", "none"); err != nil || r.Value() != "none" || r.Note() != "0 of 4" {
		t.Errorf("none: %v, %q", err, r.Value())
	}
	// Only shipped ones: no headings; none at all: no row.
	if rows := featureRows(&s, Host{Features: h.Features[:2]}); len(rows[0].Sub) != 2 {
		t.Errorf("headings with one kind: %d rows", len(rows[0].Sub))
	}
	if rows := featureRows(&s, Host{}); len(rows) != 0 {
		t.Errorf("no features: %d rows", len(rows))
	}
}

// The form's own rows are those Ask asks, then advanced: a Sub of the
// rest; a vm's are hidden there on container.
func TestAdvancedRows(t *testing.T) {
	h := Host{CPUs: 8, MemMiB: 16384, GitName: "A", GitEmail: "a@b", VMs: true, Engine: true, Git: true,
		Features: []FeatureChoice{{Name: "build", Summary: "b"}}}
	s := Proposal(Defaults(h), h)
	labels := func(rows []ui.Row) (shown []string) {
		for _, r := range rows {
			if r.Hidden == nil || !r.Hidden() {
				shown = append(shown, r.Label)
			}
		}
		return shown
	}
	rows := Rows(&s, h)
	if got, want := labels(rows), []string{"backend", "linux", "version", "size", "network", "sudo", "features", "mounts", "devices", "advanced"}; !slices.Equal(got, want) {
		t.Errorf("vm: rows %q, want %q", got, want)
	}
	adv := rows[len(rows)-1]
	if got, want := labels(adv.Sub), []string{"cpus", "memory", "disk", "git", "ssh_agent", "nested", "clone", "clipboard", "notify"}; !slices.Equal(got, want) {
		t.Errorf("vm: advanced %q, want %q", got, want)
	}
	if rowNamed(rows, "backend").Move(1); s.Backend != engine.BackendContainer {
		t.Fatalf("to container: %s", s.Backend)
	}
	if got, want := labels(rows), []string{"backend", "engine", "linux", "version", "network", "sudo", "features", "mounts", "devices", "advanced"}; !slices.Equal(got, want) {
		t.Errorf("container: rows %q, want %q", got, want)
	}
	if got, want := labels(adv.Sub), []string{"git", "ssh_agent", "clone", "clipboard", "notify"}; !slices.Equal(got, want) {
		t.Errorf("container: advanced %q, want %q", got, want)
	}
}

// advanced sums up what differs from the defaults: "default", else how
// many and which; a preset size is no change, cpus and memory of no
// preset are; a vm's do not count on container.
func TestAdvancedSummary(t *testing.T) {
	h := Host{CPUs: 8, MemMiB: 16384, GitName: "A", GitEmail: "a@b", VMs: true, Engine: true, Git: true}
	s := Proposal(Defaults(h), h)
	adv := rowNamed(Rows(&s, h), "advanced")
	if v := adv.Value(); v != "default" {
		t.Errorf("defaults: %q", v)
	}
	s.CPUs, s.MemMiB = 2, 4096 // small
	if v := adv.Value(); v != "default" {
		t.Errorf("size small: %q", v)
	}
	s.Nested, s.Clipboard = true, ClipboardNo
	if v := adv.Value(); v != "2 changed · nested yes, clipboard no" {
		t.Errorf("nested, clipboard: %q", v)
	}
	s.CPUs, s.MemMiB, s.DiskGiB, s.GitName, s.GitEmail, s.SSHAgent, s.Clone, s.NoNotify = 6, 8192, 200, "", "", true, true, true
	if v := adv.Value(); v != "8 changed · cpus 6, disk 200 GiB, git no, ssh_agent yes, nested yes, clone yes, clipboard no, notify no" {
		t.Errorf("all: %q", v)
	}
	s.Backend = engine.BackendContainer
	if v := adv.Value(); v != "5 changed · git no, ssh_agent yes, clone yes, clipboard no, notify no" {
		t.Errorf("container: %q", v)
	}
}
