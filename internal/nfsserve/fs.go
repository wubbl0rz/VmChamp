package nfsserve

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"hash/fnv"
	"os"
	"path"
	"strings"
	"time"

	billy "github.com/go-git/go-billy/v5"
	"github.com/pkg/sftp"

	"github.com/wubbl0rz/VmChamp/internal/nfs3/file"
)

// ErrOutside is the answer to reading a symlink whose target leaves the
// served tree: the Mac's kernel follows a link itself, so such a link
// would name a file of the Mac (/Users/you/.ssh/...).
var ErrOutside = errors.New("symlink out of the served dir")

// SFTPFS is a billy.Filesystem (with Change) over SFTP below Dir. The
// machine user's files (the owner of Dir) show as the Mac user's, as
// sshfs's idmap=user does on Linux.
type SFTPFS struct {
	C          *sftp.Client
	Dir        string // the served dir in the machine: absolute, cleaned
	RUID, RGID uint32 // the owner of Root in the machine
	LUID, LGID uint32 // the Mac user
}

// NewSFTPFS serves root (absolute) of c, mapping its owner to luid/lgid.
func NewSFTPFS(c *sftp.Client, root string, luid, lgid uint32) (*SFTPFS, error) {
	root = path.Clean(root)
	if !strings.HasPrefix(root, "/") {
		return nil, errors.New("the served dir must be absolute")
	}
	fi, err := c.Stat(root)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, errors.New(root + " is not a directory")
	}
	f := &SFTPFS{C: c, Dir: root, LUID: luid, LGID: lgid}
	if s, ok := fi.Sys().(*sftp.FileStat); ok {
		f.RUID, f.RGID = s.UID, s.GID
	}
	return f, nil
}

// abs is the path in the machine of n, a path of the tree; ".." cannot
// leave the root.
func (f *SFTPFS) abs(n string) string { return path.Join(f.Dir, path.Clean("/"+n)) }

func (f *SFTPFS) Join(e ...string) string { return path.Join(e...) }

