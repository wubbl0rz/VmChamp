package guest

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	debian13 = Target{ID: "debian", VersionID: "13", Codename: "trixie", Systemd: true, PM: "apt"}
	ubuntu22 = Target{ID: "ubuntu", VersionID: "22.04", Codename: "jammy", IDLike: []string{"debian"}, Systemd: true, PM: "apt"}
	ubuntu24 = Target{ID: "ubuntu", VersionID: "24.04", Codename: "noble", IDLike: []string{"debian"}, Systemd: true, PM: "apt"}
	fedora45 = Target{ID: "fedora", VersionID: "45", Systemd: true, PM: "dnf"}
	alma9    = Target{ID: "almalinux", VersionID: "9.9", IDLike: []string{"rhel", "centos", "fedora"}, Systemd: true, PM: "dnf"}
	alma8    = Target{ID: "almalinux", VersionID: "8.10", IDLike: []string{"rhel", "centos", "fedora"}, Systemd: true, PM: "dnf"}
	arch     = Target{ID: "arch", Systemd: true, PM: "pacman"}
	cachyos  = Target{ID: "cachyos", IDLike: []string{"arch"}, Systemd: true, PM: "pacman"}
)

// browserTOML is a test-only feature (the built-ins have no notHere
// and no enableRepos).
const browserTOML = `summary = "a browser"

[packages]
debian = ["chromium"]
fedora = ["chromium"]
rhel = ["chromium"]
arch = ["chromium"]

[notHere]
ubuntu = "Ubuntu's chromium package only installs the snap"
almalinux-8 = "EPEL 8's chromium is no longer updated"

[enableRepos]
rhel = ["epel"]
`

// testCatalog is the built-in catalog plus the test feature "chromium".
func testCatalog(t *testing.T) map[string]*Feature {
	t.Helper()
	c, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	f, err := ParseFeature("chromium", []byte(browserTOML))
	if err != nil {
		t.Fatal(err)
	}
	c[f.Name] = f
	return c
}

func TestCatalogParses(t *testing.T) {
	c, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"docker", "build"} {
		if c[n] == nil || c[n].Hash == "" {
			t.Errorf("no built-in feature %s", n)
		}
	}
}

func TestResolveDistros(t *testing.T) {
	c := testCatalog(t)
	for _, tc := range []struct {
		t            Target
		names        []string
		pkgs, repos  string
		enable, errs string
	}{
		{debian13, []string{"docker", "chromium", "build", "docker"}, "docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin chromium build-essential", "docker-ce", "", ""},
		{ubuntu24, []string{"docker"}, "docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin", "docker-ce", "", ""},
		{ubuntu24, []string{"chromium"}, "", "", "", "chromium is not for ubuntu 24.04: Ubuntu's chromium package only installs the snap"},
		{fedora45, []string{"docker", "chromium"}, "docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin chromium", "docker-ce", "", ""},
		{alma9, []string{"docker", "chromium"}, "docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin chromium", "docker-ce", "epel", ""},
		{alma8, []string{"chromium"}, "", "", "", "chromium is not for almalinux 8.10: EPEL 8's"},
		{arch, []string{"docker", "chromium"}, "docker docker-compose docker-buildx chromium", "", "", ""},
		{cachyos, []string{"docker", "build"}, "docker docker-compose docker-buildx base-devel", "", "", ""},
		{debian13, []string{"build", "mise"}, "build-essential mise", "mise", "", ""},
		{ubuntu22, []string{"mise"}, "mise", "mise", "", ""},
		{fedora45, []string{"build", "mise"}, "@development-tools @c-development mise", "mise", "", ""},
		{alma9, []string{"build", "mise"}, "@development mise", "mise", "", ""},
		{arch, []string{"build", "mise"}, "base-devel mise", "", "", ""},
		{debian13, []string{"nope"}, "", "", "", `"nope" is not a feature (vmchamp features on the host lists them); install packages with apt-get: sudo apt-get install nope`},
		{alma9, []string{"tree"}, "", "", "", "install packages with dnf: sudo dnf install tree"},
	} {
		p, err := Resolve(c, tc.names, tc.t)
		if tc.errs != "" {
			if err == nil || !strings.Contains(err.Error(), tc.errs) {
				t.Errorf("%s %v: error %v, want %q", tc.t, tc.names, err, tc.errs)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s %v: %v", tc.t, tc.names, err)
			continue
		}
		var repos []string
		for _, r := range p.Repos {
			repos = append(repos, r.Name)
		}
		if got := strings.Join(p.Packages, " "); got != tc.pkgs {
			t.Errorf("%s %v: packages %q, want %q", tc.t, tc.names, got, tc.pkgs)
		}
		if got := strings.Join(repos, " "); got != tc.repos {
			t.Errorf("%s %v: repos %q, want %q", tc.t, tc.names, got, tc.repos)
		}
		if got := strings.Join(p.Enable, " "); got != tc.enable {
			t.Errorf("%s %v: enable %q, want %q", tc.t, tc.names, got, tc.enable)
		}
	}
}

func TestResolveDocker(t *testing.T) {
	c := testCatalog(t)
	p, err := Resolve(c, []string{"docker"}, alma9)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Services, []string{"docker"}) || !slices.Equal(p.Groups, []string{"docker"}) {
		t.Errorf("services %v groups %v", p.Services, p.Groups)
	}
	if got := strings.Join(p.Hosts(), " "); got != "download.docker.com" {
		t.Errorf("hosts %q", got)
	}
	// A container machine (no systemd) is a target like any other.
	ct := debian13
	ct.Systemd = false
	p, err = Resolve(c, []string{"docker", "chromium", "build", "mise"}, ct)
	if err != nil || !slices.Equal(p.Services, []string{"docker"}) {
		t.Errorf("docker, chromium, build, mise without systemd: %v %+v", err, p)
	}
}

