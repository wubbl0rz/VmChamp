package main

// The caged netd's copies of the files it goes by: the project's rules, the
// global groups, the user's features. It cannot read the originals: beside
// them are other projects' settings and the ssh keys, and Landlock opens
// dirs, not names. The keeper brings the copies up to date each time the
// caged netd is about to look (netdMsgSync), so an edit counts from the next
// request on.

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/guest"
	"github.com/wubbl0rz/VmChamp/internal/project"
)

// netdFileMax caps a copy; a larger file counts as one that does not read.
const netdFileMax = 8 << 20

// netdCopies are the copies in dir, laid out as the originals below conf
// (project.GroupsFileOfRules and so on work on both).
type netdCopies struct {
	dir, conf string
	real      string // the rules file
	seen      map[string]*netdCopy
	stale     error // of the last sync: a copy that could not be renewed
	failed    error // of the last sync: one that could not be removed either
}

// netdCopy is what is known of an original and its copy.
type netdCopy struct {
	state string // "", "gone", "bad" (does not read), "ok"
	mod   time.Time
	size  int64
	read  time.Time
	data  []byte
}

// newNetdCopies makes the copies of rules and what belongs to it in dir,
// anew, and one of the record of blocks, which is read once.
func newNetdCopies(dir, rules string) (*netdCopies, error) {
	f := &netdCopies{dir: dir, conf: filepath.Dir(filepath.Dir(rules)), real: rules, seen: map[string]*netdCopy{}}
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	for _, d := range []string{dir, filepath.Dir(f.rules())} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return nil, err
		}
	}
	if err := f.sync(); err != nil {
		return nil, err
	}
	f.copy(blocks.Path(rules))
	return f, nil
}

func (f *netdCopies) remove() { os.RemoveAll(f.dir) }

// rules is the copy of the rules file.
func (f *netdCopies) rules() string { return f.at(f.real) }

// at is the copy of the original path (below conf).
func (f *netdCopies) at(path string) string {
	return filepath.Join(f.dir, strings.TrimPrefix(path, f.conf))
}

// realPaths is the log line s with the originals' paths.
func (f *netdCopies) realPaths(s string) string { return strings.ReplaceAll(s, f.dir, f.conf) }

// sync brings the copies up to date. When one cannot be renewed (a full disk;
// stale says why), the copy of the rules goes, so that no old rule and no rule
// of an old group lives on: without it nothing is allowed. An error: it could
// not even be removed.
func (f *netdCopies) sync() error {
	f.stale, f.failed = nil, nil
	f.syncAll()
	if c := f.seen[f.real]; f.stale != nil && c != nil && c.state != "gone" {
		*c = netdCopy{}
		f.drop(f.rules(), c)
	}
	return f.failed
}

func (f *netdCopies) syncAll() {
	f.copy(f.real)
	f.copy(project.GroupsFileOfRules(f.real))
	f.features(project.FeaturesDirOfRules(f.real))
}

// features copies the features dir's files LoadUserFeatures looks at.
func (f *netdCopies) features(dir string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		os.RemoveAll(f.at(dir))
		for p := range f.seen {
			if filepath.Dir(p) == dir {
				delete(f.seen, p)
			}
		}
		return
	}
	os.Mkdir(f.at(dir), 0o700)
	there := map[string]bool{}
	for _, e := range ents {
		if p := filepath.Join(dir, e.Name()); strings.HasSuffix(p, guest.Ext) && !strings.HasPrefix(e.Name(), ".") {
			there[p] = true
			f.copy(p)
		}
	}
	for p := range f.seen {
		if filepath.Dir(p) == dir && !there[p] {
			os.Remove(f.at(p))
			delete(f.seen, p)
		}
	}
}

// copy brings the copy of path up to date, with its mtime. One that is gone
// has none; one that does not read has a copy that does not either.
func (f *netdCopies) copy(path string) {
	c := f.seen[path]
	if c == nil {
		c = &netdCopy{}
		f.seen[path] = c
	}
	to := f.at(path)
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		if c.state != "gone" {
			*c = netdCopy{state: "gone"}
			f.drop(to, c)
		}
		return
	}
	now := time.Now()
	var b []byte
	if err == nil {
		// As egress reads them: an edit may keep mtime and size.
		if c.state == "ok" && fi.ModTime().Equal(c.mod) && fi.Size() == c.size && now.Sub(c.mod) >= time.Second && now.Sub(c.read) < time.Second {
			return
		}
		b, err = readCapped(path, fi)
	}
	mode := fs.FileMode(0o600)
	if err != nil {
		if c.state == "bad" {
			return
		}
		b, mode = nil, 0
		*c = netdCopy{state: "bad"}
	} else {
		if c.state == "ok" && fi.ModTime().Equal(c.mod) && bytes.Equal(b, c.data) {
			c.read = now
			return
		}
		*c = netdCopy{state: "ok", mod: fi.ModTime(), size: fi.Size(), read: now, data: b}
	}
	tmp := to + "~"
	os.Remove(tmp)
	err = os.WriteFile(tmp, b, 0o600)
	if err == nil && mode == 0 {
		err = os.Chmod(tmp, 0)
	} else if err == nil {
		err = os.Chtimes(tmp, c.mod, c.mod)
	}
	if err == nil {
		err = os.Rename(tmp, to)
	}
	if err != nil {
		f.stale = err
		os.Remove(tmp)
		*c = netdCopy{} // again at the next look
		f.drop(to, c)
	}
}

// drop removes the copy to of c.
func (f *netdCopies) drop(to string, c *netdCopy) {
	if err := os.Remove(to); err != nil && !errors.Is(err, fs.ErrNotExist) {
		c.state = ""
		f.failed = err
	}
}

func readCapped(path string, fi fs.FileInfo) ([]byte, error) {
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a file")
	}
	r, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, netdFileMax+1))
	if err == nil && len(b) > netdFileMax {
		err = errors.New("too large")
	}
	return b, err
}
