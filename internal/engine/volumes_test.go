package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A cloned machine's /work is the dir work in its home, which the
// machine writes: a symlink planted there (or on the way) must not make
// the next start mount what it points to.
func TestCheckVolumesNested(t *testing.T) {
	tmp := t.TempDir()
	hostSSH := filepath.Join(tmp, "host", ".ssh")
	if err := os.MkdirAll(hostSSH, 0o700); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(tmp, "home", "p-1234abcd")
	if err := os.MkdirAll(filepath.Join(home, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	vols := func(work string) []string { return []string{work + ":/work", home + ":/home/u"} }

	if err := checkVolumes(vols(filepath.Join(home, "real"))); err != nil {
		t.Errorf("real dir: %v", err)
	}
	if err := os.Symlink(hostSSH, filepath.Join(home, "work")); err != nil {
		t.Fatal(err)
	}
	if err := checkVolumes(vols(filepath.Join(home, "work"))); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("absolute symlink: %v", err)
	}
	if err := os.Symlink("../../host", filepath.Join(home, "rel")); err != nil {
		t.Fatal(err)
	}
	if err := checkVolumes(vols(filepath.Join(home, "rel", ".ssh"))); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("symlink on the way: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkVolumes(vols(filepath.Join(home, "file"))); err == nil {
		t.Error("a file as /work: no error")
	}
	if err := checkVolumes(vols(filepath.Join(home, "gone"))); err == nil {
		t.Error("missing dir: no error")
	}
	// Not nested: the project dir and the home, wherever they are.
	other := filepath.Join(tmp, "other")
	os.Mkdir(other, 0o755)
	if err := checkVolumes([]string{hostSSH + ":/work", home + ":/home/u", other + ":/y:ro"}); err != nil {
		t.Errorf("not nested: %v", err)
	}
}

// A machine's volumes are recorded by their real paths: a part of one
// swapped for a symlink after that (by anyone) is refused at the next
// start, before the engine or virtiofsd follows it (HF-1).
func TestCheckVolumesPinned(t *testing.T) {
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(tmp, "src", "proj")
	secret := filepath.Join(tmp, "secret", "proj")
	for _, d := range []string{proj, secret} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkVolumes([]string{proj + ":/work"}); err != nil {
		t.Fatalf("real path: %v", err)
	}
	if err := os.Rename(filepath.Join(tmp, "src"), filepath.Join(tmp, "src.old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(tmp, "secret"), filepath.Join(tmp, "src")); err != nil {
		t.Fatal(err)
	}
	err = checkVolumes([]string{proj + ":/work"})
	if err == nil || !strings.Contains(err.Error(), filepath.Join(tmp, "src")+" is a symlink") || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("swapped for a link: %v", err)
	}
}

// Podman's inspect lists named volumes among the binds: they are the
// engine's, not host paths, and a stopped machine must start again.
func TestCheckVolumesNamed(t *testing.T) {
	dir := t.TempDir()
	vols := []string{
		dir + ":/work",
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef:/var/lib/vmchamp-podman",
		"vmchamp-boot-abc:/.vmchamp:ro",
	}
	if err := checkVolumes(vols); err != nil {
		t.Fatalf("checkVolumes(%q): %v", vols, err)
	}
}

// A mount of the setting in the machine's home (~/ai/skills): the
// machine could make a part of the way there a symlink (~/ai -> /etc),
// and the mount would land over a dir of its own system. Each part must
// be a real dir on the host; one not there is made.
func TestCheckVolumesGuestNested(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	skills := filepath.Join(tmp, "skills")
	for _, d := range []string{home, skills} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	vols := []string{home + ":/home/u", skills + ":/home/u/ai/skills:rw"}
	if err := checkVolumes(vols); err != nil {
		t.Fatalf("fresh: %v", err)
	}
	if fi, err := os.Lstat(filepath.Join(home, "ai", "skills")); err != nil || !fi.IsDir() {
		t.Errorf("the way not made: %v", err)
	}
	// ~/ai made a link by the machine.
	os.RemoveAll(filepath.Join(home, "ai"))
	etc := filepath.Join(tmp, "etc")
	os.MkdirAll(filepath.Join(etc, "skills"), 0o755)
	if err := os.Symlink(etc, filepath.Join(home, "ai")); err != nil {
		t.Fatal(err)
	}
	if err := checkVolumes(vols); err == nil || !strings.Contains(err.Error(), "/home/u/ai in the machine is a symlink") {
		t.Errorf("link on the way: %v", err)
	}
	// The mount point itself a link.
	os.Remove(filepath.Join(home, "ai"))
	os.Mkdir(filepath.Join(home, "ai"), 0o755)
	os.Symlink(etc, filepath.Join(home, "ai", "skills"))
	if err := checkVolumes(vols); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("link as the mount point: %v", err)
	}
}
