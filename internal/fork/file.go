package fork

// An export file (vmchamp export, import) is what the source sends to a
// target, kept: no second format. Its first line is "vmchamp-export
// <Proto>", then comes the stream (hello, Manifest, parts) as zstd, then
// the footer, the sha256 of all before it. A file cut off or changed is
// refused by the footer before any of it is read (Export.Verify). The sum
// is no signature: who makes a file makes its sum, so what is in it stays
// untrusted, and the receive's own limits hold.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/klauspost/compress/zstd"
)

// FileMagic starts an export file, followed by a space, Proto and a newline.
const FileMagic = "vmchamp-export"

// FileExt is the extension of an export file.
const FileExt = ".vmchamp"

// footerStart comes before the sum in hex and a newline, at the file's end.
const footerStart = "\nsha256 "

const footerLen = len(footerStart) + 2*sha256.Size + 1

// fileWindow is the zstd window written, and the most a file may ask for
// (its memory when read).
const fileWindow = 8 << 20

// WriteFile writes m and its parts from trees (part name → dir) into the
// new file path (0600), whole or not at all: a file of that name is never
// replaced. It returns the file's size. progress, if not nil, gets the
// bytes of all parts read so far.
func WriteFile(ctx context.Context, path string, m *Manifest, trees map[string]string, progress func(int64)) (int64, error) {
	tmp := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".part-"+randHex())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmp) // renamed: gone already
	defer f.Close()
	if err := writeExport(ctxWriter{ctx, f}, m, trees, progress); err != nil {
		return 0, err
	}
	if err := f.Sync(); err != nil {
		return 0, err
	}
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	return fi.Size(), renameNoReplace(tmp, path)
}

// writeExport writes an export file to w.
func writeExport(w io.Writer, m *Manifest, trees map[string]string, progress func(int64)) error {
	m.Proto = Proto
	h := sha256.New()
	hw := io.MultiWriter(w, h)
	if _, err := fmt.Fprintf(hw, "%s %d\n", FileMagic, Proto); err != nil {
		return err
	}
	z, err := zstd.NewWriter(hw, zstd.WithWindowSize(fileWindow))
	if err != nil {
		return err
	}
	defer z.Close()
	if err := writeHello(z); err != nil {
		return err
	}
	if err := writeLine(z, m); err != nil {
		return err
	}
	var sent int64
	for _, pt := range m.Parts {
		base := sent
		st, err := pack(z, trees[pt.Name], leftOut[pt.Name], func(n int64) {
			if progress != nil {
				progress(base + n)
			}
		})
		if err != nil {
			return fmt.Errorf("the %s: %w", partWords(pt.Name), err)
		}
		sent += st.Bytes
	}
	if err := z.Close(); err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s%s\n", footerStart, hex.EncodeToString(h.Sum(nil)))
	return err
}

// Export is an export file open for reading.
type Export struct {
	f    *os.File
	head int64 // the first line's length
	size int64
}

// OpenFile opens the export file path and reads its first line. A file of
// another kind or another version is an error; Verify checks the rest.
func OpenFile(path string) (*Export, error) {
	// O_NONBLOCK: a fifo must not hang the open.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", path)
	}
	var head int64
	if err == nil {
		if head, err = readFileHead(f); err != nil {
			err = fmt.Errorf("%s %w", path, err)
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return &Export{f: f, head: head, size: fi.Size()}, nil
}

var errNotExport = errors.New("is not a vmchamp export file")

// readFileHead reads an export file's first line: its length. The errors
// go on after the file's name.
func readFileHead(r io.ReaderAt) (int64, error) {
	b := make([]byte, len(FileMagic)+16)
	n, err := r.ReadAt(b, 0)
	if err != nil && err != io.EOF {
		return 0, fmt.Errorf("cannot be read: %w", err)
	}
	line, _, ok := strings.Cut(string(b[:n]), "\n")
	v, magic := strings.CutPrefix(line, FileMagic+" ")
	if !ok || !magic {
		return 0, errNotExport
	}
	proto, err := strconv.Atoi(v)
	switch {
	case err != nil || proto < 1:
		return 0, errNotExport
	case proto > Proto:
		return 0, fmt.Errorf("is from a newer vmchamp (export %d, this one reads %d): vmchamp self upgrade", proto, Proto)
	case proto < Proto:
		return 0, fmt.Errorf("is from an older vmchamp (export %d, this one reads %d): export it again with this version", proto, Proto)
	}
	return int64(len(line)) + 1, nil
}

// Size is the file's size.
func (e *Export) Size() int64 { return e.size }

// Close closes the file.
func (e *Export) Close() error { return e.f.Close() }

// Verify reads the whole file and checks its sum: a file cut off or
// changed is an error. progress, if not nil, gets the bytes read so far.
func (e *Export) Verify(ctx context.Context, progress func(int64)) error {
	end := e.size - int64(footerLen)
	foot := make([]byte, footerLen)
	if end < e.head {
		return errors.New("is not complete: it ends early, copy or export it again")
	}
	if _, err := e.f.ReadAt(foot, end); err != nil {
		return fmt.Errorf("cannot be read: %w", err)
	}
	sum, ok := strings.CutPrefix(string(foot), footerStart)
	if !ok || sum[len(sum)-1] != '\n' {
		return errors.New("is not complete: it ends early, copy or export it again")
	}
	h := sha256.New()
	if _, err := io.Copy(h, ctxReader{ctx, counted(io.NewSectionReader(e.f, 0, end), progress)}); err != nil {
		return fmt.Errorf("cannot be read: %w", err)
	}
	if hex.EncodeToString(h.Sum(nil)) != sum[:len(sum)-1] {
		return errors.New("is damaged: its content does not match its sum, copy or export it again")
	}
	return nil
}

// Receive puts the project of the file in place, as Receive does with a
// source's stream (place's Place has Import set). progress, if not nil,
// gets the bytes of the file read so far, of Size.
func (e *Export) Receive(version string, place func(*Manifest) (*Place, error), progress func(int64)) error {
	body := io.NewSectionReader(e.f, e.head, max(e.size-e.head-int64(footerLen), 0))
	z, err := zstd.NewReader(counted(body, progress), zstd.WithDecoderMaxWindow(fileWindow),
		zstd.WithDecoderLowmem(true), zstd.WithDecoderConcurrency(1)) // no reading ahead: progress is the caller's goroutine
	if err != nil {
		return err
	}
	defer z.Close()
	return Receive(z, io.Discard, version, place)
}

// counted is r that tells progress (nil: nobody) the bytes read so far.
func counted(r io.Reader, progress func(int64)) io.Reader {
	if progress == nil {
		return r
	}
	return &progressReader{r: r, on: progress}
}

// ctxWriter and ctxReader fail once ctx ends: Ctrl+C in a big home.
type ctxWriter struct {
	ctx context.Context
	w   io.Writer
}

func (c ctxWriter) Write(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.w.Write(b)
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}
