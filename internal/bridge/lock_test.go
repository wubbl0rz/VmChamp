package bridge

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestReady(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge.lock")
	if err := WaitReady(path, 5*time.Second, nil); !errors.Is(err, ErrGone) {
		t.Fatalf("WaitReady without a bridge: %v", err)
	}
	release, ok, err := Lock(path)
	if err != nil || !ok {
		t.Fatalf("Lock: %v, %v", ok, err)
	}
	if Ready(path) {
		t.Fatal("ready before SetReady")
	}
	if err := SetReady(path, true); err != nil {
		t.Fatal(err)
	}
	if !Ready(path) {
		t.Fatal("not ready after SetReady")
	}
	if h, err := ReadHolder(path); err != nil || h.PID != os.Getpid() || time.Since(h.Since) > time.Minute {
		t.Fatalf("holder %+v, %v", h, err)
	}
	if err := WaitReady(path, time.Second, nil); err != nil {
		t.Fatal(err)
	}
	since, _ := ReadHolder(path)
	if err := SetReady(path, false); err != nil {
		t.Fatal(err)
	}
	if h, err := ReadHolder(path); err != nil || h.Ready || h.PID != os.Getpid() || !h.Since.Equal(since.Since) {
		t.Fatalf("holder after SetReady(false) %+v, %v", h, err)
	}
	// Held, not ready: WaitReady waits for it to the end.
	if err := WaitReady(path, 100*time.Millisecond, nil); err == nil || !strings.Contains(err.Error(), "not ready after") {
		t.Fatalf("WaitReady for a bridge not ready: %v", err)
	}
	SetReady(path, true)
	release()
	if Ready(path) {
		t.Fatal("ready without the lock held")
	}
	// The bridge started ended, nobody holds the lock: no waiting.
	exited := make(chan struct{})
	close(exited)
	start := time.Now()
	if err := WaitReady(path, 10*time.Second, exited); err == nil || !strings.Contains(err.Error(), "ended before") {
		t.Fatalf("WaitReady after the bridge ended: %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("WaitReady waited for a bridge that ended")
	}
}

func TestLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "bridge.lock")
	if Running(path) {
		t.Fatal("running without a lock file")
	}
	if err := Stop(path); err != nil {
		t.Fatalf("Stop without a bridge: %v", err)
	}
	release, ok, err := Lock(path)
	if err != nil || !ok {
		t.Fatalf("Lock: %v, %v", ok, err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("lock file %v, %v", fi.Mode(), err)
	}
	if h, err := ReadHolder(path); err != nil || h.PID != os.Getpid() || time.Since(h.Since) > time.Minute {
		t.Fatalf("holder %+v, %v", h, err)
	}
	if !Running(path) {
		t.Fatal("not running with the lock held")
	}
	if _, ok, err := Lock(path); ok || err != nil {
		t.Fatalf("second Lock: %v, %v", ok, err)
	}
	if err := Stop(path); err == nil {
		t.Fatal("Stop signaled its own process")
	}
	release()
	release()
	if Running(path) {
		t.Fatal("running after release")
	}
	if b, _ := os.ReadFile(path); len(b) != 0 {
		t.Fatalf("PID %q left after release", b)
	}
	if err := Stop(path); err != nil {
		t.Fatal(err)
	}
}

// A PID in a file nobody holds the lock on is stale: Stop leaves it alone.
func TestStopStalePID(t *testing.T) {
	sleep := exec.Command("sleep", "30")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { sleep.Process.Kill(); sleep.Wait() }()
	path := filepath.Join(t.TempDir(), "bridge.lock")
	os.WriteFile(path, []byte(strconv.Itoa(sleep.Process.Pid)+"\n"), 0o600)
	if Running(path) {
		t.Fatal("running with nobody holding the lock")
	}
	if err := Stop(path); err != nil {
		t.Fatal(err)
	}
	if err := sleep.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("Stop killed the process of a stale PID: %v", err)
	}
}

func TestStop(t *testing.T) {
	exe, _ := helper(t)
	path := filepath.Join(t.TempDir(), "bridge.lock")
	holder := exec.Command(exe, "lock", path)
	stdout, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	defer holder.Process.Kill()
	line, _ := bufio.NewReader(stdout).ReadString('\n')
	if strings.TrimSpace(line) != "locked" {
		t.Fatalf("helper: %q", line)
	}
	if !Running(path) {
		t.Fatal("not running")
	}
	if _, ok, _ := Lock(path); ok {
		t.Fatal("Lock taken while another process holds it")
	}
	if err := Stop(path); err != nil {
		t.Fatal(err)
	}
	if Running(path) {
		t.Fatal("still running after Stop")
	}
	err = holder.Wait()
	if ee, ok := err.(*exec.ExitError); !ok || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Fatalf("helper ended with %v, want SIGTERM", err)
	}
}

