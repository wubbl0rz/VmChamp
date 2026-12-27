package fork

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// exportOf is a file of the sample tree as directory and home.
func exportOf(t *testing.T) (path, src string) {
	t.Helper()
	src = sampleTree(t)
	write(t, src, map[string]string{".claude/.credentials.json": "login"})
	rules := "allow name/https @office:443\n"
	m := &Manifest{Version: "v1", From: "laptop", Name: "app", Dir: "app", Settings: "x", Rules: &rules,
		Groups: "group @office\n  include a.example.com\n", Features: map[string]string{"mine": myFeature}}
	trees := map[string]string{PartDir: src, PartHome: src}
	for _, n := range []string{PartDir, PartHome} {
		st, err := MeasurePart(n, src)
		if err != nil {
			t.Fatal(err)
		}
		m.Parts = append(m.Parts, Part{Name: n, Bytes: st.Bytes, Files: st.Files})
	}
	path = filepath.Join(t.TempDir(), "app.vmchamp")
	if _, err := WriteFile(t.Context(), path, m, trees, nil); err != nil {
		t.Fatal(err)
	}
	return path, src
}

// importTo opens, verifies and receives path into a place under dir.
func importTo(t *testing.T, path, dir string, change func(*Place)) error {
	t.Helper()
	e, err := OpenFile(path)
	if err != nil {
		return err
	}
	defer e.Close()
	if err := e.Verify(t.Context(), nil); err != nil {
		return err
	}
	return e.Receive("v1", func(m *Manifest) (*Place, error) {
		pl := place(dir)
		pl.Host, pl.FromFile = "this host", true
		if m.Scratch {
			pl.Dir = ""
		}
		if change != nil {
			change(pl)
		}
		return pl, nil
	}, nil)
}

// target is an empty target dir; empty tells what is in it beyond src/.
func newTarget(t *testing.T) string {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { project.RemoveHome(filepath.Join(dir, "src")); project.RemoveHome(filepath.Join(dir, "data")) })
	return dir
}

// placed are the project's files under dir (not empty dirs).
func placed(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, l := range tree(t, dir) {
		if !strings.Contains(l, " d") {
			out = append(out, l)
		}
	}
	return out
}

func TestExportFile(t *testing.T) {
	path, src := exportOf(t)
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the file: %v %v, want 0600", fi.Mode(), err)
	}
	if ents, _ := os.ReadDir(filepath.Dir(path)); len(ents) != 1 {
		t.Errorf("beside the file: %v", ents)
	}
	dst := newTarget(t)
	if err := importTo(t, path, dst, nil); err != nil {
		t.Fatal(err)
	}
	pl := place(dst)
	want := withoutFifo(tree(t, src))
	if got := tree(t, pl.Dir); !slices.Equal(got, want) {
		t.Errorf("the directory\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, err := os.Stat(filepath.Join(pl.HomeDir, ".claude/.credentials.json")); err == nil {
		t.Error("the login of Claude Code is in the file")
	}
	if b, _ := os.ReadFile(filepath.Join(pl.HomeDir, ".ssh/id_ed25519")); string(b) != "secret" {
		t.Error("the home")
	}
	if b, _ := os.ReadFile(pl.GroupsFile); !strings.HasPrefix(string(b), "# from laptop (vmchamp fork)\n") {
		t.Errorf("groups %q", b)
	}
	if left := temps(t, dst); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	// Again: there already, in words for a file.
	if err := importTo(t, path, dst, nil); err == nil || !strings.Contains(err.Error(), "is there already, and fork never writes into it") {
		t.Errorf("again: %v", err)
	}
}

