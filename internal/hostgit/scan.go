package hostgit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// A mounted project's .git is the machine's to write, and the user's own
// git on the host runs what is there: hooks, and programs its config
// names. Scan lists those entries so that vmchamp can say when they are
// new or changed (Diff): a program in the machine may have planted them.

// Entry is one thing in a project's .git that makes git on the host run
// a program (or read config the scan cannot follow).
type Entry struct {
	// File is where, relative to the project dir, with "/": ".git/config",
	// ".git/hooks/post-checkout".
	File string
	// Key is the config key as git names it (section and name lowercase);
	// "" for a file that is an entry itself (a hook, info/attributes).
	Key string
	// Value is the key's value (values, joined with "; ", if it has more),
	// or "-> TARGET" for a link that leads out of the project. Only for
	// showing (cut and cleaned): never stored.
	Value string
	// Hash is a short hash of the value or of the file's content and mode.
	Hash string
}

// ID tells an entry apart from the others of a scan.
func (e Entry) ID() string { return e.File + "\x00" + e.Key }

// Name is the entry without its value: ".git/config core.pager".
func (e Entry) Name() string {
	if e.Key == "" {
		return e.File
	}
	return e.File + " " + e.Key
}

// Scan lists the entries in the .git of the project at dir that make git
// on the host run programs: config keys (in config, config.worktree, the
// files they include, the submodules' and linked work trees'), hooks (all
// but *.sample, also in the hooks dir core.hooksPath names in the
// project), info/attributes. It runs nothing of the repo's: config files
// are read with git config --file --no-includes; includes are followed by
// Scan, only inside the project. Anything that leads out of the project
// (.git as a gitdir file or link, an include, a link) is an entry itself.
// None when dir has no .git.
func Scan(ctx context.Context, dir string) ([]Entry, error) {
	es, _, err := scanWatch(ctx, dir)
	return es, err
}

// Watched is what a scan read, for a watch: dir to the names in it that
// matter, nil for all of them.
type Watched map[string]map[string]bool

func (w Watched) name(dir, name string) {
	names, ok := w[dir]
	switch {
	case ok && names == nil: // all
	case ok:
		names[name] = true
	default:
		w[dir] = map[string]bool{name: true}
	}
}

func (w Watched) all(dir string) { w[dir] = nil }

// scanWatch is Scan and the dirs (and names in them) it read: where a
// change can change what it finds.
func scanWatch(ctx context.Context, dir string) ([]Entry, Watched, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, nil, err
	}
	s := &scan{ctx: ctx, dir: dir, root: root, done: map[string]bool{}, watch: Watched{}}
	s.watch.name(root, ".git")
	dotgit := filepath.Join(root, ".git")
	fi, err := os.Lstat(dotgit)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, s.watch, nil
	case err != nil:
		return nil, s.watch, err
	case fi.IsDir():
		err = s.gitDir(dotgit)
	case fi.Mode()&fs.ModeSymlink != 0:
		to, _ := os.Readlink(dotgit)
		err = s.linkedGitDir(dotgit, to, "link")
	case fi.Mode().IsRegular():
		b, rerr := readSmall(dotgit)
		if rerr != nil {
			return nil, s.watch, rerr
		}
		to, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
		if !ok {
			return nil, s.watch, nil // no repo git knows
		}
		err = s.linkedGitDir(dotgit, strings.TrimSpace(to), "gitdir")
	}
	if err != nil {
		return nil, s.watch, err
	}
	slices.SortFunc(s.out, func(a, b Entry) int { return strings.Compare(a.ID(), b.ID()) })
	return slices.CompactFunc(s.out, func(a, b Entry) bool { return a.ID() == b.ID() }), s.watch, nil
}

type scan struct {
	ctx       context.Context
	dir, root string // as given, and its real path
	done      map[string]bool
	out       []Entry
	watch     Watched
}

// watchFile notes path's dir, for path's name in it, if in the project.
func (s *scan) watchFile(path string) {
	if _, in := s.inside(s.root, filepath.Dir(path)); in {
		s.watch.name(filepath.Dir(path), filepath.Base(path))
	}
}

// rel is path for an Entry: relative to the project, with "/".
func (s *scan) rel(path string) string {
	if r, err := filepath.Rel(s.root, path); err == nil && r != ".." && !strings.HasPrefix(r, "../") {
		return filepath.ToSlash(r)
	}
	return path
}

// inside resolves path (relative to base) and tells whether it is in the
// project: what it leads to, following every link.
func (s *scan) inside(base, path string) (string, bool) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		// Not there (yet): inside if its path is; the next scan reads it.
		real = filepath.Clean(path)
	}
	return real, real == s.root || strings.HasPrefix(real, s.root+string(filepath.Separator))
}

