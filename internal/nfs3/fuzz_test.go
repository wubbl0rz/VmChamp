package nfs3

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	billy "github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
)

// FuzzServe: whatever bytes a client sends, a connection ends without a
// panic or hang, and each reply is one whole record (last-fragment bit set,
// at least xid, REPLY and reply_stat). The file system is in memory, the
// handles are the paths themselves ("h" and the path), so the fuzzer can
// reach every procedure with handles that resolve.
func FuzzServe(f *testing.F) {
	Log.SetLevel(PanicLevel)
	root := []byte("h")
	file := []byte("h/f")
	for _, in := range [][]byte{
		call(1, nfsServiceID, 3, uint32(NFSProcedureNull), nil),
		call(2, mountServiceID, 3, uint32(MountProcMount), opaque([]byte("/"))),
		call(3, mountServiceID, 3, uint32(MountProcUmnt), opaque([]byte("/"))),
		call(4, nfsServiceID, 3, uint32(NFSProcedureGetAttr), opaque(root)),
		cat(
			call(5, nfsServiceID, 3, uint32(NFSProcedureCreate), cat(opaque(root), opaque([]byte("f")), u32(0), sattr())),
			call(6, nfsServiceID, 3, uint32(NFSProcedureWrite), cat(opaque(file), u64(0), u32(5), u32(2), opaque([]byte("hello")))),
			call(7, nfsServiceID, 3, uint32(NFSProcedureRead), cat(opaque(file), u64(1), u32(16))),
			call(8, nfsServiceID, 3, uint32(NFSProcedureSetAttr), cat(opaque(file), sattr(), u32(0))),
			call(9, nfsServiceID, 3, uint32(NFSProcedureCommit), cat(opaque(file), u64(0), u32(0))),
		),
		cat(
			call(10, nfsServiceID, 3, uint32(NFSProcedureMkDir), cat(opaque(root), opaque([]byte("d")), sattr())),
			call(11, nfsServiceID, 3, uint32(NFSProcedureSymlink), cat(opaque(root), opaque([]byte("l")), sattr(), opaque([]byte("d")))),
			call(12, nfsServiceID, 3, uint32(NFSProcedureReadlink), opaque([]byte("h/l"))),
			call(13, nfsServiceID, 3, uint32(NFSProcedureLookup), cat(opaque(root), opaque([]byte("d")))),
			call(14, nfsServiceID, 3, uint32(NFSProcedureReadDir), cat(opaque(root), u64(0), make([]byte, 8), u32(4096))),
			call(15, nfsServiceID, 3, uint32(NFSProcedureReadDirPlus), cat(opaque(root), u64(0), make([]byte, 8), u32(4096), u32(8192))),
			call(16, nfsServiceID, 3, uint32(NFSProcedureRename), cat(opaque(root), opaque([]byte("d")), opaque(root), opaque([]byte("e")))),
			call(17, nfsServiceID, 3, uint32(NFSProcedureRmDir), cat(opaque(root), opaque([]byte("e")))),
			call(18, nfsServiceID, 3, uint32(NFSProcedureRemove), cat(opaque(root), opaque([]byte("l")))),
		),
		cat(
			call(19, nfsServiceID, 3, uint32(NFSProcedureAccess), cat(opaque(root), u32(0x3f))),
			call(20, nfsServiceID, 3, uint32(NFSProcedureFSStat), opaque(root)),
			call(21, nfsServiceID, 3, uint32(NFSProcedureFSInfo), opaque(root)),
			call(22, nfsServiceID, 3, uint32(NFSProcedurePathConf), opaque(root)),
			call(23, nfsServiceID, 3, uint32(NFSProcedureLink), cat(opaque(file), opaque(root), opaque([]byte("g")))),
			call(24, nfsServiceID, 3, uint32(NFSProcedureMkNod), cat(opaque(root), opaque([]byte("p")), u32(7), sattr())),
		),
		call(25, nfsServiceID, 4, 0, nil),
		call(26, 99, 1, 0, nil),
	} {
		f.Add(in)
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		fs := &boundedFS{memfs.New()}
		_ = fs.MkdirAll("d0", 0o755)
		_ = billyWrite(fs, "f0", []byte("data"))
		s := &Server{Handler: &pathHandler{fs: fs}}
		c := &fakeConn{r: bytes.NewReader(in)}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.newConn(c, cancel).serve(ctx)
		}()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Fatal("serve hangs")
		}
		out := c.w.Bytes()
		for len(out) > 0 {
			if len(out) < 4 {
				t.Fatalf("a reply's record mark cut off: %x", out)
			}
			m := binary.BigEndian.Uint32(out)
			n := int(m &^ (1 << 31))
			if m&(1<<31) == 0 || n < 12 || n > len(out)-4 {
				t.Fatalf("record mark %#x with %d bytes left", m, len(out)-4)
			}
			if typ := binary.BigEndian.Uint32(out[8:]); typ != 1 {
				t.Fatalf("reply of type %d", typ)
			}
			out = out[4+n:]
		}
	})
}

// call is an RPC call record (AUTH_UNIX cred, AUTH_NULL verifier).
func call(xid, prog, vers, proc uint32, args []byte) []byte {
	cred := cat(u32(0), opaque([]byte("fuzz")), u32(501), u32(20), u32(1), u32(20))
	b := cat(u32(xid), u32(0), u32(2), u32(prog), u32(vers), u32(proc),
		u32(1), opaque(cred), u32(0), u32(0), args)
	return append(u32(uint32(len(b))|1<<31), b...)
}

