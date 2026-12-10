package usb

import (
	"slices"
	"strings"
	"testing"
)

// FuzzParseList: the setting devices reads or fails, never panics; what
// reads FormatList writes so that it reads again the same, and each
// entry is something a udev rule takes as it is (no quote, no comma, no
// line end).
func FuzzParseList(f *testing.F) {
	for _, s := range []string{
		"0fcf:1009", "0403:6010:FT1234", "0fcf:1009, 0403:6010:A.b_c+d-1", "none", "",
		"0fcf:1009:x\"", "0fcf:1009:a,b", "0FCF:1009 0fcf:1009", "+fcf:1009", "0fcf:1009:" + strings.Repeat("a", 65),
		"0x0f:1009", "0fcf:1009:a\nSUBSYSTEM", " 0fcf:1009 ", "0fcf:1009:a:b",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, v string) {
		ss, err := ParseList(v)
		if err != nil {
			return
		}
		for i, s := range ss {
			if s.Serial != "" && !validSerial(s.Serial) {
				t.Fatalf("%q: serial %q", v, s.Serial)
			}
			if slices.Contains(ss[:i], s) {
				t.Fatalf("%q: %v twice", v, s)
			}
			r := SpecRule(s, "alice")
			if strings.ContainsAny(r, "\n\r") || strings.Count(r, `"`)%2 != 0 {
				t.Fatalf("%q: rule %q", v, r)
			}
		}
		out := FormatList(ss)
		ss2, err := ParseList(out)
		if err != nil || !slices.Equal(ss, ss2) {
			t.Fatalf("%q: FormatList %q reads as %v (%v), want %v", v, out, ss2, err, ss)
		}
	})
}

// FuzzUpdateRules: whatever RuleFile holds, UpdateRules changes only
// user's entries: the other users' stay as they were, so do the other
// lines, each added spec has its entry with SpecRule's rule.
func FuzzUpdateRules(f *testing.F) {
	full := FormatRules([]Given{
		{User: "bob", Spec: Spec{Vendor: 0x0fcf, Product: 0x1009}, Rule: SpecRule(Spec{Vendor: 0x0fcf, Product: 0x1009}, "bob")},
		{User: "alice", Spec: Spec{Vendor: 0x0403, Product: 0x6010, Serial: "FT1"}, Rule: "x"},
	}, []string{"# own line", `SUBSYSTEM=="usb", MODE="0666"`})
	for _, s := range [][2]string{
		{full, "alice"}, {"", "alice"}, {"# vmchamp alice 0fcf:1009", "alice"}, {"# vmchamp alice\n# vmchamp bob 0fcf:1009\nr\n", "bob"},
		{full, "a\nb"}, {"# vmchamp alice 0fcf:1009\n", "alice"},
	} {
		f.Add(s[0], s[1], "0fcf:1009,0403:6010:S1", true)
	}
	f.Fuzz(func(t *testing.T, content, user, add string, keepAll bool) {
		specs, err := ParseList(add)
		if err != nil {
			return
		}
		out, added, _, changed := UpdateRules(content, user, specs, func(Spec) bool { return keepAll })
		if !changed {
			if out != content {
				t.Fatalf("not changed, yet %q became %q", content, out)
			}
			return
		}
		if !plainName(user) {
			t.Fatalf("changed for user %q", user)
		}
		before, otherBefore := ParseRules(content)
		after, otherAfter := ParseRules(out)
		var othersB, othersA []Given
		for _, g := range before {
			if g.User != user {
				othersB = append(othersB, g)
			}
		}
		for _, g := range after {
			if g.User != user {
				othersA = append(othersA, g)
			}
		}
		if !slices.Equal(othersB, othersA) {
			t.Fatalf("%q -> %q: other users' entries %v became %v", content, out, othersB, othersA)
		}
		if !slices.Equal(otherBefore, otherAfter) {
			t.Fatalf("%q -> %q: other lines %q became %q", content, out, otherBefore, otherAfter)
		}
		for _, sp := range added {
			if !slices.Contains(after, Given{User: user, Spec: sp, Rule: SpecRule(sp, user)}) {
				t.Fatalf("%q -> %q: no entry for %v", content, out, sp)
			}
		}
	})
}
