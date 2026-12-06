package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// mise is a feature, in no base: neither its package nor its repository
// or host.
func TestNoMiseInBases(t *testing.T) {
	for _, d := range slices.Concat(Distros, MoreDistros) {
		for _, arch := range Arches {
			if slices.Contains(d.RepoHostsFor(arch), "mise.jdx.dev") {
				t.Errorf("%s: mise's host in the repo hosts", d.Name)
			}
		}
		df, _ := BaseDockerfile(&project.Project{Dir: "/p", Name: "p", User: "champ", UID: 1000, GID: 1000}, d, Host{}, true)
		if strings.Contains(df, "mise") {
			t.Errorf("%s: the base has mise", d.Name)
		}
	}
}

// The bases come from their registry by full name: no engine's short-name
// lookup picks the image.
func TestDistroFromRegistry(t *testing.T) {
	for _, d := range slices.Concat(Distros, MoreDistros) {
		if !strings.HasPrefix(d.From, "docker.io/library/") && d != CachyOS {
			t.Errorf("%s: %s is not a docker.io/library image", d.Name, d.From)
		}
	}
	if CachyOS.From != "docker.io/cachyos/cachyos:latest" {
		t.Errorf("cachyos: %s", CachyOS.From)
	}
}

// Arch's install keeps the image's pacman.conf and mirrorlist, and pulls
// in what its NoExtract leaves out (the locales above all); the
// signatures stay checked.
func TestArchInstall(t *testing.T) {
	if Arch.From != "docker.io/library/archlinux:latest" || !slices.Equal(Arch.Arches, []string{"amd64"}) {
		t.Errorf("arch: %s %v", Arch.From, Arch.Arches)
	}
	install := Arch.install([]string{"vim"})
	if strings.Contains(install, "SigLevel") || strings.Contains(install, "pacman-key") {
		t.Errorf("arch's install touches the signature checks: %s", install)
	}
	if strings.Contains(CachyOS.install(nil), "NoExtract") {
		t.Error("cachyos's install changes NoExtract")
	}
	sed, _, ok := strings.Cut(install, " && pacman ")
	if !ok {
		t.Fatalf("no pacman in %s", install)
	}
	_, sed, _ = strings.Cut(sed, " && ")
	if _, err := exec.LookPath("sed"); err != nil {
		t.Skip("no sed")
	}
	// As in the image.
	conf := "[options]\nHoldPkg     = pacman glibc\nSigLevel    = Required DatabaseOptional\n[core]\nInclude = /etc/pacman.d/mirrorlist\n" +
		"[options]\nNoExtract  = usr/share/locale/* usr/share/X11/locale/* usr/share/i18n/*\nNoExtract   = !*locale*/en*/* !usr/share/i18n/charmaps/UTF-8.gz\n" +
		"NoExtract  = usr/share/man/* usr/share/info/*\nNoExtract  = etc/pacman.conf etc/pacman.d/mirrorlist\n"
	f := filepath.Join(t.TempDir(), "pacman.conf")
	if err := os.WriteFile(f, []byte(conf), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-c", strings.ReplaceAll(sed, "/etc/pacman.conf", f)).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v %s", sed, err, out)
	}
	want := "[options]\nHoldPkg     = pacman glibc\nSigLevel    = Required DatabaseOptional\n[core]\nInclude = /etc/pacman.d/mirrorlist\n" +
		"[options]\nNoExtract  = etc/pacman.conf etc/pacman.d/mirrorlist\n"
	if got, _ := os.ReadFile(f); string(got) != want {
		t.Errorf("pacman.conf:\n%s\nwant\n%s", got, want)
	}
}

// A Linux without an image for the host's architecture is refused with
// the ones it has (settings.Parse).
func TestArchError(t *testing.T) {
	arch := DistroByName("arch")
	if err := arch.ArchError("amd64"); err != nil {
		t.Errorf("arch on amd64: %v", err)
	}
	if err := arch.ArchError("arm64"); err == nil || !strings.Contains(err.Error(), "arch has no image for arm64 (only amd64)") || !strings.Contains(err.Error(), "vmchamp setup") {
		t.Errorf("arch on arm64: %v", err)
	}
	if err := DistroByName("debian").ArchError("arm64"); err != nil {
		t.Errorf("debian on arm64: %v", err)
	}
}
