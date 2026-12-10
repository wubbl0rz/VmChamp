package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Engine names an engine lock: runs on the same engine take turns, in
// the order they came (LockFile); runs on different engines do not wait.
//
//   - HostEngine: one per host daemon (EngineID), since a build moves and
//     removes base image tags there.
//   - EngineQBuilder: builds hold it shared (lockShared); starting,
//     stopping and removing the builder take it exclusive.
//
// Lock order is always base (LockBase), then host engine, then
// EngineQBuilder (as LockAll does), so two runs never deadlock. The vm
// backend releases HostEngine before taking EngineQBuilder (MakeVMBase).
type Engine string

const (
	// EngineHost is only the prefix of HostEngine's locks.
	EngineHost     Engine = "host"
	EngineQBuilder Engine = "qbuilder"
)

// HostEngine is the lock of the host's daemon id (EngineID).
func HostEngine(id string) Engine {
	h := sha256.Sum256([]byte(id))
	return EngineHost + Engine("-"+hex.EncodeToString(h[:])[:12])
}

func (e Engine) desc() string {
	switch {
	case strings.HasPrefix(string(e), string(EngineHost)):
		return "the host's engine"
	}
	return "the VM " + QBuilderName
}

// lockDir is where the engine locks are.
func lockDir() (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	return cache, nil
}

// enginePath is the lock file of e in dir.
func enginePath(dir string, e Engine) string {
	return filepath.Join(dir, "engine-"+string(e)+".lock")
}

// Lock takes e's lock and returns the unlock; while waiting it logs who
// holds it. An flock, so it dies with the process.
func Lock(ctx context.Context, log io.Writer, e Engine) (unlock func(), err error) {
	dir, err := lockDir()
	if err != nil {
		return nil, err
	}
	path := enginePath(dir, e)
	return LockFile(ctx, path, func(ahead int) {
		if e == EngineQBuilder {
			// Builds share it (lockShared) and say who they are elsewhere.
			ui.Sub(log, "%s, waiting%s", qbuilderBusy(path), AheadText(ahead))
			return
		}
		ui.Sub(log, "another vmchamp%s is using %s, waiting for it%s", HolderText(path), e.desc(), AheadText(ahead))
	})
}

// LockBase takes the lock of owner's bases (user, distro, kind, variant:
// what a new base replaces), before any engine lock. Held while looking
// for, building and recording the base, so two runs never build the same
// base or remove each other's tags; other bases build in parallel.
func LockBase(ctx context.Context, log io.Writer, owner, distro string) (unlock func(), err error) {
	dir, err := lockDir()
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256([]byte(owner))
	path := filepath.Join(dir, "base-"+hex.EncodeToString(h[:])[:12]+".lock")
	return LockFile(ctx, path, func(ahead int) {
		ui.Sub(log, "another vmchamp%s is making the %s base, waiting for it%s", HolderText(path), distro, AheadText(ahead))
	})
}

// LockLayer takes the lock of the feature layer prekey (plan's
// LayerPrekey), so a second start reuses the first's layer.
func LockLayer(ctx context.Context, log io.Writer, prekey, what string) (unlock func(), err error) {
	dir, err := lockDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "layer-"+prekey+".lock")
	return LockFile(ctx, path, func(ahead int) {
		ui.Sub(log, "another vmchamp%s is installing the features %s, waiting for it%s", HolderText(path), what, AheadText(ahead))
	})
}

// LockHost takes the lock of the host's daemon cli talks to (HostEngine).
func LockHost(ctx context.Context, log io.Writer, cli *docker.Client) (unlock func(), err error) {
	id, err := EngineID(cli)
	if err != nil {
		return nil, err
	}
	return Lock(ctx, log, HostEngine(id))
}

// AheadText describes how many runs wait before this one; "" for none.
func AheadText(ahead int) string {
	switch ahead {
	case 0:
		return ""
	case 1:
		return " (1 more run before this one)"
	}
	return " (" + strconv.Itoa(ahead) + " more runs before this one)"
}

// lockOwner is written beside the PID into held lock files (SetLockOwner).
var lockOwner atomic.Pointer[string]

