package egress

// Timed rules (vmchamp filter add --for): allow rules for a while, kept
// apart from the rules file (that stays the user's) in vmchamp's own
// file beside it, a line each: the end in Unix seconds, then the rule.
// They go BEFORE the file's rules: a timed allow means "let this through
// now", so it wins over a deny of the file too. Each counts until its
// end by the wall clock, then not any more: netd drops it by itself, no
// command is needed (TimedFile goes by the clock at each decision).
// Only allows are timed; numbered t1, t2, … in the file's order among
// those still in force.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// statFile stats a timed rules file; a var for tests.
var statFile = os.Stat

// TimedRule is a rule of the timed rules file: its text and its end.
type TimedRule struct {
	Until time.Time // wall clock, whole seconds
	Text  string    // as ParseLine normalises it
}

// TimedHeader is the first line of a timed rules file.
const TimedHeader = "# vmchamp's timed rules (vmchamp filter add --for): the end in Unix seconds, then the rule. Written by vmchamp; vmchamp filter rm t1 ends one early."

// ParseTimed reads a timed rules file: "UNIXTIME rule" lines; comments,
// blank lines and lines that do not read so are left out.
func ParseTimed(b []byte) []TimedRule {
	var out []TimedRule
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		ts, text, ok := strings.Cut(l, " ")
		u, err := strconv.ParseInt(ts, 10, 64)
		text = strings.Join(strings.Fields(text), " ")
		if !ok || err != nil || u <= 0 || text == "" {
			continue
		}
		out = append(out, TimedRule{Until: time.Unix(u, 0), Text: text})
	}
	return out
}

// FormatTimed is the timed rules file of ts.
func FormatTimed(ts []TimedRule) []byte {
	var b strings.Builder
	b.WriteString(TimedHeader + "\n")
	for _, t := range ts {
		fmt.Fprintf(&b, "%d %s\n", t.Until.Unix(), t.Text)
	}
	return []byte(b.String())
}

// ActiveTimed are those of ts still in force at now, in order.
func ActiveTimed(ts []TimedRule, now time.Time) []TimedRule {
	var out []TimedRule
	for _, t := range ts {
		if t.Until.After(now) {
			out = append(out, t)
		}
	}
	return out
}

// TimedError is a timed rule that does not read with the groups as they
// are now (one removed since): it opens nothing.
type TimedError struct {
	Ref  string // t1, …
	Rule TimedRule
	Err  error
}

func (e TimedError) Error() string {
	return fmt.Sprintf("timed rule %s (%s): %v", e.Ref, e.Rule.Text, e.Err)
}

// TimedRef is the name of the i-th (from 0) timed rule in force: t1, ….
func TimedRef(i int) string { return "t" + strconv.Itoa(i+1) }

// ParseTimedRef reads a timed rule's name (t1, T2): its number from 1,
// 0 if s is none.
func ParseTimedRef(s string) int {
	n, ok := strings.CutPrefix(strings.ToLower(s), "t")
	if !ok {
		return 0
	}
	i, err := strconv.Atoi(n)
	if err != nil || i < 1 || strconv.Itoa(i) != n {
		return 0
	}
	return i
}

// CheckTimed is why the rule r may not be timed ("" : it may): only an
// allow is.
func CheckTimed(r Rule) error {
	if !r.Allow {
		return errors.New("only an allow is timed (a deny goes into the rules file: vmchamp filter add without --for)")
	}
	return nil
}

// WithTimed is rs with the timed rules ts in force at now before its
// rules (Rules.Timed), each read with rs's groups and numbered by its
// place among those in force (t1, …); one that does not read, or is no
// allow, is left out and is in errs (its number stays its own). rs
// itself does not change.
func (rs *Rules) WithTimed(ts []TimedRule, now time.Time) (out *Rules, errs []TimedError) {
	act := ActiveTimed(ts, now)
	if rs == nil {
		rs = &Rules{}
	}
	c := *rs
	c.timed, c.act = nil, nil
	for i, t := range act {
		r, err := rs.ParseLine(t.Text)
		if err == nil {
			err = CheckTimed(r)
		}
		if err != nil {
			errs = append(errs, TimedError{Ref: TimedRef(i), Rule: t, Err: err})
			continue
		}
		r.Timed, r.Until = i+1, t.Until
		c.timed = append(c.timed, r)
	}
	if len(c.timed) > 0 {
		c.act = append(slices.Clone(c.timed), rs.rules...)
	}
	return &c, errs
}

// Timed are the timed rules in force (WithTimed), in order (a copy).
func (rs *Rules) Timed() []Rule {
	if rs == nil {
		return nil
	}
	return slices.Clone(rs.timed)
}