// A file that is there is never replaced, and a cancelled or failed
// export leaves nothing.
func TestWriteFileNoReplace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.vmchamp")
	os.WriteFile(path, []byte("mine"), 0o644)
	if _, err := WriteFile(t.Context(), path, &Manifest{Name: "app"}, nil, nil); !errors.Is(err, os.ErrExist) {
		t.Errorf("over a file: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "mine" {
		t.Errorf("replaced: %q", b)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := WriteFile(ctx, filepath.Join(dir, "y.vmchamp"), &Manifest{Name: "app"}, nil, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("left: %v", ents)
	}
}

// A file cut off or changed anywhere is refused before a byte is written.
func TestExportFileDamaged(t *testing.T) {
	path, _ := exportOf(t)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	n := len(good)
	cases := map[string][]byte{"empty": {}, "longer": append(slices.Clone(good), 'x'), "only the head": good[:len(FileMagic)+3]}
	for _, cut := range []int{1, 10, footerLen, footerLen + 1, n / 2, n - 30} {
		cases[fmt.Sprintf("cut by %d", cut)] = good[:n-cut]
	}
	for _, at := range []int{0, len(FileMagic) + 1, 20, 100, n / 2, n - footerLen, n - 10, n - 1} {
		b := slices.Clone(good)
		b[at] ^= 0x20
		cases[fmt.Sprintf("changed at %d", at)] = b
	}
	for name, b := range cases {
		p := filepath.Join(t.TempDir(), "f")
		os.WriteFile(p, b, 0o600)
		dst := newTarget(t)
		if err := importTo(t, p, dst, nil); err == nil {
			t.Errorf("%s: taken", name)
		}
		if got := tree(t, dst); len(got) != 1 {
			t.Errorf("%s: wrote %v", name, got)
		}
	}
}

func TestOpenFileKinds(t *testing.T) {
	dir := t.TempDir()
	for name, c := range map[string]struct{ text, want string }{
		"other":   {"PK\x03\x04", "is not a file of vmchamp fork"},
		"stream":  {"vmchamp-fork 1\n{}\n", "is not a file of vmchamp fork"},
		"no line": {"vmchamp-fork-file 1", "is not a file of vmchamp fork"},
		"word":    {"vmchamp-fork-file x\n", "is not a file of vmchamp fork"},
		"minus":   {"vmchamp-fork-file -1\n", "is not a file of vmchamp fork"},
		"newer":   {fmt.Sprintf("vmchamp-fork-file %d\n", Proto+1), "is from a newer vmchamp"},
	} {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(c.text), 0o600)
		if _, err := OpenFile(p); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{fifo, dir} {
		if _, err := OpenFile(p); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("%s: %v", p, err)
		}
	}
}

