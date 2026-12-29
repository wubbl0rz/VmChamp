package fork

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// Stats is what a tree (a home, a project directory) holds, as Pack sends it.
type Stats struct {
	Files      int      // entries sent: files, directories, symlinks
	Bytes      int64    // of the regular files
	Skipped    []string // sockets, fifos, devices: not sent (relative paths)
	Unreadable []string // what the user cannot read (relative paths)
	Left       []string // files there that fork leaves out (LeftOut), relative
}

// leftOut are the files of a part fork never sends, relative to it: the
// logins of Claude Code and Codex in the home. A login of their own in
// the machine holds a refresh token, which these tools replace when
// they renew: two machines with one refresh token log each other out.
// (The access token vmchamp hands to a machine with auth = claude or
// codex is there too: the target hands its own.)
var leftOut = map[string][]string{PartHome: {".claude/.credentials.json", ".codex/auth.json"}}

// nixLinks lead into the Nix store of a home (feature nix). Where the
// store is a disk or a volume (project.NixDiskExt, NixVolumeExt: on a Mac) it
// does not go along, and they would lead nowhere: the target makes the
// store anew, and what devbox global has listed comes back with it.
var nixLinks = []string{".nix-profile", ".nix-defexpr", ".local/state/nix"}

// leftOutOf is what fork leaves out of dir, the part name.
func leftOutOf(name, dir string) []string {
	out := leftOut[name]
	if name == PartHome {
		for _, ext := range []string{project.NixDiskExt, project.NixVolumeExt} {
			if _, err := os.Lstat(dir + ext); err == nil {
				return slices.Concat(out, nixLinks)
			}
		}
	}
	return out
}

// skip tells whether rel (a path in a tree, as filepath.Rel has it) is
// one of skip; then it notes it in st.Left.
func (s *Stats) skip(skip []string, rel string) bool {
	if !slices.Contains(skip, filepath.ToSlash(rel)) {
		return false
	}
	s.Left = append(s.Left, filepath.ToSlash(rel))
	return true
}

// maxListed bounds Skipped and Unreadable.
const maxListed = 20

func (s *Stats) note(list *[]string, rel string) {
	if len(*list) < maxListed {
		*list = append(*list, rel)
	}
}

// Measure walks the tree dir as Pack would, without sending: for the
// question before (its size) and to refuse early what Pack could not
// read. Symlinks are not followed.
func Measure(dir string) (Stats, error) { return measure(dir, nil) }

// MeasurePart is Measure for the part name of a Manifest: without what
// fork leaves out of it (Stats.Left), as Send packs it.
func MeasurePart(name, dir string) (Stats, error) { return measure(dir, leftOutOf(name, dir)) }

func measure(dir string, skip []string) (Stats, error) {
	var st Stats
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(dir, path)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				st.note(&st.Unreadable, rel)
				return fs.SkipDir
			}
			return err
		}
		if rel == "." {
			return nil
		}
		if st.skip(skip, rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case fi.Mode().IsRegular():
			f, err := openRegular(nil, path)
			if errors.Is(err, errNotRegular) {
				st.note(&st.Skipped, rel)
				return nil
			}
			if err != nil {
				st.note(&st.Unreadable, rel)
				return nil
			}
			f.Close()
			st.Bytes += fi.Size()
		case fi.IsDir(), fi.Mode()&fs.ModeSymlink != 0:
		default:
			st.note(&st.Skipped, rel)
			return nil
		}
		st.Files++
		return nil
	})
	return st, err
}

// Pack writes the tree dir to w as a tar stream, then the Trailer as a
// JSON line: dir itself first (as ".", its mode and time; not counted
// as a file), directories, regular files and symlinks (not followed),
// with their modes and times, no owners (the target's user owns
// them). Hard links become separate files. Sockets, fifos and devices
// are left out (Stats.Skipped); something it cannot read is an error.
// progress, if not nil, gets the bytes sent so far.
func Pack(w io.Writer, dir string, progress func(int64)) (Stats, error) {
	return pack(w, dir, nil, progress)
}

