package settings

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/guest"
)

// The settings file is TOML: the header comment, the user's keys with
// their real types (numbers, booleans, a list of features), then what
// vmchamp keeps itself under a comment of its own; Parse reads it back.
func TestFormatTOML(t *testing.T) {
	s := Settings{
		Name: "app", Distro: "debian", Backend: engine.BackendContainer,
		Engine: engine.KindDocker, EngineHost: "unix:///run/docker.sock",
		Network: engine.NetFiltered, Features: "docker,mise", Auth: []string{"claude", "ssh"},
		Clone: true, CloneID: "0123abcd", NoSudo: true, Clipboard: ClipboardQuiet,
		GitName: `Ann "A" O'Neil`, GitEmail: "ann@example.org",
	}
	want := `# vmchamp setup for /src/app; change it with: vmchamp setup
name = "app"
distro = "debian"
backend = "container"
network = "filtered"
features = ["docker", "mise"]
clone = true
sudo = false
clipboard = "quiet"
auth = ["claude", "ssh"]
git_name = "Ann \"A\" O'Neil"
git_email = "ann@example.org"

# managed by vmchamp
engine = "docker"
engine_host = "unix:///run/docker.sock"
clone_id = "0123abcd"
`
	b := s.Format("/src/app")
	if string(b) != want {
		t.Errorf("Format:\n%s\nwant:\n%s", b, want)
	}
	back, err := Parse(b)
	if err != nil || !reflect.DeepEqual(*back, s) {
		t.Errorf("Parse(Format) = %+v, %v; want %+v", back, err, s)
	}

	// A vm: its sizes as numbers, no features an empty list, nothing
	// managed yet: no such comment.
	vm := Settings{Distro: "debian", Backend: engine.BackendVM, CPUs: 4, MemMiB: 8192, DiskGiB: 60, Nested: true, Balloon: true, Network: engine.NetAll}
	b = vm.Format("/src/v")
	for _, l := range []string{"\ncpus = 4\n", "\nmemory = 8192\n", "\ndisk = 60\n", "\nnested = true\n", "\nfeatures = []\n"} {
		if !strings.Contains(string(b), l) {
			t.Errorf("no %q in:\n%s", l, b)
		}
	}
	if strings.Contains(string(b), "managed") {
		t.Errorf("a managed section without managed keys:\n%s", b)
	}
	if back, err := Parse(b); err != nil || !reflect.DeepEqual(*back, vm) {
		t.Errorf("vm: Parse(Format) = %+v, %v; want %+v", back, err, vm)
	}
}

// A file written by hand: comments, keys in any order, quoted keys,
// literal strings; a key of the user's in the managed part counts the
// same.
func TestParseHandWritten(t *testing.T) {
	in := `# mine
'backend' = 'container'   # by hand
features = [
  "mise",   # tools
  "docker",
]
clone_id = "0123abcd"
"network" = "internet"
`
	s, err := Parse([]byte(in))
	if err != nil || s.Backend != engine.BackendContainer || s.Features != "docker,mise" || s.Network != engine.NetInternet || s.CloneID != "0123abcd" {
		t.Errorf("%+v, %v", s, err)
	}
}

// Peek reads one key, also of settings that do not load.
func TestPeek(t *testing.T) {
	b := []byte("backend = \"nope\"\nname = \"x\"\nfeatures = [\"a\", \"b\"]\n")
	if Peek(b, "name") != "x" || Peek(b, "features") != "a,b" || Peek(b, "clone_id") != "" {
		t.Errorf("Peek: %q %q", Peek(b, "name"), Peek(b, "features"))
	}
	broken := []byte("bogus\nname = \"y\"\n")
	if Peek(broken, "name") != "y" {
		t.Errorf("broken: %q", Peek(broken, "name"))
	}
}

