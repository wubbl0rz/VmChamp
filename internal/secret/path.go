package secret

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// Rules are what Check and Read hold a secret's source to.
type Rules struct {
	Home string // the user's home, for ~
	// Forbidden are dirs a machine can write (every project dir, the
	// homes kept for machines, vmchamp's own dirs): no file under them,
	// and no symlink on the way, is read, and no program there runs.
	// SystemDirs come on top for files.
	Forbidden []string
	UID       int // the user's: only their files are read
	// Environ is the environment programs start from, VAR=value each
	// (os.Environ if nil): only envKeep of it passes (source.go).
	Environ func() []string
	// Bus is the address of the session bus, for the keyring; nil or ""
	// is none.
	Bus func() string
	// Extra are VAR=value for a command (cmd), on top of envKeep: the
	// machine's name and the project dir (VMCHAMP_PROJECT,
	// VMCHAMP_PROJECT_DIR).
	Extra []string
}

// SystemDirs are never read from: kernel and runtime files.
var SystemDirs = []string{"/proc", "/sys", "/dev", "/run"}

// Checked is a listed secret as Check found it.
type Checked struct {
	Path     string // a file: resolved, absolute, no symlinks; "" for other kinds
	Dev, Ino uint64 // a file's identity, which Read wants again
	Size     int64
	// From is where another kind reads, for the question: "keyring
	// Title=npm", "rbw npm", "command /home/u/bin/get npm".
	From string
	// Prog is the program a command or rbw runs, resolved: Read wants
	// it again.
	Prog string
}

// Where is c for the user: the file, or From.
func (c Checked) Where() string {
	if c.Path != "" {
		return c.Path
	}
	return c.From
}

// Expand is p with ~ for home; p is CheckPathText's.
func Expand(p, home string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home == "" || !filepath.IsAbs(home) {
			return "", errors.New("no home dir to expand ~")
		}
		p = home + p[1:]
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("%s: not an absolute path", p)
	}
	return filepath.Clean(p), nil
}

// maxLinks is the most symlinks one path may go through.
const maxLinks = 40

// within tells whether p is root or under it.
func within(p, root string) bool {
	return p == root || root == "/" || strings.HasPrefix(p, root+"/")
}

// forbidden is the dir of r's that p is in, "" if none.
func (r Rules) forbidden(p string) string {
	for _, d := range append(append([]string{}, SystemDirs...), r.roots()...) {
		if within(p, d) {
			return d
		}
	}
	return ""
}

// roots are r.Forbidden as given and with their symlinks resolved.
func (r Rules) roots() []string {
	var out []string
	for _, d := range r.Forbidden {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		d = filepath.Clean(d)
		out = append(out, d)
		if real, err := filepath.EvalSymlinks(d); err == nil && real != d {
			out = append(out, real)
		}
	}
	return out
}

// Resolve follows p's symlinks one part at a time, as the kernel would,
// and is where it ends up. Every path on the way (each part as looked
// up, each symlink's target) must lie outside r's forbidden dirs: a
// symlink in a project dir that points out is refused as well as one
// that points in.
func (r Rules) Resolve(p string) (string, error) {
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("%s: not an absolute path", p)
	}
	check := func(q string) error {
		if d := r.forbidden(q); d != "" {
			if q == p {
				return fmt.Errorf("%s lies in %s, which a machine can write (or the system's): refused", p, d)
			}
			return fmt.Errorf("%s goes through %s, in %s, which a machine can write (or the system's): refused", p, q, d)
		}
		return nil
	}
	done := "/"
	rest := strings.Split(strings.TrimPrefix(filepath.Clean(p), "/"), "/")
	links := 0
	for len(rest) > 0 {
		c := rest[0]
		rest = rest[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			done = filepath.Dir(done)
			continue
		}
		next := filepath.Join(done, c)
		if err := check(next); err != nil {
			return "", err
		}
		fi, err := os.Lstat(next)
		if err != nil {
			return "", err
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			done = next
			continue
		}
		if links++; links > maxLinks {
			return "", fmt.Errorf("%s: too many symlinks", p)
		}
		t, err := os.Readlink(next)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(t) {
			done = "/"
		}
		rest = append(strings.Split(t, "/"), rest...)
	}
	if err := check(done); err != nil {
		return "", err
	}
	return done, nil
}

// checkFile resolves e's path (Expand, Resolve) and checks the file: a
// regular file of the user's (r.UID), not writable by group or others,
// at most MaxSecret bytes, readable.
func (r Rules) checkFile(e Entry) (Checked, error) {
	p, err := Expand(e.Path, r.Home)
	if err != nil {
		return Checked{}, err
	}
	real, err := r.Resolve(p)
	if err != nil {
		return Checked{}, err
	}
	f, c, err := r.open(real)
	if err != nil {
		return Checked{}, err
	}
	f.Close()
	return c, nil
}

// readFile checks e again as checkFile does and reads it: it must be the
// file checkFile found (want), else the file changed while the user was
// asked.
func (r Rules) readFile(e Entry, want Checked) ([]byte, error) {
	c, err := r.checkFile(e)
	if err != nil {
		return nil, err
	}
	if c.Path != want.Path || c.Dev != want.Dev || c.Ino != want.Ino {
		return nil, fmt.Errorf("%s changed while asking: refused, ask again", c.Path)
	}
	f, c2, err := r.open(c.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if c2.Dev != want.Dev || c2.Ino != want.Ino {
		return nil, fmt.Errorf("%s changed while asking: refused, ask again", c.Path)
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxSecret+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxSecret {
		return nil, fmt.Errorf("%s is larger than %d KiB", c.Path, MaxSecret>>10)
	}
	return b, nil
}

// open opens the resolved path real without following a symlink in any
// part of it (its dir by fsutil.OpenDirNoFollow, then the file with
// O_NOFOLLOW), without blocking (a FIFO), and checks what it opened.
func (r Rules) open(real string) (*os.File, Checked, error) {
	dir, err := fsutil.OpenDirNoFollow(filepath.Dir(real))
	if err != nil {
		return nil, Checked{}, err
	}
	defer dir.Close()
	fd, err := unix.Openat(int(dir.Fd()), filepath.Base(real), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, Checked{}, &os.PathError{Op: "open", Path: real, Err: err}
	}
	f := os.NewFile(uintptr(fd), real)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		f.Close()
		return nil, Checked{}, err
	}
	c := Checked{Path: real, Dev: uint64(st.Dev), Ino: uint64(st.Ino), Size: st.Size}
	fail := func(f2 string, a ...any) (*os.File, Checked, error) {
		f.Close()
		return nil, Checked{}, fmt.Errorf(f2, a...)
	}
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return fail("%s is not a regular file", real)
	case int(st.Uid) != r.UID:
		return fail("%s is not yours (owner uid %d): only your own files are read", real, st.Uid)
	case st.Mode&0o022 != 0:
		return fail("%s is writable by group or others (mode %04o): chmod go-w it", real, st.Mode&0o7777)
	case st.Size > MaxSecret:
		return fail("%s is larger than %d KiB", real, MaxSecret>>10)
	}
	return f, c, nil
}
