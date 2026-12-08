package guest

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// requires reads: backends and Linuxes (families, settings names) it
// knows, nothing else; it is not in the hash (the host checks it,
// nothing installs it).
func TestParseRequires(t *testing.T) {
	const base = "summary = \"x\"\n%s\n[packages]\ndefault = [\"a\"]\n"
	plain, err := ParseFeature("x", []byte(strings.Replace(base, "%s", "", 1)))
	if err != nil {
		t.Fatal(err)
	}
	for _, ok := range []string{
		`requires = { }`,
		`requires = { kind = ["vm"] }`,
		`requires = { kind = ["vm", "container"], linux = ["debian", "ubuntu24", "rhel", "cachyos", "fedora-rawhide"], hint = "take y" }`,
		`requires = { features = ["docker", "build"] }`,
		`requires = { kvm = true }`,
		`requires = { any = [{ features = ["docker"] }, { features = ["podman"] }, { kvm = true }] }`,
		`requires = { features = ["mise"], any = [{ features = ["build"], kvm = true }] }`,
		`requires = { unfit = [{ kind = ["container"], linux = ["alma8"], why = "w" }, { linux = ["rhel"], why = "v" }] }`,
		`requires = { unfit = [{ linux = ["alma8"], features = ["docker"], why = "w" }] }`,
		`requires = { unfit = [{ features = ["docker", "build"], why = "w" }] }`,
	} {
		f, err := ParseFeature("x", []byte(strings.Replace(base, "%s", ok, 1)))
		if err != nil {
			t.Errorf("%s: %v", ok, err)
			continue
		}
		if f.Hash != plain.Hash {
			t.Errorf("%s: hash %s, want %s (without requires)", ok, f.Hash, plain.Hash)
		}
	}
	for bad, want := range map[string]string{
		`requires = { kind = ["podman"] }`:                             `kind "podman": want one of vm, container`,
		`requires = { kind = ["docker"] }`:                             `kind "docker"`,
		`requires = { backend = ["vm"] }`:                              `unknown key backend`,
		`requires = { linux = ["alma"] }`:                              `linux "alma": want a family (debian, ubuntu, fedora, rhel, arch)`,
		`requires = { linux = ["almalinux"] }`:                         `linux "almalinux"`,
		`requires = { os = ["debian"] }`:                               `line 2: unknown key os`,
		`requires = { hint = "a\nb" }`:                                 `hint: one line`,
		`requires = { features = ["Docker"] }`:                         `features: "Docker" is not a feature name`,
		`requires = { features = ["x"] }`:                              `features: itself`,
		`requires = { features = "docker" }`:                           `line 2: cannot decode TOML string`,
		`requires = { kvm = "yes" }`:                                   `line 2: cannot decode TOML string`,
		`requires = { any = [{ }] }`:                                   `any[0]: empty: want features or kvm`,
		`requires = { any = [{ kvm = false }] }`:                       `any[0]: empty`,
		`requires = { any = [{ kvm = true }, { features = ["x"] }] }`:  `any[1]: features: itself`,
		`requires = { any = [{ features = ["a b"] }] }`:                `any[0]: features: "a b"`,
		`requires = { any = [{ kind = ["vm"] }] }`:                     `unknown key kind`,
		`requires = { any = [{ hint = "x" }] }`:                        `unknown key hint`,
		`requires = { any = [{ any = [] }] }`:                          `unknown key any`,
		`requires = { any = { kvm = true } }`:                          `cannot decode TOML inline table`,
		`requires = { unfit = [{ kind = ["podman"], why = "w" }] }`:    `unfit[0]: kind "podman"`,
		`requires = { unfit = [{ linux = ["alma"], why = "w" }] }`:     `unfit[0]: linux "alma"`,
		`requires = { unfit = [{ why = "w" }] }`:                       `unfit[0]: names no machine`,
		`requires = { unfit = [{ linux = ["alma8"] }] }`:               `unfit[0]: why: one line`,
		`requires = { unfit = [{ linux = ["alma8"], why = "a\nb" }] }`: `unfit[0]: why: one line`,
		`requires = { unfit = [{ linux = ["alma8"], hint = "x" }] }`:   `unknown key hint`,
		`requires = { unfit = [{ features = ["x"], why = "w" }] }`:     `unfit[0]: features: itself`,
		`requires = { unfit = [{ features = ["A"], why = "w" }] }`:     `unfit[0]: features: "A" is not a feature name`,
		`requires = { unfit = [{ features = [], why = "w" }] }`:        `unfit[0]: names no machine: want kind, linux or features`,
	} {
		_, err := ParseFeature("x", []byte(strings.Replace(base, "%s", bad, 1)))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", bad, err, want)
		}
	}
}

