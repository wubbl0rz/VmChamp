package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// LogFile is a log file only for the user, appended to, that rotates:
// once it has grown to max bytes, a write first renames it to Old (path
// ".1", replacing the one there) and starts a new one, so there are at
// most two. Writes from several goroutines are fine. Other processes may
// append to the same path (each with a LogFile of its own, or a child's
// stdout): one that finds the file renamed by another goes on in the new
// one.
type LogFile struct {
	mu       sync.Mutex
	path     string
	max      int64
	f        *os.File
	onRotate func(*os.File)
}

// Old is the path a log at path rotates to.
func Old(path string) string { return path + ".1" }

// OpenLog opens the log at path (made, with its directory, if needed),
// rotated at once if it is max bytes or more.
func OpenLog(path string, max int64) (*LogFile, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	l := &LogFile{path: path, max: max}
	if fi, err := os.Stat(path); err == nil && fi.Size() >= max {
		if err := os.Rename(path, Old(path)); err != nil {
			return nil, err
		}
	}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *LogFile) open() error {
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	// An older one may have been made with other permissions.
	f.Chmod(0o600)
	l.f = f
	return nil
}

// OnRotate has fn called with the new file after each rotation (or
// reopen after another process rotated), before the write that caused it.
func (l *LogFile) OnRotate(fn func(*os.File)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.onRotate = fn
}

// File is the file written now, say for a child's stdout and stderr: what
// the child writes does not rotate the log, nor follow a rotation.
func (l *LogFile) File() *os.File {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f
}

func (l *LogFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return 0, os.ErrClosed
	}
	// Failing, rather a log too big than none.
	_ = l.rotate()
	return l.f.Write(p)
}

// rotate rotates the log if it is due, or reopens it if another process
// rotated it.
func (l *LogFile) rotate() error {
	fi, err := l.f.Stat()
	if err != nil {
		return err
	}
	cur, err := os.Stat(l.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// Removed (rm) or renamed: start it anew.
	case err != nil:
		return err
	case !os.SameFile(fi, cur):
		// Another process rotated it.
	case fi.Size() < l.max:
		return nil
	default:
		if err := os.Rename(l.path, Old(l.path)); err != nil {
			return err
		}
	}
	old := l.f
	if err := l.open(); err != nil {
		l.f = old
		return err
	}
	old.Close()
	if l.onRotate != nil {
		l.onRotate(l.f)
	}
	return nil
}

// Close closes the file.
func (l *LogFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// SameFD tells whether the open file descriptor fd is the file f (same
// device and inode): whether a process's stdout or stderr goes to it.
func SameFD(fd int, f *os.File) bool {
	var a, b syscall.Stat_t
	if syscall.Fstat(fd, &a) != nil || syscall.Fstat(int(f.Fd()), &b) != nil {
		return false
	}
	return a.Dev == b.Dev && a.Ino == b.Ino
}
