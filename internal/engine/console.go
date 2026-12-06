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
)

// The serial console of a machine (VMSpec.ConsoleCap) does not go to a
// file of qemu's, which grows as long as the guest writes: qemu sends it
// to the socket of `vmchamp internal consoled` (RunConsoled), which writes the
// log and cuts it at consoleMax. The log is then the .1 file (the one
// before is gone) and a new one begins: at most twice consoleMax of a
// boot. consoled ends when qemu does.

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

// startConsoled starts a detached `vmchamp internal consoled` for the runtime dir
// run that writes the console to log, and waits for its socket.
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

// RunConsoled is `vmchamp internal consoled`: it listens on the console socket of
// the runtime dir run, takes qemu's connection (within
// consoleConnectWait) and writes what comes to the log at path, a new one
// (and no .1), cut at consoleMax, until qemu ends or ctx is done.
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
	// For the live suite, which cannot wait for 8 MiB at the speed of a
	// serial port (about 25 KB/s).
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

// cappedLog is a log file that, at max bytes, becomes path.1 (replacing
// the one there) and starts anew.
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
