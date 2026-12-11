package main

import (
	"strings"
	"testing"
)

// A # in the rule is refused (notes need --note), as is --note without a
// rule.
func TestFilterAddNoteErrors(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"filter", "add", "allow name/https a.example:@https # docs"}, `a note goes in --note: vmchamp filter add --note "…" <rule>`},
		{[]string{"filter", "add", "allow", "name/https", "a.example:@https", "#", "docs"}, "a note goes in --note"},
		{[]string{"filter", "add", "--note", "x"}, "filter add needs a RULE"},
		{[]string{"filter", "add"}, "filter add needs a RULE\n  vmchamp filter · picks from what was blocked"},
		{[]string{"filter", "add", "--top"}, "filter add needs a RULE"},
		{[]string{"filter", "--note", "x"}, "--top, --at and --note are options of filter add"},
		{[]string{"filter", "add", "--note", "a\nb", "allow", "name/https", "a.example:@https"}, "a note is one line"},
	} {
		_, stderr, code := runMain(t, c.args...)
		if code != 2 || !strings.Contains(stderr, c.want) {
			t.Errorf("%q: exit %d, %q; want 2 and %q", c.args, code, stderr, c.want)
		}
	}
}

// A suggested command is copyable: no #, shell-quoted only where needed.
func TestAddCommand(t *testing.T) {
	for _, c := range []struct{ opts, rule, note, want string }{
		{"", "allow name/https @debian:@https", "", "vmchamp filter add allow name/https @debian:@https"},
		{"--at 2 ", "allow name/https *.example.com:@https", "", "vmchamp filter add --at 2 allow name/https '*.example.com:@https'"},
		{"", "allow name/https @docker-hub:@https", "feature docker: Docker's pulls", `vmchamp filter add --note "feature docker: Docker's pulls" allow name/https @docker-hub:@https`},
		{"", "allow ip/tcp 1.2.3.4/32:22", `say "$x"`, `vmchamp filter add --note 'say "$x"' allow ip/tcp 1.2.3.4/32:22`},
	} {
		if got := addCommand(c.opts, c.rule, c.note); got != c.want {
			t.Errorf("addCommand(%q, %q, %q) = %s, want %s", c.opts, c.rule, c.note, got, c.want)
		}
	}
}