// setup KEY=VALUE: each key set as the form sets it, checked as the
// form checks it; what vmchamp keeps itself is no key of setup's.
func TestSet(t *testing.T) {
	h := Host{CPUs: 8, MemMiB: 16384, VMs: true, Vsock: true, Engine: true, Git: true,
		Features: []FeatureChoice{{Name: "docker", Groups: []string{"docker"}, Requires: &guest.Requires{Kind: []string{"vm"}}}, {Name: "mise"}}}
	base := Settings{Distro: "debian", Backend: engine.BackendVM, CPUs: 2, MemMiB: 2048, DiskGiB: 40, Network: engine.NetFiltered, Balloon: true}
	for _, c := range []struct {
		pairs [][2]string
		check func(Settings) bool
	}{
		{[][2]string{{"cpus", "4"}}, func(s Settings) bool { return s.CPUs == 4 }},
		{[][2]string{{"memory", "8G"}}, func(s Settings) bool { return s.MemMiB == 8192 }},
		{[][2]string{{"memory", "4096"}}, func(s Settings) bool { return s.MemMiB == 4096 }},
		{[][2]string{{"disk", "100"}}, func(s Settings) bool { return s.DiskGiB == 100 }},
		{[][2]string{{"network", "internet"}}, func(s Settings) bool { return s.Network == engine.NetInternet }},
		{[][2]string{{"features", "mise,docker"}}, func(s Settings) bool { return s.Features == "docker,mise" }},
		{[][2]string{{"features", "docker"}, {"features", "none"}}, func(s Settings) bool { return s.Features == "" }},
		{[][2]string{{"sudo", "no"}}, func(s Settings) bool { return s.NoSudo }},
		{[][2]string{{"nested", "true"}, {"auth", "ssh,claude"}, {"clone", "on"}}, func(s Settings) bool { return s.Nested && s.AuthSSH() && s.AuthClaude() && s.Clone }},
		{[][2]string{{"clipboard", "quiet"}}, func(s Settings) bool { return s.Clipboard == ClipboardQuiet }},
		{[][2]string{{"name", "other"}}, func(s Settings) bool { return s.Name == "other" }},
		{[][2]string{{"distro", "fedora"}}, func(s Settings) bool { return s.Distro != "debian" && strings.HasPrefix(s.Distro, "fedora") }},
		// The backend makes the network one it has, as the form does.
		{[][2]string{{"backend", "container"}}, func(s Settings) bool { return s.Backend == engine.BackendContainer && s.Network == engine.NetFiltered }},
	} {
		s := base
		for _, p := range c.pairs {
			if err := s.Set(h, p[0], p[1]); err != nil {
				t.Errorf("%v: %v", c.pairs, err)
			}
		}
		if !c.check(s) {
			t.Errorf("%v: %+v", c.pairs, s)
		}
	}
	for _, c := range []struct{ key, value, want string }{
		{"cpus", "0", `cpus: "0" is not a number of CPUs`},
		{"cpus", "9", "cpus: 9 CPUs are more than the host has (at most 8)"},
		{"memory", "lots", `memory: "lots" is not an amount of memory`},
		{"disk", "5", `disk: "5" is not a disk size (10 to 2048 GiB)`},
		{"network", "wifi", `network: "wifi" is not a network: all, internet, filtered, closed`},
		{"backend", "qemu", `backend: "qemu" is not a backend: vm or container`},
		{"features", "nope", "no feature nope (there are: docker, mise)"},
		{"nested", "maybe", `nested: "maybe" is not true or false`},
		{"clipboard", "loud", `clipboard: "loud" is not yes, quiet or no`},
		{"distro", "plan9", `distro: "plan9" is not one of the Linuxes: `},
		{"name", "a b", `name: "a b" is not a name: lowercase letters`},
		{"clone_id", "0123abcd", `unknown key "clone_id": the keys are name, distro, backend, arch, cpus,`},
		{"engine", "docker", `unknown key "engine": `},
		{"timezone", "UTC", `unknown key "timezone": `},
	} {
		s := base
		err := s.Set(h, c.key, c.value)
		if err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%s=%s: %v, want %s…", c.key, c.value, err, c.want)
		}
		if !reflect.DeepEqual(s, base) {
			t.Errorf("%s=%s changed s: %+v", c.key, c.value, s)
		}
	}
	// A container has no sizes; docker does not fit it (vm only).
	ctr := base
	ctr.Backend = engine.BackendContainer
	if err := ctr.Set(h, "cpus", "2"); err == nil || !strings.Contains(err.Error(), "cpus: not with backend container") {
		t.Errorf("container cpus: %v", err)
	}
	if err := ctr.Set(h, "features", "docker"); err == nil || !strings.Contains(err.Error(), "feature docker does not fit") {
		t.Errorf("container docker: %v", err)
	}
	// sudo no and a feature that puts the user in a group: refused.
	ns := base
	ns.NoSudo = true
	if err := ns.Set(h, "features", "docker"); err == nil || !strings.Contains(err.Error(), "group docker") {
		t.Errorf("no sudo docker: %v", err)
	}
	// clone needs a git repo.
	if s := base; s.Set(Host{}, "clone", "true") == nil {
		t.Error("clone without git")
	}
	if !slices.Equal(SetupKeys()[:3], []string{"name", "distro", "backend"}) || slices.ContainsFunc(SetupKeys(), func(k string) bool { return managedKeys[k] }) {
		t.Errorf("SetupKeys = %q", SetupKeys())
	}
	for _, k := range SetupKeys() {
		if KeyHelp(k) == "" {
			t.Errorf("%s has no help", k)
		}
	}
}

// auth takes only the tools of vmchamp auth (claude, codex, ssh), from setup and from
// the file; the file has it only when some are set.
func TestAuthSetting(t *testing.T) {
	h := Host{CPUs: 8, MemMiB: 16384, VMs: true, Engine: true}
	s := Settings{Distro: "debian", Backend: engine.BackendContainer, Network: engine.NetFiltered}
	if strings.Contains(string(s.Format("/p")), "auth") {
		t.Errorf("auth written while none:\n%s", s.Format("/p"))
	}
	for _, v := range []string{"gemini", "claude,gemini", "agent", "yes"} {
		if err := s.Set(h, "auth", v); err == nil || !strings.Contains(err.Error(), "claude") {
			t.Errorf("auth=%s: %v, want refused naming claude", v, err)
		}
	}
	if _, err := Parse([]byte(`auth = ["gemini"]` + "\n")); err == nil {
		t.Error("auth = [gemini] read")
	}
	cs := s
	if err := cs.Set(h, "auth", "codex, claude"); err != nil || !cs.AuthCodex() || !slices.Equal(cs.Auth, []string{"claude", "codex"}) {
		t.Errorf("auth=codex,claude: %v %q", err, cs.Auth)
	}
	if c, err := Parse(cs.Format("/p")); err != nil || !c.AuthCodex() || !c.AuthClaude() {
		t.Errorf("auth = [claude, codex] read back: %v", err)
	}
	if err := s.Set(h, "auth", "Claude, claude"); err != nil || !s.AuthClaude() || !slices.Equal(s.Auth, []string{"claude"}) {
		t.Fatalf("auth=claude: %v %q", err, s.Auth)
	}
	b := s.Format("/p")
	if !strings.Contains(string(b), "\nauth = [\"claude\"]\n") {
		t.Errorf("auth not written:\n%s", b)
	}
	if back, err := Parse(b); err != nil || !back.AuthClaude() {
		t.Errorf("read back: %v %+v", err, back)
	}
	if err := s.Set(h, "auth", "none"); err != nil || s.AuthClaude() || s.Auth != nil {
		t.Errorf("auth=none: %v %q", err, s.Auth)
	}
}
