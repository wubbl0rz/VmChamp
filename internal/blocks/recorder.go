package blocks

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Path is the record's file of the rules file rules: <key>.blocked
// beside <key>.rules, on the host where no machine writes.
func Path(rules string) string {
	return strings.TrimSuffix(rules, ".rules") + ".blocked"
}

// Load reads the record saved at path; none there is an empty one.
func Load(path string) (*State, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &State{}, nil
	} else if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	for i := range s.Targets {
		s.Targets[i].Untrusted()
	}
	for i := range s.Events {
		s.Events[i].Untrusted()
	}
	s.reindex()
	return &s, nil
}

// Save writes s to path at once (WriteFile, encode).
func Save(path string, s *State) error {
	b, err := encode(s)
	if err != nil {
		return err
	}
	return WriteFile(path, b)
}

// encode is s as its file has it, with its last SaveEvents events.
func encode(s *State) ([]byte, error) {
	c := *s
	if len(c.Events) > SaveEvents {
		c.Events = c.Events[len(c.Events)-SaveEvents:]
	}
	if c.Targets == nil {
		c.Targets = []Target{}
	}
	if c.Events == nil {
		c.Events = []Event{}
	}
	b, err := json.Marshal(&c)
	return append(b, '\n'), err
}

// WriteFile writes the record b to path at once: a new file renamed over it.
func WriteFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// Msg is what a subscriber gets: a new event, or the record cleared.
type Msg struct {
	Event *Event
	Clear bool
}

// Timing of a Recorder: refusals of one target closer than Repeat are
// one (a DNS question for A and AAAA, retries); a change is saved
// SaveAfter later, with those that come meanwhile. Vars for tests.
var (
	Repeat    = time.Second
	SaveAfter = 2 * time.Second
)

// subBuffer is how many messages a subscriber may lag behind; more are
// dropped for it.
const subBuffer = 1024

// Recorder is netd's record, saved to its file.
type Recorder struct {
	path  string // "": not saved
	log   func(string)
	write func(b []byte) error // the record's file, whole
	clear func() error         // removes it

	mu    sync.Mutex
	state *State
	last  map[string]time.Time // per target: its last refusal, recorded or not
	subs  map[chan Msg]struct{}
	timer *time.Timer
	dirty bool
	// ignore: tcp addr:port vmchamp itself tries (start's LAN check),
	// not recorded until when.
	ignore map[string]time.Time
}

// Open is the record saved at path ("": none, not saved), or an empty
// one if it cannot be read; log (nil: nowhere) gets failed saves.
func Open(path string, log func(string)) *Recorder {
	return OpenVia(path, log, func(b []byte) error { return WriteFile(path, b) }, func() error {
		if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
}

// OpenVia is Open for a process that may only read path: write (the whole
// file) and clear (no file) change it.
func OpenVia(path string, log func(string), write func([]byte) error, clear func() error) *Recorder {
	if log == nil {
		log = func(string) {}
	}
	r := &Recorder{path: path, log: log, write: write, clear: clear, state: &State{}, last: map[string]time.Time{}, subs: map[chan Msg]struct{}{}}
	if path != "" {
		if s, err := Load(path); err == nil {
			r.state = s
		} else {
			log("blocks " + path + ": " + err.Error() + ", starting anew")
		}
	}
	return r
}

// Record records e (its Time set if zero), unless the same target was
// refused less than Repeat ago.
func (r *Recorder) Record(e Event) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	e.Time = e.Time.Round(time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	ap := fmt.Sprintf("%s:%d", e.Addr, e.Port)
	if until, ok := r.ignore[ap]; ok && e.Kind == "tcp" {
		if e.Time.Before(until) {
			return
		}
		delete(r.ignore, ap)
	}
	k := e.key()
	prev, ok := r.last[k]
	r.last[k] = e.Time
	if len(r.last) > 2*MaxTargets {
		for k, t := range r.last {
			if e.Time.Sub(t) >= Repeat {
				delete(r.last, k)
			}
		}
	}
	if ok && e.Time.Sub(prev) < Repeat {
		return
	}
	r.state.Add(e)
	for c := range r.subs {
		select {
		case c <- Msg{Event: &e}:
		default:
		}
	}
	r.changed()
}

// changed saves the record SaveAfter from now, with what comes
// meanwhile; r.mu held.
func (r *Recorder) changed() {
	r.dirty = true
	if r.path == "" || r.timer != nil {
		return
	}
	r.timer = time.AfterFunc(SaveAfter, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.timer = nil
		r.save()
	})
}

// save writes the record if it changed; r.mu held.
func (r *Recorder) save() {
	if !r.dirty || r.path == "" {
		return
	}
	r.dirty = false
	b, err := encode(r.state)
	if err == nil {
		err = r.write(b)
	}
	if err != nil {
		r.log("blocks " + r.path + ": " + err.Error())
	}
}

// Ignore leaves out refused tcp flows to targets (address:port) for d:
// what vmchamp itself tries, as start's check that the machine keeps
// out of the LAN, is no block of the machine's.
func (r *Recorder) Ignore(targets []string, d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ignore == nil {
		r.ignore = map[string]time.Time{}
	}
	now := time.Now()
	for k, t := range r.ignore {
		if !t.After(now) {
			delete(r.ignore, k)
		}
	}
	for _, t := range targets {
		if len(r.ignore) < MaxTargets {
			r.ignore[t] = now.Add(d)
		}
	}
}

// State is a copy of the record.
func (r *Recorder) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state.Clone()
}

// Subscribe is a copy of the record and every change after it, until
// cancel.
func (r *Recorder) Subscribe() (State, <-chan Msg, func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := make(chan Msg, subBuffer)
	r.subs[c] = struct{}{}
	return r.state.Clone(), c, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if _, ok := r.subs[c]; ok {
			delete(r.subs, c)
			close(c)
		}
	}
}

// Clear empties the record, and its file at once.
func (r *Recorder) Clear() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state, r.last = &State{}, map[string]time.Time{}
	for c := range r.subs {
		select {
		case c <- Msg{Clear: true}:
		default:
		}
	}
	if r.path == "" {
		return nil
	}
	r.dirty = false
	return r.clear()
}

// Close saves what is not saved yet and ends the subscriptions.
func (r *Recorder) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	r.save()
	for c := range r.subs {
		delete(r.subs, c)
		close(c)
	}
}
