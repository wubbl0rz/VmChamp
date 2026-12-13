// Package asks keeps what a machine asked for (askrule): an agent in a
// filtered machine asks for a network rule with vmchamp-info filter ask,
// the bridge on the host records it here, and the user decides in
// vmchamp filter (allow until stop, allow always, deny). One file per
// project (project.AskFile), JSON, written whole under a lock.
//
// The machine is not trusted: the bridge checks a rule before it gets
// here (egress.Rule.Wide, the network mode), and only the host writes
// a decision. File keeps at most MaxOpen open asks, one per rule, and a
// denied rule is not asked again for DeniedFor.
package asks

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// The states of an ask.
const (
	Open    = "open"
	Allowed = "allowed"
	Denied  = "denied"
)

// MaxOpen is how many asks may be open at once: one more is refused
// (ErrFull) until the user decided some.
const MaxOpen = 10

// DeniedFor is how long a denied rule is not asked for again: a short
// brake on an agent asking again at once (user, 2026-12-12).
const DeniedFor = 5 * time.Minute

// keepFor is how long a decided ask stays in the file (the last one
// always stays, for vmchamp-info filter ask --status).
const keepFor = time.Hour

// NoteUntilStop ends the note of a rule allowed until the machine stops
// ("asked by NAME · until stop"): StopRules takes such rules out again.
const NoteUntilStop = " · until stop"

// Note is the note of a rule allowed on an ask of machine name.
func Note(name string, untilStop bool) string {
	n := "asked by " + name
	if untilStop {
		n += NoteUntilStop
	}
	return n
}

// StripUntilStop is the rules file b without the rules allowed until the
// machine stops (their note Note(name, true), on or off), and those
// rules' lines. Every other line stays as it is.
func StripUntilStop(b []byte) ([]byte, []string) {
	if len(b) == 0 {
		return b, nil
	}
	lines := strings.SplitAfter(string(b), "\n")
	var out strings.Builder
	var gone []string
	for _, l := range lines {
		if untilStopLine(l) {
			gone = append(gone, strings.TrimRight(l, "\n"))
			continue
		}
		out.WriteString(l)
	}
	if gone == nil {
		return b, nil
	}
	return []byte(out.String()), gone
}

// untilStopLine tells whether l is an allow rule noted as allowed until
// the machine stops.
func untilStopLine(l string) bool {
	i := strings.LastIndexByte(l, '#')
	if i < 0 {
		return false
	}
	note := strings.TrimSpace(l[i+1:])
	body := strings.TrimSpace(l[:i])
	body = strings.TrimSpace(strings.TrimPrefix(body, "#"))
	return strings.HasPrefix(note, "asked by ") && strings.HasSuffix(note, NoteUntilStop) &&
		strings.HasPrefix(strings.ToLower(body), "allow ")
}

// Ask is one ask: the rule (as egress writes it), why (from the agent,
// cleaned and cut by the bridge), and what became of it.
type Ask struct {
	Rule      string    `json:"rule"`
	Key       string    `json:"key,omitempty"` // the rule's egress.Rule.Key
	Why       string    `json:"why,omitempty"`
	Asked     time.Time `json:"asked"`
	State     string    `json:"state"`
	Decided   time.Time `json:"decided,omitzero"`
	UntilStop bool      `json:"until_stop,omitempty"` // allowed until the machine stops
}

// File is the asks of a project: the open ones and those decided
// lately, oldest first.
type File struct {
	Asks []Ask `json:"asks"`
}

// ErrFull: MaxOpen asks are open; the user decides some first.
var ErrFull = fmt.Errorf("%d asks are open, the most there may be", MaxOpen)

// DeniedError: the rule was denied lately.
type DeniedError struct{ Until time.Time }

func (e *DeniedError) Error() string {
	return "denied lately; not asked again before " + e.Until.Format("15:04")
}

// Opens are the open asks, oldest first.
func (f *File) Opens() []Ask {
	var out []Ask
	for _, a := range f.Asks {
		if a.State == Open {
			out = append(out, a)
		}
	}
	return out
}