func TestHolder(t *testing.T) {
	since := time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC)
	for _, h := range []Holder{{PID: 42}, {PID: 42, Ready: true}, {PID: 42, Since: since}, {PID: 42, Ready: true, Since: since}} {
		got, err := parseHolder(h.lines())
		if err != nil || got.PID != h.PID || got.Ready != h.Ready || !got.Since.Equal(h.Since) {
			t.Errorf("%+v → %q → %+v, %v", h, h.lines(), got, err)
		}
	}
	if h, err := parseHolder(""); err != nil || h.PID != 0 {
		t.Errorf("empty: %+v, %v", h, err)
	}
	for _, bad := range []string{"x\n", "1\n", "-5 ready\n"} {
		if _, err := parseHolder(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	if s := (Holder{PID: 7, Since: since}).String(); s != "pid 7, since 2026-12-02T16:00:00Z" {
		t.Errorf("String %q", s)
	}
}

// startHolder starts a helper process that takes the lock at path (mode
// "lock", or "lockhang": it ignores SIGTERM) and waits until it has.
func startHolder(t *testing.T, mode, path string) *exec.Cmd {
	t.Helper()
	exe, _ := helper(t)
	holder := exec.Command(exe, mode, path)
	holder.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdout, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { holder.Process.Kill(); holder.Wait() })
	line, _ := bufio.NewReader(stdout).ReadString('\n')
	if strings.TrimSpace(line) != "locked" {
		t.Fatalf("helper: %q", line)
	}
	return holder
}

// A bridge that was stopped (SIGSTOP) gets SIGCONT with its SIGTERM: it
// ends as one that runs does.
func TestStopStopped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge.lock")
	holder := startHolder(t, "lock", path)
	if err := holder.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := Stop(path); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > stopWait {
		t.Fatalf("Stop took %s", d)
	}
	err := holder.Wait()
	if ee, ok := err.(*exec.ExitError); !ok || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Fatalf("helper ended with %v, want SIGTERM", err)
	}
}

// A bridge that does not end on SIGTERM is killed after stopWait, with
// its process group.
func TestStopHung(t *testing.T) {
	defer func(s, k time.Duration) { stopWait, killWait = s, k }(stopWait, killWait)
	stopWait, killWait = 300*time.Millisecond, 2*time.Second
	path := filepath.Join(t.TempDir(), "bridge.lock")
	holder := startHolder(t, "lockhang", path)
	if err := Stop(path); err != nil {
		t.Fatal(err)
	}
	if Running(path) {
		t.Fatal("still running after Stop")
	}
	err := holder.Wait()
	if ee, ok := err.(*exec.ExitError); !ok || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("helper ended with %v, want SIGKILL", err)
	}
}

// The PID in the file of a held lock that is not the holder's (a process
// that does not have the file open) is not signaled.
func TestStopNotHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge.lock")
	startHolder(t, "lock", path)
	sleep := exec.Command("sleep", "30")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { sleep.Process.Kill(); sleep.Wait() }()
	if err := os.WriteFile(path, []byte(strconv.Itoa(sleep.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Stop(path); err == nil || !strings.Contains(err.Error(), "holds no lock") {
		t.Fatalf("Stop: %v", err)
	}
	if err := sleep.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("Stop signaled a process that is not the bridge: %v", err)
	}
	if !Running(path) {
		t.Fatal("the holder ended")
	}
}

// WaitReady without a bridge it started ends as soon as the one holding
// the lock is gone.
func TestWaitReadyHolderEnds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge.lock")
	holder := startHolder(t, "lock", path)
	go func() {
		time.Sleep(200 * time.Millisecond)
		holder.Process.Kill()
	}()
	start := time.Now()
	if err := WaitReady(path, 10*time.Second, nil); !errors.Is(err, ErrGone) {
		t.Fatalf("WaitReady: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("WaitReady took %s", d)
	}
}

// A bridge that is stopped is not ready, whatever its lock file says.
func TestReadyStopped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge.lock")
	holder := startHolder(t, "lock", path)
	h, err := ReadHolder(path)
	if err != nil {
		t.Fatal(err)
	}
	h.Ready = true
	if err := os.WriteFile(path, []byte(h.lines()), 0o600); err != nil {
		t.Fatal(err)
	}
	if !Ready(path) {
		t.Fatal("not ready")
	}
	holder.Process.Signal(syscall.SIGSTOP)
	defer holder.Process.Signal(syscall.SIGCONT)
	for end := time.Now().Add(5 * time.Second); !procStopped(holder.Process.Pid) && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if Ready(path) {
		t.Fatal("a stopped bridge is ready")
	}
	if procStopped(os.Getpid()) {
		t.Fatal("this process is stopped")
	}
}

// Holding: no file, a PID left by a bridge gone (not its file open), a
// bridge just starting (no PID yet) are none; the holder with the file
// open is it. It leaves the lock be: a Lock right after takes it.
func TestHolding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge.lock")
	if _, ok, err := Holding(path); ok || err != nil {
		t.Errorf("no file: %v, %v", ok, err)
	}
	os.WriteFile(path, []byte("2\n"), 0o600)
	if _, ok, err := Holding(path); ok || err != nil {
		t.Errorf("a PID gone: %v, %v", ok, err)
	}
	os.WriteFile(path, nil, 0o600)
	if _, ok, err := Holding(path); ok || err != nil {
		t.Errorf("no PID yet: %v, %v", ok, err)
	}
	os.WriteFile(path, []byte("x\n"), 0o600)
	if _, _, err := Holding(path); err == nil {
		t.Error("a bad PID is no error")
	}
	release, ok, err := Lock(path)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	h, ok, err := Holding(path)
	if !ok || err != nil || h.PID != os.Getpid() || h.Since.IsZero() {
		t.Errorf("held: %+v, %v, %v", h, ok, err)
	}
	release()
	if _, ok, _ := Holding(path); ok {
		t.Error("held after the release")
	}
	release, ok, err = Lock(path)
	if !ok || err != nil {
		t.Fatalf("Lock after Holding: %v, %v", ok, err)
	}
	release()
}
