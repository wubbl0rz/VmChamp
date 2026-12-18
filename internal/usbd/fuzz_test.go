package usbd

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// FuzzSession: whatever vmchamp's side sends the daemon, each line gets
// one JSON reply and the daemon goes on serving, never panics.
func FuzzSession(f *testing.F) {
	for _, s := range []string{
		"{\"Op\":\"hello\"}\n",
		"{\"Op\":\"claim\",\"Specs\":[\"1209:0001\"]}\n{\"Op\":\"list\"}\n",
		"{\"Op\":\"attach\",\"Location\":4262461440,\"Spec\":\"1209:0001\"}\n",
		"{\"Op\":\"detach\",\"ID\":1}\n",
		"{\"Op\":\"claim\",\"Specs\":[\"x\"]}\n",
		"nonsense\n",
	} {
		f.Add([]byte(s))
	}
	dir, err := os.MkdirTemp("", "usbdfuzz")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		f.Fatal(err)
	}
	s := &Server{B: NewVirtual(), UID: os.Getuid(), Version: "fuzz", Log: func(string, ...any) {}}
	done := make(chan error, 1)
	go func() { done <- s.Serve(l) }()
	f.Cleanup(func() { l.Close(); <-done })
	f.Fuzz(func(t *testing.T, in []byte) {
		c, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(20 * time.Second))
		go func() {
			c.Write(in)
			c.(*net.UnixConn).CloseWrite()
		}()
		br := bufio.NewReader(c)
		for {
			line, err := br.ReadBytes('\n')
			if err == io.EOF && len(line) == 0 {
				break
			}
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					t.Fatal("the daemon hangs")
				}
				break // a request too long: the daemon hangs up
			}
			var r Reply
			if err := json.Unmarshal(line, &r); err != nil {
				t.Fatalf("reply %q: %v", line, err)
			}
		}
	})
}
