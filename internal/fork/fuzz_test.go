package fork

import (
	"archive/tar"
	"bufio"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// FuzzUnpack: whatever stream the other end sends, Unpack writes only
// into its dir: beside it nothing appears, not through "..", absolute
// names or symlinks it made before; and it never hangs (10 s).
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
		done := make(chan struct{})
		go func() {
			defer close(done)
			Unpack(bufio.NewReader(bytes.NewReader(data)), dir, 1<<20)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("Unpack hangs on %q", data)
		}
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

// FuzzReceive: whatever the source sends, the receive writes only under
// its place's dirs (beside them nothing appears), leaves no temp dir or
// journal, and on an error puts nothing in place.
func FuzzReceive(f *testing.F) {
	src := f.TempDir()
	os.MkdirAll(filepath.Join(src, "a"), 0o755)
	os.WriteFile(filepath.Join(src, "a", "f"), []byte("x"), 0o644)
	os.Symlink("..", filepath.Join(src, "up"))
	var tree bytes.Buffer
	st, err := Pack(&tree, src, nil)
	if err != nil {
		f.Fatal(err)
	}
	rules, custom := "allow name/https @office:443\n", "#!/bin/sh\n"
	for _, m := range []Manifest{
		{Proto: Proto, Name: "app", Dir: "src/app", Settings: "x", Rules: &rules, Custom: &custom,
			Groups: "group @office\n  include a.example.com\n", Features: map[string]string{"mine": "summary = \"m\"\n\n[packages]\ndefault = [\"jq\"]\n"},
			Parts: []Part{{Name: PartDir, Bytes: st.Bytes, Files: st.Files}, {Name: PartHome, Bytes: st.Bytes, Files: st.Files}}},
		{Proto: Proto, Name: "app", Scratch: true, Settings: "x", Parts: []Part{{Name: PartHome, Bytes: st.Bytes, Files: st.Files}}},
		{Proto: Proto, Name: "app", Dir: "src/app", NoDir: true, Settings: "x"},
	} {
		var b bytes.Buffer
		writeHello(&b)
		writeLine(&b, m)
		for range m.Parts {
			b.Write(tree.Bytes())
		}
		f.Add(b.Bytes())
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		parent := t.TempDir()
		root := filepath.Join(parent, "r")
		os.MkdirAll(filepath.Join(root, "src"), 0o755)
		pl := place(root)
		err := Receive(bytes.NewReader(data), io.Discard, "v", func(m *Manifest) (*Place, error) {
			q := *pl
			if m.Scratch {
				q.Dir = ""
			}
			if m.NoDir {
				// --no-dir: the directory is there already.
				os.Mkdir(q.Dir, 0o755)
				pl.Dir = ""
			}
			return &q, nil
		})
		if ents, _ := os.ReadDir(parent); len(ents) != 1 || ents[0].Name() != "r" {
			t.Fatalf("beside the place: %v", ents)
		}
		if left := temps(t, root); len(left) > 0 {
			t.Fatalf("left behind: %v", left)
		}
		if err != nil {
			for _, p := range []string{pl.SettingsFile, cmpOr(pl.Dir, pl.SettingsFile), pl.HomeDir, pl.RulesFile, pl.CustomFile, pl.GroupsFile} {
				if _, serr := os.Lstat(p); serr == nil {
					t.Fatalf("%s there after %v", p, err)
				}
			}
			if ents, _ := os.ReadDir(pl.FeaturesDir); len(ents) > 0 {
				t.Fatalf("features there after %v", err)
			}
		}
		project.RemoveHome(parent)
	})
}
