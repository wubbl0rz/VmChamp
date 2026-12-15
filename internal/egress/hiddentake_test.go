package egress

import (
	"slices"
	"strings"
	"testing"
)

// HiddenTakes: a rule naming a group of vmchamp's that the user's hides
// would take the target with vmchamp's, though the user's does not.
func TestHiddenTakes(t *testing.T) {
	https := func(n string) Query { return Query{Proto: "tcp", Name: n, Port: 443, Carries: WhatTLS} }
	mine := []Group{global("@github", "example.org")}
	for _, c := range []struct {
		what   string
		levels []Group
		rules  string
		q      Query
		want   []string
	}{
		{what: "denied", levels: mine,
			rules: "allow name/https example.com:@https\nallow name/https pypi.org:@https\nallow name/https @github:@https\n",
			q:     https("github.com"),
			want:  []string{"@github: the vmchamp @github would take github.com in rule 3, but yours (the global groups) hides it; rename yours to use the vmchamp one"}},
		{what: "a later rule decides", levels: mine,
			rules: "allow name/https @github:@https\ndeny name/https *:@https\n",
			q:     https("github.com"),
			want:  []string{"@github: the vmchamp @github would take github.com in rule 1, but yours (the global groups) hides it; rename yours to use the vmchamp one"}},
		{what: "a deny of the group", levels: mine,
			rules: "deny name/https @github:@https\nallow name/https *:@https\n",
			q:     https("github.com"),
			want:  []string{"@github: the vmchamp @github would take github.com in rule 1, but yours (the global groups) hides it; rename yours to use the vmchamp one"}},
		{what: "vmchamp's would not take it either", levels: mine,
			rules: "allow name/https @github:@https\n",
			q:     https("nothing.example")},
		{what: "the user's takes it (the deciding rule's own warning)", levels: mine,
			rules: "allow name/https @github:@https\n",
			q:     https("example.org")},
		{what: "a rule above decides first", levels: mine,
			rules: "deny name/https github.com:@https\nallow name/https @github:@https\n",
			q:     https("github.com")},
		{what: "no rule names it", levels: mine,
			rules: "allow name/https example.com:@https\n",
			q:     https("github.com")},
		{what: "nothing hidden",
			rules: "allow name/https example.com:@https\n",
			q:     https("github.com")},
		{what: "a port group", rules: "allow ip/tcp 10.0.0.0/8:@ssh\n\ngroup @ssh\n  include 2222\n",
			q:    Query{Proto: "tcp", Addr: mustAddr("10.1.2.3"), Port: 22},
			want: []string{"@ssh: the vmchamp @ssh would take 10.1.2.3 in rule 1, but yours (the global groups) hides it; rename yours to use the vmchamp one"}},
	} {
		rs, errs := parseG([]byte(c.rules), []GroupSource{Shipped(nil, ""), StaticSource(c.levels...)})
		if errs != nil {
			t.Fatalf("%s: %v", c.what, errs)
		}
		var got []string
		for _, h := range rs.HiddenTakes(c.q, nil) {
			got = append(got, h.String())
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s:\n%s\nwant\n%s", c.what, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
		// rs itself still goes by the user's group.
		if e := rs.Explain(https("github.com"), nil); e.Allowed && e.Rule != nil && e.Rule.Target == "@github" && c.levels != nil {
			t.Errorf("%s: the user's @github took github.com", c.what)
		}
	}
}
