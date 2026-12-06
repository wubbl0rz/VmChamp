package main

import (
	"strings"
	"testing"
)

// filter add takes a note only with --note: a # in the rule is
// refused (also quoted as one argument), --note with --for or without
// a rule too; --note is filter add's.
func TestFilterAddNoteErrors(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"filter", "add", "allow name/https a.example:@https # docs"}, `a note goes in --note: vmchamp filter add --note "…" <rule>`},
		{[]string{"filter", "add", "allow", "name/https", "a.example:@https", "#", "docs"}, "a note goes in --note"},
		{[]string{"filter", "add", "--for", "10m", "--note", "x", "allow", "name/https", "a.example:@https"}, "it keeps no note (no --note with it)"},
		{[]string{"filter", "add", "--note", "x"}, "which rule?"},
		{[]string{"filter", "--note", "x"}, "--top, --at, --for and --note are options of filter add"},
		{[]string{"filter", "add", "--note", "a\nb", "allow", "name/https", "a.example:@https"}, "a note is one line"},
	} {
		_, stderr, code := runMain(t, c.args...)
		if code != 2 || !strings.Contains(stderr, c.want) {
			t.Errorf("%q: exit %d, %q; want 2 and %q", c.args, code, stderr, c.want)
		}
	}
}

// The command a suggestion prints is copyable: no #, the rule bare but
// for a word the shell would change, the note quoted.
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
