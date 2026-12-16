package hostgit

import (
	"path/filepath"
	"slices"
	"sync"

	"golang.org/x/sys/unix"
)

// kqueue watches the dirs a scan read and the files in them that matter;
// links are not followed. A dir's vnode tells of names that come, go or
// are renamed, not which, and not of a write into a file: so each file
// has a watch too, and a change of any name in a dir kicks (Watch then
// scans once, after Debounce).
type kqueue struct {
	fd int
	ch chan struct{}

	mu   sync.Mutex
	fds  []int // the watched dirs and files
	shut bool
	done chan struct{}
}

const (
	kqueueMask = unix.NOTE_WRITE | unix.NOTE_EXTEND | unix.NOTE_ATTRIB | unix.NOTE_DELETE | unix.NOTE_RENAME | unix.NOTE_REVOKE
	// kqueueMax bounds the open files a watch takes (a process has 256 by
	// default on macOS, which Go raises); the rescan covers the rest.
	kqueueMax = 512
	// kqueueStop is the EVFILT_USER event that ends read.
	kqueueStop = 1
)

func systemNotifier() notifier {
	fd, err := unix.Kqueue()
	if err != nil {
		return nil // Watch rescans only
	}
	unix.CloseOnExec(fd)
	stop := unix.Kevent_t{Ident: kqueueStop, Filter: unix.EVFILT_USER, Flags: unix.EV_ADD | unix.EV_CLEAR}
	if _, err := unix.Kevent(fd, []unix.Kevent_t{stop}, nil, nil); err != nil {
		unix.Close(fd)
		return nil
	}
	k := &kqueue{fd: fd, ch: make(chan struct{}, 1), done: make(chan struct{})}
	go k.read()
	return k
}

func (k *kqueue) changes() <-chan struct{} { return k.ch }

// set watches each dir of w and its names, after letting go of the old
// ones. One that fails (a limit, a file not there) is left out: its dir's
// watch tells when it comes, the rescan covers the rest.
func (k *kqueue) set(w Watched) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.shut {
		return
	}
	k.drop()
	// The dirs first: they tell of most changes (git renames into place).
	for dir := range w {
		k.add(dir, unix.O_DIRECTORY)
	}
	for dir, names := range w {
		if names == nil {
			all, _ := filepath.Glob(filepath.Join(globQuote(dir), "*"))
			slices.Sort(all)
			for _, p := range all {
				k.add(p, 0)
			}
			continue
		}
		for name := range names {
			k.add(filepath.Join(dir, name), 0)
		}
	}
}

// globQuote quotes what filepath.Glob takes for a pattern in dir.
func globQuote(dir string) string {
	var b []rune
	for _, r := range dir {
		if r == '*' || r == '?' || r == '[' || r == '\\' {
			b = append(b, '\\')
		}
		b = append(b, r)
	}
	return string(b)
}

func (k *kqueue) add(path string, flags int) {
	if len(k.fds) >= kqueueMax {
		return
	}
	// O_EVTONLY: no access, so a volume can still be unmounted.
	fd, err := unix.Open(path, unix.O_EVTONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK|flags, 0)
	if err != nil {
		return
	}
	ev := unix.Kevent_t{Ident: uint64(fd), Filter: unix.EVFILT_VNODE, Flags: unix.EV_ADD | unix.EV_CLEAR, Fflags: kqueueMask}
	if _, err := unix.Kevent(k.fd, []unix.Kevent_t{ev}, nil, nil); err != nil {
		unix.Close(fd)
		return
	}
	k.fds = append(k.fds, fd)
}

// drop closes the watched files, which takes their watches away.
func (k *kqueue) drop() {
	for _, fd := range k.fds {
		unix.Close(fd)
	}
	k.fds = nil
}

func (k *kqueue) read() {
	defer close(k.done)
	evs := make([]unix.Kevent_t, 16)
	for {
		n, err := unix.Kevent(k.fd, nil, evs, nil)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return
		}
		for _, ev := range evs[:n] {
			if ev.Filter == unix.EVFILT_USER {
				return
			}
		}
		select {
		case k.ch <- struct{}{}:
		default:
		}
	}
}

func (k *kqueue) close() {
	k.mu.Lock()
	k.shut = true
	k.drop()
	k.mu.Unlock()
	stop := unix.Kevent_t{Ident: kqueueStop, Filter: unix.EVFILT_USER, Fflags: unix.NOTE_TRIGGER}
	unix.Kevent(k.fd, []unix.Kevent_t{stop}, nil, nil)
	<-k.done
	unix.Close(k.fd)
}
