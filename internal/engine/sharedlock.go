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

// A shared lock lets many runs use one thing at once (the QEMU builder),
// while starting, stopping or removing it is exclusive. It is a flock, so it
// dies with its process (SIGKILL too) and no count goes stale.
//
//   - Users lock shared (lockShared); if the thing is not usable they lock
//     exclusive, prepare it and downgrade. Waiters are served in order
//     (LockFile's queue), so a pending remove is not overtaken by later builds.
//   - The last user to leave (releaseShared) stops it (idle), unless another
//     run holds or waits for the lock; that run decides next.
//   - Removing it (rm --all) locks exclusive (Lock).
//
// Per-use files beside the lock (sharedUsers), named by PID and start time,
// serve only the waiting messages; the lock never depends on them.

type sharedOpts struct {
	// usable is called with the lock held, shared or exclusive.
	usable func() bool
	// prepare makes it usable, with the lock exclusive.
	prepare func(ctx context.Context) error
	// action names prepare for waiting runs ("starting").
	action string
	// waiting, if not nil, is LockFile's waiting.
	waiting func(ahead int)
	// users is sharedUsers' dir; owner goes into this run's file.
	users, owner string
}

type sharedHold struct {
	f    *os.File
	path string
	use  string // this use's file in the users dir
}

// lockShared locks path shared with the thing usable; releaseShared undoes it.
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
		// Exclusive, unless another run made it usable while we waited.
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
		// Linux downgrades a flock atomically; should another get in anyway, start over.
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err == nil && o.usable() {
			return newHold(f, path, o), nil
		}
		f.Close()
		if prepared && try >= 2 {
			return nil, fmt.Errorf("%s: stopped by another run right after its start, %d times", path, try+1)
		}
	}
}

func newHold(f *os.File, path string, o sharedOpts) *sharedHold {
	h := &sharedHold{f: f, path: path}
	if o.users != "" {
		h.use = addUser(o.users, o.owner)
	}
	return h
}

// releaseShared lets go of h and runs idle (exclusive) if no other run uses
// or waits for the thing; it tells whether idle ran.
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

var userSeq atomic.Int64

// addUser writes dir/<pid>-<start time>-<n> holding owner; "" on failure
// (only messages suffer).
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

type sharedUser struct {
	PID   int
	Owner string
}

// sharedUsers are the live uses in dir by PID; files of dead runs (PID gone
// or reused, by start time) are removed.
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

// procStart is pid's start time (stat field 22); with the PID it names a process despite PID reuse.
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

// cleanText strips control characters, for display.
func cleanText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, s))
}
