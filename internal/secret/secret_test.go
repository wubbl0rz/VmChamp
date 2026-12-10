package secret

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

func TestValidName(t *testing.T) {
	for _, n := range []string{"a", "gh-token", "x.y_z-1", "0abc", strings.Repeat("a", 32)} {
		if !ValidName(n) {
			t.Errorf("%q refused", n)
		}
	}
	for _, n := range []string{"", "-a", ".a", "_a", "A", "a b", "a/b", "../x", "a\n", strings.Repeat("a", 33), "ä", "a;b", "$x"} {
		if ValidName(n) {
			t.Errorf("%q accepted", n)
		}
	}
}

func TestCheckComment(t *testing.T) {
	for _, c := range []string{"", "GitHub token for releases", "Ünïcode ok 👍", strings.Repeat("x", 80)} {
		if err := CheckComment(c); err != nil {
			t.Errorf("%q: %v", c, err)
		}
	}
	for _, c := range []string{"a\tb", "a\nb", "x\x1b[31m", "a\u202eb", "a\u200bb", "\u0301x", "a\u3164b", "a\u00a0b", strings.Repeat("x", 81), "\xff"} {
		if err := CheckComment(c); err == nil {
			t.Errorf("%q accepted", c)
		}
	}
}

func TestCheckPathText(t *testing.T) {
	for _, p := range []string{"/a", "~", "~/x", "/a b/ç"} {
		if err := CheckPathText(p); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
	for _, p := range []string{"", "x", "~u/x", "$HOME/x", "./x", "/a\nb", "/a\x00"} {
		if err := CheckPathText(p); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
}

// Format and Parse round-trip, dots in names quoted; Parse is strict.
func TestFormatParse(t *testing.T) {
	es := []Entry{{Name: "z.key", Path: `/a "q" \b`, Comment: "with \"quotes\""}, {Name: "gh-token", Path: "~/.config/gh/token"}}
	b := Format(es)
	got, err := Parse(b)
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if len(got) != 2 || !reflect.DeepEqual(got, []Entry{es[1], es[0]}) {
		t.Errorf("got %+v\n%s", got, b)
	}
	for _, bad := range []string{
		"[gh]\npath = \"/x\"\nmode = 1\n",              // unknown key
		"[Gh]\npath = \"/x\"\n",                        // bad name
		"[gh]\npath = \"x\"\n",                         // relative
		"[gh]\npath = \"/x\"\ncomment = \"\\u001b\"\n", // control
		"path = \"/x\"\n",                              // not a table
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("accepted:\n%s", bad)
		}
	}
	var many strings.Builder
	for i := range MaxEntries + 1 {
		many.WriteString("[n" + strings.Repeat("x", i%3) + string(rune('a'+i%26)) + string(rune('a'+i/26)) + "]\npath = \"/x\"\n")
	}
	if _, err := Parse([]byte(many.String())); err == nil {
		t.Error("more than MaxEntries accepted")
	}
}

func TestLoadSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.secrets")
	if es, err := Load(path); err != nil || es != nil {
		t.Fatalf("no file: %v %v", es, err)
	}
	if err := Save(path, []Entry{{Name: "a", Path: "/x"}}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v %v", fi.Mode(), err)
	}
	if es, err := Load(path); err != nil || len(es) != 1 {
		t.Errorf("%v %v", es, err)
	}
	if err := Save(path, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("an empty list leaves the file: %v", err)
	}
}

// rulesIn are Rules with home and a project dir (forbidden) under a
// temp dir, its real path (no symlink in TMPDIR).
func rulesIn(t *testing.T) (r Rules, home, proj string) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, proj = filepath.Join(dir, "home"), filepath.Join(dir, "proj")
	os.MkdirAll(home, 0o700)
	os.MkdirAll(proj, 0o700)
	return Rules{Home: home, UID: os.Getuid(), Forbidden: []string{proj}}, home, proj
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	os.Chmod(path, mode)
}

