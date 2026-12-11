package hostgit

import (
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// inotify watches the dirs a scan read; links are not followed.
type inotify struct {
	f  *os.File
	ch chan struct{}

	mu   sync.Mutex
	wds  map[int32]map[string]bool // watch to names (nil: all)
	done chan struct{}
}

const inotifyMask = unix.IN_CREATE | unix.IN_DELETE | unix.IN_MODIFY | unix.IN_ATTRIB | unix.IN_CLOSE_WRITE |
	unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF | unix.IN_ONLYDIR | unix.IN_DONT_FOLLOW

func systemNotifier() notifier {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil // Watch rescans only
	}
	n := &inotify{f: os.NewFile(uintptr(fd), "inotify"), ch: make(chan struct{}, 1), wds: map[int32]map[string]bool{}, done: make(chan struct{})}
	go n.read()
	return n
}

func (n *inotify) changes() <-chan struct{} { return n.ch }

func (n *inotify) kick() {
	select {
	case n.ch <- struct{}{}:
	default:
	}
}

// set adds a watch per dir of w, after taking the old ones away. One that
// fails (a limit, a dir gone) is left out: the rescan covers it.
func (n *inotify) set(w Watched) {
	n.mu.Lock()
	defer n.mu.Unlock()
	fd := int(n.f.Fd())
	for wd := range n.wds {
		unix.InotifyRmWatch(fd, uint32(wd))
	}
	n.wds = map[int32]map[string]bool{}
	for dir, names := range w {
		wd, err := unix.InotifyAddWatch(fd, dir, inotifyMask)
		if err != nil {
			continue
		}
		if old, ok := n.wds[int32(wd)]; ok && old != nil && names != nil {
			for k := range names {
				old[k] = true
			}
			continue
		}
		n.wds[int32(wd)] = names
	}
}

// read tells of each event on a name that matters, of a watched dir that
// went or moved, and of a lost event (queue overflow).
func (n *inotify) read() {
	defer close(n.done)
	buf := make([]byte, 64<<10)
	for {
		k, err := n.f.Read(buf)
		if err != nil {
			return // closed
		}
		for off := 0; off+unix.SizeofInotifyEvent <= k; {
			ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[off]))
			name := ""
			if ev.Len > 0 {
				b := buf[off+unix.SizeofInotifyEvent : off+unix.SizeofInotifyEvent+int(ev.Len)]
				for i, c := range b {
					if c == 0 {
						b = b[:i]
						break
					}
				}
				name = string(b)
			}
			off += unix.SizeofInotifyEvent + int(ev.Len)
			if n.matters(ev.Wd, ev.Mask, name) {
				n.kick()
			}
		}
	}
}

func (n *inotify) matters(wd int32, mask uint32, name string) bool {
	switch {
	case mask&unix.IN_Q_OVERFLOW != 0:
		return true
	case mask&unix.IN_IGNORED != 0:
		return false // a watch set took away, or its dir is gone (DELETE_SELF told)
	case mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF) != 0:
		return true
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	names, ok := n.wds[wd]
	return ok && (names == nil || names[name])
}

func (n *inotify) close() {
	n.f.Close()
	<-n.done
}
