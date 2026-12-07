package ui

import (
	"os"
	"strconv"
	"testing"
	"time"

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

// The terminal gets the query, the answer is read up to DA1's end, and
// the terminal's mode is back as it was; a terminal that answers
// nothing ends the wait after the timeout, its mode back too.
func TestQueryTerminal(t *testing.T) {
	m, s := openPTY(t)
	fd := int(s.Fd())
	before, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	if before.Lflag&unix.ECHO == 0 || before.Lflag&unix.ICANON == 0 {
		t.Fatalf("a new pty without echo or canonical mode: %#x", before.Lflag)
	}
	const answer = "\x1b]11;rgb:fdfd/f6f6/e3e3\x1b\\\x1b[?62;22c"
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 64)
		n, _ := m.Read(buf)
		got <- string(buf[:n])
		m.Write([]byte(answer))
	}()
	b := queryTerminal(fd, fd, 2*time.Second)
	if q := <-got; q != bgQuery {
		t.Errorf("query %q", q)
	}
	if string(b) != answer {
		t.Errorf("answer %q", b)
	}
	if l, ok := bgLight(b); !l || !ok {
		t.Errorf("light %v ok %v", l, ok)
	}
	restored := func(what string) {
		after, err := unix.IoctlGetTermios(fd, unix.TCGETS)
		if err != nil {
			t.Fatal(err)
		}
		if after.Lflag != before.Lflag || after.Cc != before.Cc {
			t.Errorf("%s: mode not restored: lflag %#x, was %#x", what, after.Lflag, before.Lflag)
		}
	}
	restored("answered")

	// No answer: the timeout ends it.
	go func() {
		buf := make([]byte, 64)
		m.Read(buf)
	}()
	start := time.Now()
	if b := queryTerminal(fd, fd, 100*time.Millisecond); len(b) != 0 {
		t.Errorf("no answer: got %q", b)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("no answer: waited %v", d)
	}
	restored("silent")
}
