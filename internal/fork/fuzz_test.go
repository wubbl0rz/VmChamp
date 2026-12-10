package fork

import (
	"archive/tar"
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// FuzzUnpack: whatever stream the other end sends, Unpack writes only
// into its dir: beside it nothing appears, not through "..", absolute
// names or symlinks it made before.
func FuzzUnpack(f *testing.F) {
	src := f.TempDir()
	os.MkdirAll(filepath.Join(src, "a", "b"), 0o755)
	os.WriteFile(filepath.Join(src, "a", "b", "f"), []byte("x"), 0o644)
	os.Symlink("../..", filepath.Join(src, "a", "up"))
	var packed bytes.Buffer
	if _, err := Pack(&packed, src, nil); err != nil {
		f.Fatal(err)
	}
	f.Add(packed.Bytes())
	for _, entries := range [][]tar.Header{
		{{Name: "../x", Typeflag: tar.TypeReg}},
		{{Name: "l", Typeflag: tar.TypeSymlink, Linkname: ".."}, {Name: "l/x", Typeflag: tar.TypeReg}},
		{{Name: "/abs", Typeflag: tar.TypeReg}},
		{{Name: "d/../../y", Typeflag: tar.TypeDir}},
		{{Name: "h", Typeflag: tar.TypeLink, Linkname: "/etc/passwd"}},
		{{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "/"}, {Name: "l/z", Typeflag: tar.TypeDir}},
	} {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		for _, h := range entries {
			h.Mode = 0o755
			tw.WriteHeader(&h)
		}
		tw.Close()
		b.WriteString("{\"files\":1}\n")
		f.Add(b.Bytes())
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		parent := t.TempDir()
		dir := filepath.Join(parent, "in")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		Unpack(bufio.NewReader(bytes.NewReader(data)), dir)
		ents, err := os.ReadDir(parent)
		if err != nil {
			t.Fatal(err)
		}
		if len(ents) != 1 || ents[0].Name() != "in" {
			t.Fatalf("beside the dir: %v", ents)
		}
		if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
			t.Fatalf("the dir itself: %v, %v", fi, err)
		}
		// Read-only dirs it made must not keep TempDir's cleanup from
		// removing them.
		filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(p, 0o700)
			}
			return nil
		})
	})
}

// FuzzReadLine: a JSON line of the other end reads into a Manifest or
// fails, never panics.
func FuzzReadLine(f *testing.F) {
	f.Add([]byte("vmchamp-fork 1\n{\"proto\":1,\"name\":\"web\",\"dir\":\"~/p\",\"parts\":[{\"name\":\"dir\"}]}\n"))
	f.Add([]byte("vmchamp-fork x\n{}\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		r := bufio.NewReader(bytes.NewReader(data))
		if _, err := readHello(r); err != nil {
			return
		}
		var m Manifest
		readLine(r, &m)
	})
}
