package fork

import (
	"archive/tar"
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// write makes the files of m (path → content) under dir.
func write(t *testing.T, dir string, m map[string]string) {
	t.Helper()
	for p, c := range m {
		p = filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// tree lists dir: path, kind, mode and content or link target.
func tree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	filepath.Walk(dir, func(path string, fi os.FileInfo, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(dir, path)
		if rel == "." {
			return nil
		}
		s := rel + " " + fi.Mode().String()
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			l, _ := os.Readlink(path)
			s += " -> " + l
		case fi.Mode().IsRegular():
			b, _ := os.ReadFile(path)
			s += " " + string(b) + " " + fi.ModTime().UTC().Format(time.RFC3339)
		}
		out = append(out, s)
		return nil
	})
	return out
}

// sampleTree is a home as tools leave them: modes, links (relative,
// absolute, dangling), a read-only dir, a fifo.
func sampleTree(t *testing.T) string {
	home := t.TempDir()
	write(t, home, map[string]string{
		".bashrc":            "export A=1\n",
		".ssh/id_ed25519":    "secret",
		"work/repo/main.go":  "package main\n",
		"go/pkg/mod/x/y.go":  "package y\n",
		"big":                strings.Repeat("x", 1<<20),
		"name with space.md": "s",
	})
	os.Chmod(filepath.Join(home, ".ssh/id_ed25519"), 0o600)
	os.Chmod(filepath.Join(home, ".ssh"), 0o700)
	os.Symlink("work/repo", filepath.Join(home, "repo"))
	os.Symlink("/etc/passwd", filepath.Join(home, "abs"))
	os.Symlink("nowhere", filepath.Join(home, "dangling"))
	os.Mkdir(filepath.Join(home, "empty"), 0o755)
	// Go's module cache: read-only dirs.
	os.Chmod(filepath.Join(home, "go/pkg/mod/x"), 0o555)
	t.Cleanup(func() { os.Chmod(filepath.Join(home, "go/pkg/mod/x"), 0o755) })
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	os.Chtimes(filepath.Join(home, ".bashrc"), old, old)
	if err := syscall.Mkfifo(filepath.Join(home, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

// writable makes the read-only dirs of a sample tree under dir
// writable at the test's end (t.TempDir removes it then).
func writable(t *testing.T, dir string) {
	t.Cleanup(func() { os.Chmod(filepath.Join(dir, "go/pkg/mod/x"), 0o755) })
}

func withoutFifo(lines []string) []string {
	return slices.DeleteFunc(lines, func(s string) bool { return strings.HasPrefix(s, "fifo ") })
}

func TestPackUnpack(t *testing.T) {
	home := sampleTree(t)
	mtime := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	os.Chmod(home, 0o751)
	os.Chtimes(home, mtime, mtime)
	ms, err := Measure(home)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	st, err := Pack(&buf, home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Files != ms.Files || st.Bytes != ms.Bytes {
		t.Errorf("Pack %d files %d bytes, Measure %d %d", st.Files, st.Bytes, ms.Files, ms.Bytes)
	}
	if !slices.Equal(st.Skipped, []string{"fifo"}) || !slices.Equal(ms.Skipped, []string{"fifo"}) {
		t.Errorf("skipped %v, measured %v", st.Skipped, ms.Skipped)
	}
	dst := t.TempDir()
	writable(t, dst)
	ust, err := Unpack(&buf, dst, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	if ust.Files != st.Files {
		t.Errorf("unpacked %d, packed %d", ust.Files, st.Files)
	}
	if got, want := tree(t, dst), withoutFifo(tree(t, home)); !slices.Equal(got, want) {
		t.Errorf("unpacked\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// The tree's own dir: its mode and time came too.
	if fi, _ := os.Stat(dst); fi.Mode().Perm() != 0o751 || !fi.ModTime().Equal(mtime) {
		t.Errorf("the tree's dir %v %v, want drwxr-x--x %v", fi.Mode(), fi.ModTime(), mtime)
	}
}

func TestMeasureUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	home := t.TempDir()
	write(t, home, map[string]string{"ok": "1", "locked": "2"})
	os.Chmod(filepath.Join(home, "locked"), 0)
	st, err := Measure(home)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.Unreadable, []string{"locked"}) {
		t.Errorf("unreadable %v", st.Unreadable)
	}
	if _, err := Pack(io.Discard, home, nil); err == nil {
		t.Error("Pack read a file it cannot")
	}
}

// rawTar is a tar stream of hdrs (regular files hold "x"), then a
// trailer that matches it.
func rawTar(t *testing.T, hdrs ...*tar.Header) *bytes.Buffer {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, h := range hdrs {
		if h.Typeflag == tar.TypeReg {
			h.Size = 1
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte("x"))
		}
	}
	tw.Close()
	writeLine(&b, Trailer{})
	return &b
}

// The receiver writes only into the dir it unpacks to: no .., no
// absolute path, nothing through a symlink, also one made by the
// stream itself, and no hard link to a file outside (not unpacked).
func TestUnpackStaysInside(t *testing.T) {
	for name, hdrs := range map[string]func(outside, victim string) []*tar.Header{
		"dotdot": func(string, string) []*tar.Header { return []*tar.Header{{Name: "../evil", Typeflag: tar.TypeReg}} },
		"dotdots": func(string, string) []*tar.Header {
			return []*tar.Header{{Name: "a/../../evil", Typeflag: tar.TypeReg}}
		},
		"absolute": func(o, _ string) []*tar.Header {
			return []*tar.Header{{Name: filepath.Join(o, "evil"), Typeflag: tar.TypeReg}}
		},
		"via symlink": func(o, _ string) []*tar.Header {
			return []*tar.Header{{Name: "link", Typeflag: tar.TypeSymlink, Linkname: o}, {Name: "link/evil", Typeflag: tar.TypeReg}}
		},
		"via relative symlink": func(string, string) []*tar.Header {
			return []*tar.Header{{Name: "up", Typeflag: tar.TypeSymlink, Linkname: "../outside"}, {Name: "up/evil", Typeflag: tar.TypeReg}}
		},
		"dir via symlink": func(o, _ string) []*tar.Header {
			return []*tar.Header{{Name: "d", Typeflag: tar.TypeSymlink, Linkname: o}, {Name: "d/sub/evil", Typeflag: tar.TypeReg}}
		},
		"over a symlink to a file": func(_, v string) []*tar.Header {
			return []*tar.Header{{Name: "v", Typeflag: tar.TypeSymlink, Linkname: v}, {Name: "v", Typeflag: tar.TypeReg}}
		},
		"hard link out": func(_, v string) []*tar.Header {
			return []*tar.Header{{Name: "h", Typeflag: tar.TypeLink, Linkname: v}, {Name: "evil", Typeflag: tar.TypeReg}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			// base/dst is unpacked to; base/outside and base itself are
			// outside.
			base := t.TempDir()
			outside, dst := filepath.Join(base, "outside"), filepath.Join(base, "dst")
			victim := filepath.Join(outside, "victim")
			write(t, outside, map[string]string{"victim": "mine"})
			os.Mkdir(dst, 0o700)
			Unpack(rawTar(t, hdrs(outside, victim)...), dst, 1<<30)
			for _, evil := range []string{filepath.Join(outside, "evil"), filepath.Join(base, "evil")} {
				if _, err := os.Lstat(evil); err == nil {
					t.Error("wrote outside: " + evil)
				}
			}
			if _, err := os.Lstat(filepath.Join(outside, "sub")); err == nil {
				t.Error("made a dir outside")
			}
			if b, _ := os.ReadFile(victim); string(b) != "mine" {
				t.Errorf("changed a file outside: %q", b)
			}
			if fi, err := os.Stat(victim); err != nil || fi.Mode().Perm() != 0o644 {
				t.Errorf("victim's mode: %v %v", fi.Mode(), err)
			}
			if _, err := os.Lstat(filepath.Join(dst, "h")); err == nil {
				t.Error("a hard link was made")
			}
		})
	}
	// A symlink in the stream is a symlink, never followed for a mode or
	// a time either.
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim")
	write(t, outside, map[string]string{"victim": "mine"})
	dst := t.TempDir()
	b := rawTar(t, &tar.Header{Name: "v", Typeflag: tar.TypeSymlink, Linkname: victim},
		&tar.Header{Name: "v/", Typeflag: tar.TypeDir, Mode: 0o777})
	Unpack(b, dst, 1<<30)
	if fi, _ := os.Stat(victim); fi.Mode().Perm() != 0o644 {
		t.Errorf("a dir entry over a link changed the victim's mode: %v", fi.Mode())
	}
}

func TestUnpackCutOrChanged(t *testing.T) {
	home := sampleTree(t)
	var buf bytes.Buffer
	if _, err := Pack(&buf, home, nil); err != nil {
		t.Fatal(err)
	}
	full := buf.Bytes()
	changed := bytes.Clone(full)
	i := bytes.Index(changed, []byte("export A=1"))
	changed[i] = 'E'
	for name, b := range map[string][]byte{
		"cut":        full[:len(full)/2],
		"no trailer": full[:bytes.LastIndex(full, []byte(`{"files":`))],
		"changed":    changed,
	} {
		t.Run(name, func(t *testing.T) {
			dst := t.TempDir()
			writable(t, dst)
			if _, err := Unpack(bytes.NewReader(b), dst, 1<<30); err == nil {
				t.Error("no error")
			}
		})
	}
}

func TestUsedGroups(t *testing.T) {
	rules := `# rules
allow name/https @office:@https  # comment @nope
deny ip/tcp 10.0.0.0/8:@db
allow name/https github.com:443
# allow name/https @commented:443
allow name/https @OFFICE:443
`
	if got, want := UsedGroups(rules), []string{"@office", "@https", "@db"}; !slices.Equal(got, want) {
		t.Errorf("UsedGroups = %v, want %v", got, want)
	}
}

const sourceGroups = `group @office
  include office.example.com
  include *.corp.example.com

group @db
  include 5432

group @unused
  include unused.example.com
`

func TestGlobalBlocksAndPlan(t *testing.T) {
	sent, err := GlobalBlocks(sourceGroups, []string{"@office", "@https", "@db"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sent, "@unused") || !strings.Contains(sent, "group @office") || !strings.Contains(sent, "group @db") {
		t.Errorf("sent:\n%s", sent)
	}
	target := "# mine\ngroup @db\n  include 5432\n\ngroup @office\n  include other.example.com\n"
	p, err := PlanGroups(sent, target)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Add) != 0 || !slices.Equal(p.Same, []string{"@db"}) || !slices.Equal(p.Clash, []string{"@office"}) {
		t.Errorf("plan %+v", p)
	}
	p, _ = PlanGroups(sent, "")
	if len(p.Add) != 2 {
		t.Fatalf("plan for none there: %+v", p)
	}
	merged := AppendGroups(target, p.Add, "laptop")
	if !strings.HasPrefix(merged, target) || !strings.Contains(merged, "# from laptop (vmchamp fork)\ngroup @office") {
		t.Errorf("merged:\n%s", merged)
	}
}

func TestResolveDir(t *testing.T) {
	for raw, want := range map[string]string{
		"/srv/app":     "/srv/app",
		"/srv/../app/": "/app",
		"~":            "", // the home itself is refused
		"~/src/app":    "/home/me/src/app",
		"src/app":      "/home/me/src/app",
		"~bob/app":     "",
		"":             "",
		"/":            "",
		"../../":       "",
	} {
		got, err := ResolveDir(raw, "/home/me")
		if got != want || (want == "") != (err != nil) {
			t.Errorf("ResolveDir(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
}

// place is a target's Place under dir, its project directory app there.
func place(dir string) *Place {
	return &Place{
		Host:         "target",
		Dir:          filepath.Join(dir, "src/app"),
		SettingsFile: filepath.Join(dir, "config/projects/app-1234.toml"),
		RulesFile:    filepath.Join(dir, "config/projects/app-1234.rules"),
		CustomFile:   filepath.Join(dir, "config/projects/app-1234.custom.sh"),
		HomeDir:      filepath.Join(dir, "data/home/app-1234"),
		GroupsFile:   filepath.Join(dir, "config/groups"),
		FeaturesDir:  filepath.Join(dir, "config/features"),
		Journals:     filepath.Join(dir, "data/fork"),
		Settings:     "backend = \"container\"\n",
	}
}

const myFeature = "summary = \"mine\"\n\n[packages]\ndefault = [\"jq\"]\n"

func noFree(string) int64 { return 0 }

// Check refuses each case with a message that says why (and, for the
// project there, the vmchamp rm to run there); nothing is replaced.
func TestCheck(t *testing.T) {
	rules := "allow name/https @office:443\n"
	base := func() *Manifest {
		return &Manifest{Name: "app", Dir: "src/app", Rules: &rules,
			Groups:   "group @office\n  include a.example.com\n",
			Features: map[string]string{"mine": myFeature},
			Parts:    []Part{{Name: PartDir, Bytes: 1 << 20}, {Name: PartHome, Bytes: 1 << 30}}}
	}
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "src"), 0o755)
	pl := place(dir)
	p, err := Check(base(), pl, noFree)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(p.Notes, "adds the global group @office") || !slices.Contains(p.Notes, "adds your feature mine") {
		t.Errorf("notes %v", p.Notes)
	}
	refused := func(name string, m *Manifest, pl *Place, free func(string) int64, want ...string) *RemoteError {
		t.Helper()
		_, err := Check(m, pl, free)
		var re *RemoteError
		if !errors.As(err, &re) {
			t.Fatalf("%s: %v, want a refusal", name, err)
		}
		for _, w := range want {
			if !strings.Contains(re.Msg+" "+re.Fix, w) {
				t.Errorf("%s: %q, want %q in it", name, re.Msg+" | "+re.Fix, w)
			}
		}
		return re
	}
	refused("small disk", base(), pl, func(string) int64 { return 100 << 20 }, "too little room")
	// Home and dir on one filesystem: together.
	refused("small disk, both", base(), pl, func(string) int64 { return (1 << 30) + 60<<20 }, "too little room")

	q := *pl
	q.NameTakenBy = "/src/other"
	refused("name taken", base(), &q, noFree, "another project named app (/src/other): --name NEW")

	q = *pl
	q.There = []string{"home", "machine", "settings"}
	re := refused("project there", base(), &q, noFree, "has a project in "+pl.Dir+" already (its home, machine, settings)", "never replaces")
	if re.Fix != "vmchamp rm -m "+pl.Dir {
		t.Errorf("fix %q", re.Fix)
	}
	q.Dir = ""
	m := base()
	m.Scratch, m.Parts = true, m.Parts[1:]
	if re := refused("scratch there", m, &q, noFree, "has the scratch machine app already", "--name NEW"); re.Fix != "vmchamp rm -m app" {
		t.Errorf("scratch fix %q", re.Fix)
	}

	// The directory: there (without --no-dir), not there (with it), no parent.
	os.MkdirAll(pl.Dir, 0o755)
	refused("dir there", base(), pl, noFree, "has "+pl.Dir+" already", "--no-dir")
	m = base()
	m.NoDir, m.Parts = true, m.Parts[1:]
	if _, err := Check(m, pl, noFree); err != nil {
		t.Errorf("--no-dir with the dir: %v", err)
	}
	os.Remove(pl.Dir)
	refused("--no-dir, none", m, pl, noFree, "has no "+pl.Dir, "must be there")
	q = *pl
	q.Dir = filepath.Join(dir, "nope/app")
	if re := refused("no parent", base(), &q, noFree, "has no "+filepath.Join(dir, "nope"), "to put app in"); re.Fix != "mkdir -p "+filepath.Join(dir, "nope") {
		t.Errorf("no parent: fix %q", re.Fix)
	}
	m = base()
	m.Parts = m.Parts[1:]
	refused("dir not sent", m, pl, noFree, "not sent")

	// Clashes: all of them, listed; nothing written.
	write(t, dir, map[string]string{
		"config/groups":             "group @office\n  include b.example.com\n\ngroup @db\n  include 1\n",
		"config/features/mine.toml": "description = \"theirs\"\n",
	})
	m = base()
	m.Groups += "\ngroup @db\n  include 2\n"
	refused("clash", m, pl, noFree, "@office, @db, the feature mine", "different from yours")

	// Names that would leave the features dir; a feature or rules
	// that do not read there.
	os.RemoveAll(filepath.Join(dir, "config"))
	m = base()
	m.Features = map[string]string{"../../evil": "x"}
	refused("feature name", m, pl, noFree, "not a feature name")
	m = base()
	m.Features = map[string]string{"mine": "no_such_key = 1\n"}
	refused("feature does not read", m, pl, noFree, "your feature mine does not read on target")
	m = base()
	m.Version = "9.9"
	q = *pl
	q.RulesErrors = func(string, []egress.Group, map[string]string) []error {
		return []error{errors.New("line 1: new syntax")}
	}
	refused("rules", m, &q, noFree, "the network rules do not read on target (line 1: new syntax)", "9.9")
	m.RulesErrors = 1 // as bad here as there: the user's own
	if _, err := Check(m, &q, noFree); err != nil {
		t.Errorf("rules as bad as on the source: %v", err)
	}
	m.Name = "Not A Name"
	refused("bad name", m, pl, noFree, "not a machine name")
}

// run sends m and trees to Receive into pl, through pipes as ssh would
// carry them.
func run(t *testing.T, m Manifest, trees map[string]string, pl *Place) (Reply, []string, error) {
	t.Helper()
	toT, fromS := io.Pipe()
	toS, fromT := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := Receive(toT, fromT, "test", func(*Manifest) (*Place, error) { q := *pl; return &q, nil })
		toT.CloseWithError(errors.New("target gone"))
		fromT.Close()
		done <- err
	}()
	var notes []string
	r, err := Send(toS, fromS, &m, "target", trees, func(r Reply) { notes = r.Notes }, nil)
	fromS.Close()
	<-done
	return r, notes, err
}

// temps are the receive's temp dirs left under dir.
func temps(t *testing.T, dir string) []string {
	var out []string
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(d.Name(), tempPrefix) {
			out = append(out, path)
		}
		return nil
	})
	js, _ := filepath.Glob(filepath.Join(dir, "data/fork/*"))
	return append(out, js...)
}

func TestSendReceive(t *testing.T) {
	home, proj := sampleTree(t), sampleTree(t)
	// The project dir arrives with its own mode, not the temp dir's
	// (0700); the home as vmchamp makes it (0700), whatever it was.
	os.Chmod(proj, 0o775)
	os.Chmod(home, 0o755)
	hs, _ := Measure(home)
	ds, _ := Measure(proj)
	target := t.TempDir()
	os.MkdirAll(filepath.Join(target, "src"), 0o755)
	pl := place(target)
	writable(t, pl.HomeDir)
	writable(t, pl.Dir)
	rules := "allow name/https @office:@https\n"
	sent, _ := GlobalBlocks(sourceGroups, UsedGroups(rules))
	cs := "run_layer() {\n\t:\n}\nrun_user() {\n\t:\n}\n"
	m := Manifest{Name: "app", Dir: "src/app", From: "laptop", Settings: "x", Rules: &rules, Custom: &cs, Groups: sent,
		Features: map[string]string{"mine": myFeature},
		Parts:    []Part{{Name: PartDir, Bytes: ds.Bytes, Files: ds.Files}, {Name: PartHome, Bytes: hs.Bytes, Files: hs.Files}}}
	r, notes, err := run(t, m, map[string]string{PartHome: home, PartDir: proj}, pl)
	if err != nil {
		t.Fatal(err)
	}
	if r.Home != pl.HomeDir || r.Dir != pl.Dir || len(notes) != 2 {
		t.Errorf("reply %+v, notes %v", r, notes)
	}
	for _, d := range []struct{ got, src string }{{pl.HomeDir, home}, {pl.Dir, proj}} {
		if got, want := tree(t, d.got), withoutFifo(tree(t, d.src)); !slices.Equal(got, want) {
			t.Errorf("%s\n%s\nwant\n%s", d.got, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
	if fi, _ := os.Stat(pl.HomeDir); fi.Mode().Perm() != 0o700 {
		t.Errorf("home's mode %v", fi.Mode())
	}
	if fi, _ := os.Stat(pl.Dir); fi.Mode().Perm() != 0o775 {
		t.Errorf("project dir's mode %v, want the source's 0775", fi.Mode())
	}
	for path, want := range map[string]string{pl.SettingsFile: pl.Settings, pl.RulesFile: rules, pl.CustomFile: cs, filepath.Join(pl.FeaturesDir, "mine.toml"): myFeature} {
		if b, _ := os.ReadFile(path); string(b) != want {
			t.Errorf("%s = %q, want %q", path, b, want)
		}
	}
	if b, _ := os.ReadFile(pl.GroupsFile); !strings.Contains(string(b), "group @office") {
		t.Errorf("groups:\n%s", b)
	}
	if left := temps(t, target); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}

	// Again: refused before anything goes, as the target's place says
	// (the receive command looks at the files and the machines).
	q := *pl
	q.There = []string{"settings"}
	if _, _, err = run(t, m, map[string]string{PartHome: home, PartDir: proj}, &q); err == nil || !strings.Contains(err.Error(), "never replaces") {
		t.Errorf("again: %v", err)
	}
	// Even with a place that missed them: the dir and home are never
	// replaced (the directory is there).
	if _, _, err = run(t, m, map[string]string{PartHome: home, PartDir: proj}, pl); err == nil {
		t.Error("a second fork into the same dir went")
	}
	if left := temps(t, target); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

// commit never renames over a home that appeared meanwhile, and undoes
// the directory then.
func TestCommitNoReplace(t *testing.T) {
	target := t.TempDir()
	os.MkdirAll(filepath.Join(target, "src"), 0o755)
	pl := place(target)
	tmpD, tmpH := filepath.Join(target, "src/.t1"), filepath.Join(target, "data/home/.t2")
	write(t, target, map[string]string{"src/.t1/a": "1", "data/home/.t2/b": "2", "data/home/app-1234/old": "theirs"})
	m := &Manifest{Name: "app"}
	err := commit(m, pl, &Plan{}, map[string]string{PartDir: tmpD, PartHome: tmpH})
	if err == nil {
		t.Fatal("renamed over a home there")
	}
	if b, _ := os.ReadFile(filepath.Join(pl.HomeDir, "old")); string(b) != "theirs" {
		t.Error("the home there changed")
	}
	if _, err := os.Stat(pl.Dir); err == nil {
		t.Error("the directory stayed in place")
	}
	if _, err := os.Stat(filepath.Join(tmpD, "a")); err != nil {
		t.Errorf("the directory did not go back to its temp dir: %v", err)
	}
	if _, err := os.Stat(pl.SettingsFile); err == nil {
		t.Error("settings written")
	}
}

// Settings made there while the copy ran stay, and nothing is put in place.
func TestCommitKeepsSettings(t *testing.T) {
	target := t.TempDir()
	pl := place(target)
	rules := "allow x.com"
	for _, there := range []string{pl.SettingsFile, pl.RulesFile} {
		os.MkdirAll(filepath.Dir(there), 0o755)
		os.WriteFile(there, []byte("theirs"), 0o600)
		if err := commit(&Manifest{Name: "app", Rules: &rules}, pl, &Plan{}, nil); err == nil {
			t.Errorf("%s: replaced", there)
		}
		if b, _ := os.ReadFile(there); string(b) != "theirs" {
			t.Errorf("%s: now %q", there, b)
		}
		os.Remove(there)
	}
}

func TestReceiveCutOff(t *testing.T) {
	for _, cut := range []string{PartDir, PartHome} {
		t.Run(cut, func(t *testing.T) {
			tr := sampleTree(t)
			var stream bytes.Buffer
			writeHello(&stream)
			writeLine(&stream, Manifest{Proto: Proto, Name: "app", Dir: "src/app", Settings: "x",
				Parts: []Part{{Name: PartDir}, {Name: PartHome}}})
			var tarb bytes.Buffer
			Pack(&tarb, tr, nil)
			if cut == PartHome {
				stream.Write(tarb.Bytes())
			}
			stream.Write(tarb.Bytes()[:tarb.Len()/2])
			target := t.TempDir()
			os.MkdirAll(filepath.Join(target, "src"), 0o755)
			var out bytes.Buffer
			err := Receive(&stream, &out, "test", func(*Manifest) (*Place, error) { return place(target), nil })
			if err == nil {
				t.Fatal("no error")
			}
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			if len(lines) != 2 || !strings.Contains(lines[1], "the connection broke while the "+partWords(cut)+" was sent; nothing changed on target: fork again") {
				t.Errorf("replies %q", lines)
			}
			if left := temps(t, target); len(left) > 0 {
				t.Errorf("left behind: %v", left)
			}
			for _, p := range []string{place(target).SettingsFile, place(target).HomeDir, place(target).Dir} {
				if _, err := os.Stat(p); err == nil {
					t.Errorf("%s made", p)
				}
			}
		})
	}
}

// A receive ended by a signal (SIGHUP when the source's ssh goes) removes
// its temp dirs and journal before it exits, not the next receive.
func TestReceiveSignal(t *testing.T) {
	var sigs chan<- os.Signal
	got := make(chan chan<- os.Signal, 1)
	exited := make(chan os.Signal, 1)
	oldN, oldS, oldE := notifySignals, stopSignals, exitOnSignal
	t.Cleanup(func() { notifySignals, stopSignals, exitOnSignal = oldN, oldS, oldE })
	notifySignals = func(c chan<- os.Signal) { got <- c }
	stopSignals = func(chan<- os.Signal) {}
	exitOnSignal = func(s os.Signal) { exited <- s }

	tr := sampleTree(t)
	var tarb bytes.Buffer
	Pack(&tarb, tr, nil)
	target := t.TempDir()
	os.MkdirAll(filepath.Join(target, "src"), 0o755)
	in, src := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Receive(in, io.Discard, "test", func(*Manifest) (*Place, error) { return place(target), nil })
	}()
	writeHello(src)
	writeLine(src, Manifest{Proto: Proto, Name: "app", Dir: "src/app", Settings: "x", Parts: []Part{{Name: PartDir}}})
	src.Write(tarb.Bytes()[:tarb.Len()/2]) // the receive waits for the rest
	select {
	case sigs = <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("no signal handler")
	}
	if left := temps(t, target); len(left) != 2 {
		t.Fatalf("temp dir and journal while it runs: %v", left)
	}
	sigs <- syscall.SIGHUP
	select {
	case s := <-exited:
		if s != syscall.SIGHUP {
			t.Errorf("exit on %v", s)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no exit on SIGHUP")
	}
	if left := temps(t, target); len(left) > 0 {
		t.Errorf("left behind at the exit: %v", left)
	}
	src.CloseWithError(errors.New("source gone"))
	if err := <-done; err == nil {
		t.Error("no error")
	}
	if left := temps(t, target); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

// receiveChildEnv makes the test binary a receive into the dir it names
// (TestMain).
const receiveChildEnv = "VMCHAMP_TEST_RECEIVE_INTO"

// A receive whose source went over ssh without a terminal gets no signal:
// its stdout is closed and its stdin ends. Its refusal on the closed stdout
// must not kill it (SIGPIPE) before it removes its temp dirs and journal
// (nightly 2026-12-17: Ctrl-C on the source left both on the target).
func TestReceiveStdoutGone(t *testing.T) {
	target := t.TempDir()
	os.MkdirAll(filepath.Join(target, "src"), 0o755)
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), receiveChildEnv+"="+target)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	tr := sampleTree(t)
	var tarb bytes.Buffer
	Pack(&tarb, tr, nil)
	writeHello(in)
	writeLine(in, Manifest{Proto: Proto, Name: "app", Dir: "src/app", Settings: "x", Parts: []Part{{Name: PartDir}}})
	in.Write(tarb.Bytes()[:tarb.Len()/2]) // the receive waits for the rest
	for deadline := time.Now().Add(10 * time.Second); len(temps(t, target)) < 2; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			cmd.Process.Kill()
			t.Fatalf("no temp dir and journal: %v", temps(t, target))
		}
	}
	out.Close() // the source's ssh went: no one reads the replies
	in.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		cmd.Process.Kill()
		t.Fatal("the receive did not end")
	}
	if left := temps(t, target); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

// A receive that was killed leaves its journal and temp dirs: the next
// receive removes them (only what the journal names as fork's temp
// dirs, not one a receive that runs holds).
func TestStaleCleanup(t *testing.T) {
	dir := t.TempDir()
	journals := filepath.Join(dir, "data/fork")
	running, err := openJournal(journals)
	if err != nil {
		t.Fatal(err)
	}
	defer running.close()
	busy, err := running.newTemp(dir, filepath.Join(dir, "busy"))
	if err != nil {
		t.Fatal(err)
	}
	killed, err := openJournal(journals)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := killed.newTemp(dir, filepath.Join(dir, "app"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, stale, map[string]string{"x/y": "half"})
	os.Chmod(filepath.Join(stale, "x"), 0o555) // read-only, as a module cache
	// A journal changed by hand names the user's own dir: never removed.
	mine := filepath.Join(dir, "mine")
	os.Mkdir(mine, 0o755)
	fmtJ := func(f *os.File, s string) { f.WriteString(s + "\n") }
	fmtJ(killed.f, mine)
	killed.f.Close() // killed: its lock is gone, nothing removed

	if got := Stale(journals); len(got) != 1 || !slices.Equal(got[0].Dirs, []string{stale}) || got[0].Journal != killed.f.Name() {
		t.Errorf("Stale = %+v", got)
	}
	removed, err := CleanStale(journals)
	if err != nil || !slices.Equal(removed, []string{stale}) {
		t.Errorf("CleanStale = %v, %v", removed, err)
	}
	for _, p := range []string{stale, killed.f.Name()} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s still there", p)
		}
	}
	for _, p := range []string{mine, busy, running.f.Name()} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s removed", p)
		}
	}
}