// pack is Pack without the paths skip (Stats.Left).
func pack(w io.Writer, dir string, skip []string, progress func(int64)) (Stats, error) {
	var st Stats
	root, err := os.OpenRoot(dir)
	if err != nil {
		return st, err
	}
	defer root.Close()
	h := sha256.New()
	tw := tar.NewWriter(io.MultiWriter(w, h))
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		if rel != "." && st.skip(skip, rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		link := ""
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			if link, err = os.Readlink(path); err != nil {
				return err
			}
		case fi.IsDir(), fi.Mode().IsRegular():
		default:
			st.note(&st.Skipped, rel)
			return nil
		}
		hdr, err := tar.FileInfoHeader(fi, link)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		if rel == "." {
			// The tree's own dir, for its mode and time (not a file):
			// else the temp dir's would stay after the rename.
			hdr.Name = "."
		}
		if fi.IsDir() {
			hdr.Name += "/"
		}
		hdr.Uid, hdr.Gid, hdr.Uname, hdr.Gname = 0, 0, "", ""
		hdr.Format = tar.FormatPAX
		hdr.AccessTime, hdr.ChangeTime = time.Time{}, time.Time{}
		if !fi.Mode().IsRegular() {
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			if rel != "." {
				st.Files++
			}
			return nil
		}
		// Through the root: never a file outside dir. Not a regular
		// file any more (swapped since the walk saw it): left out.
		f, err := openRegular(root, rel)
		if errors.Is(err, errNotRegular) {
			st.note(&st.Skipped, rel)
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		defer f.Close()
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		var src io.Reader = f
		if progress != nil {
			// Within a file too: a big one is most of the time.
			src = &progressReader{r: f, base: st.Bytes, on: progress}
		}
		n, err := io.Copy(tw, src)
		if err != nil {
			// A file that grew or shrank: the machine writes (it should be stopped).
			return fmt.Errorf("%s: %w", rel, err)
		}
		st.Files++
		st.Bytes += n
		if progress != nil {
			progress(st.Bytes)
		}
		return nil
	})
	if err != nil {
		return st, err
	}
	if err := tw.Close(); err != nil {
		return st, err
	}
	return st, writeLine(w, Trailer{Files: st.Files, Bytes: st.Bytes, SHA256: hex.EncodeToString(h.Sum(nil))})
}

// progressReader is r that tells on the bytes read so far, after base.
type progressReader struct {
	r    io.Reader
	base int64
	on   func(int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.base += int64(n)
		p.on(p.base)
	}
	return n, err
}

// errNotRegular: what was a regular file in the walk is not one at open.
var errNotRegular = errors.New("not a regular file")

// openRegular opens name for reading (in root, if not nil) without
// following a symlink or blocking on a fifo swapped in since the walk,
// and only if it is a regular file then.
func openRegular(root *os.Root, name string) (*os.File, error) {
	flags := os.O_RDONLY | syscall.O_NONBLOCK | syscall.O_NOFOLLOW
	var f *os.File
	var err error
	if root != nil {
		f, err = root.OpenFile(name, flags, 0)
	} else {
		f, err = os.OpenFile(name, flags, 0)
	}
	if errors.Is(err, syscall.ELOOP) {
		return nil, errNotRegular // a symlink now
	}
	if err != nil {
		return nil, err
	}
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		f.Close()
		if err == nil {
			err = errNotRegular
		}
		return nil, err
	}
	return f, nil
}

// Unpack reads Pack's stream from r into dir (made, empty), then the
// Trailer, and checks it: a stream cut off or changed is an error. Every
// path stays in dir (os.Root: no .., no absolute path, no symlink out);
// directories, dir itself too ("."), get their modes at the end (a
// read-only one would not take its files). Anything but a directory,
// file or symlink is skipped. Its files hold max bytes at most (the
// room the target checked): more is an error before it is written, as
// is a sparse file (Pack never sends one; its few bytes can stand for
// any size).
func Unpack(r io.Reader, dir string, max int64) (Stats, error) {
	return unpack(r, dir, max, math.MaxInt)
}

