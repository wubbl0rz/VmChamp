package bridge

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// maxSunPath is the most bytes of a unix socket's path (sun_path, NUL
// included).
const maxSunPath = 108

// shortPath calls f with path, or, when path is too long for a unix
// socket, with /proc/self/fd/N/NAME for its dir opened as N.
func shortPath(path string, f func(string) error) error {
	if len(path) < maxSunPath {
		return f(path)
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	short := "/proc/self/fd/" + strconv.Itoa(int(d.Fd())) + "/" + filepath.Base(path)
	if len(short) >= maxSunPath {
		return fmt.Errorf("%s: the name is too long for a socket", path)
	}
	return f(short)
}

// listenSock listens on the unix socket path, mode 0600.
func listenSock(path string) (net.Listener, error) {
	var l net.Listener
	// The dir is the user's alone (0700, engine.SecureCacheRoot), so the
	// chmod after the umask's mode leaves no gap.
	err := shortPath(path, func(p string) error {
		var err error
		l, err = net.Listen("unix", p)
		return err
	})
	if err != nil {
		return nil, err
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// dialSock connects to the unix socket path within wait.
func dialSock(path string, wait time.Duration) (net.Conn, error) {
	var c net.Conn
	err := shortPath(path, func(p string) error {
		var err error
		c, err = net.DialTimeout("unix", p, wait)
		return err
	})
	return c, err
}

// peerIsUser checks that the process at the other end of c runs as the
// user (SO_PEERCRED).
func peerIsUser(c net.Conn) error {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return errors.New("not a unix socket")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return err
	}
	var cred *unix.Ucred
	var cerr error
	if err := raw.Control(func(fd uintptr) {
		cred, cerr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return err
	}
	if cerr != nil {
		return cerr
	}
	if int(cred.Uid) != os.Getuid() {
		return fmt.Errorf("from uid %d, not the user's", cred.Uid)
	}
	return nil
}
