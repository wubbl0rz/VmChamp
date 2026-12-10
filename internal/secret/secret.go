// Package secret is the host side of vmchamp-secret: a project's list of
// secrets, each by a NAME with a comment, that a machine may ask for (the
// bridge asks the user first). A secret comes from a host file, the
// desktop's keyring (the Secret Service), rbw, or a command of the user's
// (source.go): it is read only after the yes. The list lives in its own file beside
// the project's settings (project.SecretsFile), never in the project dir or
// the machine's home: both are writable from inside the machine.
//
// What it guards: the machine never names a path, only a NAME of the
// list; the path is resolved and checked on the host at every read
// (Check, Read). Files under anything a machine can write are refused, so
// a machine cannot swap a listed file for a symlink to another one.
package secret

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
)

// MaxSecret is the most bytes a secret may have.
const MaxSecret = 64 << 10

// MaxEntries is the most names a project lists.
const MaxEntries = 64

// MaxName is the longest NAME; MaxComment the most runes of a comment.
const MaxName, MaxComment = 32, 80

// MaxPath is the longest path a list holds, in bytes.
const MaxPath = 4096

// Entry is one listed secret. Exactly one of Path, From and Cmd says
// where it comes from (Kind).
type Entry struct {
	Name    string   // ValidName
	Path    string   // a file as the user gave it: absolute, or under ~ (Expand)
	From    string   // a reference (CheckFrom): keyring:ATTR=VALUE,… or rbw:NAME[#FIELD]
	Cmd     []string // a command of the user's (CheckCmd): the program and its arguments
	Comment string   // CheckComment; the machine sees it
}

// ValidName tells whether n may name a file: [a-z0-9][a-z0-9._-]{0,31}. It
// travels as is in the bridge's protocol and the completion.
func ValidName(n string) bool {
	if n == "" || len(n) > MaxName {
		return false
	}
	for i := 0; i < len(n); i++ {
		c := n[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case i > 0 && (c == '.' || c == '_' || c == '-'):
		default:
			return false
		}
	}
	return true
}

// NameRule says ValidName's rule in words, for errors.
const NameRule = "a name is 1 to 32 of a-z, 0-9, '.', '_' and '-', starting with a letter or digit"

// CheckComment accepts a comment of at most MaxComment runes of UTF-8,
// without control or invisible characters (format characters, blank
// letters, a combining mark at the start): the machine sees the comment
// in completion and must not be shown one text as another.
func CheckComment(c string) error {
	switch {
	case !utf8.ValidString(c):
		return errors.New("the comment is not UTF-8")
	case utf8.RuneCountInString(c) > MaxComment:
		return fmt.Errorf("the comment is longer than %d characters", MaxComment)
	}
	for i, r := range c {
		switch {
		case unicode.IsControl(r):
			return fmt.Errorf("the comment has a control character (%U)", r)
		case unicode.Is(unicode.Cf, r), r == 0x2028, r == 0x2029, blankRunes[r]:
			return fmt.Errorf("the comment has an invisible character (%U)", r)
		case i == 0 && unicode.Is(unicode.M, r):
			return fmt.Errorf("the comment starts with a combining mark (%U)", r)
		case unicode.IsSpace(r) && r != ' ':
			return fmt.Errorf("the comment has a space character other than a plain space (%U)", r)
		}
	}
	return nil
}

// blankRunes show as nothing in most fonts (as package bridge's).
var blankRunes = map[rune]bool{0x3164: true, 0x115F: true, 0x1160: true, 0xFFA0: true, 0x2800: true, 0x034F: true}

// CheckPathText accepts what a list may hold as a path: absolute, or
// "~" or "~/…"; UTF-8 without control characters, at most MaxPath bytes.
// No $VAR: it is taken as is.
func CheckPathText(p string) error {
	switch {
	case p == "":
		return errors.New("the path is empty")
	case len(p) > MaxPath:
		return fmt.Errorf("the path is longer than %d bytes", MaxPath)
	case !utf8.ValidString(p):
		return errors.New("the path is not UTF-8")
	case strings.IndexFunc(p, unicode.IsControl) >= 0:
		return errors.New("the path has a control character")
	case p == "~", strings.HasPrefix(p, "~/"), strings.HasPrefix(p, "/"):
		return nil
	}
	return errors.New("the path must be absolute or start with ~/")
}