func TestCheckRead(t *testing.T) {
	r, home, proj := rulesIn(t)
	tok := filepath.Join(home, ".config/gh/token")
	write(t, tok, "ghp_secret\n", 0o600)
	e := Entry{Name: "gh", Path: "~/.config/gh/token"}
	c, err := r.Check(e)
	if err != nil || c.Path != tok || c.Size != 11 {
		t.Fatalf("%+v %v", c, err)
	}
	b, err := r.Read(context.Background(), e, c)
	if err != nil || string(b) != "ghp_secret\n" {
		t.Fatalf("%q %v", b, err)
	}

	// A symlink outside to the token: followed, the question shows the end.
	link := filepath.Join(home, "tok-link")
	os.Symlink(tok, link)
	if c2, err := r.Check(Entry{Name: "l", Path: link}); err != nil || c2.Path != tok {
		t.Errorf("link: %+v %v", c2, err)
	}

	refused := func(what string, e Entry, want string) {
		t.Helper()
		if _, err := r.Check(e); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
	}
	// In the project dir: the machine writes there.
	write(t, filepath.Join(proj, "creds"), "x", 0o600)
	refused("in the project", Entry{Name: "p", Path: filepath.Join(proj, "creds")}, "which a machine can write")
	// The swap: a listed file in the project became a symlink to the key.
	key := filepath.Join(home, ".ssh/id_ed25519")
	write(t, key, "PRIVATE", 0o600)
	swap := filepath.Join(proj, "token")
	os.Symlink(key, swap)
	refused("symlink in the project, pointing out", Entry{Name: "s", Path: swap}, "which a machine can write")
	// A symlink outside that points into the project.
	in := filepath.Join(home, "into-proj")
	os.Symlink(filepath.Join(proj, "creds"), in)
	refused("symlink pointing into the project", Entry{Name: "i", Path: in}, "goes through")
	// A dir symlink on the way into the project.
	dl := filepath.Join(home, "projlink")
	os.Symlink(proj, dl)
	refused("dir symlink into the project", Entry{Name: "d", Path: filepath.Join(dl, "creds")}, "goes through")
	// Via .. out of a forbidden dir the walk still saw it.
	refused("system dir", Entry{Name: "x", Path: "/proc/self/environ"}, "/proc")
	refused("run", Entry{Name: "x", Path: "/run/user/1/bus"}, "/run")

	// Not a regular file, too big, group-writable, not the user's.
	refused("dir", Entry{Name: "d", Path: home}, "not a regular file")
	fifo := filepath.Join(home, "fifo")
	syscall.Mkfifo(fifo, 0o600)
	refused("fifo", Entry{Name: "f", Path: fifo}, "not a regular file")
	big := filepath.Join(home, "big")
	write(t, big, strings.Repeat("x", MaxSecret+1), 0o600)
	refused("big", Entry{Name: "b", Path: big}, "larger than 64 KiB")
	write(t, big, strings.Repeat("x", MaxSecret), 0o600)
	if _, err := r.Check(Entry{Name: "b", Path: big}); err != nil {
		t.Errorf("64 KiB: %v", err)
	}
	gw := filepath.Join(home, "gw")
	write(t, gw, "x", 0o620)
	refused("group-writable", Entry{Name: "g", Path: gw}, "writable by group or others")
	other := r
	other.UID = os.Getuid() + 1
	if _, err := other.Check(e); err == nil || !strings.Contains(err.Error(), "not yours") {
		t.Errorf("other owner: %v", err)
	}
	refused("missing", Entry{Name: "m", Path: "~/nope"}, "no such file")

	// Changed while asking: another file now, refused.
	write(t, tok+".new", "new", 0o600) // a new inode while the old one lives
	os.Rename(tok+".new", tok)
	if _, err := r.Read(context.Background(), e, c); err == nil || !strings.Contains(err.Error(), "changed while asking") {
		t.Errorf("swapped: %v", err)
	}
}

// A forbidden dir given through a symlink is matched by its real path.
func TestForbiddenSymlinked(t *testing.T) {
	r, home, proj := rulesIn(t)
	alias := filepath.Join(home, "alias")
	os.Symlink(proj, alias)
	r.Forbidden = []string{alias}
	write(t, filepath.Join(proj, "f"), "x", 0o600)
	if _, err := r.Check(Entry{Name: "f", Path: filepath.Join(proj, "f")}); err == nil {
		t.Error("a file in the real path of a forbidden symlink accepted")
	}
}

func TestExpand(t *testing.T) {
	if p, err := Expand("~/a/../b", "/h"); err != nil || p != "/h/b" {
		t.Errorf("%q %v", p, err)
	}
	if _, err := Expand("~/a", ""); err == nil {
		t.Error("~ without home")
	}
}
