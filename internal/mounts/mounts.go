// Package mounts is the extra host directories a machine gets beside
// /work and its home: the setting mounts, in vmchamp's config (every
// machine) and in a project's settings. Each is live (the machine sees
// the host's directory as it is) and read-only unless it says rw; the
// read-only is the host side's (virtiofsd --readonly, a ro bind), so
// root in the machine cannot write either.
//
// All of them land under HostRoot, at their host path as given
// (~/dotfiles: /vmchamp/host/home/<user>/dotfiles, /srv/data:
// /vmchamp/host/srv/data), apart from the machine's own dirs.
//
// Sensitive dirs are mounted, after a warning (Mount.Warning, which add
// asks about): checked by the path given and by its real path (symlinks
// followed), so that a link hides none of them: /, the home and what
// holds it; ~/.ssh, ~/.gnupg, ~/.minisign and other credential dirs
// (~/.aws, ~/.kube, ~/.config/gh, ...), what lies in them or holds
// them; ~/.claude and ~/.config as a whole (what lies in them is fine);
// vmchamp's own dirs (config, cache, data: the machines' disks and
// homes, the root key), what lies in them or holds them. Refused is
// only what cannot work: the project directory or a dir in it (it is
// /work already), a file, a mount in another one of the same mode
// (ResolveAll).
package mounts

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// HostRoot is where a directory outside the host user's home lands in
// the machine: HostRoot + its host path.
const HostRoot = "/vmchamp/host"

// Entry is one item of a mounts list: a host directory as the user gave
// it (~/ kept, cleaned) and whether the machine may write in it.
type Entry struct {
	Path string
	RW   bool
}

// String is e as the list has it: the path, ":rw" if it is rw.
func (e Entry) String() string {
	if e.RW {
		return e.Path + ":rw"
	}
	return e.Path
}

// Parse reads one entry: an absolute path or one starting with ~/,
// optionally ending in :rw (or :ro, the default).
func Parse(s string) (Entry, error) {
	s = strings.TrimSpace(s)
	var e Entry
	switch {
	case strings.HasSuffix(s, ":rw"):
		e.RW, s = true, strings.TrimSuffix(s, ":rw")
	case strings.HasSuffix(s, ":ro"):
		s = strings.TrimSuffix(s, ":ro")
	}
	if s == "" {
		return Entry{}, errors.New("empty path")
	}
	if i := strings.IndexFunc(s, badRune); i >= 0 {
		return Entry{}, fmt.Errorf("%q: no %q in a mount's path (nor a comma, colon, quote, backslash or space)", s, s[i:i+1])
	}
	switch {
	case s == "~" || strings.HasPrefix(s, "~/"):
		rest := filepath.Clean("/" + strings.TrimPrefix(s, "~"))
		if rest == "/" {
			s = "~"
		} else {
			s = "~" + rest
		}
	case filepath.IsAbs(s):
		s = filepath.Clean(s)
	default:
		return Entry{}, fmt.Errorf("%q: want an absolute path or one starting with ~/", s)
	}
	e.Path = s
	return e, nil
}

// badRune is a character a mount's path may not have: the lists'
// separators (comma, colon), what the guest's mount script and the
// engines' bind syntax would take apart, quotes, spaces and controls.
func badRune(r rune) bool {
	return r == ',' || r == ':' || r == '"' || r == '\'' || r == '\\' || unicode.IsSpace(r) || unicode.IsControl(r)
}

// ParseList reads a list: entries by commas, spaces around them ignored.
// A path given twice is refused.
func ParseList(v string) ([]Entry, error) {
	var es []Entry
	for _, f := range strings.Split(v, ",") {
		if strings.TrimSpace(f) == "" {
			continue
		}
		e, err := Parse(f)
		if err != nil {
			return nil, err
		}
		if Index(es, e.Path) >= 0 {
			return nil, fmt.Errorf("%s is in the list twice", e.Path)
		}
		es = append(es, e)
	}
	return es, nil
}

