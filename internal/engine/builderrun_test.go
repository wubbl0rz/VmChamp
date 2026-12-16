package engine

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// Two cache dirs with one $XDG_RUNTIME_DIR (VMCHAMP_DIR only) have a
// builder runtime dir each: the builder's disk and lock are per cache dir,
// so one's running builder is never the other's (qbuilderAlive,
// StartQBuilder's usable). Setups with their own config dir and one cache
// share it; the default cache dir's is the plain name's.
func TestBuilderRunDirPerCache(t *testing.T) {
	home := t.TempDir()
	run := shortRun(t, t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("XDG_RUNTIME_DIR", run)
	for _, x := range []string{project.DirEnv, "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(x, "")
	}
	dirs := func() [2]string {
		t.Helper()
		_, b := vmRuntimePath(builderRunName(QBuilderName))
		_, s := vmRuntimePath(builderRunName(bootstrapName))
		if filepath.Dir(b) != filepath.Join(run, "vmchamp") || b == s {
			t.Fatalf("builder %s, bootstrap %s", b, s)
		}
		return [2]string{b, s}
	}
	def := dirs()
	if _, plain := vmRuntimePath(QBuilderName); def[0] != plain {
		t.Errorf("default cache dir: %s, want %s", def[0], plain)
	}
	t.Setenv(project.DirEnv, filepath.Join(home, "a"))
	a := dirs()
	t.Setenv(project.DirEnv, filepath.Join(home, "b"))
	b := dirs()
	for i, what := range []string{"builder", "bootstrap"} {
		if a[i] == b[i] || a[i] == def[i] || b[i] == def[i] {
			t.Errorf("%s: default %s, a %s, b %s: want three dirs", what, def[i], a[i], b[i])
		}
	}

	// a's builder runs (a pidfile with a live qemu's pid is all vmAlive
	// could see of it here): b sees none.
	t.Setenv(project.DirEnv, filepath.Join(home, "a"))
	d, err := vmRuntimeDir(builderRunName(QBuilderName))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(d, qemuPidFile), []byte(strconv.Itoa(os.Getpid())), 0o600)
	os.WriteFile(filepath.Join(d, qbuilderRevFile), []byte("rev-a"), 0o600)
	t.Setenv(project.DirEnv, filepath.Join(home, "b"))
	_, db := vmRuntimePath(builderRunName(QBuilderName))
	if _, err := os.Stat(filepath.Join(db, qemuPidFile)); err == nil {
		t.Errorf("setup b reads setup a's builder pidfile in %s", db)
	}

	// One cache dir, two config dirs (an e2e machine with its own config):
	// one builder.
	t.Setenv(project.DirEnv, "")
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "c"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "cfg1"))
	c1 := dirs()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "cfg2"))
	if c2 := dirs(); c1 != c2 || c1 == def {
		t.Errorf("one cache dir, two config dirs: %v and %v (default %v)", c1, c2, def)
	}
}