func u32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
func u64(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }

func opaque(b []byte) []byte {
	out := append(u32(uint32(len(b))), b...)
	return append(out, make([]byte, (4-len(b)%4)%4)...)
}

// sattr is a sattr3 that sets the mode only.
func sattr() []byte { return cat(u32(1), u32(0o644), u32(0), u32(0), u32(0), u32(0), u32(0)) }

func cat(bs ...[]byte) []byte { return bytes.Join(bs, nil) }

func billyWrite(fs billy.Filesystem, name string, b []byte) error {
	fh, err := fs.Create(name)
	if err != nil {
		return err
	}
	defer fh.Close()
	_, err = fh.Write(b)
	return err
}

// pathHandler hands out the path as the handle: "h", then "/" and each
// element.
type pathHandler struct{ fs *boundedFS }

func (h *pathHandler) Mount(_ context.Context, _ net.Conn, req MountRequest) (MountStatus, billy.Filesystem, []AuthFlavor) {
	if string(req.Dirpath) != "/" {
		return MountStatusErrNoEnt, nil, nil
	}
	return MountStatusOk, h.fs, []AuthFlavor{AuthFlavorUnix}
}

func (h *pathHandler) Change(billy.Filesystem) billy.Change { return h.fs }

func (h *pathHandler) FSStat(_ context.Context, _ billy.Filesystem, s *FSStat) error {
	s.TotalSize, s.FreeSize, s.AvailableSize = 1<<30, 1<<29, 1<<29
	return nil
}

func (h *pathHandler) ToHandle(_ billy.Filesystem, path []string) []byte {
	return []byte(strings.Join(append([]string{"h"}, path...), "/"))
}

func (h *pathHandler) FromHandle(fh []byte) (billy.Filesystem, []string, error) {
	s, ok := strings.CutPrefix(string(fh), "h")
	if !ok || s != "" && s[0] != '/' {
		return nil, nil, errors.New("stale")
	}
	if s == "" {
		return h.fs, []string{}, nil
	}
	return h.fs, strings.Split(s[1:], "/"), nil
}

func (h *pathHandler) InvalidateHandle(billy.Filesystem, []byte) error { return nil }
func (h *pathHandler) HandleLimit() int                                { return 1 << 16 }

// boundedFS is memfs with files of at most fileMax bytes (memfs would
// allocate whatever offset a WRITE names) and Change's methods.
type boundedFS struct{ billy.Filesystem }

const fileMax = 1 << 20

func (b *boundedFS) Create(n string) (billy.File, error) {
	return b.OpenFile(n, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
}
func (b *boundedFS) Open(n string) (billy.File, error) { return b.OpenFile(n, os.O_RDONLY, 0) }
func (b *boundedFS) OpenFile(n string, flag int, perm os.FileMode) (billy.File, error) {
	fh, err := b.Filesystem.OpenFile(n, flag, perm)
	if err != nil {
		return nil, err
	}
	return &boundedFile{File: fh}, nil
}
func (b *boundedFS) Chmod(n string, m os.FileMode) error {
	if c, ok := b.Filesystem.(billy.Change); ok {
		return c.Chmod(n, m)
	}
	return nil
}
func (b *boundedFS) Lchown(string, int, int) error               { return nil }
func (b *boundedFS) Chown(string, int, int) error                { return nil }
func (b *boundedFS) Chtimes(string, time.Time, time.Time) error  { return nil }
func (b *boundedFS) Chroot(string) (billy.Filesystem, error)     { return nil, errors.New("no chroot") }
func (b *boundedFS) TempFile(string, string) (billy.File, error) { return nil, errors.New("no temp") }
func (b *boundedFS) Capabilities() billy.Capability              { return billy.DefaultCapabilities }

type boundedFile struct {
	billy.File
	pos int64
}

var errTooBig = errors.New("file too big")

func (f *boundedFile) Seek(off int64, whence int) (int64, error) {
	if whence != io.SeekStart || off < 0 || off > fileMax {
		return 0, errTooBig
	}
	n, err := f.File.Seek(off, whence)
	f.pos = n
	return n, err
}
func (f *boundedFile) Write(p []byte) (int, error) {
	if f.pos+int64(len(p)) > fileMax {
		return 0, errTooBig
	}
	n, err := f.File.Write(p)
	f.pos += int64(n)
	return n, err
}
func (f *boundedFile) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 || off+int64(len(p)) > fileMax {
		return 0, errTooBig
	}
	w, ok := f.File.(io.WriterAt)
	if !ok {
		return 0, errors.New("no WriteAt")
	}
	return w.WriteAt(p, off)
}
func (f *boundedFile) Truncate(n int64) error {
	if n < 0 || n > fileMax {
		return errTooBig
	}
	return f.File.Truncate(n)
}

// fakeConn reads the fuzzer's bytes and keeps what is written.
type fakeConn struct {
	r *bytes.Reader
	w bytes.Buffer
}

func (c *fakeConn) Read(b []byte) (int, error)       { return c.r.Read(b) }
func (c *fakeConn) Write(b []byte) (int, error)      { return c.w.Write(b) }
func (c *fakeConn) Close() error                     { return nil }
func (c *fakeConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *fakeConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c *fakeConn) SetDeadline(time.Time) error      { return nil }
func (c *fakeConn) SetReadDeadline(time.Time) error  { return nil }
func (c *fakeConn) SetWriteDeadline(time.Time) error { return nil }
