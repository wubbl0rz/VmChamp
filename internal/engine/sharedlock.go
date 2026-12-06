package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
)

// A shared lock lets many runs use one thing at once (the QEMU builder:
// builds side by side in its dockerd), while starting, stopping or
// removing it is one run's alone. It is the flock of a lock file, so it
// goes with a process that dies (SIGKILL too): no count to go stale.
//
//   - A user takes it shared (lockShared). If the thing is not usable
//     (not running, or half started by a run that died), it takes it
//     exclusive instead, makes it usable (prepare: start it) and then
//     goes down to shared. Exclusive waits for the users there are; they
//     all wait for an exclusive holder. Both wait in the order they came
//     (LockFile's queue): a run waiting to remove it is not overtaken by
//     builds coming after it.
//   - A user lets go (releaseShared); the last one, the one that then
//     gets it exclusive at once, stops the thing (idle). If another run
//     holds it exclusive at that moment, or waits in the queue, that run
//     is the one to use or stop it next: the leaver does nothing.
//   - Removing it (rm --all) takes it exclusive (Lock), as before.
//
// Who uses it is kept beside the lock (sharedUsers): a file per use,
// named by its PID and the process's start time, for the messages of a
// run that waits. Files of runs that are gone are ignored and removed;
// the lock itself never depends on them.

// sharedOpts is what lockShared does around the lock.
type sharedOpts struct {
	// usable tells whether the thing can be used as it is; called with
	// the lock held (shared or exclusive).
	usable func() bool
	// prepare makes it usable, with the lock exclusive.
	prepare func(ctx context.Context) error
	// action is what prepare does, for a run that waits ("starting").
	action string
	// waiting, if not nil, is LockFile's waiting.
	waiting func(ahead int)
	// users is the dir of sharedUsers; owner what this run's file says.
	users, owner string
}

// sharedHold is a use of the thing, the lock held shared.
type sharedHold struct {
	f    *os.File
	path string
	use  string // this use's file in the users dir
}

// lockShared takes the lock file at path shared, with the thing usable
// (see the top). It returns the hold; releaseShared lets go of it.
func lockShared(ctx context.Context, path string, o sharedOpts) (*sharedHold, error) {
	for try := 0; ; try++ {
		f, _, err := lockFileHow(ctx, path, syscall.LOCK_SH, nil, o.waiting)
		if err != nil {
			return nil, err
		}
		if o.usable() {
			return newHold(f, path, o), nil
		}
		f.Close()
		// Exclusive, unless the thing became usable while this run
		// waited: then another started it, and this one uses it too.
		f, shared, err := lockFileHow(ctx, path, syscall.LOCK_EX, func(f *os.File) bool {
			fd := int(f.Fd())
			if syscall.Flock(fd, syscall.LOCK_SH|syscall.LOCK_NB) != nil {
				return false
			}
			if o.usable() {
				return true
			}
			syscall.Flock(fd, syscall.LOCK_UN)
			return false
		}, o.waiting)
		if err != nil {
			return nil, err
		}
		if shared {
			return newHold(f, path, o), nil
		}
		prepared := false
		if !o.usable() {
			writeHolder(f, o.action)
			if err := o.prepare(ctx); err != nil {
				f.Truncate(0)
				f.Close()
				return nil, err
			}
			prepared = true
		}
		f.Truncate(0)
		// Down to shared. Linux converts a flock without letting another
		// in between; should another get in all the same, start over.
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err == nil && o.usable() {
			return newHold(f, path, o), nil
		}
		f.Close()
		if prepared && try >= 2 {
			return nil, fmt.Errorf("%s: stopped by another run right after its start, %d times", path, try+1)
		}
	}
}

// newHold records the use of f in o.users.
func newHold(f *os.File, path string, o sharedOpts) *sharedHold {
	h := &sharedHold{f: f, path: path}
	if o.users != "" {
		h.use = addUser(o.users, o.owner)
	}
	return h
}

// releaseShared lets go of h; if no other run uses the thing or waits
// for it, idle (with the lock exclusive) stops it. It tells whether idle
// ran.
func releaseShared(h *sharedHold, idle func()) bool {
	if h.use != "" {
		os.Remove(h.use)
	}
	defer h.f.Close()
	fd := int(h.f.Fd())
	syscall.Flock(fd, syscall.LOCK_UN)
	if queueWaiting(h.path) {
		return false // the next one uses it, or stops it
	}
	if syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return false // others use it, or one holds it: theirs
	}
	writeHolder(h.f, "stopping")
	idle()
	h.f.Truncate(0)
	return true
}

// userSeq tells this process's uses apart.
var userSeq atomic.Int64

// addUser writes a use's file into dir: <pid>-<start time>-<n>, with
// owner in it. It returns its path ("" if it could not be written: only
// messages lack it then).
func addUser(dir, owner string) string {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	sharedUsers(dir) // the files of runs gone go
	pid := os.Getpid()
	st, ok := procStart(pid)
	if !ok {
		return ""
	}
	p := filepath.Join(dir, fmt.Sprintf("%d-%d-%d", pid, st, userSeq.Add(1)))
	if os.WriteFile(p, []byte(owner+"\n"), 0o600) != nil {
		return ""
	}
	return p
}

// sharedUser is a run using the thing.
type sharedUser struct {
	PID   int
	Owner string
}

// sharedUsers are the uses in dir of runs still there, by PID; the files
// of runs that are gone (their PID is not there, or another process has
// it now: its start time differs) go.
func sharedUsers(dir string) []sharedUser {
	entries, _ := os.ReadDir(dir)
	var us []sharedUser
	for _, e := range entries {
		f := strings.Split(e.Name(), "-")
		if len(f) != 3 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		st, err2 := strconv.ParseUint(f[1], 10, 64)
		p := filepath.Join(dir, e.Name())
		if errors.Join(err1, err2) != nil {
			continue
		}
		if now, ok := procStart(pid); !ok || now != st {
			os.Remove(p)
			continue
		}
		b, _ := os.ReadFile(p)
		us = append(us, sharedUser{PID: pid, Owner: cleanText(string(b))})
	}
	sort.Slice(us, func(i, j int) bool { return us[i].PID < us[j].PID })
	return us
}

// procStart is pid's start time (field 22 of /proc/<pid>/stat, in clock
// ticks since boot): with the PID, it names a process (a PID is reused).
func procStart(pid int) (uint64, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	return parseProcStart(string(b))
}

func parseProcStart(s string) (uint64, bool) {
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(s[i+1:])
	// f[0] is field 3 (state): the start time, field 22, is f[19].
	if len(f) < 20 {
		return 0, false
	}
	n, err := strconv.ParseUint(f[19], 10, 64)
	return n, err == nil
}

// cleanText is s without control characters, trimmed: only shown.
func cleanText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, s))
}