func TestRequiresFits(t *testing.T) {
	vm := &Requires{Kind: []string{"vm"}, Hint: "take z"}
	lin := &Requires{Linux: []string{"debian", "alma9", "arch"}}
	al8 := &Requires{Unfit: []Unfit{{Kind: []string{"container"}, Linux: []string{"alma8"}, Why: "EL 8 fails"}}}
	for _, tc := range []struct {
		r            *Requires
		kind, distro string
		want         string
	}{
		{nil, "container", "debian", ""},
		{&Requires{}, "container", "debian", ""},
		{vm, "vm", "fedora", ""},
		{vm, "container", "fedora", "vm only: take z"},
		{&Requires{Kind: []string{"vm", "container"}}, "container", "x", ""},
		{lin, "container", "debian", ""},
		{lin, "container", "debian-sid", ""}, // the family
		{lin, "vm", "alma9", ""},
		{lin, "vm", "alma10", "only on debian, alma9, arch"},
		{lin, "vm", "ubuntu", "only on debian, alma9, arch"},
		{lin, "vm", "cachyos", ""}, // arch's family
		{&Requires{Linux: []string{"cachyos"}}, "vm", "arch", "only on cachyos"},
		{&Requires{Kind: []string{"vm"}, Linux: []string{"fedora"}}, "container", "debian", "vm only"},
		{&Requires{Kind: []string{"vm"}, Linux: []string{"fedora"}}, "vm", "debian", "only on fedora"},
		{al8, "container", "alma8", "not on a container with alma8: EL 8 fails"},
		{al8, "container", "alma9", ""},
		{al8, "vm", "alma8", ""},
		{&Requires{Unfit: []Unfit{{Linux: []string{"rhel"}, Why: "w"}}}, "vm", "alma9", "not on a vm with alma9: w"},
		{&Requires{Kind: []string{"vm"}, Unfit: []Unfit{{Kind: []string{"container"}, Why: "w"}}}, "container", "debian", "vm only"},
	} {
		if got := tc.r.Fits(tc.kind, tc.distro); got != tc.want {
			t.Errorf("%+v on %s %s: %q, want %q", tc.r, tc.kind, tc.distro, got, tc.want)
		}
	}
	if got := (&Requires{Kind: []string{"vm"}, Linux: []string{"debian", "fedora"}}).Text(); got != "vm; debian,fedora" {
		t.Errorf("text %q", got)
	}
	if got := al8.Text(); got != "not container on alma8" {
		t.Errorf("text %q", got)
	}
}

