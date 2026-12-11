package hostgit

import (
	"context"
	"time"
)

// How Watch waits: after a change it lets the writes settle for Debounce,
// and it scans every RescanEvery anyway (inotify limits, missed events,
// no inotify at all).
var Debounce, RescanEvery = time.Second, 30 * time.Second

// notifier tells of changes in the dirs it watches (inotify on Linux).
type notifier interface {
	// set watches the dirs of w (replacing what it watched before); a
	// change to a name w lists (any, for nil) goes to changes.
	set(w Watched)
	changes() <-chan struct{}
	close()
}

// newNotifier is the system's notifier; nil if there is none (then Watch
// only rescans). Tests replace it.
var newNotifier = systemNotifier

// Watch scans the project at dir (Scan) at once, after each change in what
// the scan read, and every RescanEvery, until ctx ends; each scan goes to
// found, in turn.
func Watch(ctx context.Context, dir string, found func([]Entry, error)) {
	n := newNotifier()
	var ch <-chan struct{}
	if n != nil {
		defer n.close()
		ch = n.changes()
	}
	tick := time.NewTicker(RescanEvery)
	defer tick.Stop()
	for {
		es, w, err := scanWatch(ctx, dir)
		if ctx.Err() != nil {
			return
		}
		if n != nil && w != nil {
			n.set(w)
		}
		found(es, err)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-ch:
			// Let the writes settle: what comes meanwhile is the same change.
			t := time.NewTimer(Debounce)
		settle:
			for {
				select {
				case <-ctx.Done():
					t.Stop()
					return
				case <-ch:
				case <-t.C:
					break settle
				}
			}
		}
	}
}
