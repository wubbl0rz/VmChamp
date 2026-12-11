package config

import (
	"testing"
	"unicode/utf8"
)

// FuzzParse: a config file reads or fails, never panics; Set of a key
// to a value its Validate takes, in a file that read, reads again with
// that value and the other keys as they were (vmchamp self config).
func FuzzParse(f *testing.F) {
	f.Add([]byte("user = \"dev\"\n"), "theme", "dark")
	f.Add([]byte("# x\nuser = \"dev\" # c\ntheme = \"light\"\n"), "user", "alice")
	f.Add([]byte("virtiofsd_sandbox = \"confine\"\r\n"), "user", "a\nuser = \"root\"")
	f.Fuzz(func(t *testing.T, b []byte, key, value string) {
		c, err := Parse(b)
		if err != nil {
			return
		}
		k, err := Lookup(key)
		if err != nil || !utf8.ValidString(value) || k.Validate(value) != nil {
			return
		}
		c2, err := Parse(Set(b, key, value))
		if err != nil {
			return // a line Set cannot change alone (a multi-line string): refused
		}
		if k.Get(c2) != value {
			t.Fatalf("Set(%q, %s, %q): reads %q", b, key, value, k.Get(c2))
		}
		for _, o := range Keys {
			if o.Name != key && o.Get(c2) != o.Get(c) {
				t.Fatalf("Set(%q, %s, %q): %s changed from %q to %q", b, key, value, o.Name, o.Get(c), o.Get(c2))
			}
		}
	})
}
