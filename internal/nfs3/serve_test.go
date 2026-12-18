package nfs3

import (
	"io"
	"net"
	"os"
	"syscall"
	"testing"
	"time"
)

// flakyListener fails its first Accept with EMFILE, as when the process
// is out of file descriptors.
type flakyListener struct {
	net.Listener
	n int
}

func (l *flakyListener) Accept() (net.Conn, error) {
	if l.n == 0 {
		l.n++
		return nil, &net.OpError{Op: "accept", Net: "tcp", Err: os.NewSyscallError("accept", syscall.EMFILE)}
	}
	return l.Listener.Accept()
}

// Any local user can run the server out of descriptors by opening
// connections; Serve must wait and go on, not end the share.
func TestServeSurvivesEMFILE(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{}
	done := make(chan error, 1)
	go func() { done <- s.Serve(&flakyListener{Listener: l}) }()
	select {
	case err := <-done:
		t.Fatalf("Serve gave up after one EMFILE: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitConns(t, s, 1)
	s.Close()
	<-done
}

func waitConns(t *testing.T, s *Server, n int) {
	t.Helper()
	for range 200 {
		if s.numConns() == n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%d connections, want %d", s.numConns(), n)
}

// open tells whether the server keeps c open: a closed one reads EOF.
func open(t *testing.T, c net.Conn) bool {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	_, err := c.Read(make([]byte, 1))
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		return true
	}
	if err != io.EOF {
		t.Logf("read: %v", err)
	}
	return false
}

// A connection over MaxConns is closed at once; once one ends, a new one
// is taken again.
func TestServeMaxConns(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{MaxConns: 2}
	done := make(chan error, 1)
	go func() { done <- s.Serve(l) }()
	defer func() { s.Close(); <-done }()
	dial := func() net.Conn {
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	a, _ := dial(), dial()
	waitConns(t, s, 2)
	if over := dial(); open(t, over) {
		t.Fatal("a third connection stays open with MaxConns 2")
	}
	a.Close()
	waitConns(t, s, 1)
	if c := dial(); !open(t, c) {
		t.Fatal("a new connection is refused after one ended")
	}
}
