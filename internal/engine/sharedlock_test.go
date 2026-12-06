package engine

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// thing is what a shared lock guards in these tests: a builder that runs
// or not, with counts of its starts and stops.
type thing struct {
	running        atomic.Bool
	starts, stops  atomic.Int32
	users, maxUses atomic.Int32
}

func (th *thing) opts(dir string) sharedOpts {
	return sharedOpts{
		usable: th.running.Load,
		prepare: func(ctx context.Context) error {
			time.Sleep(50 * time.Millisecond) // a boot
			th.starts.Add(1)
			th.running.Store(true)
			return nil
		},
		action: "starting it",
		users:  filepath.Join(dir, "users"), owner: "test",
	}
}

func (th *thing) idle() {
	if th.running.Swap(false) {
		th.stops.Add(1)
	}
}

func (th *thing) use() {
	n := th.users.Add(1)
	for {
		m := th.maxUses.Load()
		if n <= m || th.maxUses.CompareAndSwap(m, n) {
			break
		}
	}
}

func lockTestDir(t *testing.T) (dir, path string) {
	dir = t.TempDir()
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	return dir, filepath.Join(dir, "thing.lock")
}

// Many runs at once: one starts it, all use it at the same time (each
// waits for all the others before it lets go: with an exclusive lock this
// would never end), the last one stops it.
func TestSharedLockConcurrent(t *testing.T) {
	dir, path := lockTestDir(t)
	var th thing
	const n = 8
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var all sync.WaitGroup
	all.Add(n)
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h, err := lockShared(ctx, path, th.opts(dir))
			if err != nil {
				errs <- err
				all.Done()
				return
			}
			if !th.running.Load() {
				errs <- fmt.Errorf("held, not running")
			}
			th.use()
			all.Done()
			all.Wait()
			if got := len(sharedUsers(filepath.Join(dir, "users"))); got == 0 {
				errs <- fmt.Errorf("no users listed while %d use it", th.users.Load())
			}
			th.users.Add(-1)
			releaseShared(h, th.idle)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if th.starts.Load() != 1 || th.stops.Load() != 1 || th.running.Load() || th.maxUses.Load() != n {
		t.Errorf("starts %d, stops %d, running %v, at most %d at once", th.starts.Load(), th.stops.Load(), th.running.Load(), th.maxUses.Load())
	}
	if us := sharedUsers(filepath.Join(dir, "users")); len(us) != 0 {
		t.Errorf("users left: %v", us)
	}
	if b, _ := os.ReadFile(path); len(b) != 0 {
		t.Errorf("lock file says %q", b)
	}
}

// Runs one after another: each starts and stops it; a run that leaves
// while another still uses it does not stop it.
func TestSharedLockLastStops(t *testing.T) {
	dir, path := lockTestDir(t)
	var th thing
	ctx := context.Background()
	a, err := lockShared(ctx, path, th.opts(dir))
	if err != nil {
		t.Fatal(err)
	}
	b, err := lockShared(ctx, path, th.opts(dir))
	if err != nil {
		t.Fatal(err)
	}
	if releaseShared(a, th.idle) || !th.running.Load() {
		t.Fatal("stopped while b uses it")
	}
	if !releaseShared(b, th.idle) || th.running.Load() {
		t.Fatal("b, the last, did not stop it")
	}
	c, err := lockShared(ctx, path, th.opts(dir))
	if err != nil {
		t.Fatal(err)
	}
	releaseShared(c, th.idle)
	if th.starts.Load() != 2 || th.stops.Load() != 2 {
		t.Errorf("starts %d, stops %d", th.starts.Load(), th.stops.Load())
	}
}

// An exclusive holder (rm --all, a prune) waits for the users, and users
// wait for it, saying who holds it and what it does.
func TestSharedLockExclusive(t *testing.T) {
	dir, path := lockTestDir(t)
	var th thing
	ctx := context.Background()
	h, err := lockShared(ctx, path, th.opts(dir))
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan func())
	go func() {
		u, err := LockFile(ctx, path, nil)
		if err != nil {
			t.Error(err)
		}
		got <- u
	}()
	select {
	case <-got:
		t.Fatal("exclusive while a run uses it")
	case <-time.After(300 * time.Millisecond):
	}
	releaseShared(h, th.idle) // the waiter is in the queue: not stopped by this one
	if !th.running.Load() {
		t.Error("stopped though a run waited for the lock")
	}
	unlock := <-got

	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	writeHolder(f, "removing it")
	f.Close()
	var said atomic.Value
	o := th.opts(dir)
	o.waiting = func(int) { said.Store(HolderText(path) + " " + holderAction(path)) }
	held := make(chan *sharedHold)
	go func() {
		h, err := lockShared(ctx, path, o)
		if err != nil {
			t.Error(err)
		}
		held <- h
	}()
	select {
	case <-held:
		t.Fatal("shared while another holds it exclusive")
	case <-time.After(300 * time.Millisecond):
	}
	if s, _ := said.Load().(string); !strings.Contains(s, fmt.Sprintf("pid %d", os.Getpid())) || !strings.HasSuffix(s, " removing it") {
		t.Errorf("waiting said %q", s)
	}
	unlock()
	releaseShared(<-held, th.idle)
}