// FormatList is es as ParseList reads it, by commas, "" for none: the
// text of a list in the settings files (tomlkv.List).
func FormatList(es []Entry) string {
	s := make([]string, len(es))
	for i, e := range es {
		s[i] = e.String()
	}
	return strings.Join(s, ",")
}

// Index is the index of the entry of path in es, -1 if none.
func Index(es []Entry, path string) int {
	return slices.IndexFunc(es, func(e Entry) bool { return e.Path == path })
}

// Expand is e's path with ~ as home.
func (e Entry) Expand(home string) string {
	if e.Path == "~" {
		return home
	}
	if strings.HasPrefix(e.Path, "~/") {
		return filepath.Join(home, e.Path[2:])
	}
	return e.Path
}

// Env is what Resolve checks against and places by.
type Env struct {
	Home    string // the host user's home
	Project string // the project directory, "" for none (scratch)
	// Own are vmchamp's own dirs: config, cache, data.
	Own []string
}

// EnvOf is the Env of p's machine on this host.
func EnvOf(p *project.Project) (Env, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Env{}, err
	}
	env := Env{Home: home, Project: p.Dir}
	for _, d := range []func() (string, error){project.ConfigDir, project.CacheDir, project.DataDir} {
		o, err := d()
		if err != nil {
			return Env{}, err
		}
		env.Own = append(env.Own, o)
	}
	return env, nil
}

// Mount is an entry resolved for a machine.
type Mount struct {
	Entry
	// Global: from vmchamp's config, not the project's settings.
	Global bool
	// Host is the directory's real path (no symlink in it), which is
	// mounted; Guest where it lands in the machine.
	Host, Guest string
	// Warning says what sensitive dir it is or holds, "" if none (the
	// package doc); add asks about it. Linked: only its real path is
	// one (a symlink leads there), which start warns of.
	Warning string
	Linked  bool
}

// ErrMissing is Resolve's error for a directory that is not there.
var ErrMissing = errors.New("there is no such directory")

// Refusal is Resolve's error for a directory that cannot be mounted.
type Refusal struct{ msg string }

func (r *Refusal) Error() string { return r.msg }

// Resolve checks e and says where it lands: its real path must be a
// directory, not the project's nor one in it; a sensitive one gets its
// Warning (package doc).
func Resolve(e Entry, env Env) (Mount, error) {
	abs := e.Expand(env.Home)
	real, err := filepath.EvalSymlinks(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return Mount{}, ErrMissing
	}
	if err != nil {
		return Mount{}, err
	}
	fi, err := os.Stat(real)
	if err != nil {
		return Mount{}, err
	}
	if !fi.IsDir() {
		return Mount{}, &Refusal{fmt.Sprintf("only directories can be mounted; mount the one it is in: vmchamp mounts add %s", filepath.Dir(e.Path))}
	}
	if env.Project != "" {
		for _, p := range []string{abs, real} {
			for _, d := range dirForms(env.Project) {
				if p == d || project.Within(p, d) {
					return Mount{}, &Refusal{"refused: it is the project directory or in it, the machine's /work already"}
				}
			}
		}
	}
	m := Mount{Entry: e, Host: real, Guest: Target(abs)}
	m.Warning = sensitive(abs, env)
	if m.Warning == "" && real != abs {
		if m.Warning = sensitive(real, env); m.Warning != "" {
			m.Linked = true
			m.Warning = fmt.Sprintf("its real path is %s (a symlink leads there): %s", tilde(real, env.Home), m.Warning)
		}
	}
	return m, nil
}

// tilde is path with the home as ~.
func tilde(path, home string) string {
	if path == home {
		return "~"
	}
	if project.Within(path, home) {
		return "~" + strings.TrimPrefix(path, home)
	}
	return path
}

// Target is where the host directory abs lands in the machine: HostRoot
// and abs.
func Target(abs string) string {
	return HostRoot + filepath.Clean(abs)
}

