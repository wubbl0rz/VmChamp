package egress

// The user's global groups (a file of group blocks only, read by
// GlobalSource) and sources that read files and follow their changes
// (Watched): netd asks its sources at every decision, so they stat
// their files (a change counts at once), read them at most once per
// checkEvery otherwise, and keep what they read.

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

// CheckGroupName tells why name (with its @) cannot be a group's name:
// not @ and letters, digits, - or _, or a reserved word; nil: it can.
// One of vmchamp's names is not refused: the user's group hides
// vmchamp's (Hidden).
func CheckGroupName(name string) error {
	switch {
	case reservedWords[name]:
		return reservedError(name)
	case !groupName(name):
		return fmt.Errorf("%s: a group's name is @ and lower case letters, digits, - or _ (@office)", name)
	}
	return nil
}

// CheckGroup reads g's entries as a rule would (CheckGroupName aside):
// what it holds, and every error of it (none: usable).
func CheckGroup(g Group) (GroupKind, []error) {
	g.Broken = ""
	rg, ges := compileGroup(g, nil, nil, nil)
	var errs []error
	for _, ge := range ges {
		errs = append(errs, errors.New(ge.msg))
	}
	return rg.Kind, errs
}

// ParseGroups reads a file of group blocks only (the global groups:
// group @x, its include lines, then its exclude lines, comments), as
// the rules file has them; origin is its groups' Origin. A group with an
// error is given Broken (it never opens anything); the errors say the
// line. A rule in it is an error. A collision with another level is
// not seen here, but when a rules file is read with it (Parse).
func ParseGroups(b []byte, origin string) ([]Group, []error) {
	lines := strings.Split(string(b), "\n")
	var ruleErrs []*LineError
	for i, l := range lines {
		t, _, _ := strings.Cut(l, "#")
		t = strings.TrimSpace(t)
		if f := strings.Fields(t); len(f) > 0 && (f[0] == "allow" || f[0] == "deny") {
			ruleErrs = append(ruleErrs, &LineError{Line: i + 1, Text: t, Msg: "a rule: this file has only groups (group @name and its include and exclude lines); rules go in a project's rules file (vmchamp filter)"})
			lines[i] = ""
		}
	}
	rs, errs := parse([]byte(strings.Join(lines, "\n")), nil)
	for _, e := range ruleErrs {
		errs = append(errs, e)
	}
	slices.SortStableFunc(errs, func(a, b error) int {
		var la, lb *LineError
		errors.As(a, &la)
		errors.As(b, &lb)
		if la == nil || lb == nil {
			return 0
		}
		return la.Line - lb.Line
	})
	var gs []Group
	for _, rg := range rs.groups.byName {
		if rg.Origin != OriginProject {
			continue
		}
		g := rg.Group
		g.Origin, g.Broken = origin, rg.broken
		g.Include, g.Exclude = slices.Clone(g.Include), slices.Clone(g.Exclude)
		gs = append(gs, g)
	}
	slices.SortFunc(gs, func(a, b Group) int { return a.Line - b.Line })
	for i := range gs {
		gs[i].Line = 0 // the project's only (Group.Line)
	}
	return gs, errs
}

// FormatGroups writes gs as group blocks, as ParseGroups reads them
// (without comments): each with its includes, then its excludes, a
// blank line after each.
func FormatGroups(gs []Group) string {
	var b strings.Builder
	for i, g := range gs {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("group " + g.Name + "\n")
		for _, e := range g.Include {
			b.WriteString("  include " + e + "\n")
		}
		for _, e := range g.Exclude {
			b.WriteString("  exclude " + e + "\n")
		}
	}
	return b.String()
}

// LoadGroupsFile reads the groups file at path (ParseGroups) with its
// groups of origin: no file is no groups and no error; err: it does not
// read (then no groups); errs: its lines with errors (path is not in
// them).
func LoadGroupsFile(path, origin string) (groups []Group, errs []error, err error) {
	b, err := readFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	gs, errs := ParseGroups(b, origin)
	return gs, errs, nil
}

// GlobalSource is the user's global groups at path (OriginGlobal), read
// again when the file changes (Watched, with its mtime and size looked
// at on every call: a change counts at once). A file that does not read
// gives no groups and an error (rules with a group no level defines are
// broken then). A file with an error in any of its lines is not gone by
// at all: the groups of its last version without errors stay (the
// error says so), or, if there was none since the start, all of its
// groups are broken. No file is no groups.
func GlobalSource(path string) *GlobalGroups {
	g := &GlobalGroups{path: path}
	g.w = &watched{stat: func() (string, time.Time) { return statKey(path) }, key: func() string { return fileKey(path) }, load: g.load}
	return g
}

// GlobalGroups is the GroupSource of the user's global groups file
// (GlobalSource).
type GlobalGroups struct {
	path string
	w    *watched

	// Under w's lock (load).
	good    []Group   // of the last version without errors
	goodMod time.Time // its mtime; zero: none
	errs    []error   // of the file as it is now
}

