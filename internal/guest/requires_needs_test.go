package guest

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testLookup is a catalog's requires: docker vm only, podman and build
// anywhere, inner (as vmchamp) docker or podman or kvm, kvmonly kvm,
// needsdocker docker, loop a cycle with loop2, ghost a feature there
// is not.
func testLookup() Lookup {
	rs := map[string]*Requires{
		"docker":      {Kind: []string{"vm"}, Hint: "take podman"},
		"podman":      nil,
		"build":       nil,
		"inner":       {Any: []Alternative{{Features: []string{"docker"}}, {Features: []string{"podman"}}, {KVM: true}}},
		"kvmonly":     {KVM: true},
		"needsdocker": {Features: []string{"docker"}},
		"both":        {Features: []string{"build"}, KVM: true},
		"loop":        {Features: []string{"loop2"}},
		"loop2":       {Features: []string{"loop"}},
		"ghost":       {Features: []string{"nope"}},
	}
	return func(n string) (*Requires, bool) {
		r, ok := rs[n]
		return r, ok
	}
}

// Each rule met and unmet: features, kvm (vm with nested only), any
// (one alternative is enough), with backend and Linux before them.
func TestRequiresMissing(t *testing.T) {
	of := testLookup()
	r := func(n string) *Requires { x, _ := of(n); return x }
	vm := func(nested bool, fs ...string) Machine {
		return Machine{Kind: "vm", CanKVM: true, Distro: "debian", Nested: nested, Features: fs}
	}
	ct := func(fs ...string) Machine { return Machine{Kind: "container", Distro: "debian", Features: fs} }
	for _, tc := range []struct {
		feature string
		m       Machine
		want    string
	}{
		// features
		{"needsdocker", vm(false, "docker"), ""},
		{"needsdocker", vm(false, "build", "docker", "needsdocker"), ""},
		{"needsdocker", vm(false), "needs docker"},
		{"needsdocker", vm(false, "podman"), "needs docker"},
		{"needsdocker", ct(), "needs docker"},
		// kvm
		{"kvmonly", vm(true), ""},
		{"kvmonly", vm(false), "needs nested"},
		{"kvmonly", ct(), "needs a vm with nested"},
		{"kvmonly", Machine{Kind: "container", Nested: true}, "needs a vm with nested"}, // nested is vm's
		// features and kvm together
		{"both", vm(true, "build"), ""},
		{"both", vm(true), "needs build"},
		{"both", vm(false, "build"), "needs nested"},
		{"both", vm(false), "needs build and nested"},
		// any: one alternative is enough
		{"inner", vm(false, "docker"), ""},
		{"inner", vm(false, "podman"), ""},
		{"inner", vm(true), ""},
		{"inner", vm(true, "docker", "podman"), ""},
		{"inner", ct("podman"), ""},
		{"inner", vm(false), "needs docker or podman, or nested"},
		{"inner", vm(false, "build"), "needs docker or podman, or nested"},
		// In a container neither docker nor kvm can be: only podman.
		{"inner", ct(), "needs podman"},
		{"inner", ct("build"), "needs podman"},
		// nothing needed
		{"build", ct(), ""},
		{"nope", ct(), ""},
	} {
		if got := r(tc.feature).Missing(tc.m, of); got != tc.want {
			t.Errorf("%s on %+v: %q, want %q", tc.feature, tc.m, got, tc.want)
		}
	}
	// Misfit: backend and Linux first (with the hint), then Missing.
	if got := r("docker").Misfit(ct(), of); got != "vm only: take podman" {
		t.Errorf("docker in a container: %q", got)
	}
	if got := r("docker").Misfit(vm(false), of); got != "" {
		t.Errorf("docker on vm: %q", got)
	}
	lin := &Requires{Linux: []string{"fedora"}, KVM: true}
	if got := lin.Misfit(vm(false), of); got != "only on fedora" {
		t.Errorf("linux first: %q", got)
	}
	if got := lin.Misfit(Machine{Kind: "vm", CanKVM: true, Distro: "fedora"}, of); got != "needs nested" {
		t.Errorf("then kvm: %q", got)
	}
	if got := lin.Misfit(Machine{Kind: "vm", CanKVM: true, Distro: "fedora", Nested: true}, of); got != "" {
		t.Errorf("fits: %q", got)
	}
}

