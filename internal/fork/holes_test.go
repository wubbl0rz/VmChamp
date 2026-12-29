package fork

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Every pattern of zeros and data arrives byte for byte.
func TestCopyHoles(t *testing.T) {
	data := bytes.Repeat([]byte("x"), holeBlock)
	zero := make([]byte, holeBlock)
	late := append(make([]byte, holeBlock-1), 'x') // one byte, the last
	for name, in := range map[string][]byte{
		"empty":          nil,
		"small zeros":    make([]byte, 10),
		"one block":      zero,
		"zeros at end":   bytes.Join([][]byte{data, zero, zero}, nil),
		"zeros at start": bytes.Join([][]byte{zero, data}, nil),
		"in between":     bytes.Join([][]byte{data, zero, data, late, []byte("tail")}, nil),
		"part at end":    bytes.Join([][]byte{data, zero, make([]byte, 77)}, nil),
	} {
		f, err := os.Create(filepath.Join(t.TempDir(), "f"))
		if err != nil {
			t.Fatal(err)
		}
		r := bytes.NewReader(append(bytes.Clone(in), "next entry"...))
		n, err := copyHoles(f, r, int64(len(in)))
		f.Close()
		if err != nil || n != int64(len(in)) {
			t.Errorf("%s: %d bytes, %v; want %d", name, n, err, len(in))
		}
		if got, err := os.ReadFile(f.Name()); err != nil || !bytes.Equal(got, in) {
			t.Errorf("%s: %d bytes arrive (%v), not the %d sent", name, len(got), err, len(in))
		}
		if rest, _ := io.ReadAll(r); string(rest) != "next entry" {
			t.Errorf("%s: left in the stream: %q", name, rest)
		}
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "short"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := copyHoles(f, bytes.NewReader(zero), 2*holeBlock); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a stream cut off: %v", err)
	}
}

// A sparse file of a tree takes no more room in the copy.
func TestUnpackKeepsHoles(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	const size = 32 << 20
	f, err := os.Create(filepath.Join(src, "disk.raw"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("in the middle"), size/2); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Truncate(size), f.Close()); err != nil {
		t.Fatal(err)
	}
	blocks := func(p string) int64 {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Size() != size {
			t.Fatalf("%s: %d bytes, want %d", p, fi.Size(), size)
		}
		return int64(fi.Sys().(*syscall.Stat_t).Blocks) * 512
	}
	if blocks(f.Name()) > size/4 {
		t.Skip("no sparse files here")
	}
	var b bytes.Buffer
	if _, err := Pack(&b, src, nil); err != nil {
		t.Fatal(err)
	}
	st, err := Unpack(&b, dst, size)
	if err != nil || st.Bytes != size {
		t.Fatalf("%d bytes, %v", st.Bytes, err)
	}
	if got := blocks(filepath.Join(dst, "disk.raw")); got > size/4 {
		t.Errorf("the copy takes %d bytes on disk", got)
	}
	want, _ := os.ReadFile(f.Name())
	if got, err := os.ReadFile(filepath.Join(dst, "disk.raw")); err != nil || !bytes.Equal(got, want) {
		t.Errorf("the copy differs (%v)", err)
	}
}
