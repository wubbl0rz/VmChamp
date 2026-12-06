package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// tryLock takes e's lock unless that waits longer than d.
func tryLock(t *testing.T, e Engine, d time.Duration) (unlock func(), log string, err error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	var b bytes.Buffer
	unlock, err = Lock(ctx, &b, e)
	return unlock, b.String(), err
}

// Runs on different engines do not wait for each other; on the same one
// they do, and say so. LockAll waits for all of them.
func TestEngineLocks(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	SetLockOwner("start \x1bt1\n")
	defer SetLockOwner("")
	// Docker and Podman are engines of their own.
	dockerLock, podmanLock := HostEngine("docker:76130a4b"), HostEngine("podman:h:/var/tmp/p")
	if dockerLock == podmanLock || dockerLock != HostEngine("docker:76130a4b") || dockerLock.desc() != "the host's engine" {
		t.Fatalf("host locks %q %q", dockerLock, podmanLock)
	}
	host, _, err := tryLock(t, dockerLock, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []Engine{podmanLock, EngineQBuilder} {
		start := time.Now()
		u, _, err := tryLock(t, e, time.Second)
		if err != nil || time.Since(start) > 500*time.Millisecond {
			t.Fatalf("%s waited for the host's engine: %v, %s", e, err, time.Since(start))
		}
		u()
	}
	_, log, err := tryLock(t, dockerLock, 700*time.Millisecond)
	who := fmt.Sprintf("another vmchamp (start t1, pid %d) is using the host's engine, waiting", os.Getpid())
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(log, who) {
		t.Fatalf("second host lock: %v, %q, want %q", err, log, who)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	_, err = LockAll(ctx, &bytes.Buffer{})
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("LockAll beside a host lock: %v", err)
	}
	// The ones LockAll took before it gave up are free again.
	u, _, err := tryLock(t, EngineQBuilder, 200*time.Millisecond)
	if err != nil {
		t.Fatalf("qbuilder after LockAll gave up: %v", err)
	}
	u()
	host()
	all, err := LockAll(context.Background(), &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	engines := []Engine{dockerLock, podmanLock, EngineQBuilder}
	for _, e := range engines {
		if _, _, err := tryLock(t, e, 600*time.Millisecond); err == nil {
			t.Errorf("%s free under LockAll", e)
		}
	}
	all()
	for _, e := range engines {
		u, _, err := tryLock(t, e, 200*time.Millisecond)
		if err != nil {
			t.Errorf("%s after LockAll's unlock: %v", e, err)
			continue
		}
		u()
	}
}

// A lock file says who holds it while held, and nothing once let go.
func TestHolderText(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "x.lock")
	SetLockOwner("")
	unlock, err := LockFile(context.Background(), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := HolderText(path), fmt.Sprintf(" (pid %d)", os.Getpid()); got != want {
		t.Errorf("held: %q, want %q", got, want)
	}
	unlock()
	if got := HolderText(path); got != "" {
		t.Errorf("let go: %q", got)
	}
	// A holder that is gone (killed while it held the lock) is none.
	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"", "x", "0 start", "-1", "abc start", strconv.Itoa(dead.Process.Pid) + " start x"} {
		os.WriteFile(path, []byte(s+"\n"), 0o644)
		if got := HolderText(path); got != "" {
			t.Errorf("%q: %q", s, got)
		}
	}
}

// Runs that wait take the lock in the order they came, not whoever polls
// first; and what a waiting run says names the current holder, anew when
// it changes, and how many wait before it.
func TestLockFileFIFO(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	defer SetLockOwner("")
	path := filepath.Join(t.TempDir(), "x.lock")
	SetLockOwner("start a")
	a, err := LockFile(context.Background(), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	const n = 4
	var (
		mu    sync.Mutex
		order []int
		said  = make([][]string, n)
		wg    sync.WaitGroup
	)
	// The owner is the process's: all waiters here say "start w".
	SetLockOwner("start w")
	for i := range n {
		wg.Go(func() {
			u, err := LockFile(context.Background(), path, func(ahead int) {
				mu.Lock()
				said[i] = append(said[i], HolderText(path)+AheadText(ahead))
				mu.Unlock()
			})
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			order = append(order, i)
			mu.Unlock()
			time.Sleep(300 * time.Millisecond) // longer than a poll: each waiter sees each holder
			u()
		})
		// Queued before the next one starts.
		for deadline := time.Now().Add(2 * time.Second); ; {
			mu.Lock()
			queued := len(said[i]) > 0
			mu.Unlock()
			if queued || time.Now().After(deadline) {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	a()
	wg.Wait()
	if fmt.Sprint(order) != "[0 1 2 3]" {
		t.Errorf("took it in the order %v", order)
	}
	// Each says the holder anew as it changes: the first "start a" with
	// all before it, then each next one.
	pid := os.Getpid()
	for i, got := range said {
		var want []string
		for k := range i + 1 {
			holder := "start w"
			if k == 0 {
				holder = "start a"
			}
			want = append(want, fmt.Sprintf(" (%s, pid %d)%s", holder, pid, AheadText(i-k)))
		}
		if !slices.Equal(got, want) {
			t.Errorf("waiter %d said %q, want %q", i, got, want)
		}
	}
	// The queue is gone with its last ticket.
	q, _ := queueDir(path)
	if _, err := os.Stat(q); !os.IsNotExist(err) {
		t.Errorf("queue dir left: %v", err)
	}
}

// The ticket of a run that died (no flock on it) is no one's turn: it goes.
func TestLockFileDeadTicket(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "x.lock")
	q, err := queueDir(path)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(q, 0o755)
	dead := filepath.Join(q, fmt.Sprintf("%020d-1-1", 1))
	os.WriteFile(dead, nil, 0o644)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	u, err := LockFile(ctx, path, nil)
	if err != nil {
		t.Fatalf("behind a dead ticket: %v", err)
	}
	u()
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Errorf("dead ticket left: %v", err)
	}
	// Given up (ctx), a run leaves no ticket.
	hold, err := LockFile(context.Background(), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel2()
	if _, err := LockFile(ctx2, path, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("beside the holder: %v", err)
	}
	hold()
	if _, err := os.Stat(q); !os.IsNotExist(err) {
		t.Errorf("queue dir left after a run gave up: %v", err)
	}
}

// Runs on different engines record their bases at once: none is lost.
func TestSetBaseConcurrent(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() {
			errs[i] = SetBase(fmt.Sprint("docker:e", i%2), fmt.Sprintf("vmchamp-base:%d", i), Base{ID: fmt.Sprint(i), Owner: fmt.Sprint("u", i)}, true)
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	bases, err := Bases()
	n := 0
	for _, refs := range bases {
		n += len(refs)
	}
	if err != nil || len(bases) != 2 || n != len(errs) {
		t.Errorf("%d bases of %d engines recorded, want %d of 2: %v", n, len(bases), len(errs), err)
	}
}
