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
func TestPodmanRequiresAlma8(t *testing.T) {
	r := testCatalog(t)["podman"].Requires
	if got := r.Fits("container", "alma8"); !strings.HasPrefix(got, "not on a container with alma8: EL 8's runc and crun") {
		t.Errorf("docker alma8: %q", got)
	}
	for _, m := range [][2]string{{"vm", "alma8"}, {"container", "alma9"}, {"container", "debian"}} {
		if got := r.Fits(m[0], m[1]); got != "" {
			t.Errorf("%s %s: %q", m[0], m[1], got)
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
// the test's and PATH only bin (mkdir, a systemctl that logs).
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
	for _, c := range []string{"mkdir"} {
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