// maxName bounds an entry's name: Linux takes no longer path, so Pack
// sends none, and each step of it would be a directory made.
const maxName = 4096

// unpack is Unpack of maxFiles entries at most: empty files cost the
// sender nothing, compressed.
func unpack(r io.Reader, dir string, max int64, maxFiles int) (Stats, error) {
	var st Stats
	root, err := os.OpenRoot(dir)
	if err != nil {
		return st, err
	}
	defer root.Close()
	h := sha256.New()
	br := asBuffered(r)
	tr := tar.NewReader(io.TeeReader(br, h))
	type dirMode struct {
		name  string
		mode  fs.FileMode
		mtime time.Time
	}
	var dirs []dirMode
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return st, fmt.Errorf("the stream: %w", err)
		}
		if hdr.Typeflag == tar.TypeGNUSparse || sparse(hdr) {
			return st, fmt.Errorf("the stream: %q is a sparse file, which fork never sends", hdr.Name)
		}
		if len(hdr.Name) > maxName {
			return st, fmt.Errorf("the stream: a name of %d bytes", len(hdr.Name))
		}
		if st.Files >= maxFiles {
			return st, fmt.Errorf("the stream: more files than announced (%d at most)", maxFiles)
		}
		name := filepath.Clean(filepath.FromSlash(hdr.Name))
		if !filepath.IsLocal(name) {
			return st, fmt.Errorf("the stream: %q leads outside", hdr.Name)
		}
		if parent := filepath.Dir(name); parent != "." {
			if err := root.MkdirAll(parent, 0o700); err != nil {
				return st, err
			}
		}
		mode := hdr.FileInfo().Mode().Perm()
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return st, err
			}
			dirs = append(dirs, dirMode{name, mode, hdr.ModTime})
			if name == "." {
				continue // dir itself: no file
			}
		case tar.TypeReg:
			if hdr.Size < 0 || hdr.Size > max-st.Bytes {
				return st, fmt.Errorf("the stream: %q goes past the room made for it (%d bytes)", hdr.Name, max)
			}
			f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return st, err
			}
			n, err := copyHoles(f, tr, hdr.Size)
			if err == nil {
				err = f.Chmod(mode)
			}
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return st, err
			}
			root.Chtimes(name, hdr.ModTime, hdr.ModTime)
			st.Bytes += n
		case tar.TypeSymlink:
			if err := root.Symlink(hdr.Linkname, name); err != nil {
				return st, err
			}
		default:
			st.note(&st.Skipped, name)
			continue
		}
		st.Files++
	}
	// The tar reader stops at its end marker: the rest is not the hash's.
	sum := hex.EncodeToString(h.Sum(nil))
	var tl Trailer
	if err := readLine(br, &tl); err != nil {
		return st, fmt.Errorf("the stream ends early (%v)", err)
	}
	if tl.Files != st.Files || tl.Bytes != st.Bytes || tl.SHA256 != sum {
		return st, fmt.Errorf("the stream does not match what was sent (%d files, %d bytes here; %d, %d sent)", st.Files, st.Bytes, tl.Files, tl.Bytes)
	}
	// Deepest first: a read-only dir is set after what is in it.
	slices.Reverse(dirs)
	for _, d := range dirs {
		root.Chmod(d.name, d.mode)
		root.Chtimes(d.name, d.mtime, d.mtime)
	}
	return st, nil
}

// sparse is whether hdr is a GNU sparse file in PAX records (the tar
// reader hands it on as a regular file of its full size).
func sparse(hdr *tar.Header) bool {
	for k := range hdr.PAXRecords {
		if strings.HasPrefix(k, "GNU.sparse.") {
			return true
		}
	}
	return false
}
