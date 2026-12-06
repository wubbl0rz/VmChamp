package engine

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
)

// newc mode type bits.
const (
	cpioIFIFO   = 0o010000
	cpioIFCHR   = 0o020000
	cpioIFDIR   = 0o040000
	cpioIFBLK   = 0o060000
	cpioIFREG   = 0o100000
	cpioIFLNK   = 0o120000
	cpioTrailer = "TRAILER!!!"
)

// CpioWriter writes a newc ("070701") archive, the initramfs format. Parent
// dirs missing when an entry is written are added (0755, root), since the
// kernel's unpacker does not create them. xattrs are not kept.
type CpioWriter struct {
	w     io.Writer
	off   int64
	ino   uint32
	names map[string]bool   // every name written
	links map[string]uint32 // regular file -> ino, for hardlinks
	err   error
}

// NewCpioWriter writes to w. Close writes the trailer; it does not close w.
func NewCpioWriter(w io.Writer) *CpioWriter {
	return &CpioWriter{w: w, names: map[string]bool{}, links: map[string]uint32{}}
}

// cpioName turns "./a/b", "/a/b/" into "a/b"; "" is the root.
func cpioName(n string) string {
	return strings.TrimPrefix(path.Clean("/"+n), "/")
}

func (c *CpioWriter) write(p []byte) {
	if c.err != nil {
		return
	}
	n, err := c.w.Write(p)
	c.off += int64(n)
	c.err = err
}

func (c *CpioWriter) pad() {
	if r := c.off % 4; r != 0 {
		c.write(make([]byte, 4-r))
	}
}

type cpioHdr struct {
	ino, mode, uid, gid, nlink uint32
	mtime                      int64
	size                       int64
	rmaj, rmin                 uint32
	name                       string
}

func (c *CpioWriter) header(h cpioHdr) error {
	if h.size > 0xffffffff {
		return fmt.Errorf("cpio: %s: too big for newc", h.name)
	}
	s := fmt.Sprintf("070701%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x",
		h.ino, h.mode, h.uid, h.gid, h.nlink, uint32(h.mtime), uint32(h.size),
		0, 0, h.rmaj, h.rmin, len(h.name)+1, 0)
	c.write([]byte(s))
	c.write([]byte(h.name))
	c.write([]byte{0})
	c.pad()
	return c.err
}

// parents adds missing parent dirs of name.
func (c *CpioWriter) parents(name string, mtime int64) error {
	dir := path.Dir(name)
	if dir == "." || c.names[dir] {
		return nil
	}
	if err := c.parents(dir, mtime); err != nil {
		return err
	}
	c.names[dir] = true
	c.ino++
	return c.header(cpioHdr{ino: c.ino, mode: cpioIFDIR | 0o755, nlink: 2, mtime: mtime, name: dir})
}

// WriteTar writes one entry from a tar header; for a regular file, data is
// its content (h.Size bytes). nlink is the newc link count: 1, or for a
// regular file that is the target of later hardlinks, 2 or more. Hardlinks
// (TypeLink) must come after their target and carry no data, which is the
// kernel unpacker's convention (data on the first name).
func (c *CpioWriter) WriteTar(h *tar.Header, data io.Reader, nlink uint32) error {
	if c.err != nil {
		return c.err
	}
	name := cpioName(h.Name)
	if name == "" {
		return nil
	}
	mt := h.ModTime.Unix()
	if err := c.parents(name, mt); err != nil {
		return err
	}
	perm := uint32(h.Mode) & 0o7777
	hd := cpioHdr{mode: perm, uid: uint32(h.Uid), gid: uint32(h.Gid), nlink: 1, mtime: mt, name: name}
	var body io.Reader
	switch h.Typeflag {
	case tar.TypeDir:
		hd.mode |= cpioIFDIR
		hd.nlink = 2
	case tar.TypeReg:
		hd.mode |= cpioIFREG
		hd.size = h.Size
		body = data
		if nlink > 1 {
			hd.nlink = nlink
		}
		defer func() { c.links[name] = hd.ino }()
	case tar.TypeSymlink:
		hd.mode |= cpioIFLNK
		hd.size = int64(len(h.Linkname))
		body = strings.NewReader(h.Linkname)
	case tar.TypeLink:
		target := cpioName(h.Linkname)
		ino, ok := c.links[target]
		if !ok {
			return fmt.Errorf("cpio: hardlink %s: target %s is no regular file written before", name, target)
		}
		c.names[name] = true
		return c.header(cpioHdr{ino: ino, mode: cpioIFREG | perm, uid: hd.uid, gid: hd.gid, nlink: 2, mtime: mt, name: name})
	case tar.TypeChar:
		hd.mode |= cpioIFCHR
		hd.rmaj, hd.rmin = uint32(h.Devmajor), uint32(h.Devminor)
	case tar.TypeBlock:
		hd.mode |= cpioIFBLK
		hd.rmaj, hd.rmin = uint32(h.Devmajor), uint32(h.Devminor)
	case tar.TypeFifo:
		hd.mode |= cpioIFIFO
	default:
		return nil // xattr/global headers are consumed by archive/tar; skip the rest
	}
	c.ino++
	hd.ino = c.ino
	c.names[name] = true
	if err := c.header(hd); err != nil {
		return err
	}
	if body != nil {
		n, err := io.Copy(writerFunc(func(p []byte) (int, error) { c.write(p); return len(p), c.err }), io.LimitReader(body, hd.size))
		if err != nil {
			return err
		}
		if n != hd.size {
			return fmt.Errorf("cpio: %s: short data (%d of %d)", name, n, hd.size)
		}
		c.pad()
	}
	return c.err
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// AddFile writes a regular file owned by root.
func (c *CpioWriter) AddFile(name string, mode fs.FileMode, data []byte) error {
	return c.WriteTar(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: int64(mode.Perm()), Size: int64(len(data))},
		bytes.NewReader(data), 1)
}

// AddTarExcept copies a tar stream, without the entries skip (nil: none)
// tells by their cpio name ("etc/x"). A tar names hardlinks only after
// their target, but newc needs the count on the target, so it reads the
// tar twice: open must return the same stream each time.
func (c *CpioWriter) AddTarExcept(open func() (io.ReadCloser, error), skip func(name string) bool) error {
	if skip == nil {
		skip = func(string) bool { return false }
	}
	links := map[string]uint32{}
	if err := eachTar(open, func(h *tar.Header, _ io.Reader) error {
		if h.Typeflag == tar.TypeLink && !skip(cpioName(h.Name)) {
			links[cpioName(h.Linkname)]++
		}
		return nil
	}); err != nil {
		return err
	}
	return eachTar(open, func(h *tar.Header, r io.Reader) error {
		if skip(cpioName(h.Name)) {
			return nil
		}
		var nlink uint32 = 1
		if n := links[cpioName(h.Name)]; n > 0 {
			nlink = n + 1
		}
		return c.WriteTar(h, r, nlink)
	})
}

func eachTar(open func() (io.ReadCloser, error), f func(*tar.Header, io.Reader) error) error {
	rc, err := open()
	if err != nil {
		return err
	}
	defer rc.Close()
	tr := tar.NewReader(rc)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := f(h, tr); err != nil {
			return err
		}
	}
}

// Close writes the trailer.
func (c *CpioWriter) Close() error {
	if c.err != nil {
		return c.err
	}
	if err := c.header(cpioHdr{nlink: 1, name: cpioTrailer}); err != nil {
		return err
	}
	return c.err
}
