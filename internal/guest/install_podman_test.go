package guest

import (
	"maps"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// The podman feature sets linger for the user: start's pids check
// (plan.userPidsCheck) needs the user's systemd up at boot (nightly-F2).
func TestPodmanLinger(t *testing.T) {
	src, ok := BuiltinSource("podman")
	if !ok {
		t.Fatal("no builtin podman")
	}
	if !strings.Contains(string(src), "touch "+plan.LingerDir+`/"$u"`) {
		t.Error("the podman feature sets no linger")
	}
}

// The podman feature on every distro: rootless Podman without
// podman-docker, plus what rootless needs that is only a weak dependency
// (uidmap tools, network, fuse-overlayfs), and its script.
func TestResolvePodman(t *testing.T) {
	c := testCatalog(t)
	ubuntu22 := Target{ID: "ubuntu", VersionID: "22.04", Codename: "jammy", IDLike: []string{"debian"}, Systemd: true, PM: "apt"}
	debianSid := Target{ID: "debian", Codename: "sid", Systemd: true, PM: "apt"}
	rawhide := Target{ID: "fedora", VersionID: "46", Systemd: true, PM: "dnf"}
	alma10 := Target{ID: "almalinux", VersionID: "10.1", IDLike: []string{"rhel", "centos", "fedora"}, Systemd: true, PM: "dnf"}
	const apt = "podman uidmap passt slirp4netns fuse-overlayfs dbus-user-session catatonit libcap2-bin nftables"
	for _, tc := range []struct {
		t    Target
		pkgs string
	}{
		{debian13, apt},
		{debianSid, apt},
		{ubuntu24, apt},
		// No passt in jammy: slirp4netns is Podman 3's network anyway.
		{ubuntu22, "podman uidmap slirp4netns fuse-overlayfs dbus-user-session libcap2-bin"},
		{fedora45, "podman crun passt fuse-overlayfs libcap"},
		{rawhide, "podman crun passt fuse-overlayfs libcap"},
		// No passt in EL 8: Podman 4 there takes slirp4netns.
		{alma8, "podman slirp4netns fuse-overlayfs libcap"},
		{alma9, "podman passt slirp4netns fuse-overlayfs libcap"},
		{alma10, "podman passt slirp4netns fuse-overlayfs libcap"},
		{arch, "podman passt fuse-overlayfs libcap"},
		{cachyos, "podman passt fuse-overlayfs libcap"},
	} {
		p, err := Resolve(c, []string{"podman"}, tc.t)
		if err != nil {
			t.Errorf("%s: %v", tc.t, err)
			continue
		}
		if got := strings.Join(p.Packages, " "); got != tc.pkgs {
			t.Errorf("%s: packages %q, want %q", tc.t, got, tc.pkgs)
		}
		if !slices.Equal(p.Scripts, []string{"podman"}) || p.scripts["podman"] != c["podman"].Script["default"] {
			t.Errorf("%s: scripts %v", tc.t, p.Scripts)
		}
		if len(p.Services) != 0 || len(p.Groups) != 0 || len(p.Repos) != 0 || len(p.Hosts()) != 0 {
			t.Errorf("%s: services %v, groups %v, repos %v", tc.t, p.Services, p.Groups, p.Repos)
		}
	}
}

// A key with packages only takes the script of a less specific key; a
// key with a script of its own keeps it.
func TestResolveScriptOfLessSpecificKey(t *testing.T) {
	f, err := ParseFeature("x", []byte(`summary = "x"
[packages]
debian = ["a"]
fedora = ["b"]
[script]
fedora = "echo fedora"
default = "echo default"
`))
	if err != nil {
		t.Fatal(err)
	}
	c := map[string]*Feature{"x": f}
	for _, tc := range []struct {
		t            Target
		pkgs, script string
	}{
		{debian13, "a", "echo default"},
		{fedora45, "b", "echo fedora"},
		{arch, "", "echo default"},
	} {
		p, err := Resolve(c, []string{"x"}, tc.t)
		if err != nil {
			t.Fatalf("%s: %v", tc.t, err)
		}
		if got := strings.Join(p.Packages, " "); got != tc.pkgs || p.scripts["x"] != tc.script {
			t.Errorf("%s: packages %q script %q, want %q %q", tc.t, got, p.scripts["x"], tc.pkgs, tc.script)
		}
	}
}

// podmanStorageDir mirrors plan.PodmanStorageDir (no import either way).
const podmanStorageDir = "/var/lib/vmchamp-podman"

// The podman feature's script under a test dir: rootless storage path in
// storage.conf's [storage] table (rest of the distro's file kept),
// docker.io for short names, subordinate ids after existing ones, the
// user's storage dir; a second run changes nothing.
func TestPodmanScript(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runs the guest script with the host sed: needs GNU sed")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	me, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	c := testCatalog(t)
	script := c["podman"].Script["default"]
	if !strings.Contains(script, `rootless_storage_path = "`+podmanStorageDir+`/$USER/storage"`) {
		t.Fatalf("the script's storage path is not %s:\n%s", podmanStorageDir, script)
	}
	distro := "[storage]\ndriver = \"overlay\"\n#rootless_storage_path = \"$HOME/x\"\nrootless_storage_path = \"$HOME/y\"\n\n[storage.options]\nmount_program = \"\"\n"
	for _, tc := range []struct {
		name          string
		etc, usrShare string // storage.conf there, "": none
		subuid        string
		want          string // storage.conf after
		wantSub       string
	}{
		{"none", "", "", "", "[storage]\n# vmchamp: rootless storage on the machine disk, not in the home\nrootless_storage_path = \"R/var/lib/vmchamp-podman/$USER/storage\"\ndriver = \"overlay\"\n",
			"U:100000:65536\n"},
		{"usr-share", "", distro, "root:100000:65536\nother:165536:65536\n",
			"[storage]\n# vmchamp: rootless storage on the machine disk, not in the home\nrootless_storage_path = \"R/var/lib/vmchamp-podman/$USER/storage\"\ndriver = \"overlay\"\n#rootless_storage_path = \"$HOME/x\"\n\n[storage.options]\nmount_program = \"\"\n",
			"root:100000:65536\nother:165536:65536\nU:231072:65536\n"},
		{"etc", distro, "ignored", "U:524288:65536\n",
			"[storage]\n# vmchamp: rootless storage on the machine disk, not in the home\nrootless_storage_path = \"R/var/lib/vmchamp-podman/$USER/storage\"\ndriver = \"overlay\"\n#rootless_storage_path = \"$HOME/x\"\n\n[storage.options]\nmount_program = \"\"\n",
			"U:524288:65536\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := t.TempDir()
			for _, d := range []string{"etc/containers", "usr/share/containers", "opt/vmchamp"} {
				if err := os.MkdirAll(filepath.Join(r, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write := func(f, s string) {
				if s != "" {
					if err := os.WriteFile(filepath.Join(r, f), []byte(strings.ReplaceAll(s, "U:", me.Username+":")), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			write("etc/containers/storage.conf", tc.etc)
			write("usr/share/containers/storage.conf", tc.usrShare)
			write("etc/subuid", tc.subuid)
			// vmchamp's repair script (the base's), for newuidmap's capabilities.
			if err := os.WriteFile(filepath.Join(r, "opt/vmchamp/repair"), []byte("#!/bin/sh\necho ran >> "+filepath.Join(r, "repair.log")+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			s := regexp.MustCompile(`(^|[ "'(=\n])/(etc|usr|var|opt)/`).ReplaceAllString(script, "${1}"+r+"/${2}/")
			for range 2 {
				cmd := exec.Command("sh", "-euc", s)
				cmd.Env = append(os.Environ(), "VMCHAMP_FEATURE=podman", "VMCHAMP_USER="+me.Username)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
			}
			if b, _ := os.ReadFile(filepath.Join(r, "repair.log")); string(b) != "ran\nran\n" {
				t.Errorf("the repair script: %q", b)
			}
			b, _ := os.ReadFile(filepath.Join(r, "etc/containers/storage.conf"))
			if got := strings.ReplaceAll(string(b), r, "R"); got != tc.want {
				t.Errorf("storage.conf:\n%s\nwant:\n%s", got, tc.want)
			}
			wantSub := strings.ReplaceAll(tc.wantSub, "U:", me.Username+":")
			for _, f := range []string{"subuid", "subgid"} {
				b, _ := os.ReadFile(filepath.Join(r, "etc", f))
				want := wantSub
				if f == "subgid" {
					want = me.Username + ":100000:65536\n"
				}
				if string(b) != want {
					t.Errorf("%s:\n%s\nwant:\n%s", f, b, want)
				}
			}
			b, _ = os.ReadFile(filepath.Join(r, "etc/containers/registries.conf.d/50-vmchamp-docker-io.conf"))
			if !strings.Contains(string(b), "\nunqualified-search-registries = [\"docker.io\"]\n") {
				t.Errorf("registries.conf.d: %q", b)
			}
			// No runtime choice of ours: EL 8 keeps runc.
			if _, err := os.Stat(filepath.Join(r, "etc/containers/containers.conf.d")); err == nil {
				t.Error("a containers.conf.d drop-in")
			}
			fi, err := os.Stat(filepath.Join(r, podmanStorageDir, me.Username))
			if err != nil || fi.Mode().Perm() != 0o700 || !fi.IsDir() {
				t.Errorf("the user's storage dir: %v %v", fi, err)
			}
		})
	}
}

// dockerCLIs are packages that ship /usr/bin/docker: only the docker
// feature may bring one, as podman-docker clashes with Docker's packages.
var dockerCLIs = []string{"podman-docker", "docker", "docker-ce", "docker-ce-cli", "docker-cli", "docker.io", "moby-engine"}

// docker and podman go together: only docker ships a docker command, the
// pair resolves on every distro, and a vm may have both except on alma8
// (podman's clash).
func TestDockerAndPodmanTogether(t *testing.T) {
	c := testCatalog(t)
	for _, n := range slices.Sorted(maps.Keys(c)) {
		if n == "docker" {
			continue
		}
		f := c[n]
		for k, ps := range f.Packages {
			for _, p := range ps {
				if slices.Contains(dockerCLIs, p) {
					t.Errorf("feature %s, %s: package %s has a docker command", n, k, p)
				}
			}
		}
		for k, ss := range f.Sources {
			for _, s := range ss {
				for _, p := range s.Packages {
					if slices.Contains(dockerCLIs, p) {
						t.Errorf("feature %s, %s (%s): package %s has a docker command", n, k, s.Name, p)
					}
				}
			}
		}
	}
	for _, tg := range []Target{debian13, ubuntu24, fedora45, alma9, alma8, arch, cachyos} {
		p, err := Resolve(c, []string{"docker", "podman"}, tg)
		if err != nil {
			t.Errorf("%s: docker and podman: %v", tg, err)
			continue
		}
		if !slices.Contains(p.Packages, "podman") || !slices.ContainsFunc(p.Packages, func(s string) bool { return slices.Contains(dockerCLIs, s) }) {
			t.Errorf("%s: docker and podman: packages %q", tg, p.Packages)
		}
		pp, err := Resolve(c, []string{"podman"}, tg)
		if err != nil {
			t.Errorf("%s: podman: %v", tg, err)
			continue
		}
		for _, s := range pp.Packages {
			if slices.Contains(dockerCLIs, s) {
				t.Errorf("%s: podman brings %s, which clashes with docker's", tg, s)
			}
		}
	}
	of := CatalogLookup(c)
	for _, d := range []string{"debian", "ubuntu22", "fedora", "alma9", "alma10", "arch", "cachyos"} {
		m := Machine{Kind: "vm", CanKVM: true, Distro: d, Features: []string{"docker", "podman"}}
		for _, n := range m.Features {
			if why := c[n].Requires.Misfit(m, of); why != "" {
				t.Errorf("vm %s with docker and podman: %s: %s", d, n, why)
			}
		}
	}
	// alma8: EL 8's podman needs runc, docker's containerd.io refuses
	// it: podman's clash says so, docker beside it fits, each alone too.
	m := Machine{Kind: "vm", CanKVM: true, Distro: "alma8", Features: []string{"docker", "podman"}}
	if why := c["podman"].Requires.Misfit(m, of); !strings.HasPrefix(why, "not with docker on alma8: EL 8's podman needs EL 8's runc") {
		t.Errorf("vm alma8 with docker and podman: podman: %q, want the clash", why)
	}
	if why := c["docker"].Requires.Misfit(m, of); why != "" {
		t.Errorf("vm alma8 with docker and podman: docker: %s", why)
	}
	for _, n := range m.Features {
		alone := Machine{Kind: "vm", CanKVM: true, Distro: "alma8", Features: []string{n}}
		if why := c[n].Requires.Misfit(alone, of); why != "" {
			t.Errorf("vm alma8 with %s alone: %s", n, why)
		}
	}
}
