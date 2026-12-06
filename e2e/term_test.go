//go:build vmlive

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// term is vmchamp run in a pseudo terminal, as a user runs it: it asks
// its questions there, and start ends in an ssh session.
type term struct {
	m      *machine
	cmd    *exec.Cmd
	pty    *os.File
	mu     sync.Mutex
	out    bytes.Buffer // all it wrote
	cursor int          // where expect goes on looking
	done   chan struct{}
	err    error
	cancel context.CancelFunc
}

// openPTY returns a new pseudo terminal's master and its slave.
func openPTY() (master, slave *os.File, err error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	master = os.NewFile(uintptr(fd), "/dev/ptmx")
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		master.Close()
		return nil, nil, fmt.Errorf("unlockpt: %w", err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		master.Close()
		return nil, nil, fmt.Errorf("ptsname: %w", err)
	}
	name := "/dev/pts/" + strconv.Itoa(n)
	sfd, err := unix.Open(name, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	unix.IoctlSetWinsize(sfd, unix.TIOCSWINSZ, &unix.Winsize{Row: 50, Col: 200})
	return master, os.NewFile(uintptr(sfd), name), nil
}

// startTerm runs vmchamp args for m in a new terminal, its controlling
// one, at most timeout.
func (m *machine) startTerm(t testing.TB, timeout time.Duration, args ...string) *term {
	t.Helper()
	tm, err := newTerm(m, timeout, args...)
	if err != nil {
		t.Fatalf("%s: vmchamp %v in a terminal: %v", m.name, args, err)
	}
	return tm
}

func newTerm(m *machine, timeout time.Duration, args ...string) (*term, error) {
	env := append([]string{}, m.env...)
	return newTermCmd(m, timeout, append(env, "TERM=xterm-256color"), append([]string{live.bin}, args...))
}

// newTermCmd runs argv (vmchamp or what runs it) for m in a new
// terminal, its controlling one, with env, at most timeout.
func newTermCmd(m *machine, timeout time.Duration, env, argv []string) (*term, error) {
	master, slave, err := openPTY()
	if err != nil {
		return nil, err
	}
	defer slave.Close()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = m.dir
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		cancel()
		master.Close()
		return nil, err
	}
	tm := &term{m: m, cmd: cmd, pty: master, done: make(chan struct{}), cancel: cancel}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				tm.mu.Lock()
				tm.out.Write(buf[:n])
				tm.mu.Unlock()
			}
			if err != nil { // EIO once the last slave fd closed
				return
			}
		}
	}()
	go func() {
		tm.err = cmd.Wait()
		close(tm.done)
	}()
	return tm, nil
}

// text is what the terminal showed so far, escapes taken out.
func (tm *term) text() string {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return clean(tm.out.String())
}

// expect waits until re shows after the last match, and returns the
// match; the process ending or timeout fails the test.
func (tm *term) expect(t testing.TB, timeout time.Duration, re string) string {
	t.Helper()
	r := regexp.MustCompile(re)
	end := time.After(timeout)
	for {
		text := tm.text()
		if tm.cursor > len(text) {
			tm.cursor = len(text)
		}
		if loc := r.FindStringIndex(text[tm.cursor:]); loc != nil {
			match := text[tm.cursor+loc[0] : tm.cursor+loc[1]]
			tm.cursor += loc[1]
			return match
		}
		select {
		case <-tm.done:
			time.Sleep(200 * time.Millisecond) // the last output
			if text := tm.text(); r.MatchString(text[min(tm.cursor, len(text)):]) {
				continue
			}
			t.Fatalf("%s: vmchamp %v ended (%v) before %q showed:\n%s", tm.m.name, tm.cmd.Args[1:], tm.err, re, indent(tail(tm.text(), 30)))
		case <-end:
			t.Fatalf("%s: waited %v for %q in the terminal:\n%s", tm.m.name, timeout, re, indent(tail(tm.text(), 30)))
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// send types s.
func (tm *term) send(s string) { tm.pty.WriteString(s) }

// wait waits for the process to end and returns its error.
func (tm *term) wait(timeout time.Duration) error {
	select {
	case <-tm.done:
	case <-time.After(timeout):
		tm.cancel()
		<-tm.done
	}
	tm.pty.Close()
	tm.cancel()
	tm.m.record(fmt.Sprintf("$ vmchamp %v (terminal, err %v)\n%s", tm.cmd.Args[1:], tm.err, tm.text()))
	return tm.err
}

// rmTerminal runs vmchamp args (rm ...) for m in a terminal, answering
// yes to each question, and returns its output.
func rmTerminal(m *machine, timeout time.Duration, args ...string) (string, error) {
	tm, err := newTerm(m, timeout, args...)
	if err != nil {
		return "", err
	}
	return tm.answerYes()
}

// answerYes answers yes to each question until the process ends, and
// returns its output.
func (tm *term) answerYes() (string, error) {
	asked := 0
	for {
		select {
		case <-tm.done:
			err := tm.wait(time.Second)
			return tm.text(), err
		case <-time.After(200 * time.Millisecond):
		}
		text := tm.text()
		if n := strings.Count(text, "[y/N]") + strings.Count(text, "[Y/n]"); n > asked {
			asked = n
			tm.send("y\r")
		}
	}
}
