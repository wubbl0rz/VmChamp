package fork

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// rawBlock is a raw tar header block: ustar, or old GNU ("ustar  ").
func rawBlock(name string, typ byte, size int64, gnu bool) []byte {
	b := make([]byte, 512)
	copy(b[0:], name)
	copy(b[100:], "0000644\x00")
	copy(b[108:], "0000000\x00")
	copy(b[116:], "0000000\x00")
	copy(b[124:], fmt.Sprintf("%011o\x00", size))
	copy(b[136:], "00000000000\x00")
	b[156] = typ
	if gnu {
		copy(b[257:], "ustar  \x00")
		// One sparse entry (offset 0, 0 bytes), realsize at 483.
		copy(b[386:], fmt.Sprintf("%011o\x00", 0))
		copy(b[398:], fmt.Sprintf("%011o\x00", 0))
		copy(b[483:], fmt.Sprintf("%011o\x00", size))
		copy(b[124:], fmt.Sprintf("%011o\x00", 0))
	} else {
		copy(b[257:], "ustar\x00")
		copy(b[263:], "00")
	}
	for i := 148; i < 156; i++ {
		b[i] = ' '
	}
	sum := 0
	for _, c := range b {
		sum += int(c)
	}
	copy(b[148:], fmt.Sprintf("%06o\x00 ", sum))
	return b
}

func paxRecord(k, v string) string {
	s := " " + k + "=" + v + "\n"
	n := len(s)
	for {
		t := fmt.Sprintf("%d%s", n, s)
		if len(t) == n {
			return t
		}
		n = len(t)
	}
}

func padBlock(b []byte) []byte {
	if r := len(b) % 512; r != 0 {
		b = append(b, make([]byte, 512-r)...)
	}
	return b
}

// dirSize is the bytes of the regular files under dir.
func dirSize(dir string) int64 {
	var n int64
	filepath.Walk(dir, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			n += fi.Size()
		}
		return nil
	})
	return n
}

// A few bytes of a sparse header stand for any size: refused, whatever
// the limit, and nothing big is written.
func TestUnpackRefusesSparse(t *testing.T) {
	pax := func(real int64) []byte {
		recs := paxRecord("GNU.sparse.major", "0") + paxRecord("GNU.sparse.minor", "1") +
			paxRecord("GNU.sparse.realsize", fmt.Sprint(real)) + paxRecord("GNU.sparse.numblocks", "1") + paxRecord("GNU.sparse.map", "0,0")
		var b bytes.Buffer
		b.Write(rawBlock("PaxHeaders/bomb", 'x', int64(len(recs)), false))
		b.Write(padBlock([]byte(recs)))
		b.Write(rawBlock("bomb", '0', 0, false))
		b.Write(make([]byte, 1024))
		b.WriteString("{\"files\":1}\n")
		return b.Bytes()
	}
	gnu := func(real int64) []byte {
		var b bytes.Buffer
		b.Write(rawBlock("bomb", 'S', real, true))
		b.Write(make([]byte, 1024))
		b.WriteString("{\"files\":1}\n")
		return b.Bytes()
	}
	for name, data := range map[string][]byte{
		"pax 1 GiB": pax(1 << 30),
		"pax small": pax(1000),
		"gnu 1 GiB": gnu(1 << 30),
		"gnu small": gnu(1000),
	} {
		t.Run(name, func(t *testing.T) {
			dst := t.TempDir()
			_, err := Unpack(bufio.NewReader(bytes.NewReader(data)), dst, 1<<20)
			if err == nil || !strings.Contains(err.Error(), "sparse") {
				t.Errorf("not refused as sparse: %v", err)
			}
			if n := dirSize(dst); n > 0 {
				t.Errorf("wrote %d bytes", n)
			}
		})
	}
}

// More than the limit is refused before it is written; up to it passes.
func TestUnpackLimit(t *testing.T) {
	src := t.TempDir()
	write(t, src, map[string]string{"a": strings.Repeat("x", 600<<10), "b": strings.Repeat("y", 600<<10)})
	var buf bytes.Buffer
	st, err := Pack(&buf, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if _, err := Unpack(bytes.NewReader(buf.Bytes()), dst, 1<<20); err == nil || !strings.Contains(err.Error(), "goes past the room made for it (1048576 bytes)") {
		t.Errorf("over the limit: %v", err)
	}
	if n := dirSize(dst); n > 1<<20 {
		t.Errorf("wrote %d bytes", n)
	}
	dst = t.TempDir()
	if got, err := Unpack(bytes.NewReader(buf.Bytes()), dst, st.Bytes); err != nil || got.Bytes != st.Bytes {
		t.Errorf("at the limit: %v, %d bytes", err, got.Bytes)
	}
}

// A fifo swapped in for a file after the walk: skipped, never opened
// blocking (the test would hang).
func TestOpenRegularFifo(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	os.Symlink("fifo", filepath.Join(dir, "link"))
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, name := range []string{"fifo", "link"} {
		if _, err := openRegular(nil, filepath.Join(dir, name)); err != errNotRegular {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := openRegular(root, name); err != errNotRegular {
			t.Errorf("%s in the root: %v", name, err)
		}
	}
}

// The receive holds a part to the room it checked for the manifest's
// bytes: a tree that grew since (or a lying manifest) is refused before
// the extra is written.
func TestReceiveLimit(t *testing.T) {
	src := t.TempDir()
	f, err := os.Create(filepath.Join(src, "big"))
	if err != nil {
		t.Fatal(err)
	}
	f.Truncate(room(0) + 1) // a hole: no disk here
	f.Close()
	target := t.TempDir()
	pl := place(target)
	pr, pw := io.Pipe()
	go func() {
		writeHello(pw)
		writeLine(pw, Manifest{Proto: Proto, Name: "app", Scratch: true, Settings: "x", Parts: []Part{{Name: PartHome, Bytes: 0, Files: 1}}})
		_, err := Pack(pw, src, nil)
		pw.CloseWithError(err)
	}()
	err = Receive(pr, io.Discard, "v", func(*Manifest) (*Place, error) { q := *pl; q.Dir = ""; return &q, nil })
	pr.Close()
	if err == nil || !strings.Contains(err.Error(), "goes past the room") {
		t.Errorf("over the room: %v", err)
	}
	if n := dirSize(target); n > 0 {
		t.Errorf("wrote %d bytes", n)
	}
}