// sensitive says what sensitive dir p is, lies in or holds, "" if none.
func sensitive(p string, env Env) string {
	type rule struct {
		dir  string
		in   bool   // what lies in dir is sensitive too
		what string // dir, for the warning
	}
	h := env.Home
	rules := []rule{
		{h, false, "your home, with all your keys and tokens"},
		{filepath.Join(h, ".ssh"), true, "ssh's keys"},
		{filepath.Join(h, ".gnupg"), true, "GnuPG's keys"},
		{filepath.Join(h, ".minisign"), true, "minisign's keys"},
		{filepath.Join(h, ".claude"), false, "Claude's settings and credentials (a dir in it would be fine)"},
		{filepath.Join(h, ".config"), false, "the config of all your programs, with their tokens (a dir in it would be fine)"},
		{filepath.Join(h, ".aws"), true, "AWS's credentials"},
		{filepath.Join(h, ".azure"), true, "Azure's credentials"},
		{filepath.Join(h, ".kube"), true, "Kubernetes' credentials"},
		{filepath.Join(h, ".docker"), true, "Docker's registry credentials"},
		{filepath.Join(h, ".password-store"), true, "pass's passwords"},
		{filepath.Join(h, ".mozilla"), true, "Firefox's passwords and cookies"},
		{filepath.Join(h, ".local", "share", "keyrings"), true, "the desktop's keyrings"},
		{filepath.Join(h, ".config", "gh"), true, "GitHub CLI's token"},
		{filepath.Join(h, ".config", "gcloud"), true, "Google Cloud's credentials"},
	}
	for _, o := range env.Own {
		rules = append(rules, rule{o, true, "vmchamp's own (the machines' disks and homes, the root key)"})
	}
	if p == "/" {
		return "it is the root directory: a machine sees all of the host"
	}
	for _, r := range rules {
		for _, d := range dirForms(r.dir) {
			switch {
			case p == d:
				return fmt.Sprintf("it is %s, %s", tilde(d, h), r.what)
			case project.Within(d, p):
				return fmt.Sprintf("it holds %s, %s", tilde(d, h), r.what)
			case r.in && project.Within(p, d):
				return fmt.Sprintf("it lies in %s, %s", tilde(d, h), r.what)
			}
		}
	}
	return ""
}

// dirForms are d and its real path (as far as it is there), cleaned.
func dirForms(d string) []string {
	d = filepath.Clean(d)
	r, err := project.RealPath(d)
	if err != nil || r == d {
		return []string{d}
	}
	return []string{d, r}
}

// Merge is the global entries and the project's: a path in both takes
// the project's entry. Order: global first, as given.
func Merge(global, own []Entry) []Mount {
	var ms []Mount
	for _, e := range global {
		if Index(own, e.Path) < 0 {
			ms = append(ms, Mount{Entry: e, Global: true})
		}
	}
	for _, e := range own {
		ms = append(ms, Mount{Entry: e})
	}
	return ms
}

