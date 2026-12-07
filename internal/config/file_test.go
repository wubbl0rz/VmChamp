package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// Every key is whole: a description, a default it takes, completion
// values it takes; none is called as a subcommand of vmchamp self config.
func TestKeys(t *testing.T) {
	if !slices.Equal(KeyNames(), []string{"user", "virtiofsd_sandbox", "theme"}) {
		t.Errorf("KeyNames = %q", KeyNames())
	}
	for _, k := range Keys {
		if k.Name == "edit" || k.Description == "" || k.Validate == nil || k.get == nil || k.set == nil {
			t.Errorf("key %+v", k)
		}
		if err := k.Validate(k.Default); err != nil {
			t.Errorf("%s: default %q: %v", k.Name, k.Default, err)
		}
		for _, v := range k.Values {
			if err := k.Validate(v); err != nil {
				t.Errorf("%s: value %q: %v", k.Name, v, err)
			}
		}
		if got := k.Get(Default()); got != k.Default {
			t.Errorf("%s: Get(Default()) = %q", k.Name, got)
		}
	}
	k, err := Lookup("user")
	if err != nil || k.Default != project.DefaultUser || k.Consequence == "" {
		t.Errorf("Lookup(user) = %+v, %v", k, err)
	}
	if _, err := Lookup("foo"); err == nil || err.Error() != `unknown key "foo": the keys are user, virtiofsd_sandbox, theme` {
		t.Errorf("Lookup(foo): %v", err)
	}
}

func TestOrigin(t *testing.T) {
	for in, want := range map[string]int{
		"":                         0,
		"# user=x\n":               0,
		"user=a\n":                 1,
		"# c\n\n user = a\n":       3,
		"user=a\n# c\nuser=b\n":    3,
		"user=a\r\n\r\nuser=b\r\n": 3,
		"user=a\n# c\nuser=b":      3,
		"# only\n  # user=a\n\n\n": 0,
	} {
		if got := Origin([]byte(in), "user"); got != want {
			t.Errorf("Origin(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestSet(t *testing.T) {
	for _, c := range []struct {
		in, want string
		others   []int
	}{
		// No file, an empty one: one line.
		{"", "user=bob\n", nil},
		// Appended at the end, comments and blank lines kept.
		{"# mine\n\n# more\n", "# mine\n\n# more\nuser=bob\n", nil},
		{"# no newline", "# no newline\nuser=bob\n", nil},
		// The line replaced in place, its spacing kept, the rest too.
		{"# a\nuser=x\n# b\n", "# a\nuser=bob\n# b\n", nil},
		{"  user =  x  \n", "  user =  bob\n", nil},
		{"user=x", "user=bob", nil},
		{"user=\n", "user=bob\n", nil},
		// CRLF stays CRLF.
		{"# a\r\nuser=x\r\n# b\r\n", "# a\r\nuser=bob\r\n# b\r\n", nil},
		{"# a\r\n", "# a\r\nuser=bob\r\n", nil},
		// Duplicates: the last one, which counts, is replaced.
		{"user=a\n# c\nuser=b\n", "user=a\n# c\nuser=bob\n", []int{1}},
		{"user=a\nuser=b\nuser=c\n", "user=a\nuser=b\nuser=bob\n", []int{1, 2}},
	} {
		got, others := Set([]byte(c.in), "user", "bob")
		if string(got) != c.want || !slices.Equal(others, c.others) {
			t.Errorf("Set(%q) = %q, %v; want %q, %v", c.in, got, others, c.want, c.others)
		}
		if cfg, err := Parse(got); err != nil || cfg.User != "bob" {
			t.Errorf("Set(%q) parses as %+v, %v", c.in, cfg, err)
		}
	}
}

func TestUnset(t *testing.T) {
	for _, c := range []struct {
		in, want string
		removed  []int
	}{
		{"", "", nil},
		{"# a\n", "# a\n", nil},
		{"user=a\n", "", []int{1}},
		{"# a\n\nuser=a\n# b\n", "# a\n\n# b\n", []int{3}},
		{"user=a\n# c\n user = b", "# c\n", []int{1, 3}},
		{"# a\r\nuser=a\r\n# b\r\n", "# a\r\n# b\r\n", []int{2}},
		{"# user=a\n", "# user=a\n", nil},
	} {
		got, removed := Unset([]byte(c.in), "user")
		if string(got) != c.want || !slices.Equal(removed, c.removed) {
			t.Errorf("Unset(%q) = %q, %v; want %q, %v", c.in, got, removed, c.want, c.removed)
		}
	}
}

// The template is the defaults, every key in it.
func TestTemplate(t *testing.T) {
	b := Template()
	c, err := Parse(b)
	if err != nil || *c != *Default() {
		t.Fatalf("Template parses as %+v, %v:\n%s", c, err, b)
	}
	for _, k := range Keys {
		if !slices.Contains(lines(b), "#"+k.Name+"="+k.Default) {
			t.Errorf("no #%s=%s in:\n%s", k.Name, k.Default, b)
		}
	}
}

func TestWriteFile(t *testing.T) {
	dir := t.TempDir()
	// Made with its dirs, only the user's (HF-4): 0600 in 0700.
	path := filepath.Join(dir, "a", "b", "config")
	if err := WriteFile(path, []byte("user=x\n")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("new file: %v, %v", fi, err)
	}
	for _, d := range []string{filepath.Join(dir, "a"), filepath.Join(dir, "a", "b")} {
		if fi, err := os.Stat(d); err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("new dir %s: %v, %v", d, fi, err)
		}
	}
	// The mode stays, no temp file is left.
	os.Chmod(path, 0o640)
	if err := WriteFile(path, []byte("user=y\n")); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, want 0640", fi.Mode())
	}
	if b, _ := os.ReadFile(path); string(b) != "user=y\n" {
		t.Errorf("content %q", b)
	}
	if es, _ := os.ReadDir(filepath.Dir(path)); len(es) != 1 {
		t.Errorf("files left: %v", es)
	}
	// A symlink stays one: the file it points to is written.
	link := filepath.Join(dir, "link")
	os.Symlink(path, link)
	if err := WriteFile(link, []byte("user=z\n")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("link replaced: %v, %v", fi, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "user=z\n" {
		t.Errorf("through the link: %q", b)
	}
}

func TestReadFile(t *testing.T) {
	if b, err := ReadFile(filepath.Join(t.TempDir(), "none")); b != nil || err != nil {
		t.Errorf("no file: %q, %v", b, err)
	}
}

// A key given twice: the last line counts.
func TestParseLastWins(t *testing.T) {
	if c, err := Parse([]byte("user=alice\n# c\nuser=bob\r\n")); err != nil || c.User != "bob" {
		t.Errorf("%+v, %v", c, err)
	}
}
