package fork

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// A receive unpacks into temp dirs beside where the parts go (tempPrefix
// names them) and lists each in its journal, a file in the journal dir
// (project.ForkDir) that it holds locked while it runs, before it makes
// the dir. A receive that ends removes its temp dirs and its journal. One
// killed on the way (SIGKILL, power cut) leaves both: the next receive
// (CleanStale) removes what an unlocked journal lists, and vmchamp self
// status names it (Stale). No resume: a fork that broke off starts anew.

// tempPrefix starts the name of a receive's temp dir.
const tempPrefix = ".vmchamp-fork-"

// tempName is what CleanStale removes, of a journal: a temp dir's name
// as newTemp makes them, nothing else (a journal is the user's file, a
// changed one must not remove the user's dirs).
var tempName = regexp.MustCompile(`^\.vmchamp-fork-[a-z0-9_-]+-[0-9a-f]{12}$`)

// journal is a receive's list of its temp dirs, locked while it runs.
type journal struct {
	f    *os.File
	dirs []string
}

// openJournal makes and locks a new journal in dir.
func openJournal(dir string) (*journal, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, randHex()+".pending"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, err
	}
	return &journal{f: f}, nil
}

// newTemp is a new temp dir (0700) in parent for a part that goes to
// dest, listed in the journal before it is made.
func (j *journal) newTemp(parent, dest string) (string, error) {
	tmp := filepath.Join(parent, tempPrefix+project.Sanitize(filepath.Base(dest), "part")+"-"+randHex())
	if _, err := fmt.Fprintln(j.f, tmp); err != nil {
		return "", err
	}
	if err := j.f.Sync(); err != nil {
		return "", err
	}
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return "", err
	}
	j.dirs = append(j.dirs, tmp)
	return tmp, nil
}

// close removes the journal's temp dirs that are still there (moved
// into place ones are not) and the journal.
func (j *journal) close() {
	for _, d := range j.dirs {
		project.RemoveHome(d)
	}
	os.Remove(j.f.Name())
	j.f.Close()
}

// randHex is 12 random hex digits.
func randHex() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// staleJournals are the journals in dir no receive holds (it ended
// without removing it), with the temp dirs each lists that are there;
// each journal locked (unlock closes them).
func staleJournals(dir string) (map[string][]string, func()) {
	out := map[string][]string{}
	var open []*os.File
	unlock := func() {
		for _, f := range open {
			f.Close()
		}
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return out, unlock
	}
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".pending") || !e.Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, e.Name())
		f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
		if err != nil {
			continue
		}
		if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
			f.Close() // a receive runs
			continue
		}
		open = append(open, f)
		b, _ := os.ReadFile(path)
		var dirs []string
		for l := range strings.Lines(string(b)) {
			d := strings.TrimSpace(l)
			if !filepath.IsAbs(d) || !tempName.MatchString(filepath.Base(d)) {
				continue
			}
			if fi, err := os.Lstat(d); err == nil && fi.IsDir() {
				dirs = append(dirs, d)
			}
		}
		out[path] = dirs
	}
	return out, unlock
}

// StaleFork is what a receive that broke off left: its journal and the
// temp dirs it lists that are there.
type StaleFork struct {
	Journal string
	Dirs    []string
}

// Stale is what receives that broke off left, by the journals in dir
// (none that a receive holds): for vmchamp self status and rm
// --leftovers. It changes nothing.
func Stale(dir string) []StaleFork {
	js, unlock := staleJournals(dir)
	defer unlock()
	var out []StaleFork
	for j, ds := range js {
		out = append(out, StaleFork{Journal: j, Dirs: ds})
	}
	slices.SortFunc(out, func(a, b StaleFork) int { return strings.Compare(a.Journal, b.Journal) })
	return out
}

// CleanStale removes the temp dirs of receives that broke off, and
// their journals, in dir; it returns the dirs removed.
func CleanStale(dir string) ([]string, error) {
	js, unlock := staleJournals(dir)
	defer unlock()
	var removed []string
	var errs []error
	for j, ds := range js {
		ok := true
		for _, d := range ds {
			if err := project.RemoveHome(d); err != nil {
				errs = append(errs, err)
				ok = false
				continue
			}
			removed = append(removed, d)
		}
		if ok {
			if err := os.Remove(j); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	return removed, errors.Join(errs...)
}
