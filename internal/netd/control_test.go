package netd

import (
	"bytes"
	"net"
	"path/filepath"
	"strings"
	"testing"
)

// An answer without end is given up.
func TestControlFlood(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	sent := make(chan int, 1)
	go func() {
		n := 0
		defer func() { sent <- n }()
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		b := append(bytes.Repeat([]byte("x"), 60<<10), '\n')
		for ; n < 4*controlMax; n += len(b) {
			if _, err := c.Write(b); err != nil {
				return
			}
		}
	}()
	if _, err := Control(t.Context(), path, "mode"); err == nil || !strings.Contains(err.Error(), "no end") {
		t.Errorf("error %v", err)
	}
	if n := <-sent; n > 2*controlMax {
		t.Errorf("took %d MiB", n>>20)
	}
}