// SetLockOwner sets how later-taken lock files describe this run to
// waiters, e.g. "start dev".
func SetLockOwner(s string) {
	s = strings.Join(strings.Fields(s), " ")
	lockOwner.Store(&s)
}

// HolderText is who holds the lock file at path: " (start dev, pid 4711)"
// or " (pid 4711)"; "" if unknown or the process is gone. Control
// characters are dropped since the text is shown.
func HolderText(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(b), "\n")
	pid, owner, _ := strings.Cut(line, " ")
	n, err := strconv.Atoi(pid)
	if err != nil || n <= 0 || !alive(n) {
		return ""
	}
	owner = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, owner))
	if owner == "" {
		return " (pid " + pid + ")"
	}
	return " (" + owner + ", pid " + pid + ")"
}

// alive reports whether pid exists (EPERM: another user's).
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// LockAll takes every engine lock in lock order, for rm --all: host
// daemons that have a lock file, then the builder.
func LockAll(ctx context.Context, log io.Writer) (unlock func(), err error) {
	dir, err := lockDir()
	if err != nil {
		return nil, err
	}
	hosts, err := filepath.Glob(filepath.Join(dir, "engine-"+string(EngineHost)+"-*.lock"))
	if err != nil {
		return nil, err
	}
	var all []Engine
	for _, h := range hosts {
		all = append(all, Engine(strings.TrimSuffix(strings.TrimPrefix(filepath.Base(h), "engine-"), ".lock")))
	}
	slices.Sort(all)
	all = append(all, EngineQBuilder)
	var unlocks []func()
	unlock = func() {
		for _, u := range slices.Backward(unlocks) {
			u()
		}
	}
	for _, e := range all {
		u, err := Lock(ctx, log, e)
		if err != nil {
			unlock()
			return nil, err
		}
		unlocks = append(unlocks, u)
	}
	return unlock, nil
}

// lockPollMax caps the poll interval while waiting (a var for tests).
var lockPollMax = 250 * time.Millisecond

// lockSeq tells this process's tickets apart.
var lockSeq atomic.Int64

// LockFile takes an exclusive flock on path (created if needed), waiting
// until ctx ends, and returns the unlock. The file is close-on-exec so
// children do not keep the lock; while held it names the holder
// (HolderText).
//
// Waiters go in arrival order via a ticket queue (takeTicket): without
// it, whoever polls first wins and a run could starve. waiting (may be
// nil) is called when waiting starts and when the holder changes.
func LockFile(ctx context.Context, path string, waiting func(ahead int)) (unlock func(), err error) {
	f, _, err := lockFileHow(ctx, path, syscall.LOCK_EX, nil, waiting)
	if err != nil {
		return nil, err
	}
	writeHolder(f, "")
	return func() {
		// Clear the holder before releasing the lock.
		f.Truncate(0)
		f.Close()
	}, nil
}

// lockFileHow waits in the queue for flock how (LOCK_EX or LOCK_SH) on
// path and returns the locked file; closing it unlocks. When its turn
// comes but how is not available, alt(f) may take another flock instead
// (byAlt is then true).
func lockFileHow(ctx context.Context, path string, how int, alt func(f *os.File) bool, waiting func(ahead int)) (_ *os.File, byAlt bool, _ error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, false, err
	}
	t, err := takeTicket(path)
	if err != nil {
		f.Close()
		return nil, false, err
	}
	announced, waited := "", false
	poll := 10 * time.Millisecond // up to lockPollMax: short holds cost little
	for {
		ahead, err := t.ahead()
		if err != nil {
			t.drop()
			f.Close()
			return nil, false, err
		}
		if ahead == 0 {
			err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
			if err == nil && isAt(f, path) {
				break
			} else if err == nil {
				// RemoveLock removed the file meanwhile: lock the new one.
				f.Close()
				if f, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644); err != nil {
					t.drop()
					return nil, false, err
				}
				continue
			}
			if !errors.Is(err, syscall.EWOULDBLOCK) {
				t.drop()
				f.Close()
				return nil, false, err
			}
			if alt != nil && alt(f) {
				t.drop()
				return f, true, nil
			}
		}
		// Report only a settled change: a new holder leaves the queue
		// before writing its name, so an empty holder is no change yet.
		if waiting != nil {
			holder := HolderText(path)
			again, err := t.ahead()
			now := holder + "\x00" + strconv.Itoa(ahead)
			if !waited || err == nil && again == ahead && holder != "" && now != announced {
				waiting(ahead)
				announced = now
			}
		}
		waited = true
		// Polling instead of a blocking flock: Ctrl+C must still work.
		select {
		case <-ctx.Done():
			t.drop()
			f.Close()
			return nil, false, ctx.Err()
		case <-time.After(poll):
		}
		poll = min(2*poll, lockPollMax)
	}
	t.drop()
	return f, false, nil
}