// An Unfit with features is a clash: Fits and Possible leave it out
// (turning the other off makes it fit), Clash and Misfit say it when
// all of them are on; ClashWith says it from either side.
func TestRequiresClash(t *testing.T) {
	pm := &Requires{Unfit: []Unfit{{Linux: []string{"alma8"}, Features: []string{"docker"}, Why: "runc"}}}
	two := &Requires{Unfit: []Unfit{{Kind: []string{"vm"}, Linux: []string{"rhel"}, Features: []string{"a", "b"}, Why: "w"}}}
	cat := map[string]*Requires{"podman": pm, "docker": nil, "x": two, "a": nil, "b": nil}
	of := func(n string) (*Requires, bool) { r, ok := cat[n]; return r, ok }
	al8 := func(fs ...string) Machine { return Machine{Kind: "vm", Distro: "alma8", CanKVM: true, Features: fs} }
	if got := pm.Fits("vm", "alma8"); got != "" {
		t.Errorf("Fits: %q", got)
	}
	if got := pm.Possible(al8("docker", "podman"), of); got != "" {
		t.Errorf("Possible: %q", got)
	}
	for _, tc := range []struct {
		r    *Requires
		m    Machine
		want string
	}{
		{pm, al8("docker", "podman"), "not with docker on alma8: runc"},
		{pm, al8("podman"), ""},
		{pm, Machine{Kind: "vm", Distro: "alma9", Features: []string{"docker", "podman"}}, ""},
		{pm, Machine{Kind: "container", Distro: "alma8", Features: []string{"docker"}}, "not with docker on alma8: runc"},
		{two, Machine{Kind: "vm", Distro: "alma9", Features: []string{"a", "b"}}, "not with a and b on a vm with alma9: w"},
		{two, Machine{Kind: "vm", Distro: "alma9", Features: []string{"a"}}, ""},
		{two, Machine{Kind: "container", Distro: "alma9", Features: []string{"a", "b"}}, ""},
		{&Requires{Unfit: []Unfit{{Features: []string{"a"}, Why: "w"}}}, Machine{Kind: "vm", Distro: "debian", Features: []string{"a"}}, "not with a: w"},
		{nil, al8("docker"), ""},
	} {
		if got := tc.r.Clash(tc.m); got != tc.want {
			t.Errorf("Clash %+v on %+v: %q, want %q", tc.r, tc.m, got, tc.want)
		}
		if got := tc.r.Misfit(tc.m, of); got != tc.want {
			t.Errorf("Misfit %+v on %+v: %q, want %q", tc.r, tc.m, got, tc.want)
		}
	}
	// Fits comes first; Missing after the clash.
	both := &Requires{Kind: []string{"container"}, Features: []string{"b"}, Unfit: pm.Unfit}
	if got := both.Misfit(al8("docker"), of); got != "container only" {
		t.Errorf("Misfit, kind first: %q", got)
	}
	both.Kind = nil
	if got := both.Misfit(al8("docker"), of); got != "not with docker on alma8: runc" {
		t.Errorf("Misfit, clash before missing: %q", got)
	}
	// ClashWith: either side, the other on.
	for _, tc := range []struct {
		name string
		m    Machine
		want string
	}{
		{"podman", al8("docker"), "not with docker on alma8: runc"},
		{"docker", al8("podman"), "not with podman on alma8: runc"},
		{"docker", al8("podman", "docker"), "not with podman on alma8: runc"},
		{"docker", al8(), ""},
		{"podman", al8(), ""},
		{"docker", Machine{Kind: "vm", Distro: "alma9", Features: []string{"podman"}}, ""},
		{"a", Machine{Kind: "vm", Distro: "alma9", Features: []string{"x", "b"}}, "not with x on a vm with alma9: w"},
		{"a", Machine{Kind: "vm", Distro: "alma9", Features: []string{"x"}}, ""},
		{"nope", al8("docker"), ""},
	} {
		if got := ClashWith(tc.name, tc.m, of); got != tc.want {
			t.Errorf("ClashWith %s on %+v: %q, want %q", tc.name, tc.m, got, tc.want)
		}
	}
	for r, want := range map[*Requires]string{
		pm:  "not with docker on alma8",
		two: "not vm with a,b on rhel",
		{Unfit: []Unfit{{Features: []string{"a"}, Why: "w"}}}: "not with a",
	} {
		if got := r.Text(); got != want {
			t.Errorf("Text %+v: %q, want %q", r, got, want)
		}
	}
}

// Every Linux of a family is the family's, once; FamilyOf finds it.
func TestFamilyOf(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range Families {
		if len(f.Distros) == 0 {
			t.Errorf("%s: no Linuxes", f.Name)
		}
		for _, d := range f.Distros {
			if seen[d] || FamilyOf(d) != f.Name {
				t.Errorf("%s: twice or FamilyOf %q", d, FamilyOf(d))
			}
			seen[d] = true
		}
	}
	if FamilyOf("nope") != "" {
		t.Error("FamilyOf of no Linux")
	}
}

