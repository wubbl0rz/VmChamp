package hostproc

import (
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestParseStat(t *testing.T) {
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
		if live, forked := ParseStat(stat); (state{live, forked}) != want {
			t.Errorf("ParseStat(%q) = %v, %v", stat, live, forked)
		}
	}
}

func TestParseStart(t *testing.T) {
	line := "4711 (a b) c) S 1 4711 4711 0 -1 4194560 100 0 0 0 5 6 0 0 20 0 1 0 987654 1000 10 18446744073709551615"
	if n, ok := ParseStart(line); !ok || n != 987654 {
		t.Errorf("%d %v", n, ok)
	}
	if _, ok := ParseStart("4711 (x) S 1"); ok {
		t.Error("short line parsed")
	}
}

func TestParseStopped(t *testing.T) {
	for s, want := range map[string]bool{
		"7 (a) T) S 1": false, "7 (a) T 1": true, "7 (x) t 1": true, "7 (x) R 1": false, "7 (x)": false, "": false,
	} {
		if ParseStopped(s) != want {
			t.Errorf("ParseStopped(%q) != %v", s, want)
		}
	}
}

func TestParseProcArgs(t *testing.T) {
	b := []byte{3, 0, 0, 0}
	b = append(b, "/usr/local/bin/vmchamp\x00\x00\x00\x00vmchamp\x00internal\x00netd\x00HOME=/Users/x\x00PATH=/bin\x00"...)
	exe, cmd, err := ParseProcArgs(b)
	if err != nil || exe != "/usr/local/bin/vmchamp" || string(cmd) != "vmchamp\x00internal\x00netd\x00" {
		t.Errorf("%q %q %v", exe, cmd, err)
	}
	if !slices.Equal(Args(cmd), []string{"vmchamp", "internal", "netd"}) {
		t.Errorf("Args %q", Args(cmd))
	}
	// argc larger than what is there: no environment, no out of range.
	if _, cmd, err := ParseProcArgs(append([]byte{9, 0, 0, 0}, "/x\x00a\x00b"...)); err != nil || string(cmd) != "a\x00b\x00" {
		t.Errorf("%q %v", cmd, err)
	}
	for _, bad := range [][]byte{nil, {1, 0}, {1, 0, 0, 0, 'x'}} {
		if _, _, err := ParseProcArgs(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

// The OS part, on whichever OS runs the test: a child's identity, start
// time, stop state and its exit seen by Wait.
func TestOwnChild(t *testing.T) {
	c := exec.Command("sleep", "30")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Process.Kill()
	pid := c.Process.Pid
	p, err := Open(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if uid, ok := UID(pid); !ok || uid != os.Getuid() {
		t.Errorf("uid %d %v", uid, ok)
	}
	b, err := Cmdline(pid)
	if err != nil || !slices.Equal(Args(b), []string{"sleep", "30"}) {
		t.Errorf("cmdline %q %v", b, err)
	}
	if exe, err := Exe(pid); err != nil || exe == "" {
		t.Errorf("exe %q %v", exe, err)
	}
	st, ok := StartTime(pid)
	if !ok || st == 0 {
		t.Errorf("start %d %v", st, ok)
	}
	if st2, _ := StartTime(pid); st2 != st {
		t.Errorf("start time moved: %d %d", st, st2)
	}
	if Stopped(pid) {
		t.Error("stopped before SIGSTOP")
	}
	p.Signal(unix.SIGSTOP)
	for end := time.Now().Add(5 * time.Second); !Stopped(pid) && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if !Stopped(pid) {
		t.Error("not stopped after SIGSTOP")
	}
	if p.Wait(50 * time.Millisecond) {
		t.Error("ended without a signal")
	}
	p.Signal(unix.SIGKILL)
	if !p.Wait(5 * time.Second) {
		t.Error("end not seen")
	}
	// Seen again (a pidfd stays readable; kqueue's one-shot event is gone).
	if !p.Wait(0) {
		t.Error("end not seen a second time")
	}
	c.Wait()
	if _, ok := UID(pid); ok {
		t.Error("reaped child still there")
	}
	if _, err := Open(pid); err == nil {
		t.Log("opened a reaped pid (reused?)")
	}
}

// HasOpen sees a file a child holds open, and not one it does not.
func TestHasOpen(t *testing.T) {
	dir := t.TempDir()
	held, other := dir+"/held", dir+"/other"
	os.WriteFile(held, nil, 0o600)
	os.WriteFile(other, nil, 0o600)
	f, err := os.Open(held)
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command("sleep", "30")
	c.ExtraFiles = []*os.File{f}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	defer func() { c.Process.Kill(); c.Wait() }()
	if !HasOpen(c.Process.Pid, held) {
		t.Error("held file not seen")
	}
	if HasOpen(c.Process.Pid, other) {
		t.Error("a file it never opened seen")
	}
	if HasOpen(c.Process.Pid, dir+"/missing") {
		t.Error("a missing file seen")
	}
}