// Possible: whether some choice of features and nested makes it fit on
// a backend and Linux (features test skips where not).
func TestRequiresPossible(t *testing.T) {
	of := testLookup()
	r := func(n string) *Requires { x, _ := of(n); return x }
	for _, tc := range []struct {
		feature, kind, want string
	}{
		{"inner", "vm", ""},
		{"inner", "container", ""}, // podman
		{"kvmonly", "vm", ""},
		{"kvmonly", "container", "needs a vm with nested"},
		{"needsdocker", "vm", ""},
		{"needsdocker", "container", "needs docker (vm only: take podman)"},
		{"both", "container", "needs a vm with nested"},
		{"ghost", "vm", "needs nope (no such feature)"},
		{"loop", "vm", ""},
		{"docker", "container", "vm only: take podman"},
		{"build", "container", ""},
	} {
		if got := r(tc.feature).Possible(Machine{Kind: tc.kind, Distro: "debian", CanKVM: tc.kind == "vm"}, of); got != tc.want {
			t.Errorf("%s on %s: %q, want %q", tc.feature, tc.kind, got, tc.want)
		}
	}
	only := &Requires{Any: []Alternative{{Features: []string{"docker"}}, {KVM: true}}}
	if got := only.Possible(Machine{Kind: "container", Distro: "debian"}, of); got != "needs docker or a vm with nested" {
		t.Errorf("no alternative in a container: %q", got)
	}
	if got := only.Possible(Machine{Kind: "vm", Distro: "debian", CanKVM: true}, of); got != "" {
		t.Errorf("on vm: %q", got)
	}
	if got := only.Missing(Machine{Kind: "container", Distro: "debian"}, of); got != "needs docker or a vm with nested" {
		t.Errorf("missing, none possible: %q", got)
	}
}

// Text: the requires column of vmchamp features.
func TestRequiresText(t *testing.T) {
	of := testLookup()
	for n, want := range map[string]string{
		"inner":       "docker|podman|kvm",
		"both":        "build+kvm",
		"needsdocker": "docker",
		"docker":      "vm",
		"build":       "",
	} {
		r, _ := of(n)
		if got := r.Text(); got != want {
			t.Errorf("%s: %q, want %q", n, got, want)
		}
	}
}

// The feature vmchamp: docker or podman or nested; its script only
// links the guest binary (the host's, mounted at every start).
func TestVmchampFeature(t *testing.T) {
	c := testCatalog(t)
	f := c["vmchamp"]
	if f == nil {
		t.Fatal("no feature vmchamp")
	}
	of := CatalogLookup(c)
	if got := f.Requires.Text(); got != "vm; docker|podman|kvm" {
		t.Errorf("requires %q", got)
	}
	if got := f.Requires.Missing(Machine{Kind: "vm", CanKVM: true, Distro: "debian"}, of); got != "needs docker or podman, or nested" {
		t.Errorf("vm alone: %q", got)
	}
	// A container machine cannot run machines of its own: vm only.
	const ct = "vm only: a container machine cannot run machines of its own"
	for _, m := range []Machine{
		{Kind: "container", Distro: "fedora"},
		{Kind: "container", Distro: "debian", Features: []string{"podman"}},
	} {
		if got := f.Requires.Misfit(m, of); got != ct {
			t.Errorf("%+v: %q", m, got)
		}
	}
	if got := f.Requires.Possible(Machine{Kind: "container", Distro: "debian"}, of); got != ct {
		t.Errorf("possible in a container: %q", got)
	}
	for _, m := range []Machine{
		{Kind: "vm", CanKVM: true, Distro: "debian", Features: []string{"docker"}},
		{Kind: "vm", CanKVM: true, Distro: "fedora", Features: []string{"podman"}},
		{Kind: "vm", CanKVM: true, Distro: "debian", Nested: true},
	} {
		if got := f.Requires.Misfit(m, of); got != "" {
			t.Errorf("%+v: %q", m, got)
		}
	}
	if why := f.Requires.Possible(Machine{Kind: "vm", Distro: "alma9", CanKVM: true}, of); why != "" {
		t.Errorf("vm: %s", why)
	}
	if fs := f.Families(); len(fs) != len(Families) {
		t.Errorf("families %v", fs)
	}
	if len(f.Packages) != 0 || len(f.Sources) != 0 || len(f.Groups) != 0 || len(f.Services) != 0 {
		t.Errorf("installs more than a link: %+v", f)
	}
	if got := f.Script["default"]; got != "ln -sfn /.vmchamp/vmchamp /usr/local/bin/vmchamp\n" {
		t.Errorf("script %q", got)
	}
	root, run := scriptEnv(t, strings.ReplaceAll(f.Script["default"], "/usr/local/bin/", "/etc/"))
	p, err := exec.LookPath("ln")
	if err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(p, filepath.Join(root, "bin", "ln")); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(root, "etc"), 0o755)
	run()
	run() // again: -f
	if l, err := os.Readlink(filepath.Join(root, "etc/vmchamp")); err != nil || l != "/.vmchamp/vmchamp" {
		t.Errorf("link %q %v", l, err)
	}
}

// Every feature a built-in one requires is a built-in one.
func TestBuiltinRequiresExist(t *testing.T) {
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for n, f := range c {
		if f.Requires == nil {
			continue
		}
		names := slices.Clone(f.Requires.Features)
		for _, a := range f.Requires.Any {
			names = append(names, a.Features...)
		}
		for _, x := range names {
			if c[x] == nil {
				t.Errorf("%s requires %s: no such feature", n, x)
			}
		}
	}
}
