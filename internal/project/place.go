package project

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// A machine writes in its project directory (mounted at /work) and in
// its home on the host (HomeDir); every other machine in its own. It can
// put a symlink anywhere in them, and swap a directory for one at any
// time. So nothing vmchamp mounts, reads or writes on the host may be
// reached through those trees (security audit HF-1, HF-2, NETD-6):
//
//   - no project lies in another one's directory, nor holds one (nested
//     projects are not allowed): the outer machine could make the inner
//     project's directory, or a dir on the way to it, a link to any host
//     dir, which the next start of the inner machine mounts rw;
//   - no project is /, the user's home or a dir above it, nor lies in
//     vmchamp's own dirs or ~/.ssh;
//   - no file of vmchamp's that it or netd reads again later (settings,
//     rules, timed rules, groups, features, the blocked record, keys,
//     ssh entries, ...) is looked up through an entry in any of those
//     trees (CheckPlace's lookups).
//
// The last one is what makes it sound for netd, which reads the rules,
// timed rules, groups and features by their unresolved paths every
// second: what a path names can change only where one of the
// directory entries looked up on the way to it changes. When none of
// them lies in a tree a machine writes, no machine can make the path
// name another file, however long netd keeps reading it; the user can,
// but the user is trusted. CheckPlace runs at each start (so before
// every boot, also the bridge's after a reboot inside, which runs start),
// before a live network switch, and in setup.

// Other is another project's machine: its project directory and the
// machine's name (for the error, which says how to remove it). Saved:
// the project has settings but no machine yet: no machine writes in its
// directory now, but its first start mounts it, so no project may lie in
// it or hold it all the same (the nesting check), while vmchamp's files
// may still be reached through it (no tree a machine writes yet).
type Other struct {
	Dir   string
	Name  string
	Saved bool
}

// PlaceError is CheckPlace's refusal.
type PlaceError struct{ msg string }

func (e *PlaceError) Error() string { return e.msg }

// NotOurs tells whether this user may not look at dir at all
// (permission denied on its way): another host user's project, whose
// machine is on an engine both share.
func NotOurs(dir string) bool {
	_, err := os.Lstat(dir)
	return errors.Is(err, fs.ErrPermission)
}

func refuse(format string, a ...any) error { return &PlaceError{fmt.Sprintf(format, a...)} }

// CheckPlace refuses p where a machine could reach the host through it:
// see above. others are the other projects that have a machine (their
// directories are trees a machine writes) or only settings (Saved: for
// the nesting check); one of p.Dir is skipped.
func CheckPlace(p *Project, others []Other) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	ssh := filepath.Join(home, ".ssh")
	var roots []string // trees a machine writes
	if p.Dir != "" {
		if err := checkDir(p.Dir, home, ssh, others); err != nil {
			return err
		}
		roots = append(roots, p.Dir)
	}
	homes, err := HomesDir()
	if err != nil {
		return err
	}
	roots = append(roots, homes)
	for _, o := range others {
		if o.Dir != "" && o.Dir != p.Dir && !o.Saved {
			roots = append(roots, o.Dir)
		}
	}
	files, err := p.hostFiles(ssh)
	if err != nil {
		return err
	}
	for _, f := range files {
		entry, root, err := lookedUpIn(f, roots)
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		if entry == "" {
			continue
		}
		where := "a machine's home on the host"
		switch {
		case root == p.Dir:
			where = "the project directory " + p.Dir
		case root != homes:
			where = "the project directory " + root + " of " + otherName(others, root)
		}
		if entry == f {
			return refuse("%s lies in %s, where a machine writes: refused, move it out of there", f, where)
		}
		return refuse("%s is reached through %s, which lies in %s, where a machine writes: refused, move it out of there", f, entry, where)
	}
	return nil
}

func otherName(others []Other, dir string) string {
	for _, o := range others {
		if o.Dir == dir {
			return "the machine " + o.Name
		}
	}
	return "another machine"
}

