package engine

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// DownloadPinned fetches url into dir (named after the URL's last element)
// unless a file with sha256 sum is already there, and returns it open,
// at its start; the caller closes it. The sum is that of what the
// returned file holds: it is checked on the open file, which is what the
// caller then reads, not on a path that may change meanwhile. A download
// goes to a temp file that is renamed once its sum matches.
func DownloadPinned(ctx context.Context, url, sum, dir string) (*os.File, error) {
	dst := filepath.Join(dir, path.Base(url))
	if f, err := os.Open(dst); err == nil {
		if got, err := fdSHA256(f); err == nil && got == sum {
			return f, nil
		}
		f.Close()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(f.Name())
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), resp.Body); err != nil {
		return nil, err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return nil, fmt.Errorf("%s: sha256 %s, want %s", url, got, sum)
	}
	if err := f.Sync(); err != nil {
		return nil, err
	}
	if err := os.Rename(f.Name(), dst); err != nil {
		return nil, err
	}
	// The same open file under its new name, for the caller's messages.
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		return nil, err
	}
	f.Close()
	ok = true
	nf := os.NewFile(uintptr(fd), dst)
	if _, err := nf.Seek(0, io.SeekStart); err != nil {
		nf.Close()
		return nil, err
	}
	return nf, nil
}

// fdSHA256 is the sha256 of what f holds, read from its start; f is left
// at its start again.
func fdSHA256(f *os.File) (string, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return fdSHA256(f)
}

// DebData reads a .deb's data.tar.* entries. Names keep the tar's form
// ("./usr/lib/…"); use debName to normalize.
type DebData struct {
	*tar.Reader
	closers []func() error
}

// Close releases the decompressor and the file.
func (d *DebData) Close() error {
	var errs []error
	for i := len(d.closers) - 1; i >= 0; i-- {
		errs = append(errs, d.closers[i]())
	}
	return errors.Join(errs...)
}