// open is the open ask of the rule with key, nil if none.
func (f *File) open(key string) *Ask {
	for i := range f.Asks {
		if f.Asks[i].State == Open && f.Asks[i].key() == key {
			return &f.Asks[i]
		}
	}
	return nil
}

// Last is the newest ask, nil if none.
func (f *File) Last() *Ask {
	if len(f.Asks) == 0 {
		return nil
	}
	return &f.Asks[len(f.Asks)-1]
}

// Of is the newest ask of the rule with key (egress.Rule.Key), nil if
// none.
func (f *File) Of(key string) *Ask {
	for i := len(f.Asks) - 1; i >= 0; i-- {
		if f.Asks[i].key() == key {
			return &f.Asks[i]
		}
	}
	return nil
}

// key is a's Key, its rule if it has none.
func (a *Ask) key() string {
	if a.Key != "" {
		return a.Key
	}
	return a.Rule
}

// Add records an ask of rule (checked already), key its egress.Rule.Key,
// at now: new reports whether it is new (the same rule asked again
// while open, written in any way, is the same ask). A DeniedError if
// the rule was denied less than DeniedFor ago, written in any way;
// ErrFull if MaxOpen asks are open.
func (f *File) Add(rule, key, why string, now time.Time) (a Ask, new bool, err error) {
	f.prune(now)
	if o := f.open(key); o != nil {
		return *o, false, nil
	}
	if l := f.Of(key); l != nil && l.State == Denied && now.Sub(l.Decided) < DeniedFor {
		return Ask{}, false, &DeniedError{Until: l.Decided.Add(DeniedFor)}
	}
	if len(f.Opens()) >= MaxOpen {
		return Ask{}, false, ErrFull
	}
	a = Ask{Rule: rule, Key: key, Why: why, Asked: now, State: Open}
	f.Asks = append(f.Asks, a)
	return a, true, nil
}

// Decide records the user's answer to the open ask of rule asked at
// asked (the ask the user saw: one asked again after a stop is another):
// allowed (until the machine stops or always) or denied. False if no
// such ask is open.
func (f *File) Decide(rule string, asked time.Time, allowed, untilStop bool, now time.Time) bool {
	var o *Ask
	for i := range f.Asks {
		if a := &f.Asks[i]; a.State == Open && a.Rule == rule && a.Asked.Equal(asked) {
			o = a
			break
		}
	}
	if o == nil {
		return false
	}
	o.State, o.Decided, o.UntilStop = Denied, now, false
	if allowed {
		o.State, o.UntilStop = Allowed, untilStop
	}
	f.prune(now)
	return true
}

// Drop ends the open asks without an answer (the machine stopped): they
// go. True if there was one.
func (f *File) Drop() bool {
	n := len(f.Asks)
	f.Asks = slices.DeleteFunc(f.Asks, func(a Ask) bool { return a.State == Open })
	return len(f.Asks) != n
}

// prune drops decided asks older than keepFor, all but the newest.
func (f *File) prune(now time.Time) {
	last := len(f.Asks) - 1
	var out []Ask
	for i, a := range f.Asks {
		if a.State == Open || i == last || now.Sub(a.Decided) < keepFor {
			out = append(out, a)
		}
	}
	f.Asks = out
}

// maxFile bounds what Read reads.
const maxFile = 256 << 10

// Read reads the file at path; a missing one is empty.
func Read(path string) (File, error) {
	var f File
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return f, nil
	case err != nil:
		return f, err
	case len(b) > maxFile:
		return f, fmt.Errorf("%s: more than %d bytes", path, maxFile)
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return File{}, fmt.Errorf("%s: %v", path, err)
	}
	return f, nil
}

// Update reads the file at path, changes it with fn and writes it back,
// all under a lock (path+".lock"), so the bridge and vmchamp filter never
// lose each other's changes. fn's error writes nothing.
func Update(path string, fn func(*File) error) error {
	unlock, err := lock(path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	f, err := Read(path)
	if err != nil {
		return err
	}
	if err := fn(&f); err != nil {
		return err
	}
	b, err := json.MarshalIndent(&f, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFile(path, append(b, '\n'), 0o600)
}