// checkDir refuses the project directory dir: /, home or above it, in
// vmchamp's dirs or ~/.ssh, in another project's directory or holding one.
func checkDir(dir, home, ssh string, others []Other) error {
	real, err := resolve(dir, 0)
	if err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	if dir == "/" || real == "/" {
		return refuse("%s is the root directory: no project, a machine would write in all of the host; make one in a directory of its own", dir)
	}
	rhome, err := resolve(home, 0)
	if err != nil {
		return err
	}
	if within(home, dir) || within(rhome, real) {
		return refuse("%s holds your home %s: no project, a machine would write in all of it (~/.bashrc, ~/.ssh); make one in a directory of its own", dir, home)
	}
	own := []string{ssh}
	for _, d := range []func() (string, error){ConfigDir, CacheDir, DataDir} {
		o, err := d()
		if err != nil {
			return err
		}
		own = append(own, o)
	}
	for _, o := range own {
		ro, err := resolve(o, 0)
		if err != nil {
			return err
		}
		if within(dir, o) || within(real, ro) {
			return refuse("%s lies in %s, vmchamp's or ssh's own: no project there", dir, o)
		}
	}
	for _, o := range others {
		if o.Dir == "" || o.Dir == dir {
			continue
		}
		what := "the project directory of the machine " + o.Name
		fix := fmt.Sprintf("nested projects are not allowed: remove that machine (vmchamp rm %s) or use another directory", o.Name)
		if o.Saved {
			what = "the project directory of " + o.Name + " (settings, no machine yet)"
			fix = fmt.Sprintf("nested projects are not allowed: remove its settings (vmchamp rm %s) or use another directory", shq.Word(o.Dir))
		}
		if entry, _, err := lookedUpIn(dir, []string{o.Dir}); err != nil {
			return fmt.Errorf("%s: %w", dir, err)
		} else if entry != "" {
			return refuse("%s lies in %s, %s: %s", dir, o.Dir, what, fix)
		}
		if entry, _, err := lookedUpIn(o.Dir, []string{dir}); err != nil {
			return fmt.Errorf("%s: %w", o.Dir, err)
		} else if entry != "" {
			return refuse("%s holds %s, %s: %s", dir, o.Dir, what, fix)
		}
	}
	return nil
}

// hostFiles are the files and dirs of vmchamp (and ssh's entries for
// it) that vmchamp or netd read or write again later, for p; the
// features dir's entries too.
func (p *Project) hostFiles(ssh string) ([]string, error) {
	var files []string
	for _, f := range []func() (string, error){
		ConfigDir, CacheDir, DataDir, KeysDir, ConfigFile, FeaturesDir, GroupsFile,
		p.SettingsFile, p.RulesFile, p.CustomFile, p.TimedRulesFile, p.BlockedFile, p.GitSeenFile,
		p.BridgeLogFile, p.BridgeLockFile, p.MachineLockFile,
	} {
		path, err := f()
		if err != nil {
			return nil, err
		}
		files = append(files, path)
	}
	files = append(files, filepath.Join(ssh, "config"), filepath.Join(ssh, "vmchamp"))
	if feat, err := FeaturesDir(); err == nil {
		ents, _ := os.ReadDir(feat)
		for _, e := range ents {
			files = append(files, filepath.Join(feat, e.Name()))
		}
	}
	return files, nil
}

// lookedUpIn is the first directory entry looked up to resolve path
// (lookups) that lies in one of roots (after their symlinks), and that
// root; "" if none does.
func lookedUpIn(path string, roots []string) (entry, root string, err error) {
	var real []string
	for _, r := range roots {
		rr, err := resolve(r, 0)
		if err != nil {
			return "", "", fmt.Errorf("%s: %w", r, err)
		}
		real = append(real, rr)
	}
	ents, final, err := lookups(path)
	if err != nil {
		return "", "", err
	}
	for i, rr := range real {
		// What path names: in a root, or the root itself (its content
		// is the machine's).
		if within(final, rr) {
			return final, roots[i], nil
		}
	}
	for _, e := range ents {
		for i, rr := range real {
			// An entry in a root: the machine can swap it. The root's own
			// entry lies in the dir above, which it cannot write.
			if e != rr && within(e, rr) {
				return e, roots[i], nil
			}
		}
	}
	return "", "", nil
}

// lookups are the directory entries the kernel looks up to resolve the
// absolute path, each named by its real place (the real directory it
// is in, and its name): the parts of path and, for each symlink on the
// way, those of its target. Whoever can change one of them can make
// path name something else. A part that is not there ends the lookup;
// the parts after it are kept as they are. final is what path names
// (its real path, as far as it is there).
func lookups(path string) (ents []string, final string, err error) {
	budget := 40
	var walk func(path string) (string, error)
	walk = func(path string) (string, error) {
		path = filepath.Clean(path)
		if !filepath.IsAbs(path) {
			return "", fmt.Errorf("%s is no absolute path", path)
		}
		cur := "/"
		parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
		for i, part := range parts {
			if part == "" {
				continue
			}
			if part == ".." {
				cur = filepath.Dir(cur)
				continue
			}
			next := filepath.Join(cur, part)
			ents = append(ents, next)
			fi, err := os.Lstat(next)
			if errors.Is(err, fs.ErrNotExist) {
				rest := filepath.Join(append([]string{next}, parts[i+1:]...)...)
				for d := rest; d != next; d = filepath.Dir(d) {
					ents = append(ents, d)
				}
				return rest, nil
			}
			if err != nil {
				return "", err
			}
			if fi.Mode()&fs.ModeSymlink == 0 {
				cur = next
				continue
			}
			if budget--; budget < 0 {
				return "", errors.New("too many symlinks")
			}
			to, err := os.Readlink(next)
			if err != nil {
				return "", err
			}
			if !filepath.IsAbs(to) {
				to = filepath.Join(cur, to)
			}
			if cur, err = walk(to); err != nil {
				return "", err
			}
		}
		return cur, nil
	}
	final, err = walk(path)
	return ents, final, err
}
