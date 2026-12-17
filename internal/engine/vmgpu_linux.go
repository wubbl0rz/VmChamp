package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// gpuAttachWait bounds GPUAttach's QMP exchange.
const gpuAttachWait = 5 * time.Second

// GPUAttach hands the running GPU machine name a new D-Bus display
// client and returns its end: a connected socket QEMU serves as a p2p
// D-Bus peer (QMP getfd + add_client protocol=@dbus-display on the
// display's own QMP socket). The viewer runs the D-Bus authentication as
// client on it and registers its listener. Each call is a new client, so
// a viewer that ended can attach again.
func GPUAttach(ctx context.Context, name string) (*os.File, error) {
	run, err := vmRuntimeDirRead(name)
	if err != nil {
		return nil, err
	}
	sock := filepath.Join(run, displayQMPFile)
	if !isSocket(sock) {
		return nil, fmt.Errorf("vm %s: runs without a GPU display (setting gpu; it comes with the next start)", name)
	}
	c, cancel := context.WithTimeout(ctx, gpuAttachWait)
	defer cancel()
	q, err := dialQMP(c, sock)
	if err != nil {
		return nil, fmt.Errorf("vm %s: its display: %w", name, err)
	}
	defer q.Close()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	ours, theirs := os.NewFile(uintptr(fds[0]), "display"), os.NewFile(uintptr(fds[1]), "display-qemu")
	defer theirs.Close()
	if err := q.ExecuteFD(c, "getfd", map[string]any{"fdname": gpuDisplayFdName}, nil, theirs); err != nil {
		ours.Close()
		return nil, fmt.Errorf("vm %s: its display: %w", name, err)
	}
	if err := q.Execute(c, "add_client", map[string]any{"protocol": "@dbus-display", "fdname": gpuDisplayFdName}, nil); err != nil {
		ours.Close()
		return nil, fmt.Errorf("vm %s: its display: %w", name, err)
	}
	return ours, nil
}

// gpuDisplayFdName is the getfd name of a display client's socket (add_client takes it).
const gpuDisplayFdName = "vmchamp-display"