func (g *GlobalGroups) Groups() ([]Group, uint64, error) { return g.w.Groups() }

// State is how the file is gone by now (it looks at it first).
func (g *GlobalGroups) State() FileState {
	_, _, err := g.w.Groups()
	g.w.mu.Lock()
	defer g.w.mu.Unlock()
	s := FileState{Errors: slices.Clone(g.errs), Good: g.goodMod}
	if len(g.errs) == 0 && err != nil {
		s.Err = err
	}
	return s
}

func (g *GlobalGroups) load() ([]Group, error) {
	var mod time.Time
	if fi, err := os.Stat(g.path); err == nil {
		mod = fi.ModTime()
	}
	gs, errs, err := LoadGroupsFile(g.path, OriginGlobal)
	g.errs = errs
	if err != nil {
		return nil, fmt.Errorf("the global groups (%s) do not read: %v", g.path, err)
	}
	if len(errs) == 0 {
		g.good, g.goodMod = gs, mod
		return gs, nil
	}
	what := "the global groups (" + g.path + ")"
	if !g.goodMod.IsZero() {
		return g.good, &GroupsFileError{What: what, Errs: errs, Kept: g.goodMod}
	}
	for i := range gs {
		gs[i].Broken = cmp.Or(gs[i].Broken, BrokenByErrors)
	}
	return gs, &GroupsFileError{What: what, Errs: errs}
}

// BrokenByErrors is why a group of a groups file with errors is broken
// (Group.Broken) when no version of it without errors was read.
const BrokenByErrors = "its file has errors"

// GroupsFileError is the error of a level of groups whose file (or one
// of its files) has errors (Errs, with their lines): its last good
// version is in force (Kept: its mtime), or (Kept zero) none was read
// since the start, so its groups are broken. The text says it as netd
// does; vmchamp asks the machine's netd (State) instead.
type GroupsFileError struct {
	What string // "the global groups (path)"
	Errs []error
	Kept time.Time
	// Partial: a level of several files (the features), of which those
	// that read give their groups when none is kept.
	Partial bool
}

// Broken is what the error means for the level's groups, without the
// errors: what is in force.
func (e *GroupsFileError) Broken() string {
	switch {
	case !e.Kept.IsZero():
		return fmt.Sprintf("netd keeps its last good version (from %s)", e.Kept.Local().Format("15:04"))
	case e.Partial:
		return "the groups of those that do not read count as broken until they read"
	}
	return "and none read without errors since netd started: its groups count as broken until it reads"
}

func (e *GroupsFileError) Error() string {
	msgs := make([]string, len(e.Errs))
	for i, x := range e.Errs {
		msgs[i] = x.Error()
	}
	return fmt.Sprintf("%s: %s: the file has errors, %s", e.What, strings.Join(msgs, "; "), e.Broken())
}

// statKey is what tells a change of the file at path cheaply: whether
// it is there, its mtime and size; and its mtime.
func statKey(path string) (string, time.Time) {
	fi, err := os.Stat(path)
	if err != nil {
		return "error " + err.Error(), time.Time{}
	}
	return fmt.Sprintf("%d %d", fi.ModTime().UnixNano(), fi.Size()), fi.ModTime()
}

// fileKey is what tells a change of the file at path: its content's
// sha256 (it is small), or why it does not read.
func fileKey(path string) string {
	b, err := readFile(path)
	if err != nil {
		return "error " + err.Error()
	}
	h := sha256.Sum256(b)
	return string(h[:])
}

// Watched is a GroupSource of what load gives: on every call it asks
// stat (cheap: a file's or a directory's mtime and size; nil: none),
// and when that changed, or its time is within checkEvery of now (too
// close for the granularity), or else at most once per checkEvery, key
// (dearer: a file's content hash); it loads again when the key changed.
// Its revision goes up when what load gives (groups or error) changed.
func Watched(stat func() (string, time.Time), key func() string, load func() ([]Group, error)) GroupSource {
	return &watched{stat: stat, key: key, load: load}
}

type watched struct {
	stat func() (string, time.Time)
	key  func() string
	load func() ([]Group, error)

	mu      sync.Mutex
	checked time.Time
	loaded  bool
	st      string
	k       string
	groups  []Group
	err     error
	rev     uint64
}

func (w *watched) Groups() ([]Group, uint64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	st, mod := "", time.Time{}
	if w.stat != nil {
		st, mod = w.stat()
	}
	if w.loaded && st == w.st && now.Sub(mod) >= checkEvery && now.Sub(w.checked) < checkEvery {
		return w.groups, w.rev, w.err
	}
	w.checked, w.st = now, st
	k := w.key()
	if w.loaded && k == w.k {
		return w.groups, w.rev, w.err
	}
	gs, err := w.load()
	if !w.loaded || !reflect.DeepEqual(gs, w.groups) || errText(err) != errText(w.err) {
		w.rev++
	}
	w.loaded, w.k, w.groups, w.err = true, k, gs, err
	return w.groups, w.rev, w.err
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
