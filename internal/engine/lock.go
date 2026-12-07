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

// An engine lock makes vmchamp runs that use the same engine take turns;
// runs on different engines do not wait for each other. A second run
// waits for the first (on a single-user desktop, it is not worth more),
// and several wait in the order they came (LockFile).
//
//   - HostEngine: a daemon on the host, docker or podman, each its own
//     (EngineID): the base image tags of a user and distro, a build moves
//     them and removes the old ones. Two daemons have nothing in common
//     but the record of the bases, which has a lock of its own (SetBase).
//   - EngineQBuilder: the QEMU builder, shared: runs build in it side by
//     side, holding its lock file shared (StartQBuilder, lockShared);
//     starting, stopping and removing it (and its data disk) take it
//     exclusive. The tags in it are each base's (LockBase).
//
// Before any of them a run takes the lock of the base it makes (LockBase):
// builds of the same base take turns, others do not. The vm backend on
// the host's engine takes its HostEngine to build, and lets go of it
// before it takes EngineQBuilder for the disk (MakeVMBase: a container of
// the image keeps it meanwhile). Locks are only ever taken in this order
// (a base's, then the engines', a host's first, as LockAll does), so two
// runs never wait on each other.
type Engine string

const (
	// EngineHost is no lock itself: HostEngine names those of the
	// host's daemons.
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

// Lock takes e's lock, saying on log while it waits who holds it, anew
// when that changes. It returns the unlock. The lock is an flock, so it
// goes with the process if that dies.
func Lock(ctx context.Context, log io.Writer, e Engine) (unlock func(), err error) {
	dir, err := lockDir()
	if err != nil {
		return nil, err
	}
	path := enginePath(dir, e)
	return LockFile(ctx, path, func(ahead int) {
		if e == EngineQBuilder {
			// Builds share it (lockShared): they say who they are elsewhere.
			ui.Sub(log, "%s, waiting%s", qbuilderBusy(path), AheadText(ahead))
			return
		}
		ui.Sub(log, "another vmchamp%s is using %s, waiting for it%s", HolderText(path), e.desc(), AheadText(ahead))
	})
}

// LockBase takes the lock of the bases of owner (a user, distro, kind
// and variant: what a new base replaces), saying on log while it waits
// who builds which (distro). Runs take it before any engine's lock, and
// hold it while they look for, build and record the base: two runs never
// build the same base at once, nor remove each other's (the tags a
// build moves), while the bases of others build at the same time, side
// by side in the QEMU builder.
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

// LockLayer takes the lock of the features' layer of prekey (plan's
// LayerPrekey; what names its features): two starts do not make the
// same layer at once, the second takes the first's.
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

// AheadText is what a run waiting for a lock (LockFile's waiting) says of
// the ahead runs waiting before it: "" for none.
func AheadText(ahead int) string {
	switch ahead {
	case 0:
		return ""
	case 1:
		return " (1 more run before this one)"
	}
	return " (" + strconv.Itoa(ahead) + " more runs before this one)"
}

// lockOwner is what this run writes into the lock files it holds, beside
// its PID (SetLockOwner).
var lockOwner atomic.Pointer[string]

// SetLockOwner sets what the lock files this run takes from now on say
// it is, for a run that waits for it: "start dev", say.
func SetLockOwner(s string) {
	s = strings.Join(strings.Fields(s), " ")
	lockOwner.Store(&s)
}

// HolderText is who holds the lock file at path, as LockFile wrote it:
// " (start dev, pid 4711)" or " (pid 4711)"; "" if it does not say (yet),
// or names a process that is gone (killed while it held it: the next
// holder writes over it). Only shown: control characters are dropped.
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

// alive tells whether the process pid is there (another user's too).
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// LockAll takes every engine's lock, in order: those of the host's daemons
// any run has used (their lock files), then the builders'; for what
// removes them all (rm --all).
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

// lockPollMax is the longest pause of a run waiting for a lock between
// its looks (a var: tests make it short).
var lockPollMax = 250 * time.Millisecond

// lockSeq tells this process's tickets apart.
var lockSeq atomic.Int64

// LockFile takes the flock on the file at path, made if needed, waiting
// while another process holds it until ctx ends. It returns the unlock.
// The file is close-on-exec: a process started or exec'd does not keep
// the lock. While held, the file says who holds it (HolderText): the PID
// and SetLockOwner's text.
//
// Runs that wait take it in the order they came: each puts a ticket into
// path's queue dir (named by the time, flocked while it waits) and tries
// the lock only once no older ticket is left. A ticket whose flock is free
// is of a run that died: it goes. Without the queue the flock is anyone's
// who polls first, and a run could wait for many that came after it.
// waiting (if not nil) is called when the run starts to wait and again
// whenever the holder changes, with how many runs wait before it.
func LockFile(ctx context.Context, path string, waiting func(ahead int)) (unlock func(), err error) {
	f, _, err := lockFileHow(ctx, path, syscall.LOCK_EX, nil, waiting)
	if err != nil {
		return nil, err
	}
	writeHolder(f, "")
	return func() {
		// Who held it goes before the lock does.
		f.Truncate(0)
		f.Close()
	}, nil
}

// lockFileHow is LockFile's wait for the flock how (LOCK_EX or LOCK_SH)
// on the file at path, in the queue. It returns the file, flocked; closing
// it unlocks. It writes nothing into it. With alt, each time its turn
// comes and how is not to be had, alt(f) may take another flock on f
// instead (true: it did; lockFileHow returns with alt true).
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
				// RemoveLock took the file away while it waited: the lock
				// is on the one at path now.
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
		// Said when it starts to wait, and whenever another holds it or
		// fewer wait before it: once the queue stood still while it read
		// the holder (a new one leaves the queue first, and then says who
		// it is; one that has not said yet is no change).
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

// isAt tells whether the open f is the file at path still: not removed
// (RemoveLock) or replaced since it was opened. A lock taken on a file
// no longer at path locks nothing.
func isAt(f *os.File, path string) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	at, err := os.Stat(path)
	return err == nil && os.SameFile(fi, at)
}

// RemoveLock removes the lock file at path unless a process holds its
// flock: held is true then, and it stays (removed, the holder would keep
// a lock on a file no other run finds, and the next would take a second
// one). It is removed while flocked, and lockers check that their file is
// still at path once they have it (isAt): none ends up holding the
// removed one. No file: nothing to do.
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

// writeHolder writes who holds f (an exclusive lock) into it, for
// HolderText: the PID and SetLockOwner's text, and on a second line
// what it does (HolderAction), if anything. Only shown to a run that
// waits: failing to write it is no error.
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

// holderAction is what the holder of the lock file at path does, as
// writeHolder wrote it ("starting", say); "" if it does not say, or is
// gone.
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

// queueDir is the queue of the lock file at path: in the user's cache,
// not beside the lock (a project's lock is among its files there).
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

// takeTicket puts a ticket into the queue of the lock file at path: made
// under a dot name, flocked, and only then renamed into place, so that no
// other run takes a ticket that is not flocked yet for one of a run that
// died. The queue dir goes with its last ticket (drop): made anew if it
// went meanwhile.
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

// ahead is how many live tickets are older than t; it removes those of
// runs that died.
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

// queueWaiting tells whether a run waits in the queue of the lock file
// at path (a live ticket).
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

// drop takes t out of the queue, and the queue dir if it was the last
// (and their parent if it was the last queue).
func (t *ticket) drop() {
	os.Remove(filepath.Join(t.dir, t.name))
	t.f.Close()
	if os.Remove(t.dir) == nil { // only if empty
		os.Remove(filepath.Dir(t.dir))
	}
}
