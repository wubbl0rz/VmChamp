package project

import (
	"os"
	"path/filepath"
	"testing"
)

// A machine plants symlinks in its home to the host's files: RemoveHome
// removes the links, neither deletes nor chmods what they point to,
// also on the walk that makes read-only dirs writable.
func TestRemoveHomeKeepsLinkTargets(t *testing.T) {
	tmp := t.TempDir()
	outDir := filepath.Join(tmp, "outside", "ssh")
	outFile := filepath.Join(tmp, "outside", "authorized_keys")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "id"), []byte("key"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outFile, []byte("keys"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(outDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(outDir, 0o755) })

	home := filepath.Join(tmp, "home")
	ro := filepath.Join(home, "ro")
	if err := os.MkdirAll(ro, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, to := range map[string]string{"to-dir": outDir, "to-file": outFile, "rel": "../../outside/ssh"} {
		if err := os.Symlink(to, filepath.Join(ro, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outDir, filepath.Join(home, "top")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outFile, filepath.Join(home, "hard")); err != nil {
		t.Fatal(err)
	}
	// The first RemoveAll fails on it: the chmod walk runs.
	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	if err := RemoveHome(home); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(home); !os.IsNotExist(err) {
		t.Fatalf("home still there: %v", err)
	}
	for path, mode := range map[string]os.FileMode{outDir: 0o500, outFile: 0o400, filepath.Join(outDir, "id"): 0o400} {
		fi, err := os.Lstat(path)
		if err != nil {
			t.Fatalf("%s gone: %v", path, err)
		}
		if fi.Mode().Perm() != mode {
			t.Errorf("%s: mode %o, want %o", path, fi.Mode().Perm(), mode)
		}
	}
}

// chmodDir refuses a symlink (one swapped in after the walk saw a dir)
// and a file.
func TestChmodDirNoFollow(t *testing.T) {
	tmp := t.TempDir()
	target := filepath.Join(tmp, "target")
	if err := os.Mkdir(target, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(target, 0o755) })
	link := filepath.Join(tmp, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := chmodDir(link, 0o777); err == nil {
		t.Error("chmodDir followed a symlink")
	}
	if fi, err := os.Stat(target); err != nil || fi.Mode().Perm() != 0o500 {
		t.Errorf("target changed: %v, %v", fi, err)
	}
	file := filepath.Join(tmp, "file")
	if err := os.WriteFile(file, nil, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := chmodDir(file, 0o777); err == nil {
		t.Error("chmodDir changed a file")
	}
	if err := chmodDir(target, 0o700); err != nil {
		t.Errorf("chmodDir on a dir: %v", err)
	}
}
