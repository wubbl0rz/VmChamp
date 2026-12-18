package check

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// storageBudget is how long Storage may walk directories in all; what is
// not walked by then is reported as cut short.
const storageBudget = 5 * time.Second

// maxEntries ends a walk that meets more entries than this.
const maxEntries = 2_000_000

// Free space on the filesystem of vmchamp's files below which Storage
// warns and fails.
const (
	freeWarn = 10 << 30
	freeFail = 3 << 30
)

// Storage is the disk use of vmchamp's files and the free space left
// where they go.
func Storage(e *Env) Section {
	sec := Section{Title: "storage"}
	ctx, cancel := context.WithTimeout(envCtx(e), storageBudget)
	defer cancel()
	cache, err := project.CacheDir()
	if err != nil {
		sec.Items = append(sec.Items, Item{Status: Warn, Label: "cache dir", Detail: err.Error(), Hint: "set HOME, VMCHAMP_DIR or XDG_CACHE_HOME"})
		return sec
	}
	ours := cache
	// The vm backend's parts, each walked once: the total skips them.
	var vm []part
	var skip []string
	for _, p := range vmParts(ours) {
		vm = append(vm, part{p.name, diskUsage(ctx, p.path)})
		skip = append(skip, p.path)
	}
	total := diskUsage(ctx, ours, skip...)
	for _, p := range vm {
		total = total.add(p.u)
	}
	homes, _ := project.HomesDir()
	if homes != "" {
		total = total.add(diskUsage(ctx, homes))
	}
	if login, err := project.Login().HomeDir(); err == nil {
		total = total.add(diskUsage(ctx, login))
	}
	if e.Home != "" {
		total = total.add(diskUsage(ctx, runcfg.SSHDir(e.Home)))
	}
	total.missing = false
	sec.Items = append(sec.Items, Item{Status: Info, Label: "total", Brief: total.String()})
	if it, ok := vmItem(vm); ok {
		sec.Items = append(sec.Items, it)
	}

	// Where new files go: images and machines into the cache dir, homes
	// into the data dir; one item if they share a filesystem.
	places := []place{{"cache", ours}}
	if homes != "" {
		places = append(places, place{"homes", homes})
	}
	sec.Items = append(sec.Items, freeItems(places)...)
	return sec
}

// vmParts are the dirs of the vm backend in ours (<cache>/vmchamp).
func vmParts(ours string) []place {
	return []place{
		{"builder", filepath.Join(ours, "vm", project.BuilderName)},
		{"old builder", filepath.Join(ours, "vm", "builder")},
		{"base disks", filepath.Join(ours, "vm", "bases")},
		{"machines", filepath.Join(ours, "vm", "machines")},
		{"kernels", filepath.Join(ours, "vm", "kernel")},
		{vmToolsPart, filepath.Join(ours, "vmassets")},
	}
}

// part is the usage of one of vmParts.
type part struct {
	name string
	u    usage
}

// vmItem sums up the parts that are there, ok false if none is.
func vmItem(ps []part) (Item, bool) {
	var s []string
	for _, p := range ps {
		if !p.u.missing {
			s = append(s, p.name+" "+p.u.String())
		}
	}
	if len(s) == 0 {
		return Item{}, false
	}
	return Item{Status: Info, Label: "vm backend", Brief: strings.Join(s, " · ")}, true
}

// usage is the disk use of a directory tree.
type usage struct {
	bytes      int64
	unreadable int  // entries that could not be read
	cut        bool // the walk ended early: bytes is a lower bound
	missing    bool // the root is not there
}

func (u usage) add(v usage) usage {
	return usage{
		bytes:      u.bytes + v.bytes,
		unreadable: u.unreadable + v.unreadable,
		cut:        u.cut || v.cut,
		missing:    u.missing && v.missing,
	}
}

// String is the usage in one short line.
func (u usage) String() string {
	if u.missing {
		return "none"
	}
	s := ui.Bytes(u.bytes)
	if u.cut {
		s = "> " + s + ", cut short"
	}
	if u.unreadable > 0 {
		s += fmt.Sprintf(", %d unreadable", u.unreadable)
	}
	return s
}

// DirUse is the disk use of a directory tree, as Storage counts it
// (DirUsage).
type DirUse struct{ u usage }

// DirUsage is the disk use of root, skipping the trees in skip, walked
// until ctx is done (then it is a lower bound, "cut short").
func DirUsage(ctx context.Context, root string, skip ...string) DirUse {
	return DirUse{diskUsage(ctx, root, skip...)}
}