// isAt reports whether f is still the file at path; a lock on a removed
// or replaced file (RemoveLock) locks nothing.
func isAt(f *os.File, path string) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	at, err := os.Stat(path)
	return err == nil && os.SameFile(fi, at)
}

// RemoveLock removes the lock file at path unless it is held (held is
// true then: removing it would let a second run lock a new file). It
// removes while flocked, and lockers recheck with isAt, so no one ends up
// holding the removed file.
func RemoveLock(path string) (held bool, err error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	if !isAt(f, path) {
		return false, nil // removed or replaced meanwhile: not ours to remove
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	return false, nil
}

// writeHolder writes the PID, SetLockOwner's text and optionally an
// action line into f, for HolderText and holderAction. Best effort.
func writeHolder(f *os.File, action string) {
	who := strconv.Itoa(os.Getpid())
	if o := lockOwner.Load(); o != nil && *o != "" {
		who += " " + *o
	}
	who += "\n"
	if action != "" {
		who += action + "\n"
	}
	if f.Truncate(0) == nil {
		f.WriteAt([]byte(who), 0)
	}
}

// holderAction is the holder's action line ("starting"); "" if none or
// the holder is gone.
func holderAction(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(b), "\n")
	if len(lines) < 2 || HolderText(path) == "" {
		return ""
	}
	return cleanText(lines[1])
}

// ticket is a run's place in the queue of a lock (LockFile).
type ticket struct {
	dir, name string
	f         *os.File // flocked while the run waits
}

// queueDir is path's queue in the user's cache, not beside the lock,
// which may be among a project's files.
func queueDir(path string) (string, error) {
	dir, err := lockDir()
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256([]byte(abs))
	return filepath.Join(dir, "queues", hex.EncodeToString(h[:])[:16]), nil
}

// takeTicket adds a ticket to path's queue. It is flocked under a dot
// name before the rename, so no one mistakes it for a dead run's ticket.
// Retries if drop removed the queue dir meanwhile.
func takeTicket(path string) (*ticket, error) {
	dir, err := queueDir(path)
	if err != nil {
		return nil, err
	}
	name := fmt.Sprintf("%020d-%d-%d", time.Now().UnixNano(), os.Getpid(), lockSeq.Add(1))
	for try := 0; ; try++ {
		t, err := tryTicket(dir, name)
		if errors.Is(err, fs.ErrNotExist) && try < 5 {
			continue
		}
		return t, err
	}
}

func tryTicket(dir, name string) (*ticket, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	tmp := filepath.Join(dir, "."+name)
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	return &ticket{dir: dir, name: name, f: f}, nil
}

// ahead counts live tickets older than t, removing dead runs' tickets.
func (t *ticket) ahead() (int, error) {
	entries, err := os.ReadDir(t.dir)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || name >= t.name {
			continue
		}
		path := filepath.Join(t.dir, name)
		f, err := os.Open(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue // it got the lock (or gave up) meanwhile
		}
		if err != nil {
			return 0, err
		}
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			os.Remove(path) // no one holds it: its run died
		} else {
			n++
		}
		f.Close()
	}
	return n, nil
}

// queueWaiting reports whether path's queue has a live ticket.
func queueWaiting(path string) bool {
	dir, err := queueDir(path)
	if err != nil {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		free := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
		f.Close()
		if !free {
			return true
		}
	}
	return false
}

// drop removes t, and the queue dir and its parent once empty.
func (t *ticket) drop() {
	os.Remove(filepath.Join(t.dir, t.name))
	t.f.Close()
	if os.Remove(t.dir) == nil { // only if empty
		os.Remove(filepath.Dir(t.dir))
	}
}
