// Package mounts is the extra host directories a machine gets beside
// /work and its home: the setting mounts, in vmchamp's config (every
// machine) and in a project's settings. Each is live (the machine sees
// the host's directory as it is) and read-only unless it says rw; the
// read-only is the host side's (virtiofsd --readonly, a ro bind), so
// root in the machine cannot write either.
//
// A directory under the host user's home lands at the same place under
// the machine user's home (~/dotfiles: /home/<user>/dotfiles); one
// elsewhere under HostRoot (/srv/data: /vmchamp/host/srv/data).
//
// Refused (Resolve), by the path given and by its real path (symlinks
// followed), so that no link brings in what the list keeps out: /, the
// home and what holds it; ~/.ssh, ~/.gnupg, ~/.minisign, what lies in
// them or holds them; ~/.claude and ~/.config as a whole (what lies in
// them is fine); vmchamp's own dirs (config, cache, data: the machines'
// homes), what lies in them or holds them; the project directory, what
// lies in it or holds it.
package mounts

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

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
	VMHome  string // the machine user's home in the machine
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
	env := Env{Home: home, VMHome: p.VMHome(), Project: p.Dir}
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
}

// ErrMissing is Resolve's error for a directory that is not there.
var ErrMissing = errors.New("there is no such directory")

// Refusal is Resolve's error for a directory the list keeps out.
type Refusal struct{ msg string }

func (r *Refusal) Error() string { return r.msg }

// Resolve checks e and says where it lands: its real path must be a
// directory, and neither it nor the path as given may be a refused one
// (package doc).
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
		return Mount{}, errors.New("not a directory")
	}
	if err := refused(abs, real, env); err != nil {
		return Mount{}, err
	}
	return Mount{Entry: e, Host: real, Guest: Target(abs, env)}, nil
}

// Target is where the host directory abs lands in the machine: under
// the machine user's home what lies under the host user's, else under
// HostRoot.
func Target(abs string, env Env) string {
	if rel, err := filepath.Rel(env.Home, abs); err == nil && rel != "." && !strings.HasPrefix(rel, "../") && rel != ".." {
		return filepath.Join(env.VMHome, rel)
	}
	return HostRoot + abs
}

// refused says why the dir abs, real path real, may not be mounted.
func refused(abs, real string, env Env) error {
	type rule struct {
		dir  string
		in   bool   // what lies in dir is refused too
		what string // dir, for the error
	}
	h := env.Home
	rules := []rule{
		{h, false, "your home"},
		{filepath.Join(h, ".ssh"), true, "ssh's keys"},
		{filepath.Join(h, ".gnupg"), true, "GnuPG's keys"},
		{filepath.Join(h, ".minisign"), true, "minisign's keys"},
		{filepath.Join(h, ".claude"), false, "Claude's settings and credentials (a dir in it is fine)"},
		{filepath.Join(h, ".config"), false, "the config of all your programs (a dir in it is fine)"},
	}
	for _, o := range env.Own {
		rules = append(rules, rule{o, true, "vmchamp's own"})
	}
	if env.Project != "" {
		rules = append(rules, rule{env.Project, true, "the project directory, the machine's /work"})
	}
	for _, p := range []string{abs, real} {
		if p == "/" {
			return &Refusal{"refused: the root directory, a machine would see all of the host"}
		}
		for _, r := range rules {
			for _, d := range dirForms(r.dir) {
				switch {
				case p == d:
					return &Refusal{fmt.Sprintf("refused: %s is %s", d, r.what)}
				case project.Within(d, p):
					return &Refusal{fmt.Sprintf("refused: it holds %s, %s", d, r.what)}
				case r.in && project.Within(p, d):
					return &Refusal{fmt.Sprintf("refused: it lies in %s, %s", d, r.what)}
				}
			}
		}
	}
	return nil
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
// Resolve (its error names the entry, ErrMissing and *Refusal wrapped),
// and none in another one (by real path or by place in the machine).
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
			if project.Within(a.Host, b.Host) || project.Within(a.Guest, b.Guest) {
				return nil, &Error{Mount: a, Err: &Refusal{fmt.Sprintf("refused: it lies in %s, also mounted: mount only one of them", b.Path)}}
			}
		}
	}
	return out, nil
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