func (s *scan) add(file, key, value, hashOf string) {
	s.out = append(s.out, Entry{File: s.rel(file), Key: key, Value: value, Hash: shortHash(hashOf)})
}

// linkedGitDir is .git as a gitdir file or link: followed only into the
// project.
func (s *scan) linkedGitDir(dotgit, to, key string) error {
	real, in := s.inside(s.root, to)
	if !in {
		s.add(dotgit, key, "-> "+to, key+" "+to)
		return nil
	}
	return s.gitDir(real)
}

// gitDir scans a git dir: its config, hooks, attributes, the common dir of
// a linked work tree, the submodules' git dirs and linked work trees'
// config.worktree.
func (s *scan) gitDir(gd string) error {
	if s.done["gitdir "+gd] {
		return nil
	}
	s.done["gitdir "+gd] = true
	for _, n := range []string{"commondir", "config", "config.worktree", "hooks", "info", "worktrees", "modules"} {
		s.watch.name(gd, n)
	}
	if fi, err := os.Lstat(filepath.Join(gd, "info")); err == nil && fi.IsDir() {
		s.watch.name(filepath.Join(gd, "info"), "attributes")
	}
	if b, err := readSmall(filepath.Join(gd, "commondir")); err == nil {
		to := strings.TrimSpace(string(b))
		if real, in := s.inside(gd, to); in {
			if err := s.gitDir(real); err != nil {
				return err
			}
		} else {
			s.add(filepath.Join(gd, "commondir"), "commondir", "-> "+to, to)
		}
	}
	for _, f := range []string{"config", "config.worktree"} {
		if err := s.config(filepath.Join(gd, f), gd, 0); err != nil {
			return err
		}
	}
	if err := s.hooks(filepath.Join(gd, "hooks")); err != nil {
		return err
	}
	attr := filepath.Join(gd, "info", "attributes")
	if h := fileSum(attr); h != "" {
		s.add(attr, "", "", h)
	}
	if ents, err := os.ReadDir(filepath.Join(gd, "worktrees")); err == nil {
		s.watch.all(filepath.Join(gd, "worktrees"))
		for _, e := range ents {
			if e.IsDir() {
				wt := filepath.Join(gd, "worktrees", e.Name())
				s.watch.name(wt, "config.worktree")
				if err := s.config(filepath.Join(wt, "config.worktree"), gd, 0); err != nil {
					return err
				}
			}
		}
	}
	return s.modules(filepath.Join(gd, "modules"), 0)
}

