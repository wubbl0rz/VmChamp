package settings

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

func TestSaveLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x", "p.conf")
	if s, err := Load(path); s != nil || err != nil {
		t.Fatalf("missing file: %v %v", s, err)
	}
	want := Settings{Name: "my-app", Distro: "fedora", Backend: engine.BackendVM, CPUs: 7, MemMiB: 21504, DiskGiB: 50, Network: engine.NetAll, SSHAgent: true, GitName: "Max = Mustermann", GitEmail: "m@x"}
	saved := want
	saved.TakeHost(Host{Timezone: "Europe/Berlin", Locale: "de_DE.UTF-8"})
	if err := saved.Save(path, "/p"); err != nil {
		t.Fatal(err)
	}
	// Only the user's (HF-4): the file 0600, the dir made for it 0700.
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("settings file: %v, %v", fi, err)
	}
	if fi, err := os.Stat(filepath.Dir(path)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("settings dir: %v, %v", fi, err)
	}
	// Timezone and locale are not saved: always the host's.
	got, err := Load(path)
	if err != nil || got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("Load = %+v, %v; want %+v", got, err, want)
	}
	// A file without disk gets the default.
	if s, err := Parse([]byte("backend = \"vm\"\ncpus = 1\nmemory = 512\n")); err != nil || s.DiskGiB != DefaultDiskGiB {
		t.Errorf("no disk: %+v, %v", s, err)
	}
	if _, err := Parse([]byte("cpus = \"x\"\nmemory = 1\n")); err == nil {
		t.Error("bad cpus must fail")
	}
	if _, err := Parse([]byte("name = \"Bad Name\"\ncpus = 1\nmemory = 512\n")); err == nil {
		t.Error("bad name must fail")
	}
	// An unknown key is refused (downgrade guard): this vmchamp would drop it.
	for _, in := range []string{"future = 1\nbackend = \"vm\"\ncpus = 1\nmemory = 512\n", "backend = \"vm\"\ncpus = 1\nmemory = 512\ntimezone = \"UTC\"\n", "backend = \"container\"\nlan = true\n"} {
		_, err := Parse([]byte(in))
		if err == nil || !strings.Contains(err.Error(), ": unknown key (known: name, distro,") || !strings.Contains(err.Error(), "written by a newer vmchamp? this is ") {
			t.Errorf("%q: %v, want unknown key", in, err)
		}
	}
}

// Sizes this host cannot give still parse; Fit brings them within range,
// saying what it changed, and changes nothing within range.
func TestFit(t *testing.T) {
	s, err := Parse([]byte("backend = \"vm\"\ncpus = 64\nmemory = 1048576\ndisk = 99999\n"))
	if err != nil {
		t.Fatalf("out of range must parse: %v", err)
	}
	h := Host{CPUs: 16, MemMiB: 32768}
	notes := s.Fit(h)
	if s.CPUs != 16 || s.MemMiB != 30<<10 || s.DiskGiB != MaxDiskGiB {
		t.Errorf("fitted: %+v", s)
	}
	want := []string{
		"cpus 64 → 16 (the host has 16)",
		"memory 1024 GiB → 30 GiB (at most: 2 GiB stay free for the host)",
		"disk 99999 → 2048 GiB (at most)",
	}
	if strings.Join(notes, "|") != strings.Join(want, "|") {
		t.Errorf("notes %q, want %q", notes, want)
	}
	if notes := s.Fit(h); notes != nil {
		t.Errorf("fitted again: %q", notes)
	}
	low := Settings{Backend: engine.BackendVM, CPUs: 1, MemMiB: 64, DiskGiB: 5}
	if notes := low.Fit(h); len(notes) != 2 || low.MemMiB != minMemMiB || low.DiskGiB != minDiskGiB {
		t.Errorf("too small: %+v, %q", low, notes)
	}
	// What the host does not know is no limit.
	big := Settings{Backend: engine.BackendVM, CPUs: 64, MemMiB: 1 << 20, DiskGiB: 100}
	if notes := big.Fit(Host{}); notes != nil || big.CPUs != 64 {
		t.Errorf("unknown host: %+v, %q", big, notes)
	}
	// A container has no sizes.
	c := Settings{Backend: engine.BackendContainer}
	if notes := c.Fit(h); notes != nil {
		t.Errorf("container: %q", notes)
	}
	cur := Settings{Distro: plan.Distros[0].Name, Backend: engine.BackendVM, CPUs: 64, MemMiB: 4096, DiskGiB: 20}
	if p := Proposal(cur, Host{CPUs: 8, MemMiB: 16384, VMs: true}); p.CPUs != 8 {
		t.Errorf("Proposal with 64 cpus on 8: %d", p.CPUs)
	}
}

