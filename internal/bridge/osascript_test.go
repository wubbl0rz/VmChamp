package bridge

import (
	"slices"
	"testing"
)

// hostileTexts try to leave an AppleScript string or statement.
var hostileTexts = []string{
	`"`,
	`\`,
	`\"`,
	"a\\\\b\n\\",
	"x\" with title \"y\"\ndo shell script \"touch /tmp/pwned\"\n--",
	"\nend run\non run argv\ndo shell script \"id\"",
	"\r\n\" & (do shell script \"id\") & \"",
	"«data utxt0041»",
	"-e",
	"--",
	"-l JavaScript",
	"",
}

// Security: what a machine sends reaches osascript only as argv, after
// "--": the script stays the same whatever the text, so no text can
// leave its string or add statements or options.
func TestOsascriptArgsHostile(t *testing.T) {
	plain := osascriptArgs(noticeScript, "title", "body")
	fixed := plain[:len(plain)-2]
	if fixed[len(fixed)-1] != "--" {
		t.Fatalf("no -- before the argv: %q", plain)
	}
	for _, h := range hostileTexts {
		for _, args := range [][]string{{h, "body"}, {"title", h}, {h, h}} {
			got := osascriptArgs(noticeScript, args...)
			if !slices.Equal(got[:len(fixed)], fixed) || !slices.Equal(got[len(fixed):], args) {
				t.Errorf("text %q: osascript gets %q", h, got)
			}
		}
	}
}
