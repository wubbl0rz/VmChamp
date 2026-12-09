package manpage

import (
	"strings"
	"testing"
)

// FuzzRender: any markdown renders, never panics, and no line of the
// body starts a roff request it did not mean ('.' or '\” at a line's
// start come from Render's own requests only: escape guards text).
func FuzzRender(f *testing.F) {
	for _, s := range []string{
		"Some *text* with `code` and a [link](vmchamp-setup.md).\n\n- a\n- b\n\n| a | b |\n|---|---|\n| 1 | 2 |\n",
		"```\n.TH x\n'br\n```\n\n.SH evil\n\n'x\n",
		"## Heading\n\n1. one\n2. two\n\n> quote\n",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, md string) {
		out := Render(Page{Name: "vmchamp-x", Section: 1, Summary: "s", Markdown: md, Link: func(string) string { return "" }})
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, ".") {
				req, _, _ := strings.Cut(strings.TrimPrefix(l, "."), " ")
				if !knownRequest[req] {
					t.Fatalf("request %q from %q", l, md)
				}
			}
			if strings.HasPrefix(l, "'") {
				t.Fatalf("line %q from %q", l, md)
			}
		}
	})
}

// knownRequest are the requests Render writes itself.
var knownRequest = map[string]bool{"\\\"": true, "TH": true, "nh": true, "ds": true, "ad": true, "SH": true, "nf": true, "fi": true, "BR": true, "PP": true, "RS": true, "RE": true, "SS": true, "PD": true, "IP": true, "TP": true, "br": true}
