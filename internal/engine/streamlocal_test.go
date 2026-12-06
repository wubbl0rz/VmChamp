package engine

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// TestServeSSHUnix pipes to a server that answers only after the client
// half-closed, as dockerd's hijacked streams need.
func TestServeSSHUnix(t *testing.T) {
	dir := t.TempDir()
	remote := filepath.Join(dir, "remote.sock")
	rl, err := net.Listen("unix", remote)
	if err != nil {
		t.Fatal(err)
	}
	defer rl.Close()
	go func() {
		for {
			c, err := rl.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				b, _ := io.ReadAll(c)
				c.Write(append([]byte("got "), b...))
			}()
		}
	}()

	f := newFakeSSHD(t)
	tg := f.target()
	defer tg.Close()
	local := filepath.Join(dir, "run", "docker.sock")
	stop, err := ServeSSHUnix(context.Background(), tg, remote, local)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(local); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("socket: %v %v", fi.Mode(), err)
	}
	if fi, _ := os.Stat(filepath.Dir(local)); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir: %v", fi.Mode())
	}

	ask := func(msg string) string {
		c, err := net.Dial("unix", local)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.Write([]byte(msg))
		c.(*net.UnixConn).CloseWrite()
		b, _ := io.ReadAll(c)
		return string(b)
	}
	if got := ask("one"); got != "got one" {
		t.Errorf("got %q", got)
	}
	(<-f.clients).Close() // the ssh connection drops
	if got := ask("two"); got != "got two" {
		t.Errorf("after a drop: %q", got)
	}

	// A connection still open when it stops is closed.
	c, err := net.Dial("unix", local)
	if err != nil {
		t.Fatal(err)
	}
	c.Write([]byte("x"))
	stop()
	io.ReadAll(c) // EOF or a reset, not a hang
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Errorf("socket left: %v", err)
	}

	os.Chmod(dir, 0o755)
	if _, err := ServeSSHUnix(context.Background(), tg, remote, filepath.Join(dir, "x.sock")); err == nil {
		t.Error("served in a dir open to others")
	}
}