// A thing that went bad while used (its qemu died): a new run waits for
// the users to leave, then starts it again.
func TestSharedLockBroken(t *testing.T) {
	dir, path := lockTestDir(t)
	var th thing
	ctx := context.Background()
	a, err := lockShared(ctx, path, th.opts(dir))
	if err != nil {
		t.Fatal(err)
	}
	th.running.Store(false)
	held := make(chan *sharedHold)
	go func() {
		h, err := lockShared(ctx, path, th.opts(dir))
		if err != nil {
			t.Error(err)
		}
		held <- h
	}()
	select {
	case <-held:
		t.Fatal("started again under a user")
	case <-time.After(300 * time.Millisecond):
	}
	releaseShared(a, th.idle)
	b := <-held
	if !th.running.Load() || th.starts.Load() != 2 {
		t.Errorf("running %v, starts %d", th.running.Load(), th.starts.Load())
	}
	releaseShared(b, th.idle)
}

// A failed start leaves the lock free and nothing held.
func TestSharedLockPrepareFails(t *testing.T) {
	dir, path := lockTestDir(t)
	var th thing
	o := th.opts(dir)
	o.prepare = func(context.Context) error { return fmt.Errorf("no kvm") }
	if _, err := lockShared(context.Background(), path, o); err == nil || err.Error() != "no kvm" {
		t.Fatalf("err %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	u, err := LockFile(ctx, path, nil)
	if err != nil {
		t.Fatalf("lock not free after a failed start: %v", err)
	}
	u()
	ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := lockShared(ctx, path, th.opts(dir)); err != nil {
		t.Fatal(err)
	}
}

// TestSharedLockHelper is a run that uses the thing until it is killed:
// for TestSharedLockKilled.
func TestSharedLockHelper(t *testing.T) {
	path := os.Getenv("SHLOCK_HELPER")
	if path == "" {
		t.Skip("a helper of TestSharedLockKilled")
	}
	o := sharedOpts{usable: func() bool { return true }, users: filepath.Join(filepath.Dir(path), "users"), owner: "helper"}
	if _, err := lockShared(context.Background(), path, o); err != nil {
		t.Fatal(err)
	}
	fmt.Println("HELD")
	time.Sleep(time.Minute)
}

// A run killed (SIGKILL) while it uses the thing: its flock went with it,
// its use's file is ignored and removed, a new run can start and stop.
func TestSharedLockKilled(t *testing.T) {
	dir, path := lockTestDir(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestSharedLockHelper$", "-test.v")
	cmd.Env = append(os.Environ(), "SHLOCK_HELPER="+path)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	sc := bufio.NewScanner(out)
	for sc.Scan() && sc.Text() != "HELD" {
	}
	users := filepath.Join(dir, "users")
	if us := sharedUsers(users); len(us) != 1 || us[0].PID != cmd.Process.Pid || us[0].Owner != "helper" {
		t.Fatalf("users %v", us)
	}
	if s := qbuilderBusyIn(path, users); !strings.Contains(s, fmt.Sprintf("(helper, pid %d) is building", cmd.Process.Pid)) {
		t.Errorf("busy: %q", s)
	}
	cmd.Process.Kill()
	cmd.Wait()
	// A leftover of another process that has the PID now.
	os.WriteFile(filepath.Join(users, fmt.Sprintf("%d-1-1", os.Getpid())), []byte("old\n"), 0o600)
	if us := sharedUsers(users); len(us) != 0 {
		t.Errorf("users of runs gone: %v", us)
	}
	if entries, _ := os.ReadDir(users); len(entries) != 0 {
		t.Errorf("files of runs gone left: %v", entries)
	}
	var th thing
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h, err := lockShared(ctx, path, th.opts(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !releaseShared(h, th.idle) || th.starts.Load() != 1 || th.stops.Load() != 1 {
		t.Errorf("starts %d, stops %d", th.starts.Load(), th.stops.Load())
	}
}

func TestParseProcStart(t *testing.T) {
	line := "4711 (a b) c) S 1 4711 4711 0 -1 4194560 100 0 0 0 5 6 0 0 20 0 1 0 987654 1000 10 18446744073709551615"
	if n, ok := parseProcStart(line); !ok || n != 987654 {
		t.Errorf("%d %v", n, ok)
	}
	if _, ok := parseProcStart("4711 (x) S 1"); ok {
		t.Error("short line parsed")
	}
	if n, ok := procStart(os.Getpid()); !ok || n == 0 {
		t.Errorf("own start time %d %v", n, ok)
	}
}
