package bridge

import (
	"net"
	"testing"
)

// listening sees a listener on 127.0.0.1 without connecting to it, and
// none once it is closed.
func TestListening(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if !listening(port) {
		t.Errorf("listening(%d) = false with a listener", port)
	}
	ln.Close()
	if listening(port) {
		t.Errorf("listening(%d) = true after Close", port)
	}
}