// forged is a file with a right sum around any stream, as someone
// who means harm makes it.
func forged(t testing.TB, stream []byte) string {
	t.Helper()
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s %d\n", FileMagic, Proto)
	z, err := zstd.NewWriter(&b)
	if err != nil {
		t.Fatal(err)
	}
	z.Write(stream)
	z.Close()
	sum := sha256.Sum256(b.Bytes())
	fmt.Fprintf(&b, "%s%s\n", footerStart, hex.EncodeToString(sum[:]))
	p := filepath.Join(t.TempDir(), "forged.vmchamp")
	if err := os.WriteFile(p, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// scratchStream is a scratch project whose home is the tar entries hdrs,
// announced as files and size.
func scratchStream(t testing.TB, files int, size int64, hdrs ...tar.Header) []byte {
	var b, tr bytes.Buffer
	writeHello(&b)
	writeLine(&b, Manifest{Proto: Proto, Name: "app", Scratch: true, Settings: "x", Parts: []Part{{Name: PartHome, Bytes: size, Files: files}}})
	tw := tar.NewWriter(&tr)
	for _, h := range hdrs {
		if h.Mode == 0 {
			h.Mode = 0o755
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	sum := sha256.Sum256(tr.Bytes())
	b.Write(tr.Bytes())
	writeLine(&b, Trailer{Files: len(hdrs), SHA256: hex.EncodeToString(sum[:])})
	return b.Bytes()
}

// A forged file with a right sum: paths out of its place, more files or
// bytes than announced, absurd announcements are refused, nothing stays.
func TestForgedFile(t *testing.T) {
	reg := func(n string) tar.Header { return tar.Header{Name: n, Typeflag: tar.TypeReg} }
	many := make([]tar.Header, 3000)
	for i := range many {
		many[i] = reg(fmt.Sprintf("f%d", i))
	}
	for name, stream := range map[string][]byte{
		"dotdot":       scratchStream(t, 1, 0, reg("../../../evil")),
		"absolute":     scratchStream(t, 1, 0, reg("/tmp/evil")),
		"through link": scratchStream(t, 2, 0, tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "../../.."}, reg("l/evil")),
		"many files":   scratchStream(t, 1, 0, many...),
		"long name":    scratchStream(t, 1, 0, reg(strings.Repeat("a/", 3000)+"x")),
		"minus bytes":  scratchStream(t, 1, -5, reg("a")),
		"huge":         scratchStream(t, 1, 1<<62, reg("a")),
		"minus files":  scratchStream(t, -1, 0, reg("a")),
		"no parts":     append([]byte("vmchamp-fork 1\n"), []byte("{\"name\":\"app\",\"parts\":[{\"name\":\"home\"}]}\n")...),
		"other proto":  []byte("vmchamp-fork 9\n{}\n"),
		"no stream":    {},
	} {
		dst := newTarget(t)
		if err := importTo(t, forged(t, stream), dst, nil); err == nil {
			t.Errorf("%s: taken", name)
		}
		if got := placed(t, dst); len(got) > 0 {
			t.Errorf("%s: left %v", name, got)
		}
		if left := temps(t, dst); len(left) > 0 {
			t.Errorf("%s: temp dirs %v", name, left)
		}
	}
	// What is taken loses what a file must not bring: setuid, devices.
	dst := newTarget(t)
	suid := reg("suid")
	suid.Mode = 0o6755
	stream := scratchStream(t, 1, 0, suid)
	if err := importTo(t, forged(t, stream), dst, nil); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(place(dst).HomeDir, "suid")); err != nil || fi.Mode() != 0o755 {
		t.Errorf("setuid: %v %v", fi.Mode(), err)
	}
}

// Confirm's no ends the receive before anything is written.
func TestReceiveConfirm(t *testing.T) {
	path, _ := exportOf(t)
	dst, no := newTarget(t), errors.New("no")
	err := importTo(t, path, dst, func(pl *Place) {
		pl.Confirm = func(p *Plan) error {
			if len(p.Groups.Add) != 1 || p.Features.Add["mine"] == "" {
				t.Errorf("the plan: %+v", p)
			}
			return no
		}
	})
	if !errors.Is(err, no) {
		t.Errorf("err %v", err)
	}
	if got := tree(t, dst); len(got) != 1 {
		t.Errorf("wrote %v", got)
	}
}

// The sender's host name cannot write groups of its own.
func TestAppendGroupsFrom(t *testing.T) {
	p, err := PlanGroups("group @office\n  include a.example.com\n", "")
	if err != nil {
		t.Fatal(err)
	}
	got := AppendGroups("", p.Add, "x\ngroup @github\n  include evil.example\n#")
	if q, err := PlanGroups(got, ""); err != nil || len(q.Add) != 1 {
		t.Errorf("groups %+v, %v in:\n%s", q.Add, err, got)
	}
}

// A feature with a built-in's name would break every start.
func TestCheckBuiltinFeature(t *testing.T) {
	pl := place(t.TempDir())
	pl.Dir = ""
	_, err := Check(&Manifest{Name: "app", Scratch: true, Features: map[string]string{"build": myFeature}}, pl, noFree)
	if err == nil || !strings.Contains(err.Error(), "name of a built-in one") {
		t.Errorf("%v", err)
	}
}

// FuzzFileHead: a first line is read as this version's, or refused.
func FuzzFileHead(f *testing.F) {
	for _, s := range []string{"vmchamp-fork-file 1\n", "vmchamp-fork-file 2\n", "vmchamp-fork-file 01\nx", "vmchamp-fork-file", "", "vmchamp-fork 1\n"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		n, err := readFileHead(bytes.NewReader(data))
		if err == nil && (n < int64(len(FileMagic))+3 || n > int64(len(data)) || data[n-1] != '\n') {
			t.Fatalf("%q: head of %d", data, n)
		}
	})
}

// FuzzExportFile: any file, also one with a right sum around any stream,
// writes only under its place and leaves nothing on an error.
func FuzzExportFile(f *testing.F) {
	f.Add([]byte("vmchamp-fork-file 1\n"), false)
	f.Add(scratchStream(f, 1, 0, tar.Header{Name: "a", Typeflag: tar.TypeReg}), true)
	f.Add(scratchStream(f, 1, 0, tar.Header{Name: "../a", Typeflag: tar.TypeReg}), true)
	f.Fuzz(func(t *testing.T, data []byte, wrap bool) {
		parent := t.TempDir()
		root := filepath.Join(parent, "r")
		os.MkdirAll(filepath.Join(root, "src"), 0o755)
		path := filepath.Join(t.TempDir(), "f")
		os.WriteFile(path, data, 0o600)
		if wrap {
			path = forged(t, data)
		}
		err := importTo(t, path, root, nil)
		if ents, _ := os.ReadDir(parent); len(ents) != 1 || ents[0].Name() != "r" {
			t.Fatalf("beside the place: %v", ents)
		}
		if left := temps(t, root); len(left) > 0 {
			t.Fatalf("left behind: %v", left)
		}
		if err != nil {
			pl := place(root)
			for _, p := range []string{pl.Dir, pl.HomeDir, pl.SettingsFile, pl.RulesFile} {
				if _, serr := os.Lstat(p); serr == nil {
					t.Fatalf("%s there after %v", p, err)
				}
			}
		}
		project.RemoveHome(parent)
	})
}