// modules finds the submodules' git dirs below dir (a dir with HEAD;
// nested names are paths), links not followed.
func (s *scan) modules(dir string, depth int) error {
	if depth > 16 {
		return nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	s.watch.all(dir) // a new submodule
	for _, e := range ents {
		if !e.IsDir() { // links too: ReadDir does not follow them
			continue
		}
		sub := filepath.Join(dir, e.Name())
		if fi, err := os.Lstat(filepath.Join(sub, "HEAD")); err == nil && !fi.IsDir() {
			if err := s.gitDir(sub); err != nil {
				return err
			}
			continue
		}
		if err := s.modules(sub, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// config reads the config file at path, and the files it includes that
// are in the project; gd is the git dir, for core.hooksPath.
func (s *scan) config(path, gd string, depth int) error {
	if depth > 10 { // as git
		return nil
	}
	s.watchFile(path)
	fi, err := os.Lstat(path)
	if err != nil {
		return nil // none: git reads none
	}
	real := path
	if fi.Mode()&fs.ModeSymlink != 0 {
		to, _ := os.Readlink(path)
		var in bool
		if real, in = s.inside(filepath.Dir(path), to); !in {
			s.add(path, "", "-> "+to, "link "+to)
			return nil
		}
		s.watchFile(real)
	}
	if s.done["config "+real] {
		return nil
	}
	s.done["config "+real] = true
	if fi, err := os.Stat(real); err != nil {
		return nil
	} else if !fi.Mode().IsRegular() {
		// A fifo would hang git config, and the user's git with it.
		s.add(path, "", fi.Mode().String(), fi.Mode().String())
		return nil
	}
	kv, err := readConfig(s.ctx, real)
	var odd oddConfig
	if errors.As(err, &odd) {
		// Swapped since the check above, or too big to check.
		s.add(path, "", string(odd), string(odd))
		return nil
	}
	if err != nil {
		return err
	}
	vals := map[string][]string{}
	var keys []string
	for _, p := range kv {
		key, value := p[0], p[1]
		if inc, ok := includeKey(key); ok {
			if inc && value != "" {
				if err := s.include(path, key, value, gd, depth); err != nil {
					return err
				}
			}
			continue
		}
		if !Risky(key, value) {
			continue
		}
		if vals[key] == nil {
			keys = append(keys, key)
		}
		vals[key] = append(vals[key], value)
		if key == "core.hookspath" {
			s.hooksPath(value, gd)
		}
	}
	for _, k := range keys {
		v := strings.Join(vals[k], "; ")
		s.add(path, k, v, strings.Join(vals[k], "\x00"))
	}
	return nil
}

// include follows include.path / includeIf.*.path (whatever its
// condition) into the project; one that leads out of it is an entry.
func (s *scan) include(from, key, value, gd string, depth int) error {
	to := value
	if rest, ok := strings.CutPrefix(to, "~/"); ok {
		home, _ := os.UserHomeDir()
		to = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(to) {
		s.watchFile(filepath.Join(filepath.Dir(from), to))
	} else {
		s.watchFile(to)
	}
	real, in := s.inside(filepath.Dir(from), to)
	if !in || strings.HasPrefix(value, "~") && !strings.HasPrefix(value, "~/") || strings.HasPrefix(value, "%(") {
		s.add(from, key, value, value)
		return nil
	}
	return s.config(real, gd, depth+1)
}

// hooksPath scans the hooks dir core.hooksPath names, if in the project
// (relative to the work tree, which is the project's for its own .git).
func (s *scan) hooksPath(value, gd string) {
	if gd != filepath.Join(s.root, ".git") {
		return
	}
	if rest, ok := strings.CutPrefix(value, "~/"); ok {
		home, _ := os.UserHomeDir()
		value = filepath.Join(home, rest)
	}
	if real, in := s.inside(s.root, value); in && real != filepath.Join(gd, "hooks") {
		s.hooks(real)
	}
}

// hooks adds each entry of the hooks dir but the *.sample ones (git runs
// only executable files, but a chmod is all it takes); a hooks dir that
// is a link is an entry itself.
func (s *scan) hooks(dir string) error {
	s.watchFile(dir)
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		to, _ := os.Readlink(dir)
		s.add(dir, "", "-> "+to, "link "+to)
		return nil
	}
	if !fi.IsDir() || s.done["hooks "+dir] {
		return nil
	}
	s.done["hooks "+dir] = true
	s.watch.all(dir)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".sample") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if h := fileSum(p); h != "" {
			s.add(p, "", "", h)
		}
	}
	return nil
}

// includeKey tells include.path and includeIf.COND.path (inc) from other
// include keys (ok, not inc: nothing git reads).
func includeKey(key string) (inc, ok bool) {
	sec, _, _ := strings.Cut(key, ".")
	if sec != "include" && sec != "includeif" {
		return false, false
	}
	return strings.HasSuffix(key, ".path"), true
}

// Risky tells whether git runs a program by key (as git config --list
// names it) with value, or goes elsewhere (another host, a proxy) for
// one. Beyond the keys named below, every key whose name ends in "cmd",
// "command", "program" or "proxy" counts (a tool's, trailer's, archive
// format's or sendemail's command; gpg's program; http.proxy), so a key
// of that kind git adds later is one too.
func Risky(key, value string) bool {
	sec, rest, _ := strings.Cut(key, ".")
	sub, name := "", rest
	if i := strings.LastIndex(rest, "."); i >= 0 {
		sub, name = rest[:i], rest[i+1:]
	}
	off := func() bool { // a plain switch, no program
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "", "true", "false", "yes", "no", "on", "off", "1", "0":
			return true
		}
		return false
	}
	for _, end := range []string{"cmd", "command", "program", "proxy"} {
		if strings.HasSuffix(name, end) && strings.TrimSpace(value) != "" {
			return true
		}
	}
	switch sec {
	case "core":
		switch name {
		case "fsmonitor":
			return sub == "" && !off()
		case "hookspath", "pager", "editor", "askpass", "worktree":
			return sub == ""
		}
	case "filter":
		return sub != ""
	case "diff":
		return sub != "" && name == "textconv" || sub == "" && name == "external"
	case "merge":
		return sub != "" && name == "driver"
	case "difftool", "mergetool", "browser", "man":
		// Besides the tool's cmd: the path of a known tool's program.
		return sub != "" && name == "path"
	case "interactive":
		return sub == "" && name == "difffilter"
	case "credential":
		return name == "helper" && value != ""
	case "url":
		return sub != "" && (name == "insteadof" || name == "pushinsteadof")
	case "sequence":
		return sub == "" && name == "editor"
	case "pager":
		return sub == "" && !off()
	case "alias":
		return strings.HasPrefix(strings.TrimSpace(value), "!")
	case "submodule":
		return sub != "" && name == "update" && strings.HasPrefix(strings.TrimSpace(value), "!")
	case "sendemail":
		// smtpServer may be a program's path; else mail goes there.
		return name == "smtpserver"
	case "remote":
		// The programs at the other end, the remote helper
		// (git-remote-VCS, or a url's TRANSPORT::address). A plain url
		// is not: every clone has one, and the machine has the code
		// anyway.
		switch name {
		case "uploadpack", "receivepack", "vcs":
			return sub != ""
		case "url", "pushurl":
			return sub != "" && strings.Contains(value, "::")
		}
	case "protocol":
		return name == "allow" && strings.TrimSpace(value) != "never"
	}
	return false
}

// configWait bounds git config on one file; maxConfig is the largest
// config file read.
var configWait = 5 * time.Second

const maxConfig = 1 << 20

// oddConfig is a config file readConfig does not read: what it is.
type oddConfig string

func (o oddConfig) Error() string { return "not a config file to read: " + string(o) }

// readConfig is the key/value pairs of the config file at path, in order,
// as git reads it (git config: nothing in it runs, its includes are not
// read); none if there is no file. The file is read here and given to git
// on stdin: no link at path is followed, a fifo does not block, and one
// over maxConfig is not read (oddConfig for those).
func readConfig(ctx context.Context, path string) ([][2]string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case errors.Is(err, syscall.ELOOP):
		return nil, oddConfig("a link")
	case err != nil:
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, oddConfig(fi.Mode().String())
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfig+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxConfig {
		return nil, oddConfig("larger than 1 MiB")
	}
	ctx, cancel := context.WithTimeout(ctx, configWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "config", "--file", "-", "--no-includes", "--null", "--list")
	cmd.Dir = "/" // no repo around it to discover
	cmd.Stdin = bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git config --file %s: %s", path, strings.TrimSpace(stderr.String()+" "+err.Error()))
	}
	var kv [][2]string
	for _, e := range strings.Split(string(out), "\x00") {
		if e == "" {
			continue
		}
		k, v, _ := strings.Cut(e, "\n")
		kv = append(kv, [2]string{k, v})
	}
	return kv, nil
}

