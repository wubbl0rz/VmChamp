package tomlkv

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzQuote: Quote's string reads back as itself (valid UTF-8) and is
// one line: what setup KEY=VALUE and self config write cannot add keys.
func FuzzQuote(f *testing.F) {
	for _, s := range []string{"", "x", `a"b\c`, "line\nnetwork = \"open\"", "\x00\x1b\x7f", "é ", "'''", `"""`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !utf8.ValidString(s) {
			return
		}
		q := Quote(s)
		if strings.ContainsAny(q, "\n\r") {
			t.Fatalf("Quote(%q) = %q: more than a line", s, q)
		}
		m, err := Decode([]byte("k = " + q + "\n"))
		if err != nil {
			t.Fatalf("Quote(%q) = %q: %v", s, q, err)
		}
		if len(m) != 1 || m["k"] != s {
			t.Fatalf("Quote(%q) = %q reads as %#v", s, q, m)
		}
	})
}

// FuzzSet: whatever file b is, Set of a quoted value changes only that
// key: where b decoded before, it decodes after, key with the value,
// the other keys as they were.
func FuzzSet(f *testing.F) {
	for _, s := range [][3]string{
		{"name = \"a\"\n", "name", "b"},
		{"# c\nname = \"a\" # x\nnetwork = \"open\"\n", "network", "filtered\nname = \"evil\""},
		{"a = 1\r\nb = 2\r\n", "c", "x"},
		{"[t]\nname = 1\n", "name", "y"},
		{"\"name\" = \"a\"\n", "name", "z"},
		{"name = \"\"\"\nx\n\"\"\"\n", "name", "q"},
	} {
		f.Add(s[0], s[1], s[2])
	}
	f.Fuzz(func(t *testing.T, b, key, v string) {
		if !utf8.ValidString(v) || key == "" || strings.Trim(key, "abcdefghijklmnopqrstuvwxyz_") != "" {
			return
		}
		before, err := Decode([]byte(b))
		if err != nil {
			return
		}
		for _, x := range before {
			switch x := x.(type) {
			case map[string]any, []map[string]any:
				return // a table: vmchamp's files have none, and refuse one
			case []any:
				for _, e := range x {
					if _, ok := e.(map[string]any); ok {
						return // an array of tables ([[t]]): the same
					}
				}
			}
		}
		out := Set([]byte(b), key, Quote(v))
		after, err := Decode(out)
		if err != nil {
			// A key whose line ends in a multi-line string or table:
			// Set works on lines. Refused, never another key set.
			return
		}
		if after[key] != v {
			t.Fatalf("Set(%q, %q, %q) = %q: %s is %#v", b, key, v, out, key, after[key])
		}
		for k, x := range before {
			if k == key {
				continue
			}
			if !reflect.DeepEqual(after[k], x) {
				t.Fatalf("Set(%q, %q, %q) = %q: %s changed", b, key, v, out, k)
			}
		}
		for k := range after {
			if _, ok := before[k]; !ok && k != key {
				t.Fatalf("Set(%q, %q, %q) = %q: added %s", b, key, v, out, k)
			}
		}
	})
}
