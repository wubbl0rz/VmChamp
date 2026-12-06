package egress

import (
	"sync"
	"time"
)

// Lines logged: logBurst per logWindow, then a count.
var (
	logBurst  = 20
	logWindow = 10 * time.Second
)

// Limiter is a log the machine can make write (denials, failed dials to
// it): a burst of lines per window; the rest are counted and summed up in
// one line when the window ends.
type Limiter struct {
	log  func(format string, a ...any)
	more string // the sum: "N more <more>"

	mu      sync.Mutex
	start   time.Time
	n       int
	dropped int
	flush   *time.Timer
	once    map[string]time.Time // DenyOnce's keys, when logged
}

// NewLimiter logs denials to log (nil: nowhere): "N more denied".
func NewLimiter(log func(format string, a ...any)) *Limiter {
	return NewLogLimiter(log, "denied")
}

// NewLogLimiter logs to log (nil: nowhere), summing up what it drops as
// "N more <more>".
func NewLogLimiter(log func(format string, a ...any), more string) *Limiter {
	if log == nil {
		log = func(string, ...any) {}
	}
	return &Limiter{log: log, more: more}
}

// Deny logs a line, unless the window's burst is used up: then the count
// of those dropped, at the window's end.
func (l *Limiter) Deny(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.deny(format, a...)
}

// deny is Deny with l.mu held: whether the line was logged (else it is
// counted).
func (l *Limiter) deny(format string, a ...any) bool {
	now := time.Now()
	if now.Sub(l.start) >= logWindow {
		l.summary()
		l.start, l.n = now, 0
	}
	if l.n < logBurst {
		l.n++
		l.log(format, a...)
		return true
	}
	l.dropped++
	if l.flush == nil {
		l.flush = time.AfterFunc(l.start.Add(logWindow).Sub(now), func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.summary()
		})
	}
	return false
}

// summary logs the dropped count and stops the window's timer, so it
// never sums up part of a later window; l.mu held.
func (l *Limiter) summary() {
	if l.flush != nil {
		l.flush.Stop()
		l.flush = nil
	}
	if l.dropped > 0 {
		l.log("%d more %s", l.dropped, l.more)
		l.dropped = 0
	}
}

// onceWindow is how long DenyOnce keeps quiet about a key it logged;
// maxOnce bounds the keys it remembers.
var (
	onceWindow = time.Minute
	maxOnce    = 4096
)

// DenyOnce is Deny, but only once per onceWindow for key: a name netd's
// DNS refuses is asked for again and again (A and AAAA, retries, each
// search domain), and logged once. A line only counted (the window's
// burst used up) does not count as logged: the next one for key is
// logged, once the window has room again.
func (l *Limiter) DenyOnce(key, format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if t, ok := l.once[key]; ok && now.Sub(t) < onceWindow {
		return
	}
	if l.once == nil {
		l.once = map[string]time.Time{}
	}
	if len(l.once) >= maxOnce {
		for k, t := range l.once {
			if now.Sub(t) >= onceWindow {
				delete(l.once, k)
			}
		}
		if len(l.once) >= maxOnce {
			clear(l.once)
		}
	}
	if l.deny(format, a...) {
		l.once[key] = now
	}
}
