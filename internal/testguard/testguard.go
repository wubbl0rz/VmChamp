// Package testguard keeps tests out of the vmchamp dirs a test run was
// started with (the user's own unless the run has a VMCHAMP_DIR): a test
// that needs a config, data or cache dir takes one of its own. Run notes
// every file there before the tests and fails the run when one is new or
// changed after them (size or modification time: a file written again
// with the same content counts too). Only for tests: no vmchamp code
// imports it.
//
// Not looked at, since a running machine or bridge of the user writes
// them meanwhile: locks, logs, sockets, .blocked files, the homes kept
// on the host (any dir "home" in the data dir) and the machines' disks
// (vm/machines in the cache). Not the runtime dir either: every vmchamp
// of the user shares its ports registry, so another run's machine writes
// there; tests keep out of it with engine.TestUserRunEnv.
package testguard

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// Guard holds what the dirs held when it was made.
type Guard struct {
	Dirs []Dir
	seen map[string]string
}

// Dir is a dir to guard and the paths below it (slash-separated, relative
// to it) not looked at.
type Dir struct {
	Path string
	Skip []string
}

// UserDirs are the config, data and cache dirs of this run.
func UserDirs() []Dir {
	var ds []Dir
	if d, err := project.ConfigDir(); err == nil {
		ds = append(ds, Dir{Path: d})
	}
	if d, err := project.DataDir(); err == nil {
		ds = append(ds, Dir{Path: d})
	}
	if d, err := project.CacheDir(); err == nil {
		ds = append(ds, Dir{Path: d, Skip: []string{"vm/machines"}})
	}
	return ds
}

// New notes the files in dirs.
func New(dirs []Dir) *Guard {
	g := &Guard{Dirs: dirs}
	g.seen = g.files()
	return g
}

// skipName tells whether a file of this name is someone else's to write.
func skipName(name string) bool {
	for _, s := range []string{".lock", ".blocked", ".log", ".sock"} {
		if strings.HasSuffix(name, s) {
			return true
		}
	}
	return false
}

func (g *Guard) files() map[string]string {
	files := map[string]string{}
	for _, d := range g.Dirs {
		filepath.WalkDir(d.Path, func(path string, e fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(d.Path, path)
			rel = filepath.ToSlash(rel)
			if e.IsDir() {
				if path != d.Path && (e.Name() == "home" || slices.Contains(d.Skip, rel)) {
					return filepath.SkipDir
				}
				return nil
			}
			if !e.Type().IsRegular() || skipName(e.Name()) {
				return nil
			}
			if fi, err := e.Info(); err == nil {
				files[path] = fmt.Sprintf("%d %d", fi.Size(), fi.ModTime().UnixNano())
			}
			return nil
		})
	}
	return files
}

// Wrote lists the files that are new or changed since New.
func (g *Guard) Wrote() []string {
	var paths []string
	for path, now := range g.files() {
		if g.seen[path] != now {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return paths
}

// Runner is what Run runs: a *testing.M.
type Runner interface{ Run() int }

// Run runs the tests and fails the run (1, a message on w) when one of
// them wrote into the dirs.
func (g *Guard) Run(m Runner, w io.Writer) int {
	code := m.Run()
	if paths := g.Wrote(); len(paths) > 0 {
		var dirs []string
		for _, d := range g.Dirs {
			dirs = append(dirs, d.Path)
		}
		fmt.Fprintf(w, "FAIL: a test wrote into the vmchamp dirs the run was started with (%s), not into its own:\n  %s\n", strings.Join(dirs, ", "), strings.Join(paths, "\n  "))
		fmt.Fprintln(w, "give that test its own dirs (t.Setenv(\"VMCHAMP_DIR\", t.TempDir())); the files are left as they are")
		return 1
	}
	return code
}

// Main is TestMain for a package that needs nothing else: m.Run with
// the user's dirs guarded.
func Main(m Runner) {
	os.Exit(New(UserDirs()).Run(m, os.Stderr))
}