// podman does not fit a container machine with alma8 (EL 8's runc and
// crun, live 2026-12-06); a vm with alma8 and alma9 anywhere it does.
// Nor alma8 with docker (EL 8's podman needs runc, Docker's
// containerd.io refuses it, live 2026-12-08): podman's clash, docker's
// lock from its side; alma9 and alma10 take both.
func TestPodmanRequiresAlma8(t *testing.T) {
	c := testCatalog(t)
	r := c["podman"].Requires
	if got := r.Fits("container", "alma8"); !strings.HasPrefix(got, "not on a container with alma8: EL 8's runc and crun") {
		t.Errorf("docker alma8: %q", got)
	}
	for _, m := range [][2]string{{"vm", "alma8"}, {"container", "alma9"}, {"container", "debian"}} {
		if got := r.Fits(m[0], m[1]); got != "" {
			t.Errorf("%s %s: %q", m[0], m[1], got)
		}
	}
	of := CatalogLookup(c)
	m := Machine{Kind: "vm", CanKVM: true, Distro: "alma8", Features: []string{"docker", "podman"}}
	if got := r.Clash(m); !strings.HasPrefix(got, "not with docker on alma8: EL 8's podman needs EL 8's runc") {
		t.Errorf("podman with docker on alma8: %q", got)
	}
	if got := ClashWith("docker", Machine{Kind: "vm", CanKVM: true, Distro: "alma8", Features: []string{"podman"}}, of); !strings.HasPrefix(got, "not with podman on alma8: ") {
		t.Errorf("docker beside podman on alma8: %q", got)
	}
	if got := r.Possible(m, of); got != "" {
		t.Errorf("podman possible on vm alma8: %q", got)
	}
	for _, d := range []string{"alma9", "alma10", "fedora", "debian"} {
		m.Distro = d
		if got := r.Clash(m); got != "" {
			t.Errorf("podman with docker on %s: %q", d, got)
		}
	}
}

// docker is vm only (dockerd needs CAP_SYS_ADMIN), with the way out.
func TestDockerRequires(t *testing.T) {
	c := testCatalog(t)
	if got := c["docker"].Requires.Fits("container", "debian"); got != "vm only: in a container take podman" {
		t.Errorf("docker in a container: %q", got)
	}
	if got := c["docker"].Requires.Fits("vm", "alma8"); got != "" {
		t.Errorf("docker on vm: %q", got)
	}
	for _, n := range []string{"podman", "build", "mise", "chrome"} {
		if why := c[n].Requires.Fits("container", "debian"); why != "" {
			t.Errorf("%s: requires %+v: %s", n, c[n].Requires, why)
		}
	}
}

// What the features need of a container machine: user namespaces for
// podman and chrome, setuid helpers for podman (newuidmap); the others
// nothing.
func TestNeeds(t *testing.T) {
	c := testCatalog(t)
	for _, tc := range []struct {
		names          []string
		userns, setuid bool
	}{
		{nil, false, false},
		{[]string{"build", "mise", "docker"}, false, false},
		{[]string{"chrome"}, true, false},
		{[]string{"build", "podman"}, true, true},
		{[]string{"nope"}, false, false},
	} {
		if u, s := Needs(c, tc.names); u != tc.userns || s != tc.setuid {
			t.Errorf("%v: userns %v setuid %v", tc.names, u, s)
		}
	}
	f, err := ParseFeature("mine", []byte("summary = \"x\"\nrequires = { userns = true }\npackages = { default = [\"x\"] }\n"))
	if err != nil {
		t.Fatal(err)
	}
	if u, s := Needs(map[string]*Feature{"mine": f}, []string{"mine"}); !u || s {
		t.Errorf("a user's feature: userns %v setuid %v", u, s)
	}
}

