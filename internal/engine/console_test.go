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
