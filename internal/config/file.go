package config

// Changing the file as vmchamp self config does: one key's line, the rest of
// the user's file (comments, order, blank lines, line ends) as it is.

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// lines splits b into its lines, without the line ends (\n, \r\n).
func lines(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	ls := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	for i, l := range ls {
		ls[i] = strings.TrimSuffix(l, "\r")
	}
	return ls
}

// parseLine reads one line: ok false for a blank or comment line.
func parseLine(line string) (k, v string, ok bool, err error) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false, nil
	}
	k, v, ok = strings.Cut(line, "=")
	if !ok {
		return "", "", false, errors.New("want key=value")
	}
	return strings.TrimSpace(k), strings.TrimSpace(v), true, nil
}

// Origin is the line (1-based) of the file b that sets key, the last if
// more do (as Parse takes it); 0 for none: the default.
func Origin(b []byte, key string) int {
	at := 0
	for n, line := range lines(b) {
		if k, _, ok, _ := parseLine(line); ok && k == key {
			at = n + 1
		}
	}
	return at
}

// Set returns the file b with key set to value, the rest as it is: the
// line that sets it (the last, which counts, if more do) gets the new
// value, its spacing kept; else key=value is added as the last line.
// others are the other lines (1-based) that set key: the last line
// wins over them. It checks neither key nor value.
func Set(b []byte, key, value string) (out []byte, others []int) {
	at := Origin(b, key)
	for n, line := range lines(b) {
		if k, _, ok, _ := parseLine(line); ok && k == key && n+1 != at {
			others = append(others, n+1)
		}
	}
	if at == 0 {
		s := string(b)
		if s != "" && !strings.HasSuffix(s, "\n") {
			s += lineEnd(b)
		}
		return []byte(s + key + "=" + value + lineEnd(b)), nil
	}
	ls := strings.SplitAfter(string(b), "\n")
	l := ls[at-1]
	end := l[len(strings.TrimRight(l, "\r\n")):]
	l = strings.TrimSuffix(l, end)
	i := strings.Index(l, "=") + 1
	space := len(l[i:]) - len(strings.TrimLeft(l[i:], " \t"))
	ls[at-1] = l[:i+space] + value + end
	return []byte(strings.Join(ls, "")), others
}

// Unset returns the file b without the lines that set key (all of them:
// else an earlier one would count), the rest as it is; removed are their
// numbers (1-based).
func Unset(b []byte, key string) (out []byte, removed []int) {
	var keep strings.Builder
	for n, line := range strings.SplitAfter(string(b), "\n") {
		if k, _, ok, _ := parseLine(line); ok && k == key {
			removed = append(removed, n+1)
			continue
		}
		keep.WriteString(line)
	}
	return []byte(keep.String()), removed
}

// lineEnd is the line end of b: \r\n if its first line has it, else \n.
func lineEnd(b []byte) string {
	if i := bytes.IndexByte(b, '\n'); i > 0 && b[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

// Template is a new file for vmchamp self config edit: every key commented
// out, with its description and default.
func Template() []byte {
	var b strings.Builder
	b.WriteString("# vmchamp's own settings, for every project.\n")
	b.WriteString("# Each line is key=value. # starts a comment.\n")
	b.WriteString("# A key left out has its default. vmchamp self config lists the keys.\n")
	for _, k := range Keys {
		fmt.Fprintf(&b, "\n# %s: %s. Default: %s.\n#%s=%s\n", k.Name, k.Description, k.Default, k.Name, k.Default)
	}
	return []byte(b.String())
}

// WriteFile replaces the file at path by b at once: a new file in its
// dir, with the old one's mode (a new one 0600: only the user reads
// vmchamp's config), renamed over it (over
// the file a symlink points to). The dir is made if missing (0700).
func WriteFile(path string, b []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	mode := fs.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}
