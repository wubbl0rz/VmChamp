package guest

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

// FuzzHostAddCommand: the host command vmchamp-info offers to paste
// (its rule comes from names the machine looked up, its machine name
// from the host) is, as an interactive bash reads it, exactly the words
// vmchamp filter add [-m machine] [--at n] rule: nothing the shell
// expands, runs or splits.
func FuzzHostAddCommand(f *testing.F) {
	for _, s := range [][2]string{
		{"myapp", "allow name/https pypi.org:@https"},
		{"my app", "allow name/https $(touch x).org:@https"},
		{"", "allow name/https `id`.org:@https"},
		{"a'b", `allow name/https a"b'c!.org:@https`},
		{"x;y", "allow ip/tcp 1.2.3.4/32:5432 # \\"},
		{"-x", "allow name/https a\nb:@https"},
	} {
		f.Add(s[0], s[1], 0)
		f.Add(s[0], s[1], 3)
	}
	f.Fuzz(func(t *testing.T, machine, rule string, above int) {
		cmd := HostAddCommand(machine, rule, above)
		got, err := bashWords(cmd)
		if err != nil {
			t.Fatalf("HostAddCommand(%q, %q, %d) = %s: %v", machine, rule, above, cmd, err)
		}
		want := []string{"vmchamp", "filter", "add"}
		if machine != "" {
			want = append(want, "-m", machine)
		}
		if above > 0 {
			want = append(want, "--at", fmt.Sprint(above))
		}
		want = append(want, rule)
		if !slices.Equal(got, want) {
			t.Fatalf("HostAddCommand(%q, %q, %d) = %s: words %q", machine, rule, above, cmd, got)
		}
	})
}

// bashWords splits a command as an interactive bash reads it, for the
// quoting HostAddCommand uses: plain words, '...', "..." and \x. It is
// an error where bash would do more than take the text: an expansion
// ($, `, ! in double quotes or plain; ~, *, ?, [ plain), an operator
// (; & | < > ( ) plain), a comment, a line end outside quotes.
func bashWords(s string) ([]string, error) {
	var words []string
	var w strings.Builder
	in := false // in a word
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == ' ' || c == '\t':
			if in {
				words = append(words, w.String())
				w.Reset()
				in = false
			}
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, fmt.Errorf("open ' at %d", i)
			}
			w.WriteString(s[i+1 : i+1+j])
			i += j + 1
			in = true
		case c == '"':
			j := i + 1
			for ; j < len(s) && s[j] != '"'; j++ {
				if strings.IndexByte("$`\\!", s[j]) >= 0 {
					return nil, fmt.Errorf("%q in double quotes at %d", s[j], j)
				}
			}
			if j == len(s) {
				return nil, fmt.Errorf("open \" at %d", i)
			}
			w.WriteString(s[i+1 : j])
			i = j
			in = true
		case c == '\\':
			if i+1 == len(s) || s[i+1] == '\n' {
				return nil, fmt.Errorf("\\ at the end of a line at %d", i)
			}
			w.WriteByte(s[i+1])
			i++
			in = true
		case strings.IndexByte("$`!;&|<>()\n\r*?[", c) >= 0, c == '#' && !in, c == '~' && !in:
			return nil, fmt.Errorf("%q plain at %d", c, i)
		default:
			w.WriteByte(c)
			in = true
		}
	}
	if in {
		words = append(words, w.String())
	}
	return words, nil
}

// FuzzNetViews: whatever the host's bridge answers for vmchamp-info
// filter, filter test and filter blocked (JSON), the views read it or
// say they cannot, and write it without a panic, -v or not.
func FuzzNetViews(f *testing.F) {
	for _, s := range []string{
		`{"network":"filtered","rules":[{"num":1,"text":"allow name/https pypi.org:@https","words":"HTTPS to pypi.org"}],"groups":[{"name":"@https","kind":"ports","origin":"vmchamp","content":"443"}],"warnings":["w"]}`,
		`{"target":"https://pypi.org","query":"q","allowed":false,"answers":[{"ask":"allow name/https pypi.org:@https","group":"@pypi","ask_group":"allow name/https @pypi:@https","above":2,"rule":{"num":2,"text":"deny x"}},{"carries":"b","allowed":true,"rule":{"num":1}}],"network":"open"}`,
		`{"live":true,"targets":[{"target":"host:22","kinds":["tcp"],"count":1,"last":"2026-12-04T12:00:00Z"},{"target":"a.b","ask":"allow x","names":3,"denied_by":{"num":3,"text":"deny a.b"},"allowed_by":null}],"more":7}`,
		`{"depends":true,"answers":[{"by_address":[{"allowed":true,"rule":{"num":1}},{"broken":"b"}],"unless":"u"},{"refused":"r","by_address":null}]}`,
		`{"answers":[]}`,
		`{"answers":null,"targets":null,"rules":null}`,
	} {
		f.Add([]byte(s), "myapp")
	}
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, b []byte, name string) {
		fakeMachineName(t, name)
		var r NetRules
		if json.Unmarshal(b, &r) == nil {
			if err := WriteNetRules(io.Discard, &r); err != nil {
				t.Fatal(err)
			}
		}
		var nt NetTest
		if json.Unmarshal(b, &nt) == nil {
			for _, v := range []bool{false, true} {
				if err := WriteNetTest(io.Discard, &nt, v); err != nil {
					t.Fatal(err)
				}
			}
		}
		var bl NetBlocked
		if json.Unmarshal(b, &bl) == nil {
			for _, v := range []bool{false, true} {
				if err := WriteNetBlocked(io.Discard, &bl, now, v); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
}