// ResolveAll resolves ms (Merge's) for a machine of env: each by
// Resolve (its error names the entry, ErrMissing and *Refusal wrapped).
// A mount in another one (by real path) is refused if it has the same
// mode (it is there already) or is read-only in a rw one (root in a vm
// would write it through the outer one); a rw one in a read-only one
// is fine, if it lies in it in the machine at the same place, or not in
// it there at all. In the order to mount: outer ones first.
func ResolveAll(ms []Mount, env Env) ([]Mount, error) {
	out := make([]Mount, 0, len(ms))
	for _, m := range ms {
		r, err := Resolve(m.Entry, env)
		if err != nil {
			return nil, &Error{Mount: m, Err: err}
		}
		r.Global = m.Global
		out = append(out, r)
	}
	for _, a := range out {
		for _, b := range out {
			if a.Path == b.Path {
				continue
			}
			if err := nested(a, b); err != nil {
				return nil, &Error{Mount: a, Err: err}
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Mount) int { return strings.Compare(a.Guest, b.Guest) })
	return out, nil
}

// nested says why a cannot be mounted beside b, nil if it can.
func nested(a, b Mount) error {
	hostIn := a.Host == b.Host || project.Within(a.Host, b.Host)
	guestIn := a.Guest == b.Guest || project.Within(a.Guest, b.Guest)
	switch {
	case !hostIn && !guestIn:
		return nil
	case hostIn && a.RW == b.RW:
		return &Refusal{fmt.Sprintf("refused: it is in %s already (%s too)", b.Path, rwText(b.RW))}
	case hostIn && !a.RW:
		return &Refusal{fmt.Sprintf("refused: read-only in %s, which is rw: root in the machine could write it there; make %s read-only, or this one rw", b.Path, b.Path)}
	case guestIn && (!hostIn || strings.TrimPrefix(a.Guest, b.Guest) != strings.TrimPrefix(a.Host, b.Host)):
		return &Refusal{fmt.Sprintf("refused: in the machine it lies in %s, on the host elsewhere (a symlink): mount only one of them", b.Path)}
	}
	return nil
}

func rwText(rw bool) string {
	if rw {
		return "rw"
	}
	return "read-only"
}

// Error is ResolveAll's error for one mount.
type Error struct {
	Mount Mount
	Err   error
}

func (e *Error) Error() string {
	return fmt.Sprintf("mount %s: %v", e.Mount.Path, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

// Volume is m as the backends take it: host:guest, :ro unless rw.
func (m Mount) Volume() string {
	v := m.Host + ":" + m.Guest
	if !m.RW {
		v += ":ro"
	}
	return v
}

// Volumes are the volumes of ms (Volume).
func Volumes(ms []Mount) []string {
	vs := make([]string, len(ms))
	for i, m := range ms {
		vs[i] = m.Volume()
	}
	return vs
}

// Key is what a machine records of ms (its label mounts): their
// volumes, sorted, by commas; "" for none. Another key is another set
// of mounts: a vm takes it at its next start, a container is replaced.
func Key(ms []Mount) string {
	vs := Volumes(ms)
	slices.Sort(vs)
	return strings.Join(vs, ",")
}

// Reals are the real paths of entries (by Entry.Path) as they were when
// the entry was added, or when a start first mounted it. A machine that
// writes a dir on a mount's way (another project's dir, a rw mount) can
// put a symlink there and so point the mount at any host dir: Pin
// refuses a mount whose real path is no longer the recorded one, as
// start does for the project dir.
type Reals map[string]string

// LoadReals reads the record at path; none there is an empty one.
func LoadReals(path string) (Reals, error) {
	r := Reals{}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &r); err != nil || r == nil {
		return nil, fmt.Errorf("%s is broken (%v): remove it, the next start records the mounts anew", path, err)
	}
	return r, nil
}

// SaveReals writes r to path, or removes path if r is empty.
func SaveReals(path string, r Reals) error {
	if len(r) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fsutil.WriteFile(path, append(b, '\n'), 0o600)
}

// Moved is Pin's error: Mount's real path is no longer Was.
type Moved struct {
	Mount Mount
	Was   string
}

func (e *Moved) Error() string {
	return fmt.Sprintf("mount %s now leads to %s, but it led to %s when it was added (a symlink on the way changed): refused, put the link back", e.Mount.Path, e.Mount.Host, e.Was)
}

// Pin checks the mounts of ms with Global == global against rec: one
// whose real path is not the recorded one is a *Moved; one rec lacks is
// recorded (added says so, to save rec).
func Pin(ms []Mount, rec Reals, global bool) (added bool, err error) {
	for _, m := range ms {
		if m.Global != global {
			continue
		}
		was, ok := rec[m.Path]
		switch {
		case !ok:
			rec[m.Path], added = m.Host, true
		case was != m.Host:
			return added, &Moved{Mount: m, Was: was}
		}
	}
	return added, nil
}
