package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/hostproc"
)

// A machine's serial console (VMSpec.ConsoleCap) goes to `vmchamp internal
// consoled`, not a qemu file that grows without bound: consoled rotates the
// log to .1 at consoleMax, keeping at most twice that per boot. A machine's
// start puts the log of the boot before aside first (keepConsole).

// Files of consoled in a machine's runtime dir.
const (
	consoleSock    = "console.sock"
	consoledPid    = "consoled.pid"
	consoledErrLog = "consoled.err"
)

// consoleMax is the size at which consoled cuts the log; a var for tests.
var consoleMax int64 = 8 << 20

// consoleConnectWait bounds consoled's wait for qemu.
const consoleConnectWait = time.Minute

// startConsoled starts a detached consoled for runtime dir run and waits for its socket.
func startConsoled(ctx context.Context, run, log string) error {
	exe, err := helperExe()
	if err != nil {
		return err
	}
	sock := filepath.Join(run, consoleSock)
	os.Remove(sock)
	errPath := filepath.Join(run, consoledErrLog)
	ef, err := os.Create(errPath)
	if err != nil {
		return err
	}
	defer ef.Close()
	cmd := exec.Command(exe, "internal", "consoled", "--run", run, "--log", log)
	cmd.Stdout, cmd.Stderr = ef, ef
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	hostproc.InheritNothing()
	if err := cmd.Start(); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(run, consoledPid), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return err
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }() // reaps it while we live
	if err := waitFor(ctx, 5*time.Second, exited, func() bool { return isSocket(sock) }); err != nil {
		cmd.Process.Kill()
		return fmt.Errorf("consoled: %w%s", err, logTail(errPath))
	}
	return nil
}

// RunConsoled is `vmchamp internal consoled`: it takes qemu's connection on
// run's console socket and writes a fresh log at path, rotated at
// consoleMax, until qemu ends or ctx is done.
func RunConsoled(ctx context.Context, run, path string) error {
	if err := privateDir(run); err != nil {
		return err
	}
	sock := filepath.Join(run, consoleSock)
	os.Remove(sock)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		return err
	}
	defer l.Close() // removes the socket
	l.SetDeadline(time.Now().Add(consoleConnectWait))
	stopListen := context.AfterFunc(ctx, func() { l.Close() })
	c, err := l.AcceptUnix()
	stopListen()
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("consoled: no qemu: %w", err)
	}
	defer c.Close()
	l.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	max := consoleMax
	// For the live suite: 8 MiB at serial speed (~25 KB/s) takes too long.
	if n, err := strconv.ParseInt(os.Getenv("VMCHAMP_CONSOLE_MAX"), 10, 64); err == nil && n > 0 {
		max = n
	}
	w := &cappedLog{path: path, max: max}
	os.Remove(path + ".1")
	if err := w.open(); err != nil {
		return err
	}
	defer w.f.Close()
	_, err = io.Copy(w, c)
	if err != nil && ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
		return fmt.Errorf("consoled: %w", err)
	}
	return nil
}

// PreviousConsole is where the console log at path is kept once its machine
// starts anew.
func PreviousConsole(path string) string { return path + ".prev" }

// keepConsole makes the console log at path, with its rotated part, the
// previous one, in place of the one kept so far. Without a log, or with an
// empty one (a vm that never wrote), the previous one stays. Renames follow
// no symlink; one at path is not kept.
func keepConsole(path string) error {
	parts := []string{path + ".1", path}
	size := int64(0)
	for _, f := range parts {
		fi, err := os.Lstat(f)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return err
		case !fi.Mode().IsRegular():
			return fmt.Errorf("%s is no regular file", f)
		default:
			size += fi.Size()
		}
	}
	if size == 0 {
		return nil
	}
	prev := PreviousConsole(path)
	for _, to := range []string{prev + ".1", prev} {
		if err := os.Remove(to); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for i, to := range []string{prev + ".1", prev} {
		err := os.Rename(parts[i], to)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err == nil {
			err = os.Chmod(to, 0o600)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// cappedLog rotates to path.1 at max bytes and starts anew.
type cappedLog struct {
	path string
	max  int64
	f    *os.File
	size int64
}

func (w *cappedLog) open() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	w.f, w.size = f, 0
	return nil
}

func (w *cappedLog) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		if w.size >= w.max {
			w.f.Close()
			if err := os.Rename(w.path, w.path+".1"); err != nil {
				return n, err
			}
			if err := w.open(); err != nil {
				return n, err
			}
		}
		k := int(min(int64(len(p)), w.max-w.size))
		m, err := w.f.Write(p[:k])
		n += m
		w.size += int64(m)
		if err != nil {
			return n, err
		}
		p = p[k:]
	}
	return n, nil
}
