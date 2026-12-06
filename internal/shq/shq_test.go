package shq

import (
	"os/exec"
	"testing"
)

func TestQuote(t *testing.T) {
	for in, want := range map[string]string{
		"":       "''",
		"a":      "'a'",
		"it's":   `'it'\''s'`,
		"$HOME":  "'$HOME'",
		"a b\nc": "'a b\nc'",
	} {
		if got := Quote(in); got != want {
			t.Errorf("Quote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestWord(t *testing.T) {
	for in, want := range map[string]string{
		"/a/b-c.d":     "/a/b-c.d",
		"/src/a-b_c.d": "/src/a-b_c.d",
		"a,b%c=d:e@f+": "a,b%c=d:e@f+",
		"/a b":         "'/a b'",
		"it's":         `'it'\''s'`,
		"~/x":          "'~/x'",
		"a*":           "'a*'",
		"":             "''",
	} {
		if got := Word(in); got != want {
			t.Errorf("Word(%q) = %s, want %s", in, got, want)
		}
	}
}

// What sh makes of the quoted words is the words.
func TestQuoteSh(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	for _, in := range []string{"", "it's", "a b", `$(x) "y" \z`, "~/x", "a,b%c", "*"} {
		for _, q := range []string{Quote(in), Word(in)} {
			out, err := exec.Command("sh", "-c", "printf %s "+q).Output()
			if err != nil || string(out) != in {
				t.Errorf("sh printf %s = %q, %v; want %q", q, out, err, in)
			}
		}
	}
}
