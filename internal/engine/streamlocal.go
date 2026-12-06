package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/crypto/ssh"
)

// The builder's Docker transport: a local unix socket whose connections
// each become a direct-streamlocal channel to dockerd's socket in the
// builder, over the one ssh connection.

// ServeSSHUnix listens on localSocket (0600, in a dir of 0700 it makes
// if missing) and pipes each connection to remotePath on t's machine,
// raw and half-closing each way, so that Docker's hijacked attach and
// exec work. A dropped ssh connection is made again for the next
// connection. It serves until ctx ends or stop, which closes the socket
// and every piped connection.
func ServeSSHUnix(ctx context.Context, t *SSHTarget, remotePath, localSocket string) (stop func(), err error) {
	dir := filepath.Dir(localSocket)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if fi, err := os.Stat(dir); err != nil {
		return nil, err
	} else if fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s is open to others (%v), not 0700", dir, fi.Mode().Perm())
	}
	if fi, err := os.Lstat(localSocket); err == nil && fi.Mode()&os.ModeSocket != 0 {
		os.Remove(localSocket) // stale
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: localSocket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	ln.SetUnlinkOnClose(true)
	if err := os.Chmod(localSocket, 0o600); err != nil {
		ln.Close()
		return nil, err
	}

	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	var mu sync.Mutex
	conns := map[net.Conn]struct{}{}
	track := func(c net.Conn, on bool) bool {
		mu.Lock()
		defer mu.Unlock()
		if !on {
			delete(conns, c)
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		conns[c] = struct{}{}
		return true
	}
	wg.Go(func() {
		// Closed here too, so that stop's wait covers the socket's
		// removal: the loop can end (a refused connection, or Accept
		// failing) before the AfterFunc's close has run.
		defer ln.Close()
		for {
			lc, err := ln.AcceptUnix()
			if err != nil {
				return
			}
			if !track(lc, true) {
				lc.Close()
				return
			}
			wg.Go(func() {
				defer track(lc, false)
				defer lc.Close()
				rc, err := dialStreamLocal(ctx, t, remotePath)
				if err != nil {
					return // the client sees EOF
				}
				if !track(rc, true) {
					rc.Close()
					return
				}
				defer track(rc, false)
				pipeHalfClose(lc, rc)
			})
		}
	})
	context.AfterFunc(ctx, func() {
		ln.Close()
		mu.Lock()
		for c := range conns {
			c.Close()
		}
		mu.Unlock()
	})
	var once sync.Once
	return func() { once.Do(func() { cancel(); wg.Wait() }) }, nil
}

// dialStreamLocal opens a streamlocal channel to path on t, connecting
// again once if t's client is dead.
func dialStreamLocal(ctx context.Context, t *SSHTarget, path string) (net.Conn, error) {
	for try := 0; ; try++ {
		c, err := t.Client(ctx)
		if err != nil {
			return nil, err
		}
		rc, err := c.Dial("unix", path)
		if err == nil {
			return rc, nil
		}
		// The channel refused (no socket there) is the machine's answer,
		// not a dead client.
		var oce *ssh.OpenChannelError
		if try > 0 || errors.As(err, &oce) {
			return nil, err
		}
		t.forget(c)
	}
}

// halfCloser is a conn whose sending side can end alone.
type halfCloser interface{ CloseWrite() error }

// pipeHalfClose copies a to b and b to a; each side's EOF ends the other
// side's sending only, and both end once both are done.
func pipeHalfClose(a, b net.Conn) {
	done := make(chan struct{}, 2)
	half := func(dst, src net.Conn) {
		io.Copy(dst, src)
		if hc, ok := dst.(halfCloser); ok {
			hc.CloseWrite()
		} else {
			dst.Close()
		}
		done <- struct{}{}
	}
	go half(a, b)
	go half(b, a)
	<-done
	<-done
	a.Close()
	b.Close()
}
