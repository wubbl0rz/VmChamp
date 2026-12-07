package main

import (
	"bufio"
	"context"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"golang.org/x/sys/unix"
)

// openPTY is a new pseudo terminal: its master and its slave.
func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	if err := unix.IoctlSetPointerInt(int(m.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Skipf("no pty: %v", err)
	}
	n, err := unix.IoctlGetInt(int(m.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	s, err := os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return m, s
}

// An outdated machine: on a terminal start asks before it replaces it,
// with why and what is lost; without one it stays, and a warning says
// how to replace it.
func TestConfirmReplace(t *testing.T) {
	p := &project.Project{Name: "app", Dir: "/src/app"}
	m := &engine.Machine{Name: p.VM(), State: "exited", Labels: map[string]string{}}
	why := []string{"cpus 2 → 4"}
	oldIn, oldStdin := os.Stdin, stdin
	t.Cleanup(func() { os.Stdin, stdin = oldIn, oldStdin })
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	os.Stdin = null // no terminal, whatever go test runs with

	var log strings.Builder
	ok, err := confirmReplace(context.Background(), ui.NewLineTask("app", time.Now(), io.Discard, &log), p, m, why)
	if ok || err != nil || !strings.Contains(ui.Plain(log.String()), "app is outdated (cpus 2 → 4) · ") {
		t.Errorf("no terminal: %v %v\n%s", ok, err, log.String())
	}

	_, tty := openPTY(t)
	os.Stdin = tty
	stdin = bufio.NewReader(strings.NewReader("y\n"))
	q := ui.Plain(stdoutOf(t, func() error {
		ok, err = confirmReplace(context.Background(), ui.NewLineTask("app", time.Now(), io.Discard, io.Discard), p, m, why)
		return err
	}))
	if !ok || err != nil {
		t.Errorf("y: %v %v", ok, err)
	}
	if want := "app is outdated (cpus 2 → 4). Replace it? Everything outside /work is lost, Docker's containers, images and volumes too [y/N]"; !strings.Contains(q, want) {
		t.Errorf("question %q, want %q", q, want)
	}
}
