package engine

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// What sysctl and kqueue say of a child: its argv, file and start, and its
// end, once it is a zombie.
func TestProcDarwin(t *testing.T) {
	c := exec.Command("/bin/sleep", "30")
	c.Env = []string{"SECRET=x"}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Wait()
	defer c.Process.Kill()
	pid := c.Process.Pid
	if b, err := procCmdline(pid); err != nil || string(b) != "/bin/sleep\x0030\x00" {
		t.Errorf("argv %q, %v", b, err)
	}
	if p, err := procExe(pid); err != nil || p != "/bin/sleep" {
		t.Errorf("exe %q, %v", p, err)
	}
	if !procMine(pid) || procMine(1) {
		t.Errorf("mine: child %v, launchd %v", procMine(pid), procMine(1))
	}
	a, ok := procStart(pid)
	if b, ok2 := procStart(os.Getpid()); !ok || !ok2 || a < b {
		t.Errorf("started %d %v, this process %d %v", a, ok, b, ok2)
	}
	fd, err := unix.Kqueue()
	if err != nil {
		t.Fatal(err)
	}
	ev := unix.Kevent_t{Ident: uint64(pid), Filter: unix.EVFILT_PROC, Flags: unix.EV_ADD, Fflags: unix.NOTE_EXIT}
	if _, err := unix.Kevent(fd, []unix.Kevent_t{ev}, nil, nil); err != nil {
		t.Fatal(err)
	}
	p := &vmProc{pid, fd}
	defer p.close()
	if p.wait(50 * time.Millisecond) {
		t.Fatal("ended already")
	}
	p.kill(5 * time.Second)
	if !p.wait(0) || !p.wait(0) {
		t.Error("not ended after kill")
	}
	if b, err := procCmdline(pid); err != nil || len(b) != 0 {
		t.Errorf("a zombie's argv %q, %v", b, err)
	}
	if _, ok := procStart(1 << 30); ok {
		t.Error("a pid that is not there has a start")
	}
}

func TestParseProcArgs(t *testing.T) {
	ok := []byte("\x02\x00\x00\x00/bin/x\x00\x00\x00a\x00\x00ENV=1\x00")
	if exe, argv, err := parseProcArgs(ok); err != nil || exe != "/bin/x" || string(argv) != "a\x00\x00" {
		t.Errorf("%q %q %v", exe, argv, err)
	}
	for _, s := range []string{"", "\x01", "\x01\x00\x00\x00", "\x01\x00\x00\x00/bin/x\x00", "\x02\x00\x00\x00/bin/x\x00a\x00b", "\xff\xff\xff\x7f/bin/x\x00a\x00"} {
		if _, _, err := parseProcArgs([]byte(s)); err == nil {
			t.Errorf("%q: no error", s)
		}
	}
}

// copyDisk clones: the copy has the content, dst's mode, and is its own.
func TestCloneFile(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	os.WriteFile(src, bytes.Repeat([]byte("x"), 1<<20), 0o644)
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if err := cloneFile(out, in); err != nil {
		t.Skipf("no clonefile on %s: %v", dir, err)
	}
	if fi, err := os.Stat(dst); err != nil || fi.Size() != 1<<20 || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", fi, err)
	}
	if err := copyDisk(src, filepath.Join(dir, "two")); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(src, []byte("y"), 0o644)
	if b, _ := os.ReadFile(filepath.Join(dir, "two")); len(b) != 1<<20 || b[0] != 'x' {
		t.Errorf("%d bytes, the source's change shows", len(b))
	}
	if es, _ := os.ReadDir(dir); len(es) != 3 {
		t.Errorf("left behind: %v", es)
	}
}