// scriptEnv runs a built-in feature's script with /etc under a dir of
// the test's and PATH only bin (mkdir, grep, sed, tr; a systemctl that
// logs to log, a sysctl that logs to sysctl.log; a modprobe that finds
// xt_addrtype unless there is a file no-addrtype).
func scriptEnv(t *testing.T, script string) (root string, run func() string) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	root = t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	stubs := map[string]string{
		"sysctl":   "echo \"sysctl $*\" >> " + filepath.Join(root, "sysctl.log"),
		"modprobe": "[ \"$*\" = \"-n -q xt_addrtype\" ] && [ ! -e " + filepath.Join(root, "no-addrtype") + " ]",
	}
	for n, s := range stubs {
		if err := os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"+s+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []string{"mkdir", "grep", "sed", "tr"} {
		p, err := exec.LookPath(c)
		if err != nil {
			t.Skip(err)
		}
		if err := os.Symlink(p, filepath.Join(bin, c)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\necho \"systemctl $*\" >> "+filepath.Join(root, "log")+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(script, "/etc/", root+"/etc/")
	return root, func() string {
		t.Helper()
		cmd := exec.Command("sh", "-euc", s)
		cmd.Env = []string{"PATH=" + bin}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
}

// docker's script writes daemon.json (docker0 10.123.0.1/24, its pools
// in 10.123.0.0/16) where there is none, restarts a running dockerd for
// it, and leaves one there alone.
func TestDockerScript(t *testing.T) {
	c := testCatalog(t)
	root, run := scriptEnv(t, c["docker"].Script["default"])
	if out := run(); out != "" {
		t.Errorf("output %q", out)
	}
	b, err := os.ReadFile(filepath.Join(root, "etc/docker/daemon.json"))
	var d struct {
		Bip   string `json:"bip"`
		Pools []struct {
			Base string `json:"base"`
			Size int    `json:"size"`
		} `json:"default-address-pools"`
	}
	if err != nil || json.Unmarshal(b, &d) != nil || d.Bip != "10.123.0.1/24" || len(d.Pools) != 1 || d.Pools[0].Base != DockerNet || d.Pools[0].Size != 24 {
		t.Errorf("daemon.json %v: %s", err, b)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "log")); string(b) != "systemctl try-restart docker.service\n" {
		t.Errorf("systemctl: %q", b)
	}
	os.Remove(filepath.Join(root, "log"))
	mine := []byte(`{"bip": "10.9.0.1/24"}`)
	if err := os.WriteFile(filepath.Join(root, "etc/docker/daemon.json"), mine, 0o644); err != nil {
		t.Fatal(err)
	}
	run()
	if b, _ := os.ReadFile(filepath.Join(root, "etc/docker/daemon.json")); string(b) != string(mine) {
		t.Errorf("the user's daemon.json: %s", b)
	}
	if _, err := os.Stat(filepath.Join(root, "log")); err == nil {
		t.Error("restarted for the user's daemon.json")
	}
	// A kernel with xt_addrtype: Docker's iptables backend, as it is.
	for _, f := range []string{"etc/sysctl.d", "sysctl.log"} {
		if _, err := os.Stat(filepath.Join(root, f)); err == nil {
			t.Errorf("%s with xt_addrtype", f)
		}
	}
}

// On a kernel without xt_addrtype (EL 10.3's vm machine) docker's script
// adds Docker's nftables firewall backend to daemon.json, ours or the
// user's (a firewall-backend of the user's stays), turns IPv4 forwarding
// on by a sysctl.d drop-in, now and for every boot, and restarts a
// running dockerd for it; a second run changes nothing.
func TestDockerScriptNoAddrtype(t *testing.T) {
	c := testCatalog(t)
	const nft = "# vmchamp, feature docker: Docker's nftables firewall backend leaves forwarding to the machine\nnet.ipv4.ip_forward = 1\n"
	type daemon struct {
		Backend string `json:"firewall-backend"`
		Bip     string `json:"bip"`
		Pools   []struct {
			Base string `json:"base"`
		} `json:"default-address-pools"`
		LogOpts map[string]string `json:"log-opts"`
	}
	for _, tc := range []struct {
		name, mine string // "-": no daemon.json
		want       daemon // its keys after (pools: their bases)
		nft        bool   // the drop-in, a restart
	}{
		{"none", "-", daemon{Backend: "nftables", Bip: "10.123.0.1/24"}, true},
		{"one line", `{"bip": "10.9.0.1/24"}`, daemon{Backend: "nftables", Bip: "10.9.0.1/24"}, true},
		{"lines", "{\n  \"log-driver\": \"json-file\",\n  \"log-opts\": {\"max-size\": \"10m\"}\n}\n", daemon{Backend: "nftables", LogOpts: map[string]string{"max-size": "10m"}}, true},
		{"empty object", " { }\n", daemon{Backend: "nftables"}, true},
		{"empty", "", daemon{Backend: "nftables"}, true},
		{"iptables of yours", `{"firewall-backend": "iptables"}`, daemon{Backend: "iptables"}, false},
		{"nftables of yours", `{"firewall-backend":"nftables"}`, daemon{Backend: "nftables"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, run := scriptEnv(t, c["docker"].Script["default"])
			if err := os.WriteFile(filepath.Join(root, "no-addrtype"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			f := filepath.Join(root, "etc/docker/daemon.json")
			if tc.mine != "-" {
				if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f, []byte(tc.mine), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if out := run(); out != "" {
				t.Errorf("output %q", out)
			}
			b, err := os.ReadFile(f)
			var d daemon
			if err != nil || json.Unmarshal(b, &d) != nil {
				t.Fatalf("daemon.json %v: not JSON:\n%s", err, b)
			}
			if tc.mine == "-" && (len(d.Pools) != 1 || d.Pools[0].Base != DockerNet) {
				t.Errorf("pools %+v", d.Pools)
			}
			d.Pools = nil
			if d.Backend != tc.want.Backend || d.Bip != tc.want.Bip || len(d.LogOpts) != len(tc.want.LogOpts) || d.LogOpts["max-size"] != tc.want.LogOpts["max-size"] {
				t.Errorf("daemon.json %+v, want %+v:\n%s", d, tc.want, b)
			}
			drop := filepath.Join(root, "etc/sysctl.d/90-vmchamp-docker.conf")
			in, _ := os.ReadFile(drop)
			sl, _ := os.ReadFile(filepath.Join(root, "sysctl.log"))
			lg, _ := os.ReadFile(filepath.Join(root, "log"))
			restart := tc.nft && !strings.Contains(tc.mine, "nftables")
			switch {
			case tc.nft && (string(in) != nft || string(sl) != "sysctl -q -p "+drop+"\n"):
				t.Errorf("drop-in %q, sysctl %q", in, sl)
			case !tc.nft && (in != nil || sl != nil):
				t.Errorf("a drop-in with the iptables backend: %q, sysctl %q", in, sl)
			case restart != (string(lg) == "systemctl try-restart docker.service\n"):
				t.Errorf("systemctl %q", lg)
			}
			// Again: the same, no restart.
			os.Remove(filepath.Join(root, "log"))
			run()
			if b2, _ := os.ReadFile(f); string(b2) != string(b) {
				t.Errorf("second run: daemon.json\n%s\nwas\n%s", b2, b)
			}
			if _, err := os.Stat(filepath.Join(root, "log")); err == nil {
				t.Error("second run restarted")
			}
		})
	}
}

// mise's script only drops its snippet into vmchamp's bash.d.
func TestMiseScript(t *testing.T) {
	c := testCatalog(t)
	root, run := scriptEnv(t, c["mise"].Script["default"])
	run()
	b, err := os.ReadFile(filepath.Join(root, "etc/vmchamp/bash.d/50-mise.sh"))
	if err != nil || string(b) != "command -v mise >/dev/null && eval \"$(mise activate bash)\"\n" {
		t.Errorf("50-mise.sh %v: %q", err, b)
	}
	ents, _ := os.ReadDir(filepath.Join(root, "etc"))
	if len(ents) != 1 || ents[0].Name() != "vmchamp" {
		t.Errorf("/etc has %v", ents)
	}
}