// fileSum is what tells the file at path: its kind and mode, and the
// content of a regular file or a link's target; "" if there is none.
// Nothing is followed.
func fileSum(path string) string {
	fi, err := os.Lstat(path)
	switch {
	case err != nil:
		return ""
	case fi.Mode()&fs.ModeSymlink != 0:
		to, _ := os.Readlink(path)
		return "link " + to
	case !fi.Mode().IsRegular():
		return fi.Mode().String()
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fi.Mode().String() + " unreadable"
	}
	defer f.Close()
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", fi.Mode())
	io.Copy(h, io.LimitReader(f, 16<<20))
	return hex.EncodeToString(h.Sum(nil))
}

func shortHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:6])
}

// readSmall reads a small file without following a link at its end.
func readSmall(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 4096))
}

// Change is an entry Diff found new or changed.
type Change struct {
	Entry
	New bool // else changed
}

// Diff is what of cur is new or changed against prev (ID to hash, as
// LoadSeen reads it). Removed entries are no change.
func Diff(prev map[string]string, cur []Entry) []Change {
	var ch []Change
	for _, e := range cur {
		h, ok := prev[e.ID()]
		if !ok || h != e.Hash {
			ch = append(ch, Change{Entry: e, New: !ok})
		}
	}
	return ch
}

type seenEntry struct {
	File string `json:"file"`
	Key  string `json:"key,omitempty"`
	Hash string `json:"hash"`
}

// LoadSeen reads a record SeenData made: ID to hash; ok false when there
// is none or it does not parse (then all is new).
func LoadSeen(path string) (map[string]string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var es []seenEntry
	if json.Unmarshal(b, &es) != nil {
		return nil, false
	}
	m := map[string]string{}
	for _, e := range es {
		m[Entry{File: e.File, Key: e.Key}.ID()] = e.Hash
	}
	return m, true
}

// SeenData is the record of cur: names and hashes, no values.
func SeenData(cur []Entry) []byte {
	es := []seenEntry{}
	for _, e := range cur {
		es = append(es, seenEntry{File: e.File, Key: e.Key, Hash: e.Hash})
	}
	b, _ := json.MarshalIndent(es, "", "  ")
	return append(b, '\n')
}

// SameSeen tells whether the record prev holds just cur.
func SameSeen(prev map[string]string, cur []Entry) bool {
	if len(prev) != len(cur) {
		return false
	}
	return len(Diff(prev, cur)) == 0
}
