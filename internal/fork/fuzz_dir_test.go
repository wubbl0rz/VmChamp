package fork

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// FuzzResolveDir: a directory a manifest names resolves to an absolute,
// clean path that is neither / nor the home, or is refused.
func FuzzResolveDir(f *testing.F) {
	for _, s := range []string{"~", "~/p", "p", "/abs/p", "~user/p", "../..", "~/..", "~/../../etc", ".", "/", "//", "~/./", "a/../../.."} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		home := "/home/u"
		d, err := ResolveDir(raw, home)
		if err != nil {
			return
		}
		if !filepath.IsAbs(d) || filepath.Clean(d) != d || d == "/" || d == home {
			t.Fatalf("ResolveDir(%q) = %q", raw, d)
		}
	})
}

// FuzzGroupsSent: the groups a source sends (GlobalBlocks of its file)
// read on the target as the same groups (PlanGroups adds them all to an
// empty file), and AppendGroups writes a file that reads with the
// target's groups and those, nothing else.
func FuzzGroupsSent(f *testing.F) {
	for _, s := range []string{
		"group @office\n include 10.10.0.0/16\n exclude 10.10.5.0/24\n",
		"group @p\n include 80\n include 8000-8100\n\ngroup @n\n include *.example.com\n",
		"group @a # c\n  include 1.2.3.4\ngroup @b\n include @a\n",
		"group @x\n include 1.2.3.4/32\nallow ip/tcp @x:22\n",
	} {
		f.Add(s, "group @t\n include 192.168.0.0/16\n", "host")
	}
	f.Fuzz(func(t *testing.T, file, target, from string) {
		if strings.ContainsAny(from, "\n\r") {
			return // os.Hostname
		}
		gs, _ := egress.ParseGroups([]byte(file), egress.OriginGlobal)
		var names []string
		for _, g := range gs {
			if g.Broken == "" {
				names = append(names, g.Name)
			}
		}
		sent, err := GlobalBlocks(file, names)
		if err != nil {
			t.Fatalf("GlobalBlocks: %v", err)
		}
		p, err := PlanGroups(sent, "")
		if err != nil {
			t.Fatalf("%q sends %q, which does not read: %v", file, sent, err)
		}
		if len(p.Add) != len(names) {
			t.Fatalf("%q sends %q: adds %d, want %v", file, sent, len(p.Add), names)
		}
		have, terrs := egress.ParseGroups([]byte(target), egress.OriginGlobal)
		if len(terrs) > 0 {
			return
		}
		p, err = PlanGroups(sent, target)
		if err != nil {
			t.Fatal(err)
		}
		out := AppendGroups(target, p.Add, from)
		after, errs := egress.ParseGroups([]byte(out), egress.OriginGlobal)
		if len(errs) > 0 {
			t.Fatalf("AppendGroups(%q, %q) = %q: %v", target, sent, out, errs)
		}
		var want []string
		for _, g := range have {
			want = append(want, g.Name)
		}
		for _, g := range p.Add {
			want = append(want, g.Name)
		}
		var got []string
		for _, g := range after {
			got = append(got, g.Name)
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(want, got) {
			t.Fatalf("AppendGroups(%q, %q) = %q: groups %v, want %v", target, sent, out, got, want)
		}
	})
}
