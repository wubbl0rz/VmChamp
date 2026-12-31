package engine

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRunConsoled(t *testing.T) {
	old := consoleMax
	consoleMax = 100
	defer func() { consoleMax = old }()
	run := t.TempDir()
	os.Chmod(run, 0o700)
	log := filepath.Join(t.TempDir(), "console.log")
	os.WriteFile(log+".1", []byte("an old boot's"), 0o600)
	os.WriteFile(log, []byte("an old boot's"), 0o600)
	done := make(chan error, 1)
	go func() { done <- RunConsoled(context.Background(), run, log) }()
	sock := filepath.Join(run, consoleSock)
	var c net.Conn
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var err error
		if c, err = net.Dial("unix", sock); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal(err)
		}
	}
	// 250 bytes, in pieces that do not end at the cut.
	var all []byte
	for i := range 25 {
		b := bytes.Repeat([]byte{'a' + byte(i)}, 10)
		all = append(all, b...)
		if _, err := c.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	c.Close() // qemu ends
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("consoled did not end with qemu")
	}
	cur, _ := os.ReadFile(log)
	prev, _ := os.ReadFile(log + ".1")
	if !bytes.Equal(cur, all[200:]) || !bytes.Equal(prev, all[100:200]) {
		t.Fatalf("log %q, .1 %q", cur, prev)
	}
	if isSocket(sock) {
		t.Error("socket left")
	}
}

func TestRunConsoledStopped(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	run := t.TempDir()
	os.Chmod(run, 0o700)
	go func() { done <- RunConsoled(ctx, run, filepath.Join(t.TempDir(), "console.log")) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("consoled did not stop")
	}
}

// A start keeps the console log of the boot before, with its rotated part,
// readable only by the user; one boot, and an empty log replaces none.
func TestKeepConsole(t *testing.T) {
	log := filepath.Join(t.TempDir(), "console.log")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := func(step string, prev, prev1 string) {
		t.Helper()
		if err := keepConsole(log); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		for path, text := range map[string]string{PreviousConsole(log): prev, PreviousConsole(log) + ".1": prev1} {
			b, err := os.ReadFile(path)
			if string(b) != text || (err != nil) != (text == "") {
				t.Errorf("%s: %s: %q, %v, want %q", step, filepath.Base(path), b, err, text)
			}
			if fi, err := os.Stat(path); err == nil && fi.Mode().Perm() != 0o600 {
				t.Errorf("%s: %s is %v", step, filepath.Base(path), fi.Mode())
			}
		}
	}
	want("no log", "", "")
	write(log+".1", "one, older\n")
	write(log, "one: Kernel panic\n")
	want("the first", "one: Kernel panic\n", "one, older\n")
	for _, f := range []string{log, log + ".1"} {
		if _, err := os.Lstat(f); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", f, err)
		}
	}
	want("a start that failed before the console", "one: Kernel panic\n", "one, older\n")
	write(log, "")
	want("an empty log", "one: Kernel panic\n", "one, older\n")
	write(log, "two\n")
	want("the second", "two\n", "")
}

// Symlinks are not followed: one at the previous log's name is replaced,
// one at the log's is refused.
func TestKeepConsoleSymlink(t *testing.T) {
	dir := t.TempDir()
	log, other := filepath.Join(dir, "console.log"), filepath.Join(dir, "other")
	os.WriteFile(other, []byte("mine"), 0o644)
	os.WriteFile(log, []byte("boot"), 0o600)
	if err := os.Symlink(other, PreviousConsole(log)); err != nil {
		t.Fatal(err)
	}
	if err := keepConsole(log); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(PreviousConsole(log)); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("the previous log: %v, %v", fi, err)
	}
	if err := os.Symlink(other, log); err != nil {
		t.Fatal(err)
	}
	if err := keepConsole(log); err == nil {
		t.Error("a symlink as the log was kept")
	}
	if b, _ := os.ReadFile(other); string(b) != "mine" {
		t.Errorf("the file behind the symlinks: %q", b)
	}
	if fi, _ := os.Stat(other); fi.Mode().Perm() != 0o644 {
		t.Errorf("the file behind the symlinks is %v", fi.Mode())
	}
}