// DebFiles returns the data.tar (.xz, .zst, .gz or plain) of the .deb f
// as a tar reader. It reads f from its start without moving f's offset,
// so f can be read so more than once (and at once); closing it leaves f
// open.
func DebFiles(f *os.File) (*DebData, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	p := f.Name()
	d := &DebData{}
	member, mname, err := arMember(bufio.NewReader(io.NewSectionReader(f, 0, fi.Size())), "data.tar")
	if err != nil {
		d.Close()
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	var r io.Reader
	switch {
	case mname == "data.tar":
		r = member
	case strings.HasSuffix(mname, ".xz"):
		x, err := xz.NewReader(bufio.NewReaderSize(member, 1<<20))
		if err != nil {
			d.Close()
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		r = x
	case strings.HasSuffix(mname, ".zst"):
		z, err := zstd.NewReader(member)
		if err != nil {
			d.Close()
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		d.closers = append(d.closers, func() error { z.Close(); return nil })
		r = z
	case strings.HasSuffix(mname, ".gz"):
		z, err := gzip.NewReader(member)
		if err != nil {
			d.Close()
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		d.closers = append(d.closers, z.Close)
		r = z
	default:
		d.Close()
		return nil, fmt.Errorf("%s: unsupported %s", p, mname)
	}
	d.Reader = tar.NewReader(r)
	return d, nil
}

// arMember scans an ar archive for the first member whose name starts with
// prefix and returns a reader over its data.
func arMember(r *bufio.Reader, prefix string) (io.Reader, string, error) {
	magic := make([]byte, 8)
	if _, err := io.ReadFull(r, magic); err != nil || string(magic) != "!<arch>\n" {
		return nil, "", fmt.Errorf("not an ar archive")
	}
	hdr := make([]byte, 60)
	for {
		if _, err := io.ReadFull(r, hdr); err != nil {
			if err == io.EOF {
				return nil, "", fmt.Errorf("no %s* member", prefix)
			}
			return nil, "", err
		}
		if string(hdr[58:60]) != "`\n" {
			return nil, "", fmt.Errorf("bad ar header")
		}
		name := strings.TrimSuffix(strings.TrimSpace(string(hdr[0:16])), "/")
		size, err := strconv.ParseInt(strings.TrimSpace(string(hdr[48:58])), 10, 64)
		if err != nil || size < 0 {
			return nil, "", fmt.Errorf("bad ar member size")
		}
		if strings.HasPrefix(name, prefix) {
			return io.LimitReader(r, size), name, nil
		}
		if _, err := r.Discard(int(size + size%2)); err != nil {
			return nil, "", err
		}
	}
}

// debName normalizes a tar name: "./usr/lib/x" -> "usr/lib/x".
func debName(n string) string {
	return strings.TrimPrefix(path.Clean("/"+n), "/")
}

// Kernel is what ExtractKernel takes from a linux-image .deb.
type Kernel struct {
	Version   string
	Vmlinuz   string   // file on disk
	ModuleDir string   // "usr/lib/modules/<ver>" (or "lib/…"), as in the .deb
	Modules   []Module // load order, deps first
}

// Module is a decompressed kernel module.
type Module struct {
	Name string
	Path string // relative to ModuleDir, without the compression suffix
	Data []byte
}

// ExtractKernel writes boot/vmlinuz-<ver> from the .deb to dir and returns
// the modules want with all their deps, decompressed. Builtins are skipped.
// Deps come from modules.dep if the .deb has it, else from .modinfo.
func ExtractKernel(deb *os.File, dir string, want []string) (*Kernel, error) {
	d, err := DebFiles(deb)
	if err != nil {
		return nil, err
	}
	defer d.Close()

	k := &Kernel{}
	raw := map[string][]byte{} // module file (relative) -> compressed data
	g := newModGraph()
	var depFile []byte
	for {
		h, err := d.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", deb.Name(), err)
		}
		n := debName(h.Name)
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if v, ok := strings.CutPrefix(n, "boot/vmlinuz-"); ok {
			if k.Version != "" && k.Version != v {
				return nil, fmt.Errorf("%s: kernels %s and %s", deb.Name(), k.Version, v)
			}
			k.Version = v
			k.Vmlinuz = filepath.Join(dir, "vmlinuz-"+v)
			if err := fsutil.WriteFrom(k.Vmlinuz, d, 0o644); err != nil {
				return nil, err
			}
			continue
		}
		mdir, rel, ok := moduleFile(n)
		if !ok {
			continue
		}
		if k.ModuleDir == "" {
			k.ModuleDir = mdir
		} else if k.ModuleDir != mdir {
			return nil, fmt.Errorf("%s: modules in %s and %s", deb.Name(), k.ModuleDir, mdir)
		}
		switch {
		case rel == "modules.dep":
			if depFile, err = io.ReadAll(d); err != nil {
				return nil, err
			}
		case rel == "modules.builtin":
			if err := g.ParseBuiltin(d); err != nil {
				return nil, err
			}
		case rel == "modules.builtin.modinfo":
			b, err := io.ReadAll(d)
			if err != nil {
				return nil, err
			}
			g.ParseBuiltinModinfo(b)
		case strings.Contains(path.Base(rel), ".ko"):
			b, err := io.ReadAll(d)
			if err != nil {
				return nil, err
			}
			raw[rel] = b
			g.Path[ModName(rel)] = rel
		}
	}
	if k.Version == "" {
		return nil, fmt.Errorf("%s: no boot/vmlinuz-*", deb.Name())
	}
	if k.ModuleDir != "" && path.Base(k.ModuleDir) != k.Version {
		return nil, fmt.Errorf("%s: modules for %s, kernel %s", deb.Name(), path.Base(k.ModuleDir), k.Version)
	}

	plain := map[string][]byte{}
	load := func(n string) ([]byte, error) {
		if b, ok := plain[n]; ok {
			return b, nil
		}
		b, err := DecompressModule(g.Path[n], raw[g.Path[n]])
		if err != nil {
			return nil, err
		}
		plain[n] = b
		return b, nil
	}
	if depFile != nil {
		dg, err := ParseModulesDep(bytes.NewReader(depFile))
		if err != nil {
			return nil, err
		}
		g.Deps = dg.Deps
	} else {
		// Read .modinfo for the closure of want only.
		queue := append([]string(nil), want...)
		for len(queue) > 0 {
			n := ModName(queue[0])
			queue = queue[1:]
			if _, seen := g.Deps[n]; seen || g.Builtin[n] {
				continue
			}
			if _, ok := g.Path[n]; !ok {
				continue // Resolve reports it
			}
			b, err := load(n)
			if err != nil {
				return nil, err
			}
			deps, err := ModuleDepends(b)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", g.Path[n], err)
			}
			g.Deps[n] = deps
			queue = append(queue, deps...)
		}
	}
	order, err := g.Resolve(want)
	if err != nil {
		return nil, err
	}
	for _, n := range order {
		b, err := load(n)
		if err != nil {
			return nil, err
		}
		k.Modules = append(k.Modules, Module{Name: n, Path: UncompressedModPath(g.Path[n]), Data: b})
	}
	return k, nil
}

// moduleFile splits "usr/lib/modules/<ver>/kernel/x.ko" into its module dir
// and the path below it.
func moduleFile(n string) (dir, rel string, ok bool) {
	for _, p := range []string{"usr/lib/modules/", "lib/modules/"} {
		if s, found := strings.CutPrefix(n, p); found {
			ver, rel, found := strings.Cut(s, "/")
			if !found || rel == "" {
				return "", "", false
			}
			return p + ver, rel, true
		}
	}
	return "", "", false
}