// A service that does not start is a warning: the install ends without
// an error, the feature counts as applied, and a rerun tries again.
func TestApplyServiceWarning(t *testing.T) {
	installed := map[string]bool{"docker-cli": true, "docker-compose": true, "docker-buildx": true, "moby-engine": true}
	c, _ := Catalog()
	rawhide := Target{ID: "fedora", VersionID: "46", Systemd: true, PM: "dnf"}
	p, err := Resolve(c, []string{"docker"}, rawhide)
	if err != nil {
		t.Fatal(err)
	}
	p.Groups = nil
	fakeRoot(t, nil)
	fs := &fakeSystem{installed: installed}
	fs.fake(t)
	runCmd = func(w io.Writer, env []string, argv ...string) error {
		fs.ran = append(fs.ran, strings.Join(argv, " "))
		if argv[0] != "systemctl" {
			return nil // the script
		}
		fmt.Fprint(w, "Synchronizing state of docker.service with SysV service script with /usr/lib/systemd/systemd-sysv-install.\n"+
			"Job for docker.service failed because the control process exited with error code.\n"+
			"See \"systemctl status docker.service\" and \"journalctl -xeu docker.service\" for details.\n")
		return errors.New("exit status 1")
	}
	const want = "features: warning: docker installed; the service docker did not start: Job for docker.service failed because the control process exited with error code.\n"
	for run := 1; run <= 2; run++ {
		fs.ran = nil
		var out bytes.Buffer
		if err := apply(&out, p, InstallOptions{}); err != nil {
			t.Fatalf("run %d: %v\n%s", run, err, out.String())
		}
		ran := []string{"systemctl enable --now docker"}
		if run == 1 {
			// Once more after the script.
			ran = append(ran, "/bin/sh -euc "+c["docker"].Script["default"], "systemctl reset-failed docker", "systemctl enable --now docker")
		}
		if !strings.HasSuffix(out.String(), want) || !slices.Equal(fs.ran, ran) {
			t.Errorf("run %d: ran %q\n%s", run, fs.ran, out.String())
		}
		if a := readApplied(); a.Features["docker"].Hash != c["docker"].Hash {
			t.Errorf("run %d: docker not applied: %+v", run, a)
		}
	}

	// Without systemd: no systemctl (the script only), the same warning
	// with the reason.
	fakeRoot(t, nil)
	fs.ran = nil
	p.Target.Systemd = false
	var out bytes.Buffer
	if err := apply(&out, p, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fs.ran, []string{"/bin/sh -euc " + c["docker"].Script["default"]}) || !strings.HasSuffix(out.String(), "features: warning: docker installed; the service docker did not start: systemd does not run here\n") {
		t.Errorf("no systemd: ran %q\n%s", fs.ran, out.String())
	}

	// A service the script makes startable (docker's daemon.json without
	// xt_addrtype): it starts after the script, no warning.
	fakeRoot(t, nil)
	fs.ran = nil
	p.Target.Systemd = true
	scriptRan := false
	runCmd = func(w io.Writer, env []string, argv ...string) error {
		fs.ran = append(fs.ran, strings.Join(argv, " "))
		switch {
		case argv[0] != "systemctl":
			scriptRan = true
		case argv[1] == "enable" && !scriptRan:
			fmt.Fprint(w, "Job for docker.service failed because the control process exited with error code.\n")
			return errors.New("exit status 1")
		}
		return nil
	}
	out.Reset()
	if err := apply(&out, p, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	ran := []string{"systemctl enable --now docker", "/bin/sh -euc " + c["docker"].Script["default"], "systemctl reset-failed docker", "systemctl enable --now docker"}
	if !slices.Equal(fs.ran, ran) || strings.Contains(out.String(), "warning") {
		t.Errorf("started after the script: ran %q\n%s", fs.ran, out.String())
	}
}

// A command's output goes to the user as it runs and to the log; its
// failure names it and its exit status, without repeating the output.
func TestRunPassesOutputThrough(t *testing.T) {
	old := runCmd
	t.Cleanup(func() { runCmd = old })
	runCmd = func(w io.Writer, env []string, argv ...string) error {
		fmt.Fprint(w, "E: Unable to locate package nope\n")
		return errors.New("exit status 100")
	}
	var out, log bytes.Buffer
	r := &runner{out: &out, log: &log, logBuf: &bytes.Buffer{}}
	err := r.run(nil, "apt-get", "install", "nope")
	if err == nil || err.Error() != "apt-get install nope failed (exit status 100)" {
		t.Errorf("error %v", err)
	}
	if out.String() != "E: Unable to locate package nope\n" || log.String() != "$ apt-get install nope\nE: Unable to locate package nope\n" {
		t.Errorf("out %q log %q", out.String(), log.String())
	}
}

func TestSystemctlWhy(t *testing.T) {
	for _, c := range []struct{ out, want string }{
		{"Failed to enable unit: Unit file docker.service does not exist.\n", "Failed to enable unit: Unit file docker.service does not exist."},
		{"Created symlink /etc/systemd/system/x → y.\nsomething odd happened\nSee the log.\n", "something odd happened"},
		{"", "systemctl enable --now docker failed (exit status 1)"},
	} {
		if got := systemctlWhy(c.out, errors.New("systemctl enable --now docker failed (exit status 1)")); got != c.want {
			t.Errorf("%q: %q, want %q", c.out, got, c.want)
		}
	}
}

func TestKeysPrecedence(t *testing.T) {
	f := &Feature{Packages: map[string][]string{"debian": {"a"}, "ubuntu": {"b"}, "ubuntu-22.04": {}, "almalinux-8": {"c8"}, "rhel": {"r"}, "fedora": {"f"}, "default": {"d"}}}
	for _, c := range []struct {
		t    Target
		want string
	}{
		{ubuntu24, "b"},
		{Target{ID: "ubuntu", VersionID: "22.04", IDLike: []string{"debian"}}, ""},
		{debian13, "a"},
		{alma8, "c8"},
		{alma9, "r"},
		{fedora45, "f"},
		{arch, "d"},
	} {
		got, ok := pick(f.Packages, c.t.Keys())
		if !ok || strings.Join(got, "") != c.want {
			t.Errorf("%s: %q %v, want %q", c.t, got, ok, c.want)
		}
	}
	if got := strings.Join(alma9.Keys(), " "); got != "almalinux-9.9 almalinux-9 almalinux rhel default" {
		t.Errorf("keys %q", got)
	}
	// Only the nearest relative: Fedora's packages are not AlmaLinux's.
	fed, err := ParseFeature("fed", []byte("summary = \"x\"\n[packages]\nfedora = [\"f\"]\ndebian = [\"d\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = Resolve(map[string]*Feature{"fed": fed}, []string{"fed"}, alma9)
	if err == nil || err.Error() != "feature fed has no entry for almalinux 9.9" {
		t.Errorf("fedora's entry on alma: %v", err)
	}
}

// familyTargets are a machine of each distro vmchamp offers, by family.
var familyTargets = []Target{
	debian13,
	{ID: "debian", Codename: "forky", Systemd: true, PM: "apt"}, // testing, sid: no VERSION_ID
	{ID: "ubuntu", VersionID: "26.04", Codename: "resolute", IDLike: []string{"debian"}, Systemd: true, PM: "apt"},
	ubuntu24, ubuntu22,
	fedora45,
	{ID: "fedora", VersionID: "46", Systemd: true, PM: "dnf"}, // rawhide
	alma8, alma9,
	{ID: "almalinux", VersionID: "10.1", IDLike: []string{"rhel", "centos", "fedora"}, Systemd: true, PM: "dnf"},
	arch, cachyos,
}

// Every built-in feature has an entry (or a deliberate refusal) for each
// distro family, not "default" by chance: "default" counts only where the
// feature has one on purpose (packages or sources under it, or script only).
func TestBuiltinFamilies(t *testing.T) {
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for n, f := range c {
		deliberate := len(f.Packages)+len(f.Sources) == 0
		if _, ok := f.Packages["default"]; ok {
			deliberate = true
		}
		if _, ok := f.Sources["default"]; ok {
			deliberate = true
		}
		for _, tg := range familyTargets {
			key := ""
			for _, k := range tg.Keys() {
				_, okN := f.NotHere[k]
				_, okP := f.Packages[k]
				_, okS := f.Script[k]
				_, okSrc := f.Sources[k]
				if okN || okP || okS || okSrc {
					key = k
					break
				}
			}
			switch {
			case key == "":
				t.Errorf("%s: no entry for %s", n, tg)
			case key == "default" && !deliberate:
				t.Errorf("%s: %s takes the default by chance", n, tg)
			}
			if _, ok := f.NotHere[key]; ok || f.Sources[key] != nil {
				continue // a refusal; sources would probe the network
			}
			if _, err := Resolve(c, []string{n}, tg); err != nil {
				t.Errorf("%s on %s: %v", n, tg, err)
			}
		}
	}
}

func TestParseFeatureChecks(t *testing.T) {
	for _, b := range []string{
		`packages = { debian = ["a\"b"] }`,
		`packages = { debian = ["a;rm"] }`,
		`packages = { debian = [] }` + "\n" + `repos = { rhel = [{ name = "x", url = "https://e", key = "https://e/k", fingerprint = "abc" }] }`,
		`packages = { debian = [] }` + "\n" + `repos = { rhel = [{ name = "x", url = "http://e", key = "https://e/k", fingerprint = "060A61C51B558A7F742B77AAC52FEB6B621E9F35" }] }`,
		`packages = { debian = [] }` + "\n" + `repos = { rhel = [{ name = "x", url = "https://e/'x", key = "https://e/k", fingerprint = "060A61C51B558A7F742B77AAC52FEB6B621E9F35" }] }`,
		`services = ["a b"]` + "\n" + `packages = { debian = [] }`,
		`unknown = 1` + "\n" + `packages = { debian = [] }`,
		`summary = "nothing"`,
		`{"summary": "json"}`,
	} {
		if _, err := ParseFeature("x", []byte(b)); err == nil {
			t.Errorf("accepted %s", b)
		}
	}
	f, err := ParseFeature("x", []byte(`[packages]
rhel = []

[[repos.rhel]]
name = "docker-ce"
url = "https://download.docker.com/linux/rhel/$releasever/$basearch/stable"
key = "https://download.docker.com/linux/rhel/gpg"
fingerprint = "060a 61c5 1B55 8A7F 742B 77AA C52F EB6B 621E 9F35"
`))
	if err != nil {
		t.Fatal(err)
	}
	if fp := f.Repos["rhel"][0].Fingerprint; fp != "060A61C51B558A7F742B77AAC52FEB6B621E9F35" {
		t.Errorf("fingerprint %q", fp)
	}
}

func TestInstallOSRelease(t *testing.T) {
	tg := parseOSRelease("PRETTY_NAME=\"Ubuntu 24.04\"\nID=ubuntu\nID_LIKE=debian\nVERSION_ID=\"24.04\"\nVERSION_CODENAME=noble\n")
	if tg.ID != "ubuntu" || tg.VersionID != "24.04" || tg.Codename != "noble" || !slices.Equal(tg.IDLike, []string{"debian"}) {
		t.Errorf("%+v", tg)
	}
}

func TestParseInstallArgs(t *testing.T) {
	o, err := ParseInstallArgs([]string{"--dry-run", "--user=max", "--", "docker", "build"})
	if err != nil || !o.DryRun || o.User != "max" || strings.Join(o.Names, ",") != "docker,build" {
		t.Errorf("%+v %v", o, err)
	}
	if _, err := ParseInstallArgs(nil); err != ErrUsage {
		t.Errorf("no names: %v", err)
	}
	if _, err := ParseInstallArgs([]string{"--bogus", "x"}); err == nil {
		t.Error("--bogus accepted")
	}
	if _, err := ParseInstallArgs([]string{"--list"}); err == nil {
		t.Error("--list accepted")
	}
}

func TestKeyFingerprint(t *testing.T) {
	key, err := os.ReadFile("testdata/docker-rhel.asc")
	if err != nil {
		t.Fatal(err)
	}
	const fp = "060A61C51B558A7F742B77AAC52FEB6B621E9F35"
	if armored, err := checkKey(key, fp); err != nil || !armored {
		t.Fatalf("docker's key: %v %v", armored, err)
	}
	if _, err := checkKey(key, "9DC858229FC7DD38854AE2D88D81803C0EBFCD88"); err == nil {
		t.Error("another fingerprint accepted")
	}
	// The binary form, and a file with a second key in it.
	bin, err := dearmor(key)
	if err != nil {
		t.Fatal(err)
	}
	if armored, err := checkKey(bin, fp); err != nil || armored {
		t.Errorf("binary: %v %v", armored, err)
	}
	if _, err := checkKey(append(slices.Clone(bin), bin...), fp); err != nil {
		t.Errorf("the same key twice: %v", err)
	}
	mise, err := os.ReadFile("testdata/mise-gpg-key.pub")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := checkKey(append(slices.Clone(key), mise...), fp); err != nil {
		// Only the first armored block is read; a binary second key is
		// caught below.
		t.Logf("two blocks: %v", err)
	}
	// The feature mise pins this key (mise.jdx.dev/gpg-key.pub, "mise
	// releases", expires 2028-01-02: a new pin before then).
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for k, rs := range c["mise"].Repos {
		if armored, err := checkKey(mise, rs[0].Fingerprint); err != nil || !armored || rs[0].Key != "https://mise.jdx.dev/gpg-key.pub" {
			t.Errorf("mise's repository for %s: %v %v %s", k, armored, err, rs[0].Key)
		}
	}
	mbin, _ := dearmor(mise)
	if _, err := checkKey(append(slices.Clone(bin), mbin...), fp); err == nil || !strings.Contains(err.Error(), "24853EC9F655CE80B48E6C3A8B81C9D17413A06D") {
		t.Errorf("a second key: %v", err)
	}
	if _, err := checkKey([]byte("hello"), fp); err == nil {
		t.Error("garbage accepted")
	}
	if _, err := checkKey([]byte(base64.StdEncoding.EncodeToString([]byte{0x99, 0x00, 0x05, 1})), fp); err == nil {
		t.Error("short packet accepted")
	}
}

func TestSetRepoEnabled(t *testing.T) {
	in := "[crb]\nname=CRB\nenabled=0\n\n[crb-source]\nenabled=0\n"
	out, found, changed := setRepoEnabled([]byte(in), "crb")
	if !found || !changed || string(out) != "[crb]\nname=CRB\nenabled=1\n\n[crb-source]\nenabled=0\n" {
		t.Errorf("%q %v %v", out, found, changed)
	}
	if _, found, changed := setRepoEnabled(out, "crb"); !found || changed {
		t.Errorf("again: %v %v", found, changed)
	}
	out, _, changed = setRepoEnabled([]byte("[a]\nname=A\n[powertools]\nname=P\n"), "powertools")
	if !changed || string(out) != "[a]\nname=A\n[powertools]\nname=P\nenabled=1\n" {
		t.Errorf("no enabled line: %q", out)
	}
	if _, found, _ := setRepoEnabled([]byte("[a]\n"), "crb"); found {
		t.Error("found crb in [a]")
	}
}

func TestRepoText(t *testing.T) {
	r := Repo{Name: "x", URL: "https://e/deb", Components: "stable", Key: "https://e/k", Fingerprint: "F"}
	k, f := repoFiles(debian13, r)
	s, err := repoText(debian13, r, k)
	if err != nil || f != "/etc/apt/sources.list.d/vmchamp-x.sources" ||
		s != "# vmchamp (features)\nTypes: deb\nURIs: https://e/deb\nSuites: trixie\nComponents: stable\nSigned-By: /etc/apt/keyrings/vmchamp-x.asc\n" {
		t.Errorf("apt: %s %q %v", f, s, err)
	}
	k, f = repoFiles(alma9, r)
	s, _ = repoText(alma9, r, k)
	if f != "/etc/yum.repos.d/vmchamp-x.repo" || !strings.Contains(s, "[x]\n") || !strings.Contains(s, "gpgcheck=1\ngpgkey=file:///etc/pki/rpm-gpg/vmchamp-x.asc\n") {
		t.Errorf("dnf: %s %q", f, s)
	}
	if _, err := repoText(Target{ID: "debian", PM: "apt"}, r, k); err == nil {
		t.Error("apt without a suite accepted")
	}
}

// fakeSystem fakes the commands apply runs and queries: installed
// packages and what each command did.
type fakeSystem struct {
	installed map[string]bool
	ran       []string
}

func (fs *fakeSystem) fake(t *testing.T) {
	oldRun, oldQuery, oldFetch := runCmd, queryCmd, fetchKey
	t.Cleanup(func() { runCmd, queryCmd, fetchKey = oldRun, oldQuery, oldFetch })
	runCmd = func(w io.Writer, env []string, argv ...string) error {
		fs.ran = append(fs.ran, strings.Join(argv, " "))
		if argv[0] == "systemctl" {
			fs.installed["unit:"+argv[len(argv)-1]] = true
		}
		if argv[0] == "dnf" && argv[1] == "install" {
			for _, a := range argv[2:] {
				if !strings.HasPrefix(a, "-") {
					fs.installed[a] = true
				}
			}
		}
		return nil
	}
	queryCmd = func(argv ...string) ([]byte, error) {
		switch argv[0] {
		case "rpm":
			if fs.installed[argv[len(argv)-1]] {
				return []byte(argv[len(argv)-1]), nil
			}
			return nil, os.ErrNotExist
		case "systemctl":
			if fs.installed["unit:"+argv[len(argv)-1]] {
				return nil, nil
			}
			return nil, os.ErrNotExist
		}
		return nil, os.ErrNotExist
	}
	fetchKey = func(string) ([]byte, error) { return os.ReadFile("testdata/docker-rhel.asc") }
}

// A second run with everything there does nothing; the first only
// what is missing.
func TestApplyIdempotent(t *testing.T) {
	fakeRoot(t, nil)
	fs := &fakeSystem{installed: map[string]bool{"docker-cli": true, "docker-compose": true, "docker-buildx": true}}
	fs.fake(t)
	c, _ := Catalog()
	rawhide := Target{ID: "fedora", VersionID: "46", Systemd: true, PM: "dnf"}
	p, err := Resolve(c, []string{"docker"}, rawhide)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := apply(&out, p, InstallOptions{User: ""}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	// The fake root has no group docker (the guard keeps the real
	// /etc/group out).
	want := []string{"dnf install -y --setopt=install_weak_deps=False moby-engine", "groupadd -r docker", "systemctl enable --now docker"}
	if len(fs.ran) < len(want) || !slices.Equal(fs.ran[:len(want)], want) {
		t.Errorf("ran %q, want %q first", fs.ran, want)
	}
	a := readApplied()
	if a.Engine != EngineVersion || a.Features["docker"].Hash != c["docker"].Hash || !strings.HasPrefix(a.Features["docker"].Source, "Fedora's moby-engine") {
		t.Errorf("applied %+v", a)
	}
	fs.ran = nil
	out.Reset()
	if err := apply(&out, p, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	// groupadd: the fake root has no group docker; the rest is there.
	if slices.ContainsFunc(fs.ran, func(s string) bool { return !strings.HasPrefix(s, "groupadd") }) {
		t.Errorf("second run ran %q\n%s", fs.ran, out.String())
	}
}

// A repository is added once: its key checked against the pin, the
// files written; the second time nothing is fetched.
func TestApplyRepo(t *testing.T) {
	fakeRoot(t, nil)
	fs := &fakeSystem{installed: map[string]bool{}}
	fs.fake(t)
	fetched := 0
	fetchKey = func(string) ([]byte, error) { fetched++; return os.ReadFile("testdata/docker-rhel.asc") }
	c, _ := Catalog()
	p, _ := Resolve(c, []string{"docker"}, alma9)
	p.Services, p.Groups = nil, nil
	var out bytes.Buffer
	if err := apply(&out, p, InstallOptions{}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	repo := read(t, "/etc/yum.repos.d/vmchamp-docker-ce.repo")
	if !strings.Contains(repo, "baseurl=https://download.docker.com/linux/rhel/$releasever/$basearch/stable\n") {
		t.Errorf("repo file:\n%s", repo)
	}
	if fetched != 1 || !strings.Contains(out.String(), "add repository docker-ce") {
		t.Errorf("fetched %d\n%s", fetched, out.String())
	}
	if err := apply(io.Discard, p, InstallOptions{}); err != nil || fetched != 1 {
		t.Errorf("second run: fetched %d, %v", fetched, err)
	}
	// A key that is not the pinned one is refused, nothing written.
	fakeRoot(t, nil)
	fs.installed = map[string]bool{}
	fetchKey = func(string) ([]byte, error) { return os.ReadFile("testdata/mise-gpg-key.pub") }
	if err := apply(io.Discard, p, InstallOptions{}); err == nil || !strings.Contains(err.Error(), "not the pinned") {
		t.Errorf("wrong key: %v", err)
	}
	if exists("/etc/yum.repos.d/vmchamp-docker-ce.repo") {
		t.Error("repo written with a wrong key")
	}
}

// A feature whose packages are all there adds no repository (the base's
// mise came from another source); its script still runs.
func TestApplyNoRepoWhenInstalled(t *testing.T) {
	fakeRoot(t, map[string]string{"/etc/bashrc": ""})
	fs := &fakeSystem{installed: map[string]bool{"mise": true}}
	fs.fake(t)
	fetched := 0
	fetchKey = func(string) ([]byte, error) { fetched++; return nil, errors.New("no") }
	c, _ := Catalog()
	p, err := Resolve(c, []string{"mise"}, alma9)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := apply(&out, p, InstallOptions{}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if fetched != 0 || exists("/etc/yum.repos.d/vmchamp-mise.repo") {
		t.Errorf("repository added for an installed mise:\n%s", out.String())
	}
	if len(fs.ran) != 1 || !strings.HasPrefix(fs.ran[0], "/bin/sh -euc") {
		t.Errorf("ran %q", fs.ran)
	}
}

// A dry run says what it would do and changes nothing.
func TestApplyDryRun(t *testing.T) {
	fakeRoot(t, nil)
	fs := &fakeSystem{installed: map[string]bool{}}
	fs.fake(t)
	c, _ := Catalog()
	p, _ := Resolve(c, []string{"docker"}, alma9)
	var out bytes.Buffer
	if err := apply(&out, p, InstallOptions{DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if len(fs.ran) != 0 || exists(AppliedFile) || exists("/etc/yum.repos.d/vmchamp-docker-ce.repo") {
		t.Errorf("dry run changed something: %q", fs.ran)
	}
	for _, w := range []string{"would add repository docker-ce", "would install docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin", "would enable and start docker"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("no %q in\n%s", w, out.String())
		}
	}
}

// The feature nix takes devbox from a pinned nixpkgs (a release of
// nixpkgs-unstable, its tarball's sha256 checked), never the flake
// registry's nixpkgs of the moment: the pin is in the manifest, so in the
// layer's key, and tools/upkeep.sh checks it.
func TestNixFeaturePinsNixpkgs(t *testing.T) {
	fs, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	s := fs["nix"].Script["default"]
	if strings.Contains(s, "nixpkgs#") || strings.Contains(s, "registry") {
		t.Error("the script takes nixpkgs from the flake registry")
	}
	np := regexp.MustCompile(`(?m)^NP=(nixpkgs-[0-9.]+pre[0-9]+\.[0-9a-f]{12})$`).FindStringSubmatch(s)
	sum := regexp.MustCompile(`(?m)^NPSUM=([0-9a-f]{64})$`).FindStringSubmatch(s)
	if np == nil || sum == nil {
		t.Fatalf("no NP= (a nixpkgs-unstable release) or NPSUM= (64 hex) in the script:\n%s", s)
	}
	for _, w := range []string{
		`"https://releases.nixos.org/nixpkgs/$NP/nixexprs.tar.xz"`,
		`echo "$NPSUM  $t/nixpkgs.tar.xz" | sha256sum -c -`,
		`eval --raw --file "$t/nixpkgs" devbox.outPath`,
	} {
		if !strings.Contains(s, w) {
			t.Errorf("the script lacks %s", w)
		}
	}
}
