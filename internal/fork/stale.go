package fork

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// A receive unpacks into temp dirs beside where the parts go (tempPrefix
// names them) and lists each in its journal, a file in the journal dir
// (project.ForkDir) that it holds locked while it runs, before it makes
// the dir. A receive that ends removes its temp dirs and its journal,
// one ended by SIGHUP, SIGTERM, SIGINT or SIGPIPE too (the source's ssh
// went: Ctrl-C there; cleanOnSignal). One killed on the way (SIGKILL, power
// cut) leaves both: the next receive (CleanStale) removes what an
// unlocked journal lists, and vmchamp self status names it (Stale). No
// resume: a fork that broke off starts anew.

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

	// mu: close and the signal's cleanup take turns, and a commit
	// (moving temp dirs into place) is never cut in half by one.
	mu     sync.Mutex
	closed bool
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
	j.mu.Lock()
	defer j.mu.Unlock()
	j.closeLocked()
}

// closeLocked is close with mu held. A temp dir that cannot be removed
// keeps the journal: the next receive (CleanStale) tries again.
func (j *journal) closeLocked() {
	if j.closed {
		return
	}
	j.closed = true
	kept := false
	for _, d := range j.dirs {
		if project.RemoveHome(d) != nil {
			kept = true
		}
	}
	if !kept {
		os.Remove(j.f.Name())
	}
	j.f.Close()
}

// The signals that end a receive whose source went; tests replace how
// they arrive and the exit. SIGPIPE: over ssh without a terminal no
// SIGHUP comes, the receive's stdout just closes, and its next write
// (the refusal) would end it before its cleanup.
var (
	notifySignals = func(c chan<- os.Signal) {
		signal.Notify(c, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT, syscall.SIGPIPE)
	}
	stopSignals  = signal.Stop
	exitOnSignal = func(s os.Signal) {
		// Ended by the signal, as without the cleanup.
		signal.Reset(s)
		if sig, ok := s.(syscall.Signal); ok {
			syscall.Kill(os.Getpid(), sig)
		}
		os.Exit(1)
	}
)

// cleanOnSignal closes the journal when SIGHUP, SIGTERM, SIGINT or SIGPIPE comes,
// then ends the process; stop ends that (before close).
func (j *journal) cleanOnSignal() (stop func()) {
	c := make(chan os.Signal, 1)
	notifySignals(c)
	done := make(chan struct{})
	go func() {
		select {
		case s := <-c:
			j.close()
			exitOnSignal(s)
		case <-done:
		}
	}()
	return func() {
		stopSignals(c)
		close(done)
	}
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
