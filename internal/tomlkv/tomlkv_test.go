package tomlkv

import (
	"strings"
	"testing"
)

// Format's values read back as Text gives them: strings of any
// character, numbers, booleans, lists.
func TestFormatRoundTrip(t *testing.T) {
	for _, c := range []struct {
		k    Kind
		text string
	}{
		{String, ""},
		{String, `a "quoted" \ back`},
		{String, "tab\tnew\nline\r\x01\x7f é"},
		{Int, "42"},
		{Bool, "false"},
		{List, ""},
		{List, "a,b-c"},
	} {
		b := []byte("k = " + Format(c.k, c.text) + "\n")
		m, err := Decode(b)
		if err != nil {
			t.Errorf("%q: %v", b, err)
			continue
		}
		if got, err := Text(c.k, m["k"]); err != nil || got != c.text {
			t.Errorf("%q: %q, %v; want %q", b, got, err, c.text)
		}
	}
}

func TestLine(t *testing.T) {
	b := []byte("# k = 1\nkk = 2\n  k=3\n[t]\nk = 4\n")
	if Line(b, "k") != 3 || Line(b, "kk") != 2 || Line(b, "t") != 4 || Line(b, "x") != 0 {
		t.Errorf("Line: %d %d %d", Line(b, "k"), Line(b, "kk"), Line(b, "t"))
	}
	if _, err := Decode([]byte("a = 1\nb = x\n")); err == nil || !strings.HasPrefix(err.Error(), "line 2: ") || !strings.Contains(err.Error(), "a string goes in quotes") {
		t.Errorf("Decode: %v", err)
	}
}