// Check checks e as the list must hold it.
func (e Entry) Check() error {
	if !ValidName(e.Name) {
		return fmt.Errorf("%q: %s", e.Name, NameRule)
	}
	n := 0
	for _, set := range []bool{e.Path != "", e.From != "", e.Cmd != nil} {
		if set {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("%s: give one of a path, a reference (from) or a command (cmd)", e.Name)
	}
	var err error
	switch e.Kind() {
	case KindFile:
		err = CheckPathText(e.Path)
	case KindCmd:
		err = CheckCmd(e.Cmd)
	default:
		err = CheckFrom(e.From)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", e.Name, err)
	}
	if err := CheckComment(e.Comment); err != nil {
		return fmt.Errorf("%s: %w", e.Name, err)
	}
	return nil
}

// fileEntry is an entry as the file holds it, under [NAME].
type fileEntry struct {
	Path    string   `toml:"path"`
	From    string   `toml:"from"`
	Cmd     []string `toml:"cmd"`
	Comment string   `toml:"comment"`
}

// Parse reads a list as Format writes it, strictly: unknown keys, bad
// names, paths or comments and more than MaxEntries are errors. The
// entries come sorted by name.
func Parse(b []byte) ([]Entry, error) {
	var m map[string]fileEntry
	d := toml.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return nil, err
	}
	if len(m) > MaxEntries {
		return nil, fmt.Errorf("%d names, at most %d", len(m), MaxEntries)
	}
	var es []Entry
	for n, f := range m {
		e := Entry{Name: n, Path: f.Path, From: f.From, Cmd: f.Cmd, Comment: f.Comment}
		if err := e.Check(); err != nil {
			return nil, err
		}
		es = append(es, e)
	}
	slices.SortFunc(es, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	return es, nil
}

// header starts the file.
const header = "# vmchamp secrets of a project: what a machine may ask for, by name.\n# Change them with: vmchamp secret add|rm. The machine sees names and comments.\n"

// Format is the file of es, sorted by name.
func Format(es []Entry) []byte {
	es = slices.Clone(es)
	slices.SortFunc(es, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	var b strings.Builder
	b.WriteString(header)
	for _, e := range es {
		key := e.Name
		if strings.Contains(key, ".") {
			key = tomlString(key)
		}
		fmt.Fprintf(&b, "\n[%s]\n", key)
		switch e.Kind() {
		case KindFile:
			fmt.Fprintf(&b, "path = %s\n", tomlString(e.Path))
		case KindCmd:
			q := make([]string, len(e.Cmd))
			for i, a := range e.Cmd {
				q[i] = tomlString(a)
			}
			fmt.Fprintf(&b, "cmd = [%s]\n", strings.Join(q, ", "))
		default:
			fmt.Fprintf(&b, "from = %s\n", tomlString(e.From))
		}
		if e.Comment != "" {
			fmt.Fprintf(&b, "comment = %s\n", tomlString(e.Comment))
		}
	}
	return []byte(b.String())
}

// tomlString is s as a TOML basic string; CheckPathText and
// CheckComment keep control characters out, escaped here all the same.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, "\\u%04X", r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Load reads the list at path; no file is an empty list.
func Load(path string) ([]Entry, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	es, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return es, nil
}

// Save writes es to path (0600), whole or not at all; no entries
// remove the file.
func Save(path string, es []Entry) error {
	if len(es) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if len(es) > MaxEntries {
		return fmt.Errorf("at most %d names", MaxEntries)
	}
	return fsutil.WriteFile(path, Format(es), 0o600)
}

// Find is the entry of name in es.
func Find(es []Entry, name string) (Entry, bool) {
	i := slices.IndexFunc(es, func(e Entry) bool { return e.Name == name })
	if i < 0 {
		return Entry{}, false
	}
	return es[i], true
}