func TestDefaults(t *testing.T) {
	s := Defaults(Host{CPUs: 8, MemMiB: 32000, GitName: "M", GitEmail: "m@x", Timezone: "UTC", Locale: "C.UTF-8"})
	if s.CPUs != 4 || s.MemMiB != 8192 || s.GitName != "M" || s.Timezone != "UTC" || s.SSHAgent || s.Nested || s.Network != engine.DefaultNetwork(s.Backend) {
		t.Errorf("Defaults = %+v", s)
	}
	if s := Defaults(Host{CPUs: 8, MemMiB: 32000, VMs: true}); s.Backend != engine.BackendVM || s.Network != engine.NetInternet {
		t.Errorf("vm: %+v", s)
	}
	if s := Defaults(Host{CPUs: 1}); s.CPUs != 1 || s.MemMiB != 4096 {
		t.Errorf("small host: %+v", s)
	}
	if s := Defaults(Host{CPUs: 2, GitName: "M"}); s.GitName != "" {
		t.Error("git identity without email must not be taken over")
	}
}

func TestNormalizeLocale(t *testing.T) {
	for in, want := range map[string]string{
		"de_DE.UTF-8": "de_DE.UTF-8", "de_DE.utf8": "de_DE.UTF-8", "C": "C.UTF-8", "POSIX": "C.UTF-8",
		"C.UTF-8": "C.UTF-8", "ca_ES.UTF-8@valencia": "ca_ES.UTF-8@valencia", "de_DE.ISO-8859-1": "", "de_DE": "",
	} {
		if got := NormalizeLocale(in); got != want {
			t.Errorf("NormalizeLocale(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPresets(t *testing.T) {
	names := func(h Host) string {
		var b strings.Builder
		for _, p := range Presets(h) {
			fmt.Fprintf(&b, "%s:%d:%d ", p.Name, p.CPUs, p.MemMiB)
		}
		return strings.TrimSpace(b.String())
	}
	for _, c := range []struct {
		h    Host
		want string
	}{
		{Host{CPUs: 16, MemMiB: 32768}, "small:2:4096 medium:4:8192 large:8:16384 max:15:21504"},
		{Host{CPUs: 8, MemMiB: 32000}, "small:2:4096 medium:4:8192 max:7:20992"},
		// max is the same as small: offered once.
		{Host{CPUs: 3, MemMiB: 6144}, "small:2:4096"},
		{Host{CPUs: 1}, "max:1:4096"},
		{Host{CPUs: 4, MemMiB: 4096}, "max:3:2048"}, // 2 GiB stay free
	} {
		if got := names(c.h); got != c.want {
			t.Errorf("Presets(%+v) = %s, want %s", c.h, got, c.want)
		}
	}
	// No room for medium: the largest that fits.
	if s := Defaults(Host{CPUs: 3, MemMiB: 6144}); s.CPUs != 2 || s.MemMiB != 4096 {
		t.Errorf("Defaults without room for medium: %+v", s)
	}
}

func TestDistro(t *testing.T) {
	h := Host{CPUs: 8, MemMiB: 16384}
	cur := Defaults(h)
	if cur.Linux() != plan.Debian {
		t.Errorf("default: %s", cur.Linux().Name)
	}
	// No distro: Debian. An unknown one: an error.
	s, err := Parse([]byte("backend = \"vm\"\ncpus = 1\nmemory = 512\n"))
	if err != nil || s.Linux() != plan.Debian {
		t.Errorf("no distro: %+v, %v", s, err)
	}
	if s, err := Parse([]byte("distro = \"alma8\"\nbackend = \"vm\"\ncpus = 1\nmemory = 512\n")); err != nil || s.Linux() != plan.Alma8 {
		t.Errorf("one more: %+v, %v", s, err)
	}
	// centos7 is gone: unknown like any other.
	for _, d := range []string{"windows", "centos7"} {
		if _, err := Parse([]byte("distro = \"" + d + "\"\ncpus = 1\nmemory = 512\n")); err == nil {
			t.Errorf("unknown distro %s must fail", d)
		}
	}
}

// A host without VMs proposes a container, and the form hides what only a
// VM has: size, cpus, memory, disk, nested.
func TestContainerSettings(t *testing.T) {
	h := Host{CPUs: 8, MemMiB: 16384, GitName: "M", GitEmail: "m@x"}
	cur := Defaults(h)
	if cur.Backend != engine.BackendContainer || len(cur.Sizes()) != 0 {
		t.Fatalf("Defaults without VMs: %+v", cur)
	}
	s := Proposal(cur, h)
	rows := Rows(&s, h)
	for _, l := range []string{"size", "cpus", "memory", "disk", "nested"} {
		if r := rowNamed(rows, l); r.Hidden == nil || !r.Hidden() {
			t.Errorf("form row %s shown for a container", l)
		}
	}
	// Saved for a container (no size), now for a VM: the default size.
	saved, err := Parse(cur.Format("/p"))
	if err != nil || saved.CPUs != 0 || saved.MemMiB != 0 || saved.DiskGiB != 0 {
		t.Fatalf("container read back: %+v, %v", saved, err)
	}
	if p := Proposal(*saved, Host{CPUs: 8, MemMiB: 16384, VMs: true}); p.CPUs == 0 || p.MemMiB == 0 || p.DiskGiB != DefaultDiskGiB {
		t.Errorf("Proposal of a container's settings: %+v", p)
	}
	// Saved for a VM, on a host without: a container is proposed.
	vm := cur
	vm.Backend = engine.BackendVM
	if p := Proposal(vm, h); len(p.Sizes()) != 0 {
		t.Errorf("Proposal without VMs: %+v", p)
	}
	// With VMs: vm by default, container when asked for (docker is no
	// backend: the engine's name).
	h.VMs = true
	if d := Defaults(h); d.Backend != engine.BackendVM {
		t.Errorf("Defaults with VMs: %+v", d)
	}
	ctr := Defaults(h)
	if err := ctr.Set(h, "backend", "lxc"); err == nil {
		t.Error("backend lxc taken")
	}
	if err := ctr.Set(h, "backend", "container"); err != nil || len(ctr.Sizes()) != 0 {
		t.Errorf("set container: %+v, %v", ctr, err)
	}
	// Neither VMs nor an engine: no machines (the form's backend note
	// says so, TestBackendRowNoVMs); on Engine alone not.
	for _, tc := range []struct {
		h    Host
		none bool
	}{{Host{CPUs: 8}, true}, {Host{CPUs: 8, Engine: true}, false}, {Host{CPUs: 8, VMs: true}, false}} {
		if tc.h.NoMachines() != tc.none {
			t.Errorf("%+v: NoMachines %v", tc.h, tc.h.NoMachines())
		}
	}
}

// Clone needs a git repo, and a Linux whose git takes updateInstead.
// clone_id goes through Format and Parse as it is, also for a
// container; a value NewCloneID would not make fails.
func TestCloneID(t *testing.T) {
	id := NewCloneID()
	if !ValidCloneID(id) {
		t.Fatalf("NewCloneID made %q, not valid", id)
	}
	if other := NewCloneID(); other == id {
		t.Errorf("NewCloneID twice %q", id)
	}
	for _, backend := range []string{engine.BackendVM, engine.BackendContainer} {
		want := Settings{Distro: "debian", Backend: backend, Network: engine.DefaultNetwork(backend), Clone: true, CloneID: id}
		if backend == engine.BackendVM {
			want.CPUs, want.MemMiB, want.DiskGiB = 1, 512, DefaultDiskGiB
		}
		got, err := Parse(want.Format("/p"))
		if err != nil || !reflect.DeepEqual(*got, want) {
			t.Errorf("%s: Parse(Format) = %+v, %v; want %+v", backend, got, err, want)
		}
	}
	for _, bad := range []string{"0123abc", "0123abcde", "0123ABCD", "0123abcg", "../../x"} {
		if _, err := Parse([]byte("backend = \"vm\"\ncpus = 1\nmemory = 512\nclone_id = \"" + bad + "\"\n")); err == nil {
			t.Errorf("clone_id=%s must fail", bad)
		}
	}
	if s, err := Parse([]byte("backend = \"vm\"\ncpus = 1\nmemory = 512\nclone_id = \"\"\n")); err != nil || s.CloneID != "" {
		t.Errorf("empty clone_id: %+v, %v", s, err)
	}
}

// The backend is saved and read back; a missing or unknown one fails
// (smolvm is no backend's name); a container's VM settings are only
// what applies to it.
func TestBackend(t *testing.T) {
	s, err := Parse([]byte("backend = \"container\"\ncpus = 2\nmemory = 4096\ndisk = 50\nnested = true\n"))
	if err != nil || len(s.Sizes()) != 0 {
		t.Fatalf("container: %+v, %v", s, err)
	}
	// What applies only to a VM is neither kept nor saved for a container.
	if s.CPUs != 0 || s.MemMiB != 0 || s.DiskGiB != 0 || s.Nested || s.Network != engine.NetInternet {
		t.Errorf("a container's VM settings: %+v", s)
	}
	if got := s.VM(); len(got) != 5 || got["sudo"] != "true" || got["features"] != "" || got["persist"] != "true" || got["clone"] != "false" || got["network"] != "internet" {
		t.Errorf("a container's VM() = %v", got)
	}
	full := Settings{Backend: engine.BackendContainer, CPUs: 2, MemMiB: 4096, DiskGiB: 50, Nested: true, Network: engine.NetFiltered}
	f := string(full.Format("/p"))
	if !strings.Contains(f, "\nbackend = \"container\"\n") || !strings.Contains(f, "\nnetwork = \"filtered\"\n") {
		t.Errorf("Format:\n%s", f)
	}
	for _, k := range []string{"cpus = \"\"", "memory = \"\"", "disk = \"\"", "nested = \"\""} {
		if strings.Contains(f, k) {
			t.Errorf("Format of a container has %s:\n%s", k, f)
		}
	}
	if _, err := Parse([]byte("backend = \"container\"\n")); err != nil {
		t.Errorf("container without a size: %v", err)
	}
	if _, err := Parse([]byte("backend = \"vm\"\n")); err == nil {
		t.Error("vm without a size must fail")
	}
	if s, err := Parse([]byte("backend = \"vm\"\ncpus = 1\nmemory = 512\n")); err != nil || s.Backend != engine.BackendVM || len(s.Sizes()) == 0 {
		t.Errorf("vm: %+v, %v", s, err)
	}
	// docker is the container backend's old name: refused, no alias.
	if _, err := Parse([]byte("backend = \"docker\"\n")); err == nil || !strings.Contains(err.Error(), `"docker" is not a backend: vm, container`) {
		t.Errorf("backend=docker: %v", err)
	}
	// kvm (smolvm's) is gone: no backend like any other.
	for _, in := range []string{"", "backend = \"\"\n", "backend = \"kvm\"\n", "backend = \"smolvm\"\n", "backend = \"lxc\"\n"} {
		if _, err := Parse([]byte(in + "cpus = 1\nmemory = 512\n")); err == nil {
			t.Errorf("%q must fail", in)
		}
	}
	// vm only where it runs (canVM).
	canVM = func() bool { return false }
	defer func() { canVM = func() bool { return true } }()
	if _, err := Parse([]byte("backend = \"vm\"\ncpus = 1\nmemory = 512\n")); err == nil || !strings.Contains(err.Error(), "not available on this host (") {
		t.Errorf("backend=vm without VMs: %v", err)
	}
}

// network is saved and read back for each mode a backend offers; empty
// is the backend's default (also before the backend's line); Load of an
// unknown one says what to do about it.
func TestNetwork(t *testing.T) {
	for _, b := range []string{engine.BackendVM, engine.BackendContainer} {
		for _, n := range engine.CapsOf(b).Networks(true) {
			s := Settings{Distro: plan.Distros[0].Name, Backend: b, CPUs: 1, MemMiB: 512, DiskGiB: 20, Network: n}
			if len(s.Sizes()) == 0 {
				s.CPUs, s.MemMiB, s.DiskGiB = 0, 0, 0
			}
			got, err := Parse(s.Format("/p"))
			if err != nil || !reflect.DeepEqual(*got, s) {
				t.Errorf("%s/%s: %+v, %v", b, n, got, err)
			}
			if v := s.VM()["network"]; v != n {
				t.Errorf("%s/%s: VM()[network] = %q", b, n, v)
			}
		}
	}
	for in, want := range map[string]string{
		"backend = \"vm\"\ncpus = 1\nmemory = 512\n":                       engine.NetInternet,
		"backend = \"container\"\n":                                        engine.NetInternet,
		"network = \"filtered\"\nbackend = \"container\"\n":                engine.NetFiltered,
		"network = \"closed\"\nbackend = \"container\"\n":                  engine.NetClosed,
		"network = \"internet\"\nbackend = \"container\"\n":                engine.NetInternet,
		"network = \"closed\"\nbackend = \"vm\"\ncpus = 1\nmemory = 512\n": engine.NetClosed,
		"network = \"\"\nbackend = \"vm\"\ncpus = 1\nmemory = 512\n":       engine.NetInternet,
		"network = \"all\"\nbackend = \"vm\"\ncpus = 1\nmemory = 512\n":    engine.NetAll,
	} {
		if s, err := Parse([]byte(in)); err != nil || s.Network != want {
			t.Errorf("%q: %+v, %v; want %s", in, s, err, want)
		}
	}
	path := filepath.Join(t.TempDir(), "p.conf")
	if err := os.WriteFile(path, []byte("backend = \"vm\"\ncpus = 1\nmemory = 512\nnetwork = \"nope\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "vmchamp setup") {
		t.Errorf("Load of network=nope: %v", err)
	}
}

// Parse's errors say the line, the key and what is wrong with the value
// in words, not Go's.
func TestParseErrors(t *testing.T) {
	for in, want := range map[string]string{
		"backend = \"vm\"\nmemory = 512\n\ncpus = \"abc\"\n":             `line 4: cpus: want a whole number, not a string`,
		"backend = \"vm\"\ncpus = 0\nmemory = 512\n":                     `line 2: cpus: 0 is less than 1`,
		"backend = \"vm\"\ncpus = 1\nmemory = \"1G\"\n":                  `line 3: memory: want a whole number, not a string`,
		"backend = \"vm\"\ncpus = 1\nmemory = 1.5\n":                     `line 3: memory: want a whole number, not a decimal number`,
		"backend = \"vm\"\ncpus = 1\nmemory = 512\ndisk = -3\n":          `line 4: disk: -3 is less than 1`,
		"cpus = \"x\"\nbackend = \"vm\"\nmemory = 512\n":                 `line 1: cpus: want a whole number, not a string`,
		"backend = \"vm\"\ncpus = 2\n":                                   `memory is missing`,
		"backend = \"vm\"\nmemory = 512\n":                               `cpus is missing`,
		"backend = \"vm\"\n":                                             `cpus and memory are missing`,
		"backend = \"vm\"\ncpus = 1\nmemory = 512\nnested = \"maybe\"\n": `line 4: nested: want true or false, not a string`,
		"backend = \"vm\"\nclone = \"true\"\n":                           `line 2: clone: want true or false, not a string`,
		"backend = \"vm\"\nssh_agent = 1\n":                              `line 2: ssh_agent: want true or false, not a number`,
		"backend = \"qemu\"\n":                                           `line 1: backend: "qemu" is not a backend: `,
		"backend = [\"vm\"]\n":                                           `line 1: backend: want a string in quotes, as "x", not a list`,
		"distro = \"plan9\"\nbackend = \"vm\"\n":                         `line 1: distro: "plan9" is not a known Linux`,
		"clone_id = \"xyz\"\nbackend = \"vm\"\n":                         `line 1: clone_id: "xyz" is not 8 hex digits`,
		"backend = \"vm\"\ncpus = 1\nmemory = 512\nnetwork = \"wifi\"\n": `line 4: network: "wifi" is not a network on vm: `,
		"# c\nnetwork = \"lan\"\nbackend = \"container\"\n":              `line 2: network: "lan" is not a network on container: `,
		"backend = \"container\"\nfeatures = \"docker\"\n":               `line 2: features: want a list of strings, as ["a", "b"], not a string`,
		"backend = \"container\"\nfeatures = [\"docker\", 1]\n":          `line 2: features: want a list of strings, as ["a", "b"], not a list with a number`,
		"backend = \"container\"\nfeatures = [\"Docker\"]\n":             `line 2: features: "Docker" is not a feature name`,
		"backend = \"vm\"\ncpus\n":                                       `line 2: expected '=' after key`,
		"backend = \"vm\"\nnetwork = filtered\n":                         `line 2: expected keyword "false" (a string goes in quotes: "x")`,
		"backend = \"vm\"\nbackend = \"container\"\n":                    `line 2: `,
		"backend = \"container\"\n[network]\nmode = \"all\"\n":           `line 2: network: want a string in quotes, as "x", not a table`,
	} {
		_, err := Parse([]byte(in))
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%q: %v, want %s…", in, err, want)
		}
		if err != nil && strings.Contains(err.Error(), "strconv") {
			t.Errorf("%q: Go's text: %v", in, err)
		}
	}
	// A container reads none of the VM's keys, so it does not check them.
	s, err := Parse([]byte("cpus = \"abc\"\nmemory = \"2G\"\ndisk = 0\nnested = \"maybe\"\nbackend = \"container\"\n"))
	if err != nil || s.CPUs != 0 || s.MemMiB != 0 || s.DiskGiB != 0 || s.Nested {
		t.Errorf("container with bad vm keys: %+v, %v", s, err)
	}
}

// HF-5: a project dir with a newline (an archive unpacked) adds no line
// to the settings file: its comment line stays one line.
func TestFormatDirNewline(t *testing.T) {
	s := Settings{Backend: engine.BackendContainer, Network: engine.NetClosed}
	b := s.Format("/src/x\nnetwork = \"all\"\r\nssh_agent = true\u0085y")
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if !strings.HasPrefix(lines[0], "# vmchamp setup for /src/x?network = \"all\"??ssh_agent = true?y;") {
		t.Errorf("comment line: %q", lines[0])
	}
	for _, l := range lines[1:] {
		if strings.HasPrefix(l, "#") || l == "network = \"all\"" || l == "ssh_agent = true" {
			t.Errorf("line from the dir name: %q in\n%s", l, b)
		}
	}
}