// Receive cleans up what an earlier one left before it goes on, and says so.
func TestReceiveCleansStale(t *testing.T) {
	target := t.TempDir()
	os.MkdirAll(filepath.Join(target, "src"), 0o755)
	pl := place(target)
	j, err := openJournal(pl.Journals)
	if err != nil {
		t.Fatal(err)
	}
	stale, _ := j.newTemp(filepath.Join(target, "src"), pl.Dir)
	j.f.Close()
	m := Manifest{Name: "app", Dir: "src/app", Settings: "x", NoDir: true}
	os.Mkdir(pl.Dir, 0o755)
	_, notes, err := run(t, m, nil, pl)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(notes, "removed "+stale+", left by a fork that broke off") {
		t.Errorf("notes %v", notes)
	}
	if left := temps(t, target); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestProtoMismatch(t *testing.T) {
	var out bytes.Buffer
	err := Receive(strings.NewReader("vmchamp-fork 99\n{}\n"), &out, "1.2.3", func(*Manifest) (*Place, error) {
		t.Fatal("place asked")
		return nil, nil
	})
	if err == nil || !strings.Contains(out.String(), "same vmchamp on both hosts; the target has 1.2.3") {
		t.Errorf("err %v, out %s", err, out.String())
	}
	// A target that prints anything else (no vmchamp, an old one).
	if _, err := Send(strings.NewReader("sh: vmchamp: not found\n"), io.Discard, &Manifest{}, "target", nil, nil, nil); !errors.Is(err, ErrNoReceiver) {
		t.Errorf("no receiver: %v", err)
	}
	if _, err := Send(strings.NewReader(""), io.Discard, &Manifest{}, "target", nil, nil, nil); !errors.Is(err, ErrNoReceiver) {
		t.Errorf("silent target: %v", err)
	}
	// Parts the receiver does not know, or one twice.
	for _, parts := range [][]Part{{{Name: "etc"}}, {{Name: PartHome}, {Name: PartHome}}} {
		var in, out bytes.Buffer
		writeHello(&in)
		writeLine(&in, Manifest{Name: "app", Parts: parts})
		if err := Receive(&in, &out, "t", func(*Manifest) (*Place, error) { t.Fatal("place asked"); return nil, nil }); err == nil {
			t.Errorf("parts %v taken", parts)
		}
	}
}

// The logins of Claude Code and Codex in the home stay here (a refresh
// token in two machines logs one out); the rest of their dirs goes.
func TestSendLeavesOutLogins(t *testing.T) {
	home := t.TempDir()
	for rel, s := range map[string]string{".claude/.credentials.json": "secret", ".claude/settings.json": "{}", ".codex/auth.json": "secret", ".bashrc": "x"} {
		os.MkdirAll(filepath.Join(home, filepath.Dir(rel)), 0o700)
		os.WriteFile(filepath.Join(home, rel), []byte(s), 0o600)
	}
	hs, err := MeasurePart(PartHome, home)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(hs.Left)
	if !slices.Equal(hs.Left, []string{".claude/.credentials.json", ".codex/auth.json"}) || hs.Files != 4 || hs.Bytes != 3 {
		t.Errorf("measured %+v", hs)
	}
	target := t.TempDir()
	pl := place(target)
	writable(t, pl.HomeDir)
	m := Manifest{Name: "app", Scratch: true, From: "laptop", Settings: "x",
		Parts: []Part{{Name: PartHome, Bytes: hs.Bytes, Files: hs.Files}}}
	pl.Dir = ""
	if _, _, err := run(t, m, map[string]string{PartHome: home}, pl); err != nil {
		t.Fatal(err)
	}
	for rel, there := range map[string]bool{".claude/.credentials.json": false, ".codex/auth.json": false, ".claude/settings.json": true, ".bashrc": true} {
		if _, err := os.Stat(filepath.Join(pl.HomeDir, rel)); (err == nil) != there {
			t.Errorf("%s there: %v", rel, err == nil)
		}
	}
}

// Pack tells the bytes sent within a big file too, not only after it.
func TestPackProgressInFile(t *testing.T) {
	dir := t.TempDir()
	const size = 4 << 20
	os.WriteFile(filepath.Join(dir, "big"), make([]byte, size), 0o644)
	var seen []int64
	if _, err := Pack(io.Discard, dir, func(n int64) { seen = append(seen, n) }); err != nil {
		t.Fatal(err)
	}
	if len(seen) < 8 || seen[len(seen)-1] != size || !slices.IsSorted(seen) {
		t.Errorf("progress %d calls, last %v", len(seen), seen[len(seen)-1:])
	}
}

// A target whose shell prints something before vmchamp runs (a greeting
// in ~/.bashrc, which bash reads for ssh's commands too): Send skips it.
func TestSendSkipsShellNoise(t *testing.T) {
	toT, fromS := io.Pipe()
	toS, fromT := io.Pipe()
	go func() {
		br := bufio.NewReader(toT)
		readHello(br)
		var m Manifest
		readLine(br, &m)
		// (After the manifest: a pipe has no buffer, ssh has.)
		io.WriteString(fromT, "welcome to the target\n\x1b[1mbold\x1b[0m\n")
		writeLine(fromT, Reply{OK: true, Proto: Proto, Notes: []string{"n"}})
		writeLine(fromT, Reply{OK: true, Proto: Proto, Dir: "/d"})
	}()
	var notes []string
	r, err := Send(toS, fromS, &Manifest{}, "target", nil, func(r Reply) { notes = r.Notes }, nil)
	if err != nil || r.Dir != "/d" || len(notes) != 1 {
		t.Errorf("reply %+v, notes %v, err %v", r, notes, err)
	}
	// Endless noise and no answer: no receiver, not read on and on.
	noise := strings.NewReader(strings.Repeat("motd line\n", 64<<10))
	if _, err := Send(noise, io.Discard, &Manifest{}, "target", nil, nil, nil); !errors.Is(err, ErrNoReceiver) {
		t.Errorf("endless noise: %v", err)
	}
}

// A target that fails while a part still goes, and stops reading: Send
// ends with the target's error, it does not hang on the write.
func TestSendTargetFailsMidway(t *testing.T) {
	home := sampleTree(t)
	toT, fromS := io.Pipe()
	toS, fromT := io.Pipe()
	go func() {
		br := bufio.NewReader(toT)
		readHello(br)
		var m Manifest
		readLine(br, &m)
		writeLine(fromT, Reply{OK: true})
		io.CopyN(io.Discard, br, 1000)
		writeLine(fromT, Reply{Error: "disk full"})
		// Reads nothing more and keeps its end open.
	}()
	done := make(chan error, 1)
	go func() {
		_, err := Send(toS, fromS, &Manifest{Parts: []Part{{Name: PartHome}}}, "target", map[string]string{PartHome: home}, nil, nil)
		done <- err
	}()
	select {
	case err := <-done:
		var re *RemoteError
		if !errors.As(err, &re) || re.Msg != "disk full" {
			t.Errorf("err %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Send hangs")
	}
}

// The target's messages name it as the user did on the source (Send's
// target), not by the target's own host name (TargetMark).
func TestSendNamesTarget(t *testing.T) {
	toT, fromS := io.Pipe()
	toS, fromT := io.Pipe()
	go func() {
		br := bufio.NewReader(toT)
		readHello(br)
		var m Manifest
		readLine(br, &m)
		writeLine(fromT, Reply{OK: true, Notes: []string{"adds to " + TargetMark}})
		writeLine(fromT, Reply{Error: TargetMark + " has the project app already", Fix: "vmchamp rm -m app"})
	}()
	var notes []string
	_, err := Send(toS, fromS, &Manifest{}, "me@desktop", nil, func(r Reply) { notes = r.Notes }, nil)
	var re *RemoteError
	if !errors.As(err, &re) || re.Msg != "me@desktop has the project app already" || !slices.Equal(notes, []string{"adds to me@desktop"}) {
		t.Errorf("err %v, notes %v", err, notes)
	}
}

// A target killed while a part goes (no answer, the connection gone):
// the error says what may be left there and what removes it, and no
// raw error of the pipe.
func TestSendConnectionBroke(t *testing.T) {
	home := sampleTree(t)
	write(t, home, map[string]string{"big": strings.Repeat("x", 1<<20)})
	toT, fromS := io.Pipe()
	toS, fromT := io.Pipe()
	go func() {
		br := bufio.NewReader(toT)
		readHello(br)
		var m Manifest
		readLine(br, &m)
		writeLine(fromT, Reply{OK: true})
		io.CopyN(io.Discard, br, 1000)
		// Killed: both ends gone, no last answer.
		toT.CloseWithError(errors.New("file already closed"))
		fromT.Close()
	}()
	_, err := Send(toS, fromS, &Manifest{Parts: []Part{{Name: PartHome}}}, "me@desktop", map[string]string{PartHome: home}, nil, nil)
	var be *BrokeError
	if !errors.As(err, &be) {
		t.Fatalf("err %v", err)
	}
	want := "the connection broke while the home was sent; nothing changed on me@desktop: fork again"
	if err.Error() != want {
		t.Errorf("err %q\nwant %q", err, want)
	}
}
