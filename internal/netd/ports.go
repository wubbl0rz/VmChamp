package netd

// The forward ports of all machines: a machine's ssh forward
// (127.0.0.1:<port> → guest:22) is a netd forward on the host's
// loopback, and the host alias (network all, filtered with a rule for
// host) reaches everything there. Through it a machine would reach the
// sshd of every other machine, and its own, with the user's forwarded
// ssh agent: a way to misuse the keys, not a feature. So each netd
// claims the port of each TCP forward of its own in Ports, the user's
// registry, before it listens there, and holds it until the listener is
// closed; the host alias never reaches a claimed port. The bridge
// claims each vmchamp-forward port the same way (its ssh -L listens
// there, audit LV-1), until that forward ends.
//
// A claim is an open file description lock (F_OFD_SETLK) on the file
// <dir>/<port>: it is held while the netd lives, the kernel drops it
// when the process ends, killed too, so a stale file claims nothing.
// A look (F_OFD_GETLK) only tests for the lock, it takes none: it
// never gets in the way of a claim. No race with a machine started
// later: its netd claims before it listens, and netd looks once more
// after its dial connected (dialHost), when the listener, so the
// claim, existed already.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"golang.org/x/sys/unix"
)

// Ports is the user's registry of the ports netd and the bridges forward
// into machines: a dir only the user writes (engine.PortsDir), the same for
// all of the user's machines whatever their runtime dir.
type Ports struct {
	dir  string
	also []string // looked into too (Has), claimed in never
}

// NewPorts is the registry in dir, which must exist; Has also looks
// into the dirs also (the user's other place for it, engine.PortsDirs:
// a claim there counts too; one missing claims nothing).
func NewPorts(dir string, also ...string) *Ports {
	p := &Ports{dir: dir}
	for _, d := range also {
		if d != dir && !slices.Contains(p.also, d) {
			p.also = append(p.also, d)
		}
	}
	return p
}

func (p *Ports) path(port uint16) string {
	return filepath.Join(p.dir, strconv.Itoa(int(port)))
}

// errClaimed: another live netd holds the port.
var errClaimed = errors.New("claimed by another forward of a vmchamp machine")

// Claim claims port until release, which removes the claim (and its
// file). It fails if another netd holds it.
func (p *Ports) Claim(port uint16) (release func(), err error) {
	path := p.path(port)
	for range 100 {
		fd, err := unix.Open(path, unix.O_RDWR|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
		if err != nil {
			return nil, fmt.Errorf("port %d: %w", port, err)
		}
		if err := claimLock(fd); err != nil {
			unix.Close(fd)
			if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EACCES) {
				return nil, fmt.Errorf("port %d: %w", port, errClaimed)
			}
			return nil, fmt.Errorf("port %d: %w", port, err)
		}
		// A release removes the file after its listener closed: one
		// opened before that is not the registry's any more.
		var fst, st unix.Stat_t
		if unix.Fstat(fd, &fst) != nil || unix.Lstat(path, &st) != nil || fst.Dev != st.Dev || fst.Ino != st.Ino {
			unix.Close(fd)
			continue
		}
		// For a look by hand: who holds it.
		unix.Ftruncate(fd, 0)
		unix.Pwrite(fd, []byte(strconv.Itoa(os.Getpid())+"\n"), 0)
		return func() {
			unix.Unlink(path)
			unix.Close(fd)
		}, nil
	}
	return nil, fmt.Errorf("port %d: its file in %s keeps changing", port, p.dir)
}

// Has tells whether a live netd claimed port (this one too), in the
// registry's dir or one of the others.
func (p *Ports) Has(port uint16) bool {
	if hasIn(p.dir, port) {
		return true
	}
	for _, d := range p.also {
		if hasIn(d, port) {
			return true
		}
	}
	return false
}

// hasIn tells whether a live netd claimed port in the registry dir.
func hasIn(dir string, port uint16) bool {
	fd, err := unix.Open(filepath.Join(dir, strconv.Itoa(int(port))), unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ENOENT) {
		return false
	}
	if err != nil {
		// Cannot tell: as claimed, the host alias loses one port.
		return true
	}
	defer unix.Close(fd)
	held, err := claimHeld(fd)
	if err != nil {
		// Cannot tell: as claimed, the host alias loses one port.
		return true
	}
	return held
}
