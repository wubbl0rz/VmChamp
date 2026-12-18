package guest

import (
	"errors"
	"runtime"
	"strings"
	"testing"
)

// unpublished are the probe URLs (parts) Docker's repository does not
// have, as of writing: Debian testing, Fedora rawhide (46), an Ubuntu
// after the newest. The tests' probe never asks the network.
var unpublished = []string{"/dists/forky/", "/dists/sid/", "/fedora/46/", "/dists/zesty2/"}

var probed []string

func init() {
	probeURL = func(u string) error {
		probed = append(probed, u)
		if strings.Contains(u, "/unreachable/") {
			return errors.New("connection refused")
		}
		for _, p := range unpublished {
			if strings.Contains(u, p) {
				return errNotPublished
			}
		}
		return nil
	}
}

// docker exists on every distro: Docker's packages where Docker has
// the release, else the distro's own.
func TestDockerSources(t *testing.T) {
	c, _ := Catalog()
	arch64 := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	ce := "docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin"
	for _, x := range []struct {
		t          Target
		pkgs, from string
		probe      string
	}{
		{debian13, ce, "docker-ce from download.docker.com", "https://download.docker.com/linux/debian/dists/trixie/Release"},
		{Target{ID: "debian", Codename: "forky", PM: "apt", Systemd: true}, "docker.io docker-cli docker-compose docker-buildx", "Debian's docker.io", ""},
		{ubuntu24, ce, "docker-ce from", "https://download.docker.com/linux/ubuntu/dists/noble/Release"},
		{Target{ID: "ubuntu", VersionID: "27.04", Codename: "zesty2", IDLike: []string{"debian"}, PM: "apt"}, "docker.io docker-compose-v2 docker-buildx", "Ubuntu's docker.io", ""},
		{fedora45, ce, "docker-ce from", "https://download.docker.com/linux/fedora/45/" + arch64 + "/stable/repodata/repomd.xml"},
		{Target{ID: "fedora", VersionID: "46", PM: "dnf"}, "moby-engine docker-cli docker-compose docker-buildx", "Fedora's moby-engine", ""},
		{alma9, ce, "docker-ce from", "https://download.docker.com/linux/rhel/9/" + arch64 + "/stable/repodata/repomd.xml"},
		{alma8, ce, "docker-ce from", ""},
		{arch, "docker docker-compose docker-buildx", "Arch's docker", ""},
		{cachyos, "docker docker-compose docker-buildx", "Arch's docker", ""},
	} {
		probed = nil
		p, err := Resolve(c, []string{"docker"}, x.t)
		if err != nil {
			t.Errorf("%s: %v", x.t, err)
			continue
		}
		if got := strings.Join(p.Packages, " "); got != x.pkgs {
			t.Errorf("%s: packages %q, want %q", x.t, got, x.pkgs)
		}
		if !strings.HasPrefix(p.Sources["docker"], x.from) {
			t.Errorf("%s: source %q, want %q...", x.t, p.Sources["docker"], x.from)
		}
		// The machine's arch is the host's: aarch64 on an arm64 host.
		probe := strings.ReplaceAll(x.probe, "x86_64", expandVars("$arch", Target{}))
		if probe != "" && (len(probed) == 0 || probed[0] != probe) {
			t.Errorf("%s: probed %q, want %q", x.t, probed, probe)
		}
		if strings.HasPrefix(x.from, "docker-ce") != (len(p.Repos) == 1) {
			t.Errorf("%s: repos %v", x.t, p.Repos)
		}
	}
}

// A source the record says was installed is kept without asking; one
// the network cannot tell about is an error, not the next source.
func TestChooseSource(t *testing.T) {
	f := &Feature{Name: "x", Hash: "h"}
	srcs := []Source{
		{Name: "vendor", Probe: "https://e/unreachable/$codename"},
		{Name: "distro", Packages: []string{"x"}},
	}
	_, err := chooseSource(f, srcs, debian13, Applied{})
	if err == nil || !strings.Contains(err.Error(), "cannot tell whether vendor has debian 13") {
		t.Errorf("unreachable: %v", err)
	}
	ft := debian13
	ft.Network = "filtered"
	if _, err := chooseSource(f, srcs, ft, Applied{}); err == nil || !strings.Contains(err.Error(), "the network rules must allow e ") {
		t.Errorf("filtered: %v", err)
	}
	probed = nil
	a := Applied{Features: map[string]AppliedFeature{"x": {Hash: "h", Source: "vendor"}}}
	if s, err := chooseSource(f, srcs, debian13, a); err != nil || s.Name != "vendor" || len(probed) != 0 {
		t.Errorf("recorded: %v %v %v", s.Name, err, probed)
	}
	a.Features["x"] = AppliedFeature{Hash: "old", Source: "vendor"}
	if _, err := chooseSource(f, srcs, debian13, a); err == nil {
		t.Error("a changed manifest kept its recorded source")
	}
	only := []Source{{Name: "vendor", Probe: "https://e/dists/forky/"}}
	if _, err := chooseSource(f, only, debian13, Applied{}); err == nil || !strings.Contains(err.Error(), "none of its sources has debian 13 (vendor)") {
		t.Errorf("none: %v", err)
	}
}

func TestExpandVars(t *testing.T) {
	if got := expandVars("$codename $version_id $major", alma9); got != " 9.9 9" {
		t.Errorf("%q", got)
	}
	if got := expandVars("$codename/$arch", debian13); got != "trixie/x86_64" && got != "trixie/aarch64" {
		t.Errorf("%q", got)
	}
}

func TestParseSources(t *testing.T) {
	for _, b := range []string{
		`sources = { debian = [] }`,
		`sources = { debian = [{ name = "a", packages = ["x"] }, { name = "b", packages = ["y"] }] }`,
		`sources = { debian = [{ name = "a", probe = "http://e", packages = ["x"] }] }`,
		`sources = { debian = [{ name = "a;b", packages = ["x"] }] }`,
		`sources = { debian = [{ name = "a", packages = ["x y"] }] }`,
	} {
		if _, err := ParseFeature("x", []byte(b)); err == nil {
			t.Errorf("accepted %s", b)
		}
	}
}
