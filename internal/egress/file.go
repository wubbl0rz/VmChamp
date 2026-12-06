package egress

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"
)

// checkEvery is how often File reads a file that looks unchanged (the
// same mtime and size), in case an edit kept both; readFile reads it.
var (
	checkEvery = time.Second
	readFile   = os.ReadFile
)

// stamp is what File tells a changed file by.
type stamp struct {
	exists bool
	mod    time.Time
	size   int64
}

func (s stamp) same(t stamp) bool {
	return s.exists == t.exists && s.mod.Equal(t.mod) && s.size == t.size
}

// File is WatchRules(path, srcs, log).Rules.
func File(path string, srcs []GroupSource, log func(format string, a ...any)) func() *Rules {
	return WatchRules(path, srcs, log).Rules
}

// RulesFile is the rules of a file as netd goes by them (WatchRules).
type RulesFile struct {
	path string
	srcs []GroupSource
	log  func(format string, a ...any)

	mu     sync.Mutex
	cur    *Rules
	read   time.Time         // when last read
	seen   stamp             // of the file last read
	sum    [sha256.Size]byte // of the file last parsed
	data   []byte            // the file last parsed
	revs   []uint64          // of srcs, when last parsed
	failed string            // the read error last logged
	errs   []error           // the errors of the file last parsed (its lines)
	// good is the last version without errors (data and mtime), nil:
	// none since netd started (or no file).
	good *goodVersion
}

type goodVersion struct {
	data []byte
	mod  time.Time
}

// FileState is how a file of rules or groups is gone by: Errors are
// those of the file as it is now (nil: none), its lines; Good the time
// (mtime) of the version in force, the last one without errors (zero:
// none, so a rules file denies everything, a groups file's groups are
// broken); Err: the file does not read now.
type FileState struct {
	Errors []error
	Good   time.Time
	Err    error
}

// WatchRules is the rules of the file at path, with the groups of srcs
// (Parse). Each call of Rules stats it: a new mtime or size, or an
// mtime within checkEvery (too close for its granularity), reads it at
// once, else it is read once per checkEvery; it is parsed again when
// its content (sha256) changed, or the revision of one of srcs (each
// call asks them: a group changed in another level counts at once,
// too). So an edit counts from the next request on. No file is no rules.
// A file with an error in any of its lines is not gone by at all: the
// last version without errors stays in force (read again with the
// groups of srcs as they are now, if it still reads so), or, if there
// was none since the start, nothing is allowed (FileState says which).
// A file that cannot be read keeps the rules in force too. Errors and
// reloads go to log (nil: nowhere), once per change.
func WatchRules(path string, srcs []GroupSource, log func(format string, a ...any)) *RulesFile {
	if log == nil {
		log = func(string, ...any) {}
	}
	return &RulesFile{path: path, srcs: srcs, log: log, cur: &Rules{}, seen: stamp{size: -1}}
}

// lineErrors are the errors of errs that are of a line of the file
// (not of another level's groups).
func lineErrors(errs []error) []error {
	var out []error
	for _, e := range errs {
		var le *LineError
		if errors.As(e, &le) && le.Line > 0 {
			out = append(out, e)
		}
	}
	return out
}

func (f *RulesFile) fail(err error) {
	if err.Error() != f.failed {
		f.failed = err.Error()
		f.log("rules %s: %v, keeping the rules in force (%s)", f.path, err, count(f.cur.Len()))
	}
}

func (f *RulesFile) reparse(levels []level) {
	l, errs := parse(f.data, levels, "")
	f.revs = l.revs
	for _, err := range errs {
		if lineOf(err) == 0 {
			f.log("rules %s: %v", f.path, err)
		}
	}
	f.errs = lineErrors(errs)
	if len(f.errs) == 0 {
		f.cur, f.good = l, &goodVersion{f.data, f.seen.mod}
		f.log("rules %s: %s", f.path, count(l.Len()))
		return
	}
	for _, err := range f.errs {
		f.log("rules %s: %v", f.path, err)
	}
	if f.good == nil {
		f.cur = &Rules{groups: l.groups, revs: l.revs}
		f.log("rules %s: the file has errors and none read without errors since netd started: nothing is allowed until it reads", f.path)
		return
	}
	// The last good version, with the groups as they are now if it
	// still reads so; else as it was.
	if g, gerrs := parse(f.good.data, levels, ""); len(lineErrors(gerrs)) == 0 {
		f.cur = g
	}
	f.log("rules %s: the file has errors: keeping the last good version (from %s, %s)", f.path, f.good.mod.Local().Format("15:04:05"), count(f.cur.Len()))
}

// Rules are the rules in force now.
func (f *RulesFile) Rules() *Rules {
	f.mu.Lock()
	defer f.mu.Unlock()
	levels := fetch(f.srcs)
	changed := !slices.Equal(f.revs, revsOf(levels))
	now := time.Now()
	fi, err := os.Stat(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		if !f.seen.same(stamp{}) || changed {
			if !f.seen.same(stamp{}) {
				f.log("rules %s: no file, nothing is allowed", f.path)
			}
			f.seen, f.data, f.failed, f.errs, f.good = stamp{}, nil, "", nil, nil
			f.cur, _ = parse(nil, levels, "")
			f.revs = f.cur.revs
		}
		return f.cur
	} else if err != nil {
		f.fail(err)
		return f.cur
	}
	st := stamp{true, fi.ModTime(), fi.Size()}
	if st.same(f.seen) && now.Sub(st.mod) >= checkEvery && now.Sub(f.read) < checkEvery {
		if changed {
			f.reparse(levels)
		}
		return f.cur
	}
	f.read = now
	b, err := readFile(f.path)
	if err != nil {
		f.fail(err)
		return f.cur
	}
	// The same mtime and size may still hide an edit.
	h := sha256.Sum256(b)
	if st.same(f.seen) && h == f.sum && !changed {
		return f.cur
	}
	f.seen, f.sum, f.data, f.failed = st, h, b, ""
	f.reparse(levels)
	return f.cur
}

// State is how the file is gone by now (it reads it first, as Rules).
func (f *RulesFile) State() FileState {
	f.Rules()
	f.mu.Lock()
	defer f.mu.Unlock()
	s := FileState{Errors: slices.Clone(f.errs)}
	if f.good != nil {
		s.Good = f.good.mod
	}
	if f.failed != "" {
		s.Err = errors.New(f.failed)
	}
	return s
}

// lineOf is the line of a LineError, 0 for any other error.
func lineOf(err error) int {
	var le *LineError
	if errors.As(err, &le) {
		return le.Line
	}
	return 0
}

func revsOf(levels []level) []uint64 {
	var rs []uint64
	for _, l := range levels {
		rs = append(rs, l.rev)
	}
	return rs
}

// count is "1 rule" or "n rules".
func count(n int) string {
	if n == 1 {
		return "1 rule"
	}
	return strconv.Itoa(n) + " rules"
}
