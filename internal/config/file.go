package config

// Changing the file as vmchamp self config does: one key's line, the rest of
// the user's file (comments, order, blank lines, line ends) as it is.

import (
	"cmp"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/tomlkv"
)

// Origin is the line (1-based) of the file b that sets key; 0 for none:
// the default.
func Origin(b []byte, key string) int { return tomlkv.Line(b, key) }

// Set returns the file b with key set to value, the rest as it is: the
// line that sets it gets the new value, its spacing kept; else
// key = "value" is added as the last line. It checks neither key nor
// value.
func Set(b []byte, key, value string) []byte {
	kind := tomlkv.String
	if k, err := Lookup(key); err == nil {
		kind = k.Kind
	}
	return tomlkv.Set(b, key, tomlkv.Format(kind, value))
}

// Unset returns the file b without the line that sets key, the rest as
// it is; removed is its number (1-based), 0 if none did.
func Unset(b []byte, key string) (out []byte, removed int) { return tomlkv.Unset(b, key) }

// Template is a new file for vmchamp self config edit: every key commented
// out, with its description and default.
func Template() []byte {
	var b strings.Builder
	b.WriteString("# vmchamp's own settings, for every project: TOML.\n")
	b.WriteString("# Each line is key = \"value\". # starts a comment.\n")
	b.WriteString("# A key left out has its default. vmchamp self config lists the keys.\n")
	for _, k := range Keys {
		fmt.Fprintf(&b, "\n# %s: %s. Default: %s.\n# %s = %s\n", k.Name, k.Description, cmp.Or(k.Default, "none"), k.Name, tomlkv.Format(k.Kind, k.Default))
	}
	return []byte(b.String())
}

// WriteFile replaces the file at path by b at once: a new file in its
// dir with the old one's mode (else 0600: only the user reads vmchamp's
// config), renamed over it (over a symlink's target). The dir is made if
// missing (0700).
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
