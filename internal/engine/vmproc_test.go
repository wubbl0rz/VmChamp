package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestVMRuntimeDir(t *testing.T) {
	x := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", x)
	d, err := vmRuntimeDir("web")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("web"))
	if want := filepath.Join(x, "vmchamp", hex.EncodeToString(sum[:6])); d != want {
		t.Fatalf("dir %s, want %s", d, want)
	}
	if d2, _ := vmRuntimeDir("web"); d2 != d {
		t.Fatalf("not stable: %s %s", d, d2)
	}
	if d3, _ := vmRuntimeDir("db"); d3 == d {
		t.Fatal("same dir for two names")
	}
	for _, p := range []string{d, filepath.Dir(d)} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v %v", p, fi.Mode(), err)
		}
	}

	os.Chmod(filepath.Dir(d), 0o755)
	if _, err := vmRuntimeDir("web"); err == nil {
		t.Fatal("open base dir accepted")
	}

	tmp := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("TMPDIR", tmp)
	// Without $XDG_RUNTIME_DIR: logind's dir of the user, if there.
	run := t.TempDir()
	defer func(f func() string) { userRunDir = f }(userRunDir)
	userRunDir = func() string { return run }
	if d, err = vmRuntimeDir("web"); err != nil || filepath.Dir(d) != filepath.Join(run, "vmchamp") {
		t.Fatalf("user run dir: %s %v", d, err)
	}
	userRunDir = func() string { return filepath.Join(run, "none") }
	d, err = vmRuntimeDir("web")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(d) != filepath.Join(tmp, "vmchamp-"+strconv.Itoa(os.Getuid())) {
		t.Fatalf("fallback %s", d)
	}

	long := filepath.Join(t.TempDir(), strings.Repeat("x", 80))
	os.Mkdir(long, 0o700)
	t.Setenv("XDG_RUNTIME_DIR", long)
	if _, err := vmRuntimeDir("web"); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("long dir: %v", err)
	}
}

// LC-3: one forward-port registry for all the user's machines, whatever $XDG_RUNTIME_DIR
// or $TMPDIR: logind's dir of the user, else /tmp's; netd looks into both.
func TestPortsDir(t *testing.T) {
	run, tmp := t.TempDir(), t.TempDir()
	defer func(f func() string, s string) { userRunDir, portsTmp = f, s }(userRunDir, portsTmp)
	userRunDir, portsTmp = func() string { return run }, tmp
	inRun := filepath.Join(run, "vmchamp", "ports")
	inTmp := filepath.Join(tmp, "vmchamp-"+strconv.Itoa(os.Getuid()), "ports")
	for _, x := range []string{t.TempDir(), t.TempDir(), ""} {
		t.Setenv("XDG_RUNTIME_DIR", x)
		t.Setenv("TMPDIR", t.TempDir())
		d, err := PortsDir()
		if err != nil || d != inRun {
			t.Fatalf("XDG_RUNTIME_DIR=%q: %s %v, want %s", x, d, err, inRun)
		}
	}
	if st, err := os.Stat(inRun); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("%s: %v %v", inRun, st, err)
	}
	userRunDir = func() string { return filepath.Join(run, "none") }
	if d, err := PortsDir(); err != nil || d != inTmp {
		t.Fatalf("without logind's dir: %s %v, want %s", d, err, inTmp)
	}
	userRunDir = func() string { return run }
	if got := PortsDirs(); !slices.Equal(got, []string{inRun, inTmp}) {
		t.Errorf("PortsDirs %v", got)
	}
	// Somebody else's (here: open to others) is refused.
	os.Chmod(filepath.Dir(inRun), 0o755)
	if _, err := PortsDir(); err == nil {
		t.Error("an open dir accepted")
	}
}