// Bytes is the bytes the tree takes on disk.
func (d DirUse) Bytes() int64 { return d.u.bytes }

// Missing tells that the root is not there.
func (d DirUse) Missing() bool { return d.u.missing }

// Add is d and e together.
func (d DirUse) Add(e DirUse) DirUse { return DirUse{d.u.add(e.u)} }

// String is the use in one short line: "1.2 GiB", "none" if the root is
// not there, "> 1.2 GiB, cut short".
func (d DirUse) String() string { return d.u.String() }

// diskUsage adds up the disk use of root without following symlinks,
// skipping the trees in skip. Hard links count once; unreadable entries
// are counted, not fatal; the walk ends with ctx or after maxEntries.
func diskUsage(ctx context.Context, root string, skip ...string) usage {
	var u usage
	if _, err := os.Lstat(root); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			u.missing = true
		} else {
			u.unreadable++
		}
		return u
	}
	type inode struct{ dev, ino uint64 }
	seen := map[inode]bool{}
	n := 0
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		n++
		if n%1024 == 0 && ctx.Err() != nil || n > maxEntries {
			u.cut = true
			return filepath.SkipAll
		}
		if err != nil {
			u.unreadable++
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() && path != root && slices.Contains(skip, path) {
			return filepath.SkipDir
		}
		info, err := d.Info() // lstat
		if err != nil {
			u.unreadable++
			return nil
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			u.bytes += info.Size()
			return nil
		}
		if st.Nlink > 1 && !info.IsDir() {
			k := inode{uint64(st.Dev), uint64(st.Ino)}
			if seen[k] {
				return nil
			}
			seen[k] = true
		}
		// Blocks, not Size: the disks of machines are sparse.
		u.bytes += int64(st.Blocks) * 512
		return nil
	})
	if ctx.Err() != nil {
		u.cut = true
	}
	return u
}

// subdirs are the directories in dir (not symlinks to some), none if it
// cannot be read.
func subdirs(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, filepath.Join(dir, e.Name()))
		}
	}
	return dirs
}

// place is a directory vmchamp puts files in, with a short name for it.
type place struct{ name, path string }

// freeItems reports the free space of the filesystems of places, one item
// per filesystem, naming the places on it.
func freeItems(places []place) []Item {
	var items []Item
	var where [][]string
	seen := map[uint64]int{} // device -> index in items
	for _, p := range places {
		free, dev, err := freeSpace(p.path)
		if err != nil {
			items = append(items, Item{Status: Warn, Label: "free space", Detail: p.name + ": " + err.Error()})
			where = append(where, nil)
			continue
		}
		if i, ok := seen[dev]; ok {
			where[i] = append(where[i], p.name)
			continue
		}
		seen[dev] = len(items)
		items = append(items, freeItem(free))
		where = append(where, []string{p.name})
	}
	for i := range items {
		if len(where[i]) > 0 {
			items[i].Detail += " for " + strings.Join(where[i], " and ")
		}
	}
	return items
}

// freeItem rates free bytes of free space.
func freeItem(free uint64) Item {
	it := Item{Status: OK, Label: "free space", Detail: ui.Bytes(int64(free)) + " free", Brief: ui.Bytes(int64(free))}
	switch {
	case free < freeFail:
		it.Status = Fail
		it.Hint = "vmchamp rm --all · removes every project without a machine"
	case free < freeWarn:
		it.Status = Warn
		it.Hint = "vmchamp rm --leftovers · removes what gone projects left"
	}
	return it
}

// freeSpace is the space free for the user on the filesystem of path, or
// of its nearest existing parent (vmchamp may not have made it yet), and
// that filesystem's device.
func freeSpace(path string) (free, dev uint64, err error) {
	at := path
	for {
		var st syscall.Stat_t
		if err = syscall.Stat(at, &st); err == nil {
			var fs syscall.Statfs_t
			if err = syscall.Statfs(at, &fs); err != nil {
				return 0, 0, err
			}
			return uint64(fs.Bavail) * uint64(fs.Bsize), uint64(st.Dev), nil
		}
		parent := filepath.Dir(at)
		if parent == at {
			return 0, 0, err
		}
		at = parent
	}
}

// tilde shortens path under home to ~/…, for a short Detail.
func tilde(home, path string) string {
	if home != "" {
		if rel, err := filepath.Rel(home, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return "~/" + rel
		}
	}
	return path
}