// active is what decides: the timed rules, then the file's.
func (rs *Rules) active() []Rule {
	if rs == nil {
		return nil
	}
	if rs.act != nil {
		return rs.act
	}
	return rs.rules
}

// Ref is the rule's name as vmchamp filter numbers it: "3", or "t1" for
// a timed rule.
func (r *Rule) Ref() string {
	if r.Timed > 0 {
		return TimedRef(r.Timed - 1)
	}
	return strconv.Itoa(r.Num)
}

// Label is "rule 3", or "timed rule t1".
func (r *Rule) Label() string {
	if r.Timed > 0 {
		return "timed rule " + r.Ref()
	}
	return "rule " + r.Ref()
}

// TimedFile is the timed rules file at a path as netd goes by it: Apply
// puts those in force now before a set of rules. A file that is not
// there is none; one that does not read keeps what was read last.
type TimedFile struct {
	path string
	log  func(format string, a ...any)
	now  func() time.Time

	mu      sync.Mutex
	seen    stamp
	checked time.Time // when last looked at (refresh)
	list    []TimedRule
	failed  string
	base    *Rules // the rules out was made of
	key     string // the timed rules in force out has
	out     *Rules
	inUse   []TimedRule // those of key, for the log
}

// WatchTimed is the timed rules file at path; log (nil: nowhere) gets
// each one that comes into force or ends. A change of the file counts
// within checkEvery (a second).
func WatchTimed(path string, log func(format string, a ...any)) *TimedFile {
	if log == nil {
		log = func(string, ...any) {}
	}
	return &TimedFile{path: path, log: log, now: time.Now, seen: stamp{size: -1}}
}

// SetClock makes f go by now instead of time.Now: for tests.
func (f *TimedFile) SetClock(now func() time.Time) { f.now = now }

// refresh looks at the file at most once per checkEvery (a decision is
// a hot path: no stat, no read in between; the ends are kept in memory
// and go by the clock) and reads it again only if it changed: its mtime
// or size, or an mtime too recent to tell. f.mu held.
func (f *TimedFile) refresh(now time.Time) {
	if d := now.Sub(f.checked); !f.checked.IsZero() && d >= 0 && d < checkEvery {
		return
	}
	f.checked = now
	fi, err := statFile(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		f.seen, f.list, f.failed = stamp{}, nil, ""
		return
	}
	if err != nil {
		f.fail(err)
		return
	}
	st := stamp{true, fi.ModTime(), fi.Size()}
	if st.same(f.seen) && now.Sub(st.mod) >= checkEvery {
		return
	}
	b, err := readFile(f.path)
	if err != nil {
		f.fail(err)
		return
	}
	f.seen, f.list, f.failed = st, ParseTimed(b), ""
}

func (f *TimedFile) fail(err error) {
	if err.Error() != f.failed {
		f.failed = err.Error()
		f.log("timed rules %s: %v, keeping those read last", f.path, err)
	}
}

// Apply is rs with the timed rules in force now before its rules
// (Rules.WithTimed); the same *Rules as long as neither changes.
func (f *TimedFile) Apply(rs *Rules) *Rules {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	f.refresh(now)
	act := ActiveTimed(f.list, now)
	var kb strings.Builder
	for _, t := range act {
		fmt.Fprintf(&kb, "%d %s\n", t.Until.Unix(), t.Text)
	}
	key := kb.String()
	if f.out != nil && f.base == rs && f.key == key {
		return f.out
	}
	if key != f.key {
		f.logChanges(act, now)
	}
	out, errs := rs.WithTimed(act, now)
	if key != f.key {
		for _, e := range errs {
			f.log("%v: it opens nothing", e)
		}
	}
	f.base, f.key, f.out, f.inUse = rs, key, out, act
	return out
}

// logChanges logs the timed rules that came into force, changed their
// end, or ended (by the clock, or removed). f.mu held.
func (f *TimedFile) logChanges(act []TimedRule, now time.Time) {
	for _, t := range act {
		i := slices.IndexFunc(f.inUse, func(o TimedRule) bool { return o.Text == t.Text })
		switch {
		case i < 0:
			f.log("timed rule %s: in force until %s", t.Text, t.Until.Local().Format(time.RFC3339))
		case !f.inUse[i].Until.Equal(t.Until):
			f.log("timed rule %s: now until %s", t.Text, t.Until.Local().Format(time.RFC3339))
		}
	}
	for _, o := range f.inUse {
		if slices.ContainsFunc(act, func(t TimedRule) bool { return t.Text == o.Text }) {
			continue
		}
		if !o.Until.After(now) {
			f.log("timed rule %s: ended (its time was up at %s)", o.Text, o.Until.Local().Format(time.RFC3339))
		} else {
			f.log("timed rule %s: removed before its end", o.Text)
		}
	}
}