// vmRuntimeDirRead makes nothing, names vmRuntimeDir's dir and checks one that is there.
func TestVMRuntimeDirRead(t *testing.T) {
	x := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", x)
	d, err := vmRuntimeDirRead("web")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(x, "vmchamp")); !os.IsNotExist(err) {
		t.Fatalf("made the base dir: %v", err)
	}
	if _, ok := vmAlive(d); ok {
		t.Fatal("alive without a dir")
	}
	made, err := vmRuntimeDir("web")
	if err != nil || made != d {
		t.Fatalf("dir %s, made %s %v", d, made, err)
	}
	if d2, err := vmRuntimeDirRead("web"); err != nil || d2 != d {
		t.Fatalf("there: %s %v", d2, err)
	}
	os.Chmod(d, 0o755)
	if _, err := vmRuntimeDirRead("web"); err == nil {
		t.Fatal("open dir accepted")
	}
}

// fakeHelper runs a copy of sleep named exe, its pid written to
// dir/pidfile.
func fakeHelper(t *testing.T, dir, exe, pidfile string) *exec.Cmd {
	t.Helper()
	if runtime.GOOS == "darwin" {
		// macOS kills a copy of its own sleep: a copy of this test blocks.
		return fakeSelf(t, dir, exe, pidfile, "60")
	}
	bin := filepath.Join(t.TempDir(), exe)
	src, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	writeExe(t, bin, b)
	cmd := exec.Command(bin, "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
	t.Cleanup(func() { cmd.Process.Kill() })
	// Start can come back before the child's execve is through: until then
	// its exe is the test binary, no helper to vmAlive (about 1 start in 60).
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if p, err := os.Readlink("/proc/" + strconv.Itoa(cmd.Process.Pid) + "/exe"); err == nil && p == bin {
			break
		}
	}
	if err := os.WriteFile(filepath.Join(dir, pidfile), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	return cmd
}

func TestVMAliveAndStop(t *testing.T) {
	dir := t.TempDir()
	if _, ok := vmAlive(dir); ok {
		t.Fatal("alive without a pidfile")
	}
	os.WriteFile(filepath.Join(dir, qemuPidFile), []byte(strconv.Itoa(os.Getpid())), 0o600)
	if _, ok := vmAlive(dir); ok {
		t.Fatal("alive on a foreign exe")
	}
	q := fakeHelper(t, dir, qemuBin, qemuPidFile)
	fs := fakeHelper(t, dir, "virtiofsd", "virtiofsd-vol0.pid")
	if pid, ok := vmAlive(dir); !ok || pid != q.Process.Pid {
		t.Fatalf("not alive: %d %v", pid, ok)
	}
	t0 := time.Now()
	if err := vmStop(context.Background(), dir, 100*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d > 3*time.Second {
		t.Errorf("stop took %v", d)
	}
	if _, ok := vmAlive(dir); ok {
		t.Fatal("alive after stop")
	}
	for _, c := range []*exec.Cmd{q, fs} {
		if exeIs(c.Process.Pid, []string{qemuBin, "virtiofsd"}) {
			t.Errorf("%d still runs", c.Process.Pid)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("runtime dir left: %v", err)
	}
}

func TestKillHelpersStale(t *testing.T) {
	dir := t.TempDir()
	fs := fakeHelper(t, dir, "virtiofsd", "virtiofsd-vol0.pid")
	nd := fakeHelper(t, dir, "virtiofsd", "netd.pid") // wrong exe for netd
	os.WriteFile(filepath.Join(dir, "virtiofsd-vol1.pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
	os.WriteFile(filepath.Join(dir, "other.pid"), []byte(strconv.Itoa(fs.Process.Pid)), 0o600)

	pids := killHelpers(dir, "qemu", "virtiofsd")
	if !slices.Equal(pids, []int{fs.Process.Pid}) {
		t.Fatalf("killed %v, want %d", pids, fs.Process.Pid)
	}
	for f, want := range map[string]bool{"virtiofsd-vol0.pid": false, "virtiofsd-vol1.pid": false, "netd.pid": true, "other.pid": true} {
		if _, err := os.Stat(filepath.Join(dir, f)); (err == nil) != want {
			t.Errorf("%s: exists=%v", f, err == nil)
		}
	}
	if pids := killHelpers(dir); len(pids) != 0 {
		t.Fatalf("killed %v", pids)
	}
	if !exeIs(nd.Process.Pid, []string{"virtiofsd"}) {
		t.Fatal("a helper of the wrong name was killed")
	}
}

// fakeSelfEnv makes this test binary, started by fakeSelf, only sleep.
const fakeSelfEnv = "VMCHAMP_TEST_FAKE_SELF"

func init() {
	if os.Getenv(fakeSelfEnv) == "1" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
}

// fakeSelf runs a stand-in for a vmchamp helper: an exe named name (not
// this vmchamp's file name), argv args, its pid in dir/pidfile.
func fakeSelf(t *testing.T, dir, name, pidfile string, args ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), name)
	writeExe(t, bin, b)
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), fakeSelfEnv+"=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
	t.Cleanup(func() { cmd.Process.Kill() })
	if err := os.WriteFile(filepath.Join(dir, pidfile), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	return cmd
}

// A helper is told right after cmd.Start, while its execve has not set
// up its argv yet: /proc/<pid>/cmdline still empty, or still the argv of
// this test (the child before its mm is replaced).
func TestSelfIsJustStarted(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip(err)
	}
	dir, wd := t.TempDir(), t.TempDir()
	// argv [sh internal vsockd <dir>/x]: a script internal that blocks in a builtin.
	if err := os.WriteFile(filepath.Join(wd, "internal"), []byte("read x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		cmd := exec.Command(sh, "internal", "vsockd", filepath.Join(dir, "x"))
		cmd.Dir = wd
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		ok := helperIs(cmd.Process.Pid, "vsockwatch", dir)
		in.Close()
		cmd.Wait()
		if !ok {
			t.Fatalf("start %d: not told", i)
		}
	}
}

func TestProcState(t *testing.T) {
	type state struct{ live, forked bool }
	for stat, want := range map[string]state{
		"7 (a b) c) R 1 7 7 0 -1 4194304 4 0":      {true, false},
		"7 (sleep) D 1 7 7 0 -1 4194560 4 0":       {true, false},
		"7 (engine.test) R 1 7 7 0 -1 4194368 2 0": {true, true}, // forked, before execve
		"7 (sleep) Z 1 7 7 0 -1 4194564 4 0":       {false, false},
		"2 (kthreadd) S 0 0 0 0 -1 2129984 0 0":    {false, false},
		"7 (sleep) R":                              {false, false},
		"garbage":                                  {false, false},
	} {
		if live, forked := procState(stat); (state{live, forked}) != want {
			t.Errorf("procState(%q) = %v, %v", stat, live, forked)
		}
	}
}

// vmchamp's own helpers are told by their argv, whatever the file name of
// the vmchamp that started them: stop ends them all the same, and leaves
// those of another machine or subcommand alone.
func TestKillSelfHelpersOtherExe(t *testing.T) {
	dir := t.TempDir()
	w := fakeSelf(t, dir, "vmchamp-old", vsockWatchPid, "internal", "vsockd", "--run", dir, "--bin", "/x/vhost-device-vsock")
	n := fakeSelf(t, dir, "my-vmchamp", vmNetdPid, "internal", "netd", "--socket", filepath.Join(dir, vmNetSock))
	o := fakeSelf(t, dir, "vmchamp", "netd-x.pid", "internal", "netd", "--socket", filepath.Join(t.TempDir(), vmNetSock))
	s := fakeSelf(t, dir, "vmchamp", "vsockwatch-x.pid", "internal", "netd", "--run", dir)
	if !helperIs(w.Process.Pid, "vsockwatch", dir) || !helperIs(n.Process.Pid, "netd", dir) {
		t.Fatal("own helpers not recognized")
	}
	if helperIs(o.Process.Pid, "netd", dir) || helperIs(s.Process.Pid, "vsockwatch", dir) {
		t.Fatal("a helper of another machine or subcommand recognized")
	}
	if helperIs(os.Getpid(), "netd", dir) {
		t.Fatal("this test recognized as netd")
	}
	pids := killHelpers(dir)
	slices.Sort(pids)
	want := []int{w.Process.Pid, n.Process.Pid}
	slices.Sort(want)
	if !slices.Equal(pids, want) {
		t.Fatalf("killed %v, want %v", pids, want)
	}
	for _, c := range []*exec.Cmd{o, s} {
		if err := c.Process.Signal(syscall.Signal(0)); err != nil {
			t.Errorf("%d was killed: %v", c.Process.Pid, err)
		}
	}
}
