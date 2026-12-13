package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// The builder vm is vmchamp-builder with its own dir: the one of beta.2
// (vmchamp-builder-vm, vm/builder) is a leftover that FindOldQBuilder
// finds and DeleteOldQBuilder removes, the new builder's dir untouched.
// A project builder of the default setup would share the builder's
// runtime dir: why project.Reserved has it.
func TestOldQBuilder(t *testing.T) {
	home, run := t.TempDir(), t.TempDir()
	cache := filepath.Dir(project.DefaultCacheDir(home)) // the default cache: no ID in the builder's runtime dir
	t.Setenv("HOME", home)
	for _, x := range []string{project.DirEnv, "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(x, "")
	}
	t.Setenv("XDG_RUNTIME_DIR", run)
	if QBuilderName != "vmchamp-builder" {
		t.Errorf("builder: %s", QBuilderName)
	}
	newDir, err := qbuilderDir()
	if err != nil {
		t.Fatal(err)
	}
	oldDir := filepath.Join(cache, "vmchamp", "vm", "builder")
	if newDir != filepath.Join(cache, "vmchamp", "vm", "vmchamp-builder") {
		t.Errorf("new dir %s", newDir)
	}
	_, b := vmRuntimePath(builderRunName(QBuilderName))
	_, o := vmRuntimePath(builderRunName(oldQBuilderName))
	_, p := vmRuntimePath((&project.Project{Name: "builder"}).VM())
	if b == o || b != p || !project.Reserved("builder") {
		t.Errorf("runtime dirs: builder %s, old %s, project builder %s (reserved %v)", b, o, p, project.Reserved("builder"))
	}

	if _, ok := FindOldQBuilder(); ok {
		t.Error("an old builder without its dir")
	}
	for _, d := range []string{oldDir, newDir} {
		if err := os.MkdirAll(filepath.Join(d, "rev"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "data.raw"), make([]byte, 64<<10), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	o2, ok := FindOldQBuilder()
	if !ok || o2.Name != "vmchamp-builder-vm" || o2.Running || o2.Size < 64<<10 {
		t.Errorf("old builder: %+v %v", o2, ok)
	}
	if err := DeleteOldQBuilder(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Errorf("old dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(newDir, "data.raw")); err != nil {
		t.Errorf("new builder: %v", err)
	}
	if _, ok := FindOldQBuilder(); ok {
		t.Error("old builder after its removal")
	}
}