func (f *SFTPFS) Create(n string) (billy.File, error) {
	return f.OpenFile(n, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
}

func (f *SFTPFS) Open(n string) (billy.File, error) { return f.OpenFile(n, os.O_RDONLY, 0) }

func (f *SFTPFS) OpenFile(n string, flag int, perm os.FileMode) (billy.File, error) {
	p := f.abs(n)
	h, err := f.C.OpenFile(p, flag)
	if err != nil {
		return nil, err
	}
	if flag&os.O_CREATE != 0 && perm != 0 {
		_ = f.C.Chmod(p, perm&0o777)
	}
	return &sftpFile{File: h, name: n}, nil
}

// info is fi with the NFS attributes go-nfs reads from Sys: owner mapped,
// a file id from the path (SFTP has no inode numbers).
func (f *SFTPFS) info(fi os.FileInfo, p string) os.FileInfo {
	if fi == nil {
		return nil
	}
	x := &file.FileInfo{Nlink: 1}
	if fi.IsDir() {
		x.Nlink = 2
	}
	if s, ok := fi.Sys().(*sftp.FileStat); ok {
		x.UID, x.GID = s.UID, s.GID
		if s.UID == f.RUID {
			x.UID = f.LUID
		}
		if s.GID == f.RGID {
			x.GID = f.LGID
		}
	}
	h := fnv.New64a()
	h.Write([]byte(p))
	x.Fileid = h.Sum64()
	return infoWith{fi, x}
}

type infoWith struct {
	os.FileInfo
	x *file.FileInfo
}

func (i infoWith) Sys() any { return i.x }

func (f *SFTPFS) Stat(n string) (os.FileInfo, error) {
	p := f.abs(n)
	fi, err := f.C.Stat(p)
	return f.info(fi, p), err
}

func (f *SFTPFS) Lstat(n string) (os.FileInfo, error) {
	p := f.abs(n)
	fi, err := f.C.Lstat(p)
	return f.info(fi, p), err
}

// Rename replaces newpath as rename(2) does (an editor's atomic save).
func (f *SFTPFS) Rename(a, b string) error { return f.C.PosixRename(f.abs(a), f.abs(b)) }

func (f *SFTPFS) Remove(n string) error { return f.C.Remove(f.abs(n)) }

func (f *SFTPFS) TempFile(dir, prefix string) (billy.File, error) {
	b := make([]byte, 8)
	rand.Read(b)
	return f.OpenFile(path.Join(dir, prefix+hex.EncodeToString(b)), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
}

func (f *SFTPFS) ReadDir(n string) ([]os.FileInfo, error) {
	p := f.abs(n)
	l, err := f.C.ReadDir(p)
	for i := range l {
		l[i] = f.info(l[i], path.Join(p, l[i].Name()))
	}
	return l, err
}

func (f *SFTPFS) MkdirAll(n string, perm os.FileMode) error {
	p := f.abs(n)
	if err := f.C.MkdirAll(p); err != nil {
		return err
	}
	return f.C.Chmod(p, perm&0o777)
}

func (f *SFTPFS) Symlink(target, link string) error { return f.C.Symlink(target, f.abs(link)) }

// Readlink refuses a link out of the tree (ErrOutside) and gives an
// absolute one into it as a relative one.
func (f *SFTPFS) Readlink(n string) (string, error) {
	p := f.abs(n)
	t, err := f.C.ReadLink(p)
	if err != nil {
		return "", err
	}
	return Contain(f.Dir, p, t)
}

// Contain is the target t of the link at p as the Mac may see it: in the
// tree root, relative; ErrOutside if it leaves root. The answer is always
// the cleaned form (leading ".." then plain names): a target like
// b/../../x is checked as text, but the Mac's kernel resolves the link b
// first and its ".." can then climb out of the mount.
func Contain(root, p, t string) (string, error) {
	full := t
	if !strings.HasPrefix(t, "/") {
		full = path.Join(path.Dir(p), t)
	}
	full = path.Clean(full)
	// TrimSuffix: a root of "/" would else need the prefix "//".
	if !strings.HasPrefix(full+"/", strings.TrimSuffix(root, "/")+"/") {
		return "", ErrOutside
	}
	return relPath(path.Dir(p), full), nil
}

func relPath(from, to string) string {
	split := func(s string) []string {
		if s = strings.Trim(s, "/"); s == "" {
			return nil
		}
		return strings.Split(s, "/")
	}
	a, b := split(from), split(to)
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	var parts []string
	for range a[i:] {
		parts = append(parts, "..")
	}
	parts = append(parts, b[i:]...)
	if len(parts) == 0 {
		return "."
	}
	return strings.Join(parts, "/")
}

func (f *SFTPFS) Chroot(string) (billy.Filesystem, error) { return nil, errors.New("no chroot") }
func (f *SFTPFS) Root() string                            { return "/" }

func (f *SFTPFS) Chmod(n string, m os.FileMode) error { return f.C.Chmod(f.abs(n), m&0o7777) }
func (f *SFTPFS) Lchown(n string, uid, gid int) error { return f.Chown(n, uid, gid) }

// Chown maps the Mac user back to the machine user.
func (f *SFTPFS) Chown(n string, uid, gid int) error {
	if uint32(uid) == f.LUID {
		uid = int(f.RUID)
	}
	if uint32(gid) == f.LGID {
		gid = int(f.RGID)
	}
	return f.C.Chown(f.abs(n), uid, gid)
}

func (f *SFTPFS) Chtimes(n string, a, m time.Time) error { return f.C.Chtimes(f.abs(n), a, m) }

type sftpFile struct {
	*sftp.File
	name string
}

func (s *sftpFile) Name() string  { return s.name }
func (s *sftpFile) Lock() error   { return nil }
func (s *sftpFile) Unlock() error { return nil }

func (f *SFTPFS) statVFS() (total, free, avail, files, ffree, favail uint64, err error) {
	v, err := f.C.StatVFS(f.Dir)
	if err != nil {
		return 0, 0, 0, 0, 0, 0, err
	}
	return v.Blocks * v.Frsize, v.Bfree * v.Frsize, v.Bavail * v.Frsize, v.Files, v.Ffree, v.Favail, nil
}
